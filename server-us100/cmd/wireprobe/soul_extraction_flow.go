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
	key := fmt.Sprintf("animator-extraction:%x:%x", s.nonce, sha256.Sum256(raw))
	var expert struct {
		Job byte `json:"expert_job"`
	}
	if err := json.Unmarshal(w.role.State, &expert); err != nil {
		return nil, err
	}
	charSvc := w.characters
	if charSvc == nil {
		charSvc = &character.Service{Store: wear.Store, Equipment: wear.Catalog}
	}
	var legacyJob byte
	if expert.Job == 0 {
		legacyJob = charSvc.CompletedExpertJob(w.role.AccountID, w.role.ID)
	}
	saved, reward, applied, err := wear.ExtractAnimatorSoul(ctx, lootSvc.Catalog, w.role, key, legacyJob, req)
	if err != nil {
		return nil, err
	}
	w.role = saved
	if !applied {
		// An exact frame retry must not replay the client's equipment removal.
		return nil, nil
	}
	ack := protocol.SoulExtractionSuccess(req, reward)
	bag, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, err
	}
	rows := [][protocol.CurrentItemRecordSize]byte{protocol.EmptySlotItem(req.ItemSlot)}
	for _, row := range bag.Rows() {
		if binary.LittleEndian.Uint16(row[:2]) == reward.Slot {
			rows = append(rows, row)
			break
		}
	}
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
