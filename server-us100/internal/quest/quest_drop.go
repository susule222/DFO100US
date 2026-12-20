package quest

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/dungeon"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
)

// QuestDropAward represents a PVF-configured quest stackable item dropped by a
// killed monster or destroyed passive scene object.
type QuestDropAward struct {
	Template uint32
	Amount   uint32
}

// QuestDropsForKill returns any active quest item drops triggered by killing the
// specified combat monster entity in run, capped against the character's bag and
// pending (unpicked) scene drops in the current room.
func (s *Service) QuestDropsForKill(ctx context.Context, role storage.Character, run *dungeon.Session, entity uint16, pending map[uint32]uint32) ([]QuestDropAward, error) {
	if s == nil || run == nil || !run.Loaded || !run.Dead[entity] || run.Unowned[entity] {
		return nil, nil
	}
	var template uint32
	for _, m := range run.Monsters {
		if m.Entity == entity {
			if m.NonCombat {
				return nil, nil
			}
			template = m.Template
			break
		}
	}
	if template == 0 {
		return nil, nil
	}
	rules := s.Index().ByMonsterDrop[template]
	if len(rules) == 0 {
		return nil, nil
	}
	return s.evaluateQuestDrops(ctx, role, run, rules, pending, uint64(entity))
}

// QuestDropsForPassiveObject returns any active quest item drops triggered by
// destroying a passive scene object (enemyType=3 in [enemy reward item]).
func (s *Service) QuestDropsForPassiveObject(ctx context.Context, role storage.Character, run *dungeon.Session, templateID uint32, seq uint32) ([]QuestDropAward, error) {
	if s == nil || run == nil || !run.Loaded || templateID == 0 {
		return nil, nil
	}
	rules := s.Index().ByPassiveDrop[templateID]
	if len(rules) == 0 {
		return nil, nil
	}
	return s.evaluateQuestDrops(ctx, role, run, rules, nil, (uint64(templateID)<<16)|uint64(seq))
}

func (s *Service) evaluateQuestDrops(ctx context.Context, role storage.Character, run *dungeon.Session, rules []QuestDropRule, pending map[uint32]uint32, salt uint64) ([]QuestDropAward, error) {
	var inDungeon []QuestDropRule
	for _, r := range rules {
		if r.Dungeon == run.Definition.ID && meetsQuestDifficulty(run, r.MinDifficulty) {
			inDungeon = append(inDungeon, r)
		}
	}
	if len(inDungeon) == 0 {
		return nil, nil
	}
	states, err := s.Store.Quests(ctx, role.AccountID, role.ID)
	if err != nil {
		return nil, err
	}
	src := s.Catalog.Source.Checksum
	accepted := make(map[uint16]bool, len(states))
	for _, q := range states {
		if q.Status == "accepted" && q.ConfigVersion == src {
			accepted[q.ID] = true
		}
	}
	var activeRules []QuestDropRule
	for _, r := range inDungeon {
		if accepted[r.QuestID] {
			activeRules = append(activeRules, r)
		}
	}
	if len(activeRules) == 0 {
		return nil, nil
	}
	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		return nil, err
	}
	have := make(map[uint32]uint32, len(bag.Items)+len(pending))
	for _, it := range bag.Items {
		if it.Template != 0 && it.Amount > 0 {
			have[it.Template] += it.Amount
		}
	}
	for tpl, amt := range pending {
		if tpl != 0 && amt > 0 {
			have[tpl] += amt
		}
	}
	var out []QuestDropAward
	for _, r := range activeRules {
		cur := have[r.Item]
		if cur >= r.Cap {
			continue
		}
		if r.RatePercent < 100 {
			if questDropRoll(run.RunID, run.Room.Map, salt, r.QuestID, r.Item) >= r.RatePercent {
				continue
			}
		}
		amt := r.Amount
		if cur+amt > r.Cap {
			amt = r.Cap - cur
		}
		if amt == 0 {
			continue
		}
		out = append(out, QuestDropAward{Template: r.Item, Amount: amt})
		have[r.Item] = cur + amt
	}
	return out, nil
}

func questDropRoll(runID string, mapID uint32, salt uint64, questID uint16, itemID uint32) uint32 {
	var buf [4 + 8 + 2 + 4]byte
	binary.LittleEndian.PutUint32(buf[0:4], mapID)
	binary.LittleEndian.PutUint64(buf[4:12], salt)
	binary.LittleEndian.PutUint16(buf[12:14], questID)
	binary.LittleEndian.PutUint32(buf[14:18], itemID)
	h := sha256.New()
	_, _ = h.Write([]byte(runID))
	_, _ = h.Write(buf[:])
	sum := h.Sum(nil)
	return binary.LittleEndian.Uint32(sum[:4]) % 100
}
