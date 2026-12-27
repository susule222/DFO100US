package quest

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"strings"
)

// isPvPArenaQuest reports whether a quest belongs to the PvP Arena (Town 10 /
// Fair_PVP) script tree. Solo US100 has no PvP Arena channel or PvE portal to
// Town 10, so Arena-only objectives and child dependencies (such as Q355
// "Learn Skills from Albert" -> Q2674 pvp_tookuk_05) cannot be reached via
// normal PvE gameplay and are satisfied directly by the ledger.
func isPvPArenaQuest(d catalog.QuestDefinition) bool {
	norm := strings.ToLower(strings.ReplaceAll(d.Script.Path, "\\", "/"))
	return strings.HasPrefix(norm, "n_quest/pvp/")
}

// NPCLocator reports where a source NPC stands in the character's current
// area. The world service owns that geometry; this package only compares.
type NPCLocator func(npc uint32) ([2]uint16, bool)

// ProximityRadius is the local acceptance distance, in source map units,
// between the character and the NPC row's own coordinates. The native client
// gates its conversation on its own reach test, which is not recovered; this
// server-side distance is an explicit local policy, not an official value.
const ProximityRadius = 180

// ReachRangeNPCRadius is a wider local acceptance distance for [reach the range]
// objectives anchored to an NPC index (sub type 0). Wide map-object NPCs such
// as the Hendon Myre bulletin board (NPC 15, Npc/Board.npc at (838, 156)) sit
// behind the walkable street line (y >= 176, typical road y = 252), so a player
// standing visually next to the board can exceed ProximityRadius horizontally.
const ReachRangeNPCRadius = 260

func near(a, b uint16) bool {
	d := int(a) - int(b)
	if d < 0 {
		d = -d
	}
	return d <= ProximityRadius
}

func nearNPC(npc uint32, at storage.WorldPosition, locate NPCLocator) bool {
	if npc == 0 || locate == nil {
		return false
	}
	p, ok := locate(npc)
	return ok && near(at.X, p[0]) && near(at.Y, p[1])
}

// ProximityProgress settles the accepted objectives that are decided by where
// the character now stands: reaching a source rectangle, and standing at the
// NPC a quest names. The client's own conversation request (CMD33) remains
// the primary path for [meet npc]; this walk is what keeps a chain moving
// when that request is not observed, and it never invents a completion — the
// character has to actually be at the source coordinates.
func (s *Service) ProximityProgress(ctx context.Context, role storage.Character, at storage.WorldPosition, locate NPCLocator) ([]uint16, error) {
	return s.refreshObjectives(ctx, role, at, locate, true)
}

// RefreshLedger only evaluates inventory and completed quests. A dungeon
// pickup must never satisfy a town objective using a saved town position.
func (s *Service) RefreshLedger(ctx context.Context, role storage.Character) ([]uint16, error) {
	return s.refreshObjectives(ctx, role, storage.WorldPosition{}, nil, false)
}

// SettleCollection checks only the requested item-collection objective. An
// already ready quest may be acknowledged again; items are only consumed by
// the reward transaction, which checks the current inventory again.
func (s *Service) SettleCollection(ctx context.Context, role storage.Character, id uint16) (bool, error) {
	en := s.Index().Entries[uint32(id)]
	if en == nil || !en.Implemented || en.Unverified != "" || en.Model != CollectItems || role.ConfigVersion != s.Catalog.Source.Checksum {
		return false, nil
	}
	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		return false, err
	}
	needs := collection(s.Catalog.Quests[uint32(id)])
	var mats map[uint32]uint32
	for _, need := range needs {
		if inventory.IsAccountCubeOrSoul(need.Template) {
			mats, err = s.Store.AccountMaterials(role.AccountID)
			if err != nil {
				return false, err
			}
			break
		}
	}
	if !s.hasRequiredItems(role, bag, mats, needs) {
		return false, nil
	}
	return s.Store.SettleQuestObjective(ctx, role.AccountID, role.ID, id, s.Catalog.Source.Checksum, CollectItems)
}

// isSequentialSubQuestParent reports whether a quest uses the sequential
// sub-quest pattern ([type] [quest clear] + [sub type] 2), where DFO completes
// the parent epic quest first once all prior sub-quests are completed and the
// final sub-quest is ready (accepted with progress == 0), then automatically
// submits the final sub-quest immediately afterward.
func isSequentialSubQuestParent(d catalog.QuestDefinition) bool {
	if d.Kind != "[quest clear]" || len(d.ObjectiveCells) == 0 {
		return false
	}
	sub := cells(d.Script.Cells, "[sub type]")
	return len(sub) == 1 && sub[0].Type == 0 && sub[0].Value == 2
}

