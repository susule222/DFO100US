package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"fmt"
	"sort"
	"time"
)

type disjointSession struct {
	nonce       [16]byte
	initialized bool
}

func (s *disjointSession) handle(service *inventory.WearService, w *worldSession, p, raw []byte) ([]outboundPacket, error) {
	if service == nil || w == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("disjoint requires owned character")
	}
	req, err := protocol.DecodeDisjoint(p)
	if err != nil {
		return nil, err
	}
	if !s.initialized {
		if _, err = rand.Read(s.nonce[:]); err != nil {
			return nil, err
		}
		s.initialized = true
	}
	hash := sha256.Sum256(raw)
	key := fmt.Sprintf("disjoint:%x:%x", s.nonce, hash)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	saved, rewards, accountMaterials, applied, err := service.Disjoint(ctx, w.role, key, req)
	if err != nil {
		return nil, err
	}

	var plan []outboundPacket
	if applied {
		ack, err := protocol.DisjointSuccess(req, rewards)
		if err != nil {
			return nil, err
		}
		plan = append(plan, outboundPacket{"disjoint_ack", 1, 26, ack})
	}

	// Authoritatively update Space 0 (clears dismantled equipment slots and/or
	// writes updated Cube Fragment & Soul totals into fixed slots 363..374) and
	// Space 1 (clears dismantled avatar slots when Space == 1).
	if req.Space == 0 {
		rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(req.Items)+len(rewards))
		for _, it := range req.Items {
			rows = append(rows, protocol.EmptySlotItem(it.Slot))
		}
		for _, r := range rewards {
			if amt := accountMaterials[r.Template]; amt > 0 {
				rows = append(rows, protocol.OrdinaryItem(r.Slot, r.Template, amt))
			}
		}
		sort.Slice(rows, func(i, j int) bool {
			return uint16(rows[i][0])|uint16(rows[i][1])<<8 < uint16(rows[j][0])|uint16(rows[j][1])<<8
		})
		body, err := protocol.US224InventorySpaceUpdate(0, rows)
		if err != nil {
			return nil, err
		}
		plan = append(plan, outboundPacket{"disjoint_slots_updated", 0, 14, body})
	} else if req.Space == 1 {
		avatarRows := make([][protocol.CurrentItemRecordSize]byte, 0, len(req.Items))
		for _, it := range req.Items {
			avatarRows = append(avatarRows, protocol.EmptySlotItem(it.Slot))
		}
		sort.Slice(avatarRows, func(i, j int) bool {
			return uint16(avatarRows[i][0])|uint16(avatarRows[i][1])<<8 < uint16(avatarRows[j][0])|uint16(avatarRows[j][1])<<8
		})
		avatarBody, err := protocol.US224InventorySpaceUpdate(1, avatarRows)
		if err != nil {
			return nil, err
		}
		plan = append(plan, outboundPacket{"disjoint_avatar_slots_updated", 0, 14, avatarBody})

		if len(rewards) > 0 {
			matRows := make([][protocol.CurrentItemRecordSize]byte, 0, len(rewards))
			for _, r := range rewards {
				if amt := accountMaterials[r.Template]; amt > 0 {
					matRows = append(matRows, protocol.OrdinaryItem(r.Slot, r.Template, amt))
				}
			}
			if len(matRows) > 0 {
				sort.Slice(matRows, func(i, j int) bool {
					return uint16(matRows[i][0])|uint16(matRows[i][1])<<8 < uint16(matRows[j][0])|uint16(matRows[j][1])<<8
				})
				matBody, err := protocol.US224InventorySpaceUpdate(0, matRows)
				if err != nil {
					return nil, err
				}
				plan = append(plan, outboundPacket{"disjoint_cube_soul_updated", 0, 14, matBody})
			}
		}
	}

	if req.Space == 1 && wornCloneAppearanceChanged(w.role.State, saved.State) &&
		w.activeDungeon == nil && !w.selectingDungeon &&
		saved.WireID != 0 && saved.WireID != 0xffff && saved.Name != "" {
		charSvc := w.characters
		if charSvc == nil {
			charSvc = &character.Service{Equipment: service.Catalog, Store: service.Store}
		}
		if appearanceBody, aerr := charSvc.EntryBasicProbeWithDisguise(saved, w.channelCtx, w.disguiseType, w.disguiseIndex); aerr == nil {
			plan = append(plan, outboundPacket{"town_appearance_updated", 0, 2, appearanceBody})
		}
	}

	w.role = saved
	if applied {
		plan = append(plan, w.checkTitleBookAfterDisjoint(uint16(len(req.Items)), rewards)...)
		plan = append(plan, w.checkTitleBookServerConditions(ctx)...)
		plan = append(plan, w.onPassDisjoint(uint16(len(req.Items)), time.Now())...)
	}
	return plan, nil
}
