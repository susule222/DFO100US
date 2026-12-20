package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
)

type soulExtractionSession struct {
	nonce       [16]byte
	initialized bool
}

func (s *soulExtractionSession) handle(ctx context.Context, wear *inventory.WearService, lootSvc *loot.Service, w *worldSession, p, raw []byte) ([]outboundPacket, error) {
	if wear == nil || wear.Store == nil || lootSvc == nil || w == nil || w.role.ID == 0 || w.activeDungeon != nil || w.selectingDungeon {
		return nil, fmt.Errorf("expert extraction requires an owned town character")
	}
	req, err := protocol.DecodeSoulExtraction(p)
	if err != nil {
		return nil, err
	}
	if !s.initialized {
		if _, err := rand.Read(s.nonce[:]); err != nil {
			return nil, err
		}
		s.initialized = true
	}
	key := fmt.Sprintf("expert-extraction:%x:%x", s.nonce, sha256.Sum256(raw))
	var before struct {
		Job         byte   `json:"expert_job"`
		Exp         uint32 `json:"expert_job_exp"`
		GiveupCount byte   `json:"expert_job_giveup_count"`
	}
	if err := json.Unmarshal(w.role.State, &before); err != nil {
		return nil, err
	}
	charSvc := w.characters
	if charSvc == nil {
		charSvc = &character.Service{Store: wear.Store, Equipment: wear.Catalog}
	}
	var legacyJob byte
	if before.Job == 0 && before.GiveupCount == 0 {
		legacyJob = charSvc.CompletedExpertJob(w.role.AccountID, w.role.ID)
	}
	mergedLoot := lootSvc.Catalog
	if w.expertJob != nil {
		mergedLoot = w.expertJob.MergeLootOverlay(mergedLoot)
	}
	saved, rewards, _, applied, err := wear.ExtractProfessionMaterial(ctx, mergedLoot, w.role, key, legacyJob, req)
	if err != nil {
		return nil, err
	}
	prevExp := before.Exp
	w.role = saved
	if !applied {
		// An exact frame retry must not replay the client's equipment removal.
		return nil, nil
	}
	ack := protocol.SoulExtractionRewardsSuccess(req, rewards)
	bag, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, err
	}
	rows := [][protocol.CurrentItemRecordSize]byte{protocol.EmptySlotItem(req.ItemSlot)}
	for _, rw := range rewards {
		if _, isAcct := inventory.AccountCubeSoulSlot(rw.Template); isAcct {
			rows = append(rows, protocol.OrdinaryItem(rw.Slot, rw.Template, rw.Total))
			continue
		}
		for _, row := range bag.Rows() {
			if binary.LittleEndian.Uint16(row[:2]) == rw.Slot {
				rows = append(rows, row)
				break
			}
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
	})
	update, err := protocol.US224InventorySpaceUpdate(0, rows)
	if err != nil {
		return nil, err
	}
	plan := []outboundPacket{
		{"soul_extraction_ack", 1, protocol.CmdExpertExtraction, ack},
		{"soul_extraction_bag_updated", 0, 14, update},
	}
	if saved.WireID != 0 && saved.WireID != 0xffff && saved.Name != "" {
		if profile, err := charSvc.EntryBasicProbe(saved, w.channelCtx); err == nil {
			plan = append(plan, outboundPacket{"soul_extraction_expert_job_updated", 0, 2, profile})
		}
	}
	if rankUpNoti := w.expertJobRankUpAutoLearnNoti(ctx, prevExp); len(rankUpNoti) > 0 {
		plan = append(plan, outboundPacket{"expert_job_autolearn_updated", 0, protocol.NotiExpertJobInfo, rankUpNoti})
	}
	if triggers, err := w.refreshInventoryQuestTriggers(ctx); err != nil {
		// The extraction is already committed. Keep its success response and
		// leave the objective to reconcile on the next check or login.
		log.Printf("quest sync after soul extraction for character %d: %v", saved.ID, err)
	} else if triggers != nil {
		plan = append(plan, outboundPacket{"soul_extraction_quest_triggers", 0, 291, triggers})
	}
	return plan, nil
}

func soulExtractionRefusal(err error) []byte {
	switch {
	case errors.Is(err, inventory.ErrSoulExtractionFull):
		return protocol.Refusal(4) // DSTR 764: bag full
	case errors.Is(err, inventory.ErrSoulExtractionMissing):
		return protocol.Refusal(17) // DSTR 760: nothing to process
	default:
		return protocol.Refusal(23) // DSTR 761: item cannot be processed
	}
}