// HasReadyNonFinalSequentialSubQuest reports whether active contains any
// progress==0 child quest that is strictly non-final in a sequential parent
// ([quest clear] [sub type] 2). Such children must be reported via NOTI 561
// (0x231) so the native client automatically submits them with CMD 34 and
// advances to the next sub-quest.
func (s *Service) HasReadyNonFinalSequentialSubQuest(active []protocol.ActiveQuest) bool {
	if s == nil || len(active) == 0 {
		return false
	}
	x := s.Index()
	for _, q := range active {
		if q.Progress != 0 {
			continue
		}
		en := x.Entries[uint32(q.ID)]
		if en == nil || en.Links.Parent == 0 {
			continue
		}
		pd, ok := s.Catalog.Quests[uint32(en.Links.Parent)]
		if !ok || !isSequentialSubQuestParent(pd) || len(pd.ObjectiveCells) < 2 {
			continue
		}
		for _, ref := range pd.ObjectiveCells[:len(pd.ObjectiveCells)-1] {
			if uint32(ref.Value) == uint32(q.ID) {
				return true
			}
		}
	}
	return false
}

func (s *Service) refreshObjectives(ctx context.Context, role storage.Character, at storage.WorldPosition, locate NPCLocator, inTown bool) ([]uint16, error) {
	states, e := s.Store.Quests(ctx, role.AccountID, role.ID)
	if e != nil {
		return nil, e
	}
	var bag inventory.Bag
	x := s.Index()
	var advanced []uint16

	// Pass 1: settle non-ClearNamedQuest active objectives so Pass 2 sees any
	// child that became ready (progress == 0) in the same pass regardless of ID order.
	for i := range states {
		q := states[i]
		if q.Status != "accepted" || q.Progress == 0 || q.ConfigVersion != x.Source {
			continue
		}
		en := x.Entries[uint32(q.ID)]
		if en == nil || !en.Implemented || en.Unverified != "" || q.ProgressModel != en.Model || en.Model == ClearNamedQuest {
			continue
		}
		satisfied := false
		switch en.Model {
		case SingleMeetNPC:
			satisfied = nearNPC(en.NPC, at, locate) || isPvPArenaQuest(s.Catalog.Quests[uint32(q.ID)])
		case SingleReachRange:
			if inTown {
				if en.Range.NPC != 0 {
					if locate != nil {
						if p, ok := locate(en.Range.NPC); ok {
							dx := int(at.X) - int(p[0])
							if dx < 0 {
								dx = -dx
							}
							dy := int(at.Y) - int(p[1])
							if dy < 0 {
								dy = -dy
							}
							rx := max(int(en.Range.W), ReachRangeNPCRadius)
							ry := max(int(en.Range.H), ReachRangeNPCRadius)
							satisfied = dx <= rx && dy <= ry
						}
					}
				} else {
					satisfied = en.Range.Contains(at)
				}
			}
		case SeekAndMeetNPC, CollectItems:
			if bag.Version == "" {
				if bag, e = inventory.ReadBag(role.State); e != nil {
					return advanced, e
				}
			}
			var acctMats map[uint32]uint32
			if s.Store != nil && role.AccountID != 0 {
				acctMats, _ = s.Store.AccountMaterials(role.AccountID)
			}
			if en.Model == CollectItems {
				satisfied = s.hasRequiredItems(role, bag, acctMats, collection(s.Catalog.Quests[uint32(q.ID)]))
			} else {
				satisfied = s.hasRequiredItems(role, bag, acctMats, en.Seek.Items) && nearNPC(en.NPC, at, locate)
			}
		}
		if !satisfied {
			continue
		}
		applied, e := s.Store.CompleteQuestObjective(ctx, role.AccountID, role.ID, q.ID, x.Source, en.Model)
		if e != nil {
			return advanced, e
		}
		if applied {
			states[i].Progress = 0
			advanced = append(advanced, q.ID)
		}
	}

	// Pass 2: evaluate ClearNamedQuest parents against the updated states.
	for _, q := range states {
		if q.Status != "accepted" || q.Progress == 0 || q.ConfigVersion != x.Source {
			continue
		}
		en := x.Entries[uint32(q.ID)]
		if en == nil || !en.Implemented || en.Unverified != "" || q.ProgressModel != en.Model || en.Model != ClearNamedQuest {
			continue
		}
		d := s.Catalog.Quests[uint32(q.ID)]
		refs := d.ObjectiveCells
		seqParent := isSequentialSubQuestParent(d)
		satisfied := true
		for idx, ref := range refs {
			childID := uint32(ref.Value)
			isFinalSeqChild := seqParent && idx == len(refs)-1
			done := false
			if child, ok := s.Catalog.Quests[childID]; ok && isPvPArenaQuest(child) {
				done = true
			}
			for _, prior := range states {
				if uint32(prior.ID) == childID && prior.ConfigVersion == x.Source {
					if prior.Status == "completed" || (isFinalSeqChild && prior.Status == "accepted" && prior.Progress == 0) {
						done = true
						break
					}
				}
			}
			if !done {
				satisfied = false
				break
			}
		}
		if !satisfied {
			continue
		}
		applied, e := s.Store.CompleteQuestObjective(ctx, role.AccountID, role.ID, q.ID, x.Source, en.Model)
		if e != nil {
			return advanced, e
		}
		if applied {
			advanced = append(advanced, q.ID)
		}
	}
	return advanced, nil
}
