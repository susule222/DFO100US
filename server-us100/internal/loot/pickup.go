package loot

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
)

type Service struct {
	AbyssPath      string
	GlobalDropPath string
	EventsPath     string
	Store          *storage.Store
	Catalog        catalog.LootCatalog
	Rules          Rules
	BagRules       inventory.BagRules
	Tables         Tables
	Equipment      *inventory.EquipmentCatalog
	Boosters       *catalog.BoosterCatalog
	CardPolicy     *CardRules
	EpicPieces     *catalog.EpicPieceCatalog
}
type PickupReceipt struct {
	Run         string
	Map, Object uint32
	Award       Award
	Destination uint16
	Source      string
}

func (s *Service) Bootstrap(role storage.Character) ([]byte, error) {
	return s.BootstrapWithAccountMaterials(role, nil)
}

func (s *Service) BootstrapWithAccountMaterials(role storage.Character, accountMaterials map[uint32]uint32) ([]byte, error) {
	if role.ConfigVersion != s.Catalog.Source.Checksum {
		// Characters persisted against an older archive carry a bag saved under
		// that archive's stackable dictionary. Its rows are not reinterpreted
		// under the current source; the entry starts with an empty bag and the
		// mismatch is surfaced instead of silently mapping foreign templates.
		return nil, fmt.Errorf("inventory source mismatch (character saved under %s)", role.ConfigVersion)
	}
	b, e := inventory.ReadBag(role.State)
	if e != nil {
		return nil, e
	}
	rows := inventory.MergeAccountCubeSoulRows(b.Rows(), accountMaterials)
	return protocol.US224InventoryRestoreWithExpansion(b.ExpandedSlots, rows)
}

// ConsolidateMaterialStacksOnEntry relocates any misplaced Space 0 stackables
// into their authoritative PVF tabs and merges duplicate same-template,
// same-upgrade stacks within every Space 0 tab (excluding quickslots 3..8),
// persisting the normalized bag once.
func (s *Service) ConsolidateMaterialStacksOnEntry(ctx context.Context, role storage.Character) storage.Character {
	if s == nil || s.Store == nil || role.ID == 0 || role.ConfigVersion != s.Catalog.Source.Checksum {
		return role
	}
	b, err := inventory.ReadBag(role.State)
	if err != nil {
		return role
	}
	relocated := b.RelocateMisplacedStackables(s.BagRules, s.Catalog)
	consolidated := b.ConsolidateTabStacks(s.BagRules, s.Catalog)
	if !relocated && !consolidated {
		return role
	}
	sum := sha256.Sum256(role.State)
	key := fmt.Sprintf("consolidate-materials:%x", sum[:8])
	model := s.Rules.Model
	if model == "" {
		model = "US224-material-consolidate-v1"
	}
	saved, _, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID,
		s.Catalog.Source.Checksum, key, model,
		func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			curBag, e := inventory.ReadBag(current.State)
			if e != nil {
				return nil, nil, e
			}
			curBag.RelocateMisplacedStackables(s.BagRules, s.Catalog)
			curBag.ConsolidateTabStacks(s.BagRules, s.Catalog)
			updated, e := inventory.SaveBag(current.State, curBag)
			if e != nil {
				return nil, nil, e
			}
			receipt, e := json.Marshal(map[string]any{"consolidated": true})
			return updated, receipt, e
		})
	if err != nil {
		return role
	}
	saved.WireID = role.WireID
	return saved
}

// ResolvePickup verifies the same owned scene object and request geometry
// before either the standard bag or a source-specific account ledger is used.
func (s *Service) ResolvePickup(role storage.Character, session *Session, d *dungeon.Session, r protocol.PickupRequest) (Drop, error) {
	if session == nil || session.Catalog.Source.Checksum != s.Catalog.Source.Checksum || session.Rules.Model != s.Rules.Model {
		return Drop{}, fmt.Errorf("pickup without loot session")
	}
	drop, e := session.Owned(d, role.AccountID, role.ID, role.WireID, r.Object)
	if e != nil {
		return Drop{}, e
	}
	distance := func(a, b uint16) int {
		n := int(a) - int(b)
		if n < 0 {
			return -n
		}
		return n
	}
	if distance(r.ActorX, r.DropX) > int(s.Rules.MaximumPickupX) || distance(r.ActorY, r.DropY) > int(s.Rules.MaximumPickupY) {
		return Drop{}, fmt.Errorf("pickup request coordinates are too far apart")
	}
	return drop, nil
}

