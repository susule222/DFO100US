package events

import (
	"crypto/rand"
	"fmt"
	"math"
	"math/big"
	"slices"
	"time"

	"dfolan/internal/catalog"
)

// WisdomRunPolicy is server configuration, never a wire argument. The EVT
// contains raw tail fields, not a confirmed sliver payout. Until this policy is
// supplied explicitly in the isolated caller we cannot open a playable run.
type WisdomRunPolicy struct {
	SliversPerBreak uint32
}

type WisdomRunID [16]byte

func NewWisdomRunID() (id WisdomRunID, err error) {
	_, err = rand.Read(id[:])
	return
}

// Internal durable state. Do not serialize this directly to players; Drop is
// resolved once at start so a failed pickup cannot reroll a full inventory.
type WisdomRun struct {
	ID                       WisdomRunID
	AutoOwner                WisdomRunID
	Channel                  uint32
	Start                    time.Time
	MoveMS, AttackMS, PickMS uint32
	EnemyHP                  uint32
	HitDamage                []uint32
	Drop                     catalog.WisdomItemID
	Slivers                  uint32
}

func (run WisdomRun) ReadyAt() time.Time {
	var damage uint32
	for i, hit := range run.HitDamage {
		damage += hit
		if damage >= run.EnemyHP && run.EnemyHP != 0 {
			return run.Start.Add((time.Duration(run.MoveMS) + time.Duration(i+1)*time.Duration(run.AttackMS) + time.Duration(run.PickMS)) * time.Millisecond)
		}
	}
	return time.Time{}
}

// StartAutoRun starts the first pillar for one authenticated world session.
// The UI being closed or ordinary dungeon entry is not a stop condition.
func (s *WisdomState) StartAutoRun(r catalog.LegacyWisdomRules, p WisdomRunPolicy, owner, id WisdomRunID, channel uint32, now time.Time) error {
	if owner == (WisdomRunID{}) {
		return fmt.Errorf("missing Wisdom automation session")
	}
	if err := s.BeginRun(r, p, id, channel, now); err != nil {
		return err
	}
	s.ActiveRun.AutoOwner = owner
	return nil
}

func (s *WisdomState) StartNativeAutoRun(r catalog.LegacyWisdomRules, p WisdomRunPolicy, owner, id WisdomRunID, now time.Time) error {
	if _, err := s.freeSlot(r); err != nil {
		return err // native client checks for a slot before allowing start
	}
	return s.StartAutoRun(r, p, owner, id, s.Channel, now)
}

// AdvanceAutoRun settles exactly one ready pillar and starts the next at
// the current server time. Do not simulate missed rounds during downtime.
// The caller must commit the two changes atomically.
func (s *WisdomState) AdvanceAutoRun(r catalog.LegacyWisdomRules, p WisdomRunPolicy, owner, id, next WisdomRunID, now time.Time) error {
	run := s.ActiveRun
	if run == nil || owner == (WisdomRunID{}) || run.AutoOwner != owner || run.ID != id || next == id {
		return fmt.Errorf("no matching Wisdom automation round")
	}
	if p.SliversPerBreak != run.Slivers {
		return fmt.Errorf("Wisdom automation policy changed mid-session")
	}
	updated := *s
	// SettleRun only writes scalar state, the fixed inventory array and the
	// active pointer. If starting the next round fails, leave this one intact.
	if err := updated.settleRun(r, id, now); err != nil {
		return err
	}
	if err := updated.StartAutoRun(r, p, owner, next, run.Channel, now); err != nil {
		return err
	}
	*s = updated
	return nil
}

func (s *WisdomState) StopAutoRun(owner, id WisdomRunID) error {
	if s.ActiveRun == nil || owner == (WisdomRunID{}) || s.ActiveRun.AutoOwner != owner || s.ActiveRun.ID != id {
		return fmt.Errorf("no matching Wisdom automation session")
	}
	s.ActiveRun = nil
	return nil
}

// PickAutoRun is the native client's pickup handshake. No result is taken
// from the request. The caller can schedule a requested pickup for its
// server-side ready time; the next pillar requires a new native start.
func (s *WisdomState) PickAutoRun(r catalog.LegacyWisdomRules, owner, id WisdomRunID, now time.Time) (slot uint32, drop catalog.WisdomItemID, err error) {
	run := s.ActiveRun
	if run == nil || owner == (WisdomRunID{}) || run.AutoOwner != owner || run.ID != id || uint64(s.Slivers)+uint64(run.Slivers) > math.MaxInt32 {
		return 0, 0, fmt.Errorf("no matching Wisdom pickup session")
	}
	at, err := s.freeSlot(r) // native branch 1 always addresses a slot, even for a zero item
	if err != nil {
		return 0, 0, err
	}
	if err = s.settleRun(r, id, now); err != nil {
		return 0, 0, err
	}
	return uint32(at), run.Drop, nil
}

type WisdomRunPhase uint8

