package loot

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
)

type MoveStackReceipt struct {
	From     uint16 `json:"from"`
	To       uint16 `json:"to"`
	Template uint32 `json:"template"`
	Count    uint32 `json:"count,omitempty"`
	Source   string `json:"source"`
}

// MoveStack settles one stack moving/merging between bag slots.
func (s *Service) MoveStack(ctx context.Context, role storage.Character, rules inventory.BagRules,
	r protocol.ItemMoveRequest) (storage.Character, MoveStackReceipt, bool, error) {
	key := fmt.Sprintf("movestack:%d:%d:%d", r.SourceSlot, r.DestinationSlot, r.DestinationItem)
	return s.MoveStackKeyed(ctx, role, rules, key, r)
}

// MoveStackKeyed settles one stack move/merge/split with a caller-supplied
// per-frame idempotency key (so repeat drags between the same pair of slots in
// a session are not silently dropped as duplicates).
func (s *Service) MoveStackKeyed(ctx context.Context, role storage.Character, rules inventory.BagRules,
	key string, r protocol.ItemMoveRequest) (storage.Character, MoveStackReceipt, bool, error) {
	var out MoveStackReceipt
	fail := func(e error) (storage.Character, MoveStackReceipt, bool, error) {
		return role, out, false, e
	}
	if role.ConfigVersion != s.Catalog.Source.Checksum {
		return fail(fmt.Errorf("stack move source mismatch"))
	}
	if r.SourceList != 0 || r.DestinationList != 0 {
		return fail(fmt.Errorf("stack moves stay inside the ordinary bag"))
	}
	if key == "" {
		key = fmt.Sprintf("movestack:%d:%d:%d", r.SourceSlot, r.DestinationSlot, r.DestinationItem)
	}
	model := s.Rules.Model
	if model == "" {
		model = "US224-stack-move-v1"
	}
	saved, applied, e := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID,
		s.Catalog.Source.Checksum, key, model,
		func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			b, e := inventory.ReadBag(current.State)
			if e != nil {
				return nil, nil, e
			}
			// The client names the item it is dragging in the destination
			// fields and leaves the source ones clear (or names the slot it is
			// dropping onto), so DestinationSlot is where the dragged stack sits.
			from, to, template := r.DestinationSlot, r.SourceSlot, r.DestinationItem
			var stackLimit uint32
			if cat, explicitLim, known := inventory.ResolveStackableCategory(rules, &s.Catalog, template); known {
				stackLimit = inventory.EffectiveStackLimit(rules, cat, explicitLim)
			} else if item, ok := s.Catalog.Items[template]; ok && item.Kind == "stackable" && item.StackLimit > 0 {
				stackLimit = item.StackLimit
			}
			var moved uint32
			b, moved, e = b.MoveStackableWithLimit(rules, from, to, template, r.Count, stackLimit)
			if e != nil {
				return nil, nil, e
			}
			updated, e := inventory.SaveBag(current.State, b)
			if e != nil {
				return nil, nil, e
			}
			out = MoveStackReceipt{From: from, To: to, Template: template, Count: moved, Source: s.Catalog.Source.Checksum}
			receipt, e := json.Marshal(out)
			return updated, receipt, e
		})
	if e != nil {
		return fail(e)
	}
	saved.WireID = role.WireID
	return saved, out, applied, nil
}
