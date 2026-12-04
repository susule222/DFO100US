package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"time"

	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

// The stock client has no proven final callback for a perfect mode-2 run.
// This route exists only for the separately selected, pinned laboratory EXE.
// A configured file fingerprint is not enough. Runtime eligibility also
// requires the accepted socket to belong to a local matching image.
type lotusLabPhase uint8

const (
	lotusLabPlaying lotusLabPhase = iota + 1
	lotusLabResult
	lotusLabHome
)

type lotusLabView struct {
	v      lotusInfiniteReplay
	cursor storage.LotusInfiniteCursor
	phase  lotusLabPhase
}

func (w *worldSession) lotusLabEnabled() bool {
	return w != nil && w.legacyBatchPreview && w.lotusLabPeerVerified && w.wisdom != nil && w.wisdom.combinedClient &&
		w.lotus != nil && w.lotus.source == w.wisdom.source && w.lotus.infiniteLab.verified &&
		events.ValidLotusInfiniteMode(w.lotus.rules.Infinite)
}

func (w *worldSession) lotusLabOwns(s *lotusLabView, season string) bool {
	return s != nil && s.v.account == w.account && s.v.role == w.role.ID && s.v.source == w.role.ConfigVersion && s.v.season == season
}

func (w *worldSession) lotusHomePacket(ctx context.Context, season string, st events.LotusNormalState, now time.Time) (outboundPacket, error) {
	base, err := w.lotusProgressPacket(st)
	if err != nil || !w.lotusLabEnabled() {
		return base, err
	}
	return projectLotusInfiniteHome(ctx, w.characters.Store, w.account, w.role.ID, w.role.ConfigVersion,
		season, w.activityDay(now), now, w.lotus.rules.Infinite, [40]byte(base.Payload))
}

func (w *worldSession) handleLotusWorldLab(ctx context.Context, season string, r protocol.LotusUIAction, body []byte, now time.Time) ([]outboundPacket, error) {
	if !w.lotusLabEnabled() || r.Mode != 2 {
		return nil, fmt.Errorf("618 mode 2 is not available on this client profile")
	}
	cur := w.lotusLab
	store, day := w.characters.Store, w.activityDay(now)
	if r.Op == protocol.LotusStart {
		var seed [events.LotusInfiniteQuestions]byte
		var binding [16]byte
		if _, err := rand.Read(seed[:]); err != nil {
			return nil, err
		}
		if _, err := rand.Read(binding[:]); err != nil {
			return nil, err
		}
		normal, _, err := w.lotusMutation(ctx, season, storage.LotusNormalMutation{Action: storage.LotusRead}, now)
		if err != nil {
			return nil, err
		}
		base, err := w.lotusProgressPacket(normal)
		if err != nil {
			return nil, err
		}
		view := lotusInfiniteReplay{account: w.account, role: w.role.ID, source: w.role.ConfigVersion, season: season,
			owner: hex.EncodeToString(binding[:]), mode: w.lotus.rules.Infinite, normal: [40]byte(base.Payload)}
		view, err = view.withNativeFinishLab(w.lotus.infiniteLab)
		if err != nil {
			return nil, err
		}
		out, err := view.act(ctx, store, day, now, protocol.CmdEventQuery, body, nil, seed)
		if err != nil {
			return nil, fmt.Errorf("618 mode-2 begin: %w", err)
		}
		if out.next == nil {
			return nil, fmt.Errorf("618 mode-2 start did not return a cursor")
		}
		w.lotusLab = &lotusLabView{v: view, cursor: *out.next, phase: lotusLabPlaying}
		return out.packets, nil
	}
	if !w.lotusLabOwns(cur, season) || (r.Op == protocol.LotusChoice && cur.phase != lotusLabPlaying) {
		return nil, fmt.Errorf("618 mode-2 request has no matching owned popup")
	}
	if r.Op == protocol.LotusLeave && cur.phase == lotusLabHome {
		return nil, nil
	}
	out, err := cur.v.act(ctx, store, day, now, protocol.CmdEventQuery, body, &cur.cursor, [events.LotusInfiniteQuestions]byte{})
	if err != nil {
		return nil, err
	}
	switch {
	case r.Op == protocol.LotusLeave:
		// Let the ordinary home poll read the committed current quota and best.
		// Don't send a guessed leave ACK or a new status over the result callback.
		cur.phase = lotusLabHome
		w.lotusPollAt = time.Time{}
	case out.next != nil:
		cur.cursor = *out.next
	default:
		cur.phase = lotusLabResult
	}
	return out.packets, nil
}

func (w *worldSession) stopLotusWorldLab(ctx context.Context, now time.Time) error {
	if w == nil || w.lotusLab == nil {
		return nil
	}
	cur := w.lotusLab
	w.lotusLab = nil
	if cur.phase != lotusLabPlaying || w.characters == nil || w.characters.Store == nil {
		return nil
	}
	// Use only the connection's recorded owner and cursor, never the newly
	// selected character or a side in a prior packet. Closed rows stay closed.
	var closeBody [8]byte
	binary.LittleEndian.PutUint32(closeBody[:], protocol.EventIDLotus)
	binary.LittleEndian.PutUint32(closeBody[4:], 5)
	_, err := cur.v.act(ctx, w.characters.Store, w.activityDay(now), now, protocol.CmdEventQuery,
		closeBody[:], &cur.cursor, [events.LotusInfiniteQuestions]byte{})
	return err
}