const (
	WisdomMoving WisdomRunPhase = iota + 1
	WisdomFighting
	WisdomPicking
	WisdomReady
)

// Progress evaluates the persisted timeline against the server clock. A hit
// occurs at the end of each attack interval, not at the moment movement ends.
func (run WisdomRun) Progress(now time.Time) (WisdomRunPhase, uint32) {
	moveEnd := run.Start.Add(time.Duration(run.MoveMS) * time.Millisecond)
	if now.Before(moveEnd) {
		return WisdomMoving, run.EnemyHP
	}
	interval := time.Duration(run.AttackMS) * time.Millisecond
	hp := run.EnemyHP
	for i, damage := range run.HitDamage {
		if now.Before(moveEnd.Add(time.Duration(i+1) * interval)) {
			return WisdomFighting, hp
		}
		if damage >= hp {
			pickEnd := moveEnd.Add(time.Duration(i+1)*interval + time.Duration(run.PickMS)*time.Millisecond)
			if now.Before(pickEnd) {
				return WisdomPicking, 0
			}
			return WisdomReady, 0
		}
		hp -= damage
	}
	return WisdomFighting, hp // A malformed or incomplete stored run must not pay out.
}

func (s *WisdomState) BeginRun(r catalog.LegacyWisdomRules, policy WisdomRunPolicy, id WisdomRunID, channel uint32, now time.Time) error {
	return s.beginRun(r, policy, id, channel, now, wisdomDraw)
}

type wisdomRoll func(uint64) (uint64, error)

func wisdomDraw(bound uint64) (uint64, error) {
	if bound == 0 {
		return 0, fmt.Errorf("empty Wisdom draw range")
	}
	n, err := rand.Int(rand.Reader, new(big.Int).SetUint64(bound))
	if err != nil {
		return 0, err
	}
	return n.Uint64(), nil
}

func (s *WisdomState) beginRun(r catalog.LegacyWisdomRules, policy WisdomRunPolicy, id WisdomRunID, channel uint32, now time.Time, roll wisdomRoll) error {
	if s.ActiveRun != nil || s.Day == "" || now.IsZero() || id == (WisdomRunID{}) || policy.SliversPerBreak == 0 ||
		r.EnemyHP == 0 || r.EnemyHP > 10000 || r.MoveMS == 0 || r.MoveMS > 60000 ||
		r.AttackMS == 0 || r.AttackMS > 60000 || r.PickMS == 0 || r.PickMS > 60000 ||
		r.Economy.CriticalCap == 0 || r.Economy.CriticalCap > 100 ||
		r.Economy.CriticalMultiplier < 100 || r.Economy.CriticalMultiplier > 1000 ||
		channel >= uint32(len(r.Channels)) || r.Channels[channel].ID != channel {
		return fmt.Errorf("invalid Wisdom run or a run is already active")
	}
	stats, percent, boost, err := s.wisdomRunStats(r, now)
	if err != nil {
		return err
	}
	base := max(1, stats[0]*(100+percent)/100)
	crit := uint64(max(0, min(int64(r.Economy.CriticalCap), stats[3])))
	// The stat combination and speed conversion are candidate rules, not claims
	// about the native animation or rounding. Freeze them for a single pillar.
	delay := func(baseMS uint32, speed int64) uint32 {
		div := max(1, 100+speed)
		return uint32((int64(baseMS)*100 + div - 1) / div)
	}
	run := &WisdomRun{ID: id, Channel: channel, Start: now.UTC(), EnemyHP: r.EnemyHP, Slivers: policy.SliversPerBreak,
		MoveMS: delay(r.MoveMS, stats[1]), AttackMS: delay(r.AttackMS, stats[2]), PickMS: r.PickMS}
	for hp := int64(r.EnemyHP); hp > 0; {
		hit := base
		if crit != 0 {
			draw, err := roll(100)
			if err != nil {
				return err
			}
			if draw < crit {
				hit = base * int64(r.Economy.CriticalMultiplier) / 100
			}
		}
		hit = min(hp, hit)
		hp -= hit
		run.HitDamage = append(run.HitDamage, uint32(hit))
	}
	run.Drop, err = wisdomFieldItem(r, r.Channels[channel], boost, roll)
	if err != nil {
		return err
	}
	s.ActiveRun = run
	return nil
}

