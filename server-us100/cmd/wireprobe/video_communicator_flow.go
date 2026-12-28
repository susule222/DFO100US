package main

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"
)

const videoCommunicatorFee uint32 = 10000

var videoCommunicatorEventSeq atomic.Uint64

// isVideoCommunicatorHologramNPC reports whether npc is a dynamically spawned
// hologram NPC summoned by Mia's Video Communicator (e.g. 2000 for Q3734/Q3735
// Melvin Richter, 2001 for Q3741/Q3742).
func isVideoCommunicatorHologramNPC(npc uint32) bool {
	return npc >= 2000 && npc <= 2099
}

// handleVideoCommunicator processes CMD 467 (0x1D3, Mia's Video Communicator):
// deducts 10,000 gold atomically, replies with ACK 467 so the client updates
// its gold balance and spawns the hologram NPC, and settles any active
// [meet npc] quest targeting a hologram NPC (2000..2099).
func (w *worldSession) handleVideoCommunicator(ctx context.Context, rawFrame, plaintext []byte, now time.Time) ([]outboundPacket, uint16, error) {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil, 4, fmt.Errorf("video communicator requires an active character")
	}
	if w.activeDungeon != nil {
		return nil, 4, fmt.Errorf("video communicator is only available in town")
	}
	if err := protocol.DecodeVideoCommunicatorRequest(plaintext); err != nil {
		return nil, 4, err
	}

	seq := videoCommunicatorEventSeq.Add(1)
	eventKey := fmt.Sprintf("video_comm/%d/%d/%d/%x", w.role.ID, now.UnixNano(), seq, sha256.Sum256(rawFrame))

	var (
		refuseCode uint16
		afterGold  uint32
	)
	saved, applied, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-video-communicator-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, berr := inventory.ReadBag(current.State)
		if berr != nil {
			return nil, nil, berr
		}
		if bag.Gold < videoCommunicatorFee {
			refuseCode = 10
			return nil, nil, fmt.Errorf("insufficient gold: have %d need %d", bag.Gold, videoCommunicatorFee)
		}
		bag.Gold -= videoCommunicatorFee
		afterGold = bag.Gold

		updated, serr := inventory.SaveBag(current.State, bag)
		if serr != nil {
			return nil, nil, serr
		}
		receipt, merr := json.Marshal(map[string]any{
			"fee":            videoCommunicatorFee,
			"remaining_gold": afterGold,
		})
		return updated, receipt, merr
	})
	if err != nil {
		if refuseCode == 0 {
			refuseCode = 4
		}
		return nil, refuseCode, err
	}
	if !applied {
		return nil, 4, fmt.Errorf("duplicate video communicator event")
	}

	saved.WireID = w.role.WireID
	w.role = saved

	plan := []outboundPacket{
		{
			Name:    "video_communicator_ack",
			Kind:    1,
			ID:      protocol.CmdVideoCommunicator,
			Payload: protocol.VideoCommunicatorSuccess(videoCommunicatorFee, afterGold),
		},
	}

	if w.quests != nil {
		active, aerr := w.quests.Active(ctx, w.role)
		if aerr != nil {
			return plan, 0, nil
		}
		idx := w.quests.Index()
		settledAny := false
		for _, q := range active {
			if q.Progress == 0 {
				continue
			}
			en := idx.Entries[uint32(q.ID)]
			if en == nil || !en.Implemented || en.Model != quest.SingleMeetNPC {
				continue
			}
			if !isVideoCommunicatorHologramNPC(en.NPC) {
				continue
			}
			if w.service != nil && w.service.CatalogHasNPC(en.NPC) {
				continue
			}
			if merr := w.quests.MeetNPC(ctx, w.role, q.ID, en.NPC); merr == nil {
				settledAny = true
			}
		}
		if settledAny {
			if _, rerr := w.quests.RefreshLedger(ctx, w.role); rerr == nil {
				if nextActive, nerr := w.quests.Active(ctx, w.role); nerr == nil {
					if qpkts, qerr := w.questTriggerPackets("video_communicator_quest_triggers", nextActive); qerr == nil {
						plan = append(plan, qpkts...)
					}
				}
			}
		}
	}

	return plan, 0, nil
}