func (s *Service) Pickup(ctx context.Context, role storage.Character, session *Session, d *dungeon.Session, r protocol.PickupRequest) (storage.Character, PickupReceipt, bool, error) {
	var result PickupReceipt
	fail := func(e error) (storage.Character, PickupReceipt, bool, error) { return role, result, false, e }
	drop, e := s.ResolvePickup(role, session, d, r)
	if e != nil {
		return fail(e)
	}
	pickupCatalog := session.PickupCatalog(s.Catalog)
	key := fmt.Sprintf("pickup:%s:%d", drop.Run, drop.Object)
	var saved storage.Character
	var applied bool
	if inventory.IsAccountCubeOrSoul(drop.Award.Template) {
		saved, _, applied, e = s.Store.CommitCharacterEventWithMaterialDeltas(ctx, role.AccountID, role.ID, s.Catalog.Source.Checksum, key, s.Rules.Model, func(current storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
			if drop.Award.Amount == 0 {
				return nil, nil, nil, fmt.Errorf("invalid zero pickup quantity")
			}
			slot, ok := inventory.AccountCubeSoulSlot(drop.Award.Template)
			if !ok {
				return nil, nil, nil, fmt.Errorf("unsupported account material %d", drop.Award.Template)
			}
			result = PickupReceipt{drop.Run, drop.Map, drop.Object, drop.Award, slot, s.Catalog.Source.Checksum}
			receipt, e := json.Marshal(result)
			if e != nil {
				return nil, nil, nil, e
			}
			return current.State, receipt, map[uint32]int64{drop.Award.Template: int64(drop.Award.Amount)}, nil
		})
	} else if s.EpicPieces != nil && s.EpicPieces.IsEpicPiece(drop.Award.Template) {
		saved, _, applied, e = s.Store.CommitCharacterEventWithMaterialDeltas(ctx, role.AccountID, role.ID, s.Catalog.Source.Checksum, key, s.Rules.Model, func(current storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
			if drop.Award.Amount == 0 {
				return nil, nil, nil, fmt.Errorf("invalid zero pickup quantity")
			}
			result = PickupReceipt{drop.Run, drop.Map, drop.Object, drop.Award, 0, s.Catalog.Source.Checksum}
			receipt, e := json.Marshal(result)
			if e != nil {
				return nil, nil, nil, e
			}
			return current.State, receipt, map[uint32]int64{drop.Award.Template: int64(drop.Award.Amount)}, nil
		})
	} else {
		saved, applied, e = s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, s.Catalog.Source.Checksum, key, s.Rules.Model, func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			b, e := inventory.ReadBag(current.State)
			if e != nil {
				return nil, nil, e
			}
			var slot uint16
			if drop.Award.Template != 0 && pickupCatalog.Items[drop.Award.Template].Kind != "stackable" {
				// Gear goes to the bag's equipment range with its own durability,
				// not into a stackable category slot.
				var slots []uint16
				b, slots, e = b.AddEquipment(s.Equipment, s.BagRules.EquipmentSlots, drop.Award.Template, drop.Award.Amount)
				if e != nil {
					return nil, nil, e
				}
				slot = slots[0]
			} else if b, slot, e = b.Add(pickupCatalog, s.BagRules, drop.Award.Template, drop.Award.Amount); e != nil {
				return nil, nil, e
			}
			updated, e := inventory.SaveBag(current.State, b)
			if e != nil {
				return nil, nil, e
			}
			result = PickupReceipt{drop.Run, drop.Map, drop.Object, drop.Award, slot, s.Catalog.Source.Checksum}
			receipt, e := json.Marshal(result)
			return updated, receipt, e
		})
	}
	if e != nil {
		return fail(e)
	}
	receipt, e := s.Store.CharacterEventReceipt(ctx, role.AccountID, role.ID, key)
	if e != nil {
		return fail(e)
	}
	if e = json.Unmarshal(receipt, &result); e != nil {
		return fail(e)
	}
	if result.Source != s.Catalog.Source.Checksum || result.Run != drop.Run || result.Object != drop.Object || result.Award != drop.Award {
		return fail(fmt.Errorf("pickup receipt conflict"))
	}
	session.MarkPicked(drop.Object)
	saved.WireID = role.WireID
	return saved, result, applied, nil
}

// AwardQuestItems idempotently grants PVF quest stackable drops directly into
// the character's bag [quest] tab (e.g. destructible passive object drops).
func (s *Service) AwardQuestItems(ctx context.Context, role storage.Character, key string, awards []Award) (storage.Character, bool, error) {
	if s == nil || len(awards) == 0 {
		return role, false, nil
	}
	cat := s.Catalog
	var cloned map[uint32]catalog.LootItem
	for _, a := range awards {
		if a.Template == 0 || a.Amount == 0 || cat.Items[a.Template].Kind == "stackable" {
			continue
		}
		if cloned == nil {
			cloned = make(map[uint32]catalog.LootItem, len(cat.Items)+len(awards))
			for k, v := range cat.Items {
				cloned[k] = v
			}
		}
		cloned[a.Template] = catalog.LootItem{
			ID:            a.Template,
			Kind:          "stackable",
			StackableType: "[quest]",
			StackLimit:    1000,
		}
	}
	if cloned != nil {
		cat.Items = cloned
	}
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, s.Catalog.Source.Checksum, key, s.Rules.Model, func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		for _, a := range awards {
			if a.Template == 0 || a.Amount == 0 {
				continue
			}
			b, _, err = b.Add(cat, s.BagRules, a.Template, a.Amount)
			if err != nil {
				return nil, nil, err
			}
		}
		updated, err := inventory.SaveBag(current.State, b)
		if err != nil {
			return nil, nil, err
		}
		receipt, err := json.Marshal(awards)
		return updated, receipt, err
	})
	if err != nil {
		return role, false, err
	}
	saved.WireID = role.WireID
	return saved, applied, nil
}