func (s WisdomState) wisdomRunStats(r catalog.LegacyWisdomRules, now time.Time) (stats [4]int64, percent, boost int64, err error) {
	if len(r.Economy.Upgrades) != 4 || len(r.Economy.Potions) != 4 || len(r.Sets) == 0 ||
		len(s.Equipment) > 11 || len(r.Items) == 0 || len(r.Items) > 1000 {
		return stats, 0, 0, fmt.Errorf("missing Wisdom combat data")
	}
	add := func(a [4]int32) {
		for i, n := range a {
			stats[i] += int64(n)
		}
	}
	add(r.DefaultStats)
	setCounts := map[uint32]int{}
	for slot, id := range s.Equipment {
		item, ok := wisdomItem(r, id)
		if !ok || slot != item.Slot {
			return stats, 0, 0, fmt.Errorf("invalid Wisdom equipped item")
		}
		setCounts[item.Set]++
		add(item.Stats)
	}
	for _, set := range r.Sets {
		for threshold, a := range set.Options {
			if setCounts[set.ID] >= int(threshold) {
				add(a)
			}
		}
	}
	for _, i := range []int{0, 2} {
		level, values := int(s.UpgradeLevels[i]), r.Economy.Upgrades[i].Value
		if level > len(values) {
			return stats, 0, 0, fmt.Errorf("invalid Wisdom permanent upgrade level")
		}
		if level != 0 {
			if i == 0 {
				stats[1] += int64(values[level-1])
				stats[2] += int64(values[level-1])
			} else {
				stats[0] += int64(values[level-1])
			}
		}
	}
	boost = 100
	for i, until := range s.PotionUntil {
		values := r.Economy.Potions[i].Value
		if len(values) != 1 || values[0] > 1000 {
			return stats, 0, 0, fmt.Errorf("invalid Wisdom potion value")
		}
		if until <= now.Unix() {
			continue
		}
		n := int64(values[0])
		switch i {
		case 0:
			stats[0] += n
		case 1:
			percent = n
		case 2:
			stats[1] += n
			stats[2] += n
		case 3:
			boost = n
		}
	}
	return stats, percent, boost, nil
}

func wisdomFieldItem(r catalog.LegacyWisdomRules, channel catalog.LegacyWisdomChannel, boost int64, roll wisdomRoll) (catalog.WisdomItemID, error) {
	d := r.FieldDrop
	if d.Scale == 0 || uint64(d.Weights[0])+uint64(d.Weights[1])+uint64(d.Weights[2]) != uint64(d.Scale) || boost < 100 {
		return 0, fmt.Errorf("invalid Wisdom field drop rules")
	}
	epic := uint64(d.Weights[1]) * uint64(boost) / 100
	mythic := uint64(d.Weights[2]) * uint64(boost) / 100
	if epic+mythic > uint64(d.Scale) {
		return 0, fmt.Errorf("Wisdom item weights overflow the field scale")
	}
	n, err := roll(uint64(d.Scale))
	if err != nil || n >= uint64(d.Scale) {
		return 0, fmt.Errorf("invalid Wisdom rarity draw: %v", err)
	}
	// Higher rarity ranges are at the end of the source field table.
	if n < uint64(d.Scale)-epic-mythic {
		return 0, nil
	}
	rarity := "epic"
	if n >= uint64(d.Scale)-mythic {
		rarity = "mysthic"
	}
	// Use the source per-item weight and favor the source-listed slots in a
	// specialized channel. The server's original bias formula is unconfirmed.
	weight := func(item catalog.LegacyWisdomItem) uint64 {
		w := uint64(item.DropValue)
		if slices.Contains(channel.Types, item.Slot) {
			w += uint64(channel.DropAdd)
		}
		return w
	}
	var total uint64
	for _, item := range r.Items {
		if item.Rarity == rarity {
			total += weight(item)
		}
	}
	n, err = roll(total)
	if err != nil || n >= total {
		return 0, fmt.Errorf("invalid Wisdom equipment draw: %v", err)
	}
	for _, item := range r.Items {
		if item.Rarity != rarity {
			continue
		}
		w := weight(item)
		if n < w && item.ID != 0 {
			return item.ID, nil
		}
		if w > n {
			break
		}
		n -= w
	}
	return 0, fmt.Errorf("Wisdom equipment draw did not resolve")
}

func (s *WisdomState) SettleRun(r catalog.LegacyWisdomRules, id WisdomRunID, now time.Time) error {
	if s.ActiveRun != nil && s.ActiveRun.AutoOwner != (WisdomRunID{}) {
		return fmt.Errorf("automatic Wisdom run requires its session")
	}
	return s.settleRun(r, id, now)
}

func (s *WisdomState) settleRun(r catalog.LegacyWisdomRules, id WisdomRunID, now time.Time) error {
	if s.ActiveRun == nil || s.ActiveRun.ID != id || now.IsZero() {
		return fmt.Errorf("no matching Wisdom run")
	}
	if phase, _ := s.ActiveRun.Progress(now); phase != WisdomReady {
		return fmt.Errorf("Wisdom pillar is not ready to pick up")
	}
	if err := s.CreditRun(r, s.ActiveRun.Drop, s.ActiveRun.Slivers); err != nil {
		return err
	}
	s.ActiveRun = nil
	return nil
}

func (s *WisdomState) AbortRun(id WisdomRunID) error {
	if s.ActiveRun == nil || s.ActiveRun.ID != id || s.ActiveRun.AutoOwner != (WisdomRunID{}) {
		return fmt.Errorf("no matching Wisdom run")
	}
	s.ActiveRun = nil
	return nil
}
