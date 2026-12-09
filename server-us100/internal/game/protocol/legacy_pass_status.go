package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	AradPassStatusBytes                = 752
	AradPassAuxBytes                   = 10
	AradRoyalNoSelector         uint32 = 0xffffffff
	BlitzNoSelector             uint32 = 0xffffffff
	NewCharacterPassStatusBytes        = 1957
)

const (
	aradStatusTrailerStart          = 448
	aradPassLevelOffset             = 4
	aradPassXPOffset                = 5
	aradPassWeeklyGainedXPOffset    = 9
	aradPassWeeklyCapXPOffset       = 13
	aradPassBuyableMileageXPOffset  = 17
	AradPassWeeklyGainableXP uint32 = 7150
	AradPassMileageCostPerUnit uint32 = 25
	AradPassMileageXPPerUnit uint32 = 100
	AradPassMaxXP            uint32 = 50000
)

// The two 30×7 vectors are consumed separately at 0x14048A603 and
// 0x14048A94C. A zero first byte means no row. The two trailing u16s
// are copied as independent fields; do not conflate claimed and eligible.
type AradPassStatus struct {
	Prefix  [27]byte
	First   [30][7]byte
	Between byte
	Second  [30][7]byte
	Trailer [304]byte
}

func DecodeAradPassStatus(b []byte) (s AradPassStatus, err error) {
	if len(b) != AradPassStatusBytes {
		return s, fmt.Errorf("NOTI 2216 must be exactly %d bytes", AradPassStatusBytes)
	}
	copy(s.Prefix[:], b[:27])
	s.Between = b[237]
	for i := range s.First {
		copy(s.First[i][:], b[27+7*i:27+7*i+7])
		copy(s.Second[i][:], b[238+7*i:238+7*i+7])
	}
	copy(s.Trailer[:], b[aradStatusTrailerStart:])
	return s, nil
}

func (s AradPassStatus) Encode() (b [AradPassStatusBytes]byte) {
	copy(b[:27], s.Prefix[:])
	b[237] = s.Between
	for i := range s.First {
		copy(b[27+7*i:], s.First[i][:])
		copy(b[238+7*i:], s.Second[i][:])
	}
	copy(b[aradStatusTrailerStart:], s.Trailer[:])
	return
}

// LevelProgress is the level and cumulative EXP pair from the 516 main
// panel. 0x1405457BE subtracts the source level threshold from the EXP word
// before rendering the gauge, so this field is not EXP within the level.
func (s AradPassStatus) LevelProgress() (level byte, cumulativeXP uint32) {
	return s.Prefix[aradPassLevelOffset], binary.LittleEndian.Uint32(s.Prefix[aradPassXPOffset:])
}

func (s *AradPassStatus) SetLevelProgress(level byte, cumulativeXP uint32) error {
	if level == 0 || level > 50 || cumulativeXP > 50000 {
		return fmt.Errorf("invalid 516 pass level or cumulative EXP")
	}
	s.Prefix[aradPassLevelOffset] = level
	binary.LittleEndian.PutUint32(s.Prefix[aradPassXPOffset:], cumulativeXP)
	return nil
}

// WeeklyEXP reads Prefix[9:13] (gained, 0x140489450) and Prefix[13:17] (cap, 0x1404893a0)
// rendered at the top-right of the Arad Pass Missions tab (`remainExpLeft` / `remainExp`).
func (s AradPassStatus) WeeklyEXP() (gained, cap uint32) {
	return binary.LittleEndian.Uint32(s.Prefix[aradPassWeeklyGainedXPOffset:]),
		binary.LittleEndian.Uint32(s.Prefix[aradPassWeeklyCapXPOffset:])
}

func (s *AradPassStatus) SetWeeklyEXP(gained, cap uint32) {
	binary.LittleEndian.PutUint32(s.Prefix[aradPassWeeklyGainedXPOffset:], gained)
	binary.LittleEndian.PutUint32(s.Prefix[aradPassWeeklyCapXPOffset:], cap)
}

// BuyableMileageEXP reads Prefix[17:21] (+0x911, getter 0x140489270), which feeds
// `BuyableExp` and the `BuyPassExp` popup upper limit.
func (s AradPassStatus) BuyableMileageEXP() uint32 {
	return binary.LittleEndian.Uint32(s.Prefix[aradPassBuyableMileageXPOffset:])
}

func (s *AradPassStatus) SetBuyableMileageEXP(exp uint32) {
	binary.LittleEndian.PutUint32(s.Prefix[aradPassBuyableMileageXPOffset:], exp)
}

// LegacyPassRewardSlot is an index in the source reward table's first integer
// after track. The display level used by CMD680 single claim is not this value.
type LegacyPassRewardSlot struct {
	Track byte
	Slot  byte
}

func (r LegacyPassRewardSlot) statusIndex() (int, error) {
	// 0x140489CF0 uses raw bases 0x1c1/0x225/0x289 (object +0x900
	// origin removed) and adds a 1-based slot. The historical EVT defines
	// fewer slots; the candidate projector separately checks that table.
	if r.Track > 2 || r.Slot == 0 || r.Slot > 99 {
		return 0, fmt.Errorf("invalid 516 reward state address")
	}
	return 0x1c1 + int(r.Track)*100 + int(r.Slot) - aradStatusTrailerStart, nil
}

func (s AradPassStatus) RewardClaimed(r LegacyPassRewardSlot) (bool, error) {
	i, err := r.statusIndex()
	if err != nil {
		return false, err
	}
	return s.Trailer[i] != 0, nil
}

func (s *AradPassStatus) SetRewardClaimed(r LegacyPassRewardSlot, claimed bool) error {
	i, err := r.statusIndex()
	if err != nil {
		return err
	}
	if claimed {
		s.Trailer[i] = 1
	} else {
		s.Trailer[i] = 0
	}
	return nil
}

// SetExistingMissionCount changes only the +1 u16 of an existing mission
// row. 0x14054613E resolves its leading ID, and 0x140546288 displays that
// count against the script target. The remaining words are independent.
// An absent or duplicated ID is not a licence to create or reindex rows.
func (s *AradPassStatus) SetExistingMissionCount(royal bool, id byte, count uint16) error {
	if id == 0 {
		return fmt.Errorf("invalid 516 mission ID")
	}
	rows := &s.First
	if royal {
		rows = &s.Second
	}
	var row *[7]byte
	for i := range rows {
		if rows[i][0] == id {
			if row != nil {
				return fmt.Errorf("duplicate 516 mission row %d", id)
			}
			row = &rows[i]
		}
	}
	if row == nil {
		return fmt.Errorf("missing 516 mission row %d", id)
	}
	binary.LittleEndian.PutUint16(row[1:3], count)
	return nil
}

// 0x140489290 reads ten bytes into the event object at +0xBF0.
// Both flags must be positive for the seasonal callback to be enqueued.
type AradPassAux struct {
	Prefix    [8]byte
	Callbacks [2]byte
}

func DecodeAradPassAux(b []byte) (a AradPassAux, err error) {
	if len(b) != AradPassAuxBytes {
		return a, fmt.Errorf("NOTI 2217 must be exactly %d bytes", AradPassAuxBytes)
	}
	copy(a.Prefix[:], b[:8])
	a.Callbacks = [2]byte{b[8], b[9]}
	return a, nil
}

// RoyalSelector is the +4 word read by 0x1404893E0. The Royal window calls
// 0x141096180 with it, comparing against the same node value that the chooser
// sends in CMD681. The window handles -1 before attempting the roster lookup.
func (a AradPassAux) RoyalSelector() uint32 {
	return binary.LittleEndian.Uint32(a.Prefix[4:])
}

// WithRoyalSelector changes only the proven word in an existing frame.
// It supplies neither an authoritative roster nor the native callback flags.
func (a AradPassAux) WithRoyalSelector(selector uint32) (b [AradPassAuxBytes]byte) {
	copy(b[:8], a.Prefix[:])
	binary.LittleEndian.PutUint32(b[4:8], selector)
	copy(b[8:], a.Callbacks[:])
	return b
}

// NOTI 2104 is a 0x7A5-byte packed block consumed at 0x1409CD6C0.
// The decoder preserves the exact fields and source offsets without
// inventing business semantics for the unresolved bytes or arrays.
type NewCharacterPassStatus struct {
	Control    byte
	LevelValue uint16
	Values     [6]uint32
	Controls   [2]byte
	First      [3][16]byte
	Second     [5][16]byte
	Third      [100][16]byte
	FirstFlags [100]byte
	LastFlags  [100]byte
}

// SelectedRoleNode is the packed +0x17 word (0x1409CD76A), read by
// 0x1409CBB30 and passed to the stock roster lookup 0x141096180. The
// sentinel is distinct from selector zero, which can be the first role.
func (s NewCharacterPassStatus) SelectedRoleNode() uint32 {
	return s.Values[5]
}

func (s *NewCharacterPassStatus) SetSelectedRoleNode(selector uint32) {
	s.Values[5] = selector
}

func DecodeNewCharacterPassStatus(b []byte) (s NewCharacterPassStatus, err error) {
	if len(b) != NewCharacterPassStatusBytes {
		return s, fmt.Errorf("NOTI 2104 must be exactly %d bytes", NewCharacterPassStatusBytes)
	}
	s.Control, s.LevelValue = b[0], binary.LittleEndian.Uint16(b[1:3])
	for i := range s.Values {
		s.Values[i] = binary.LittleEndian.Uint32(b[3+4*i:])
	}
	s.Controls = [2]byte{b[27], b[28]}
	for i := range s.First {
		copy(s.First[i][:], b[29+16*i:29+16*i+16])
	}
	for i := range s.Second {
		copy(s.Second[i][:], b[77+16*i:77+16*i+16])
	}
	for i := range s.Third {
		copy(s.Third[i][:], b[157+16*i:157+16*i+16])
	}
	copy(s.FirstFlags[:], b[1757:1857])
	copy(s.LastFlags[:], b[1857:1957])
	return s, nil
}

func (s NewCharacterPassStatus) Encode() (b [NewCharacterPassStatusBytes]byte) {
	b[0] = s.Control
	binary.LittleEndian.PutUint16(b[1:3], s.LevelValue)
	for i, v := range s.Values {
		binary.LittleEndian.PutUint32(b[3+4*i:], v)
	}
	b[27], b[28] = s.Controls[0], s.Controls[1]
	for i := range s.First {
		copy(b[29+16*i:], s.First[i][:])
	}
	for i := range s.Second {
		copy(b[77+16*i:], s.Second[i][:])
	}
	for i := range s.Third {
		copy(b[157+16*i:], s.Third[i][:])
	}
	copy(b[1757:1857], s.FirstFlags[:])
	copy(b[1857:1957], s.LastFlags[:])
	return b
}

// SetLevelProgress writes wire offsets +1/u16 and +3/u32. For the stock
// Blitz window, 0x140DECF97 gets cumulative EXP and 0x140DECF9E subtracts
// the source level threshold; all other packed header values are independent.
func (s *NewCharacterPassStatus) SetLevelProgress(level uint16, cumulativeXP uint32) error {
	if level == 0 || level > 40 || cumulativeXP > 20700 {
		return fmt.Errorf("invalid 802 pass level or cumulative EXP")
	}
	s.LevelValue, s.Values[0] = level, cumulativeXP
	return nil
}

// SetRewardClaimed uses the source reward slot as a one-based index into
// each 100-byte flag vector (0x1409CC420). Index zero and the unverified
// extra states are left intact, and the solo paid track does not alias Free.
func (s *NewCharacterPassStatus) SetRewardClaimed(r LegacyPassRewardSlot, claimed bool) error {
	if r.Track > 1 || r.Slot == 0 || r.Slot > 99 {
		return fmt.Errorf("invalid 802 reward state address")
	}
	flags := &s.FirstFlags
	if r.Track == 1 {
		flags = &s.LastFlags
	}
	if claimed {
		flags[r.Slot] = 1
	} else {
		flags[r.Slot] = 0
	}
	return nil
}

type BlitzMissionTab uint8

const (
	BlitzDailyMission BlitzMissionTab = iota
	BlitzWeeklyMission
	BlitzSeasonMission
)

func (s *NewCharacterPassStatus) blitzMissionRow(tab BlitzMissionTab, id uint32) (*[16]byte, error) {
	var rows [][16]byte
	switch tab {
	case BlitzDailyMission:
		rows = s.First[:]
	case BlitzWeeklyMission:
		rows = s.Second[:]
	case BlitzSeasonMission:
		rows = s.Third[:]
	default:
		return nil, fmt.Errorf("unknown 802 mission tab")
	}
	if id == 0 || id > 255 {
		return nil, fmt.Errorf("invalid 802 mission ID")
	}
	var row *[16]byte
	for i := range rows {
		// The daily and weekly UI reads one byte at 0x140DED951;
		// the season panel compares the entire ID word at 0x1409CC383.
		rowID := uint32(rows[i][0])
		if tab == BlitzSeasonMission {
			rowID = binary.LittleEndian.Uint32(rows[i][:4])
		}
		if rowID == id {
			if row != nil {
				return nil, fmt.Errorf("duplicate 802 mission row %d in tab %d", id, tab)
			}
			row = &rows[i]
		}
	}
	if row == nil {
		return nil, fmt.Errorf("missing 802 mission row %d in tab %d", id, tab)
	}
	return row, nil
}

// ValidateMissionRow checks that the trusted window's layout contains this
// mission once. It does not use its displayed count to authorize a claim.
func (s *NewCharacterPassStatus) ValidateMissionRow(tab BlitzMissionTab, id uint32) error {
	_, err := s.blitzMissionRow(tab, id)
	return err
}

// SetExistingMissionProgress replaces only the proven count and state words.
// Daily/weekly uses 0=in progress, 1=EXP claim enabled, 2=EXP taken. The
// season window uses 1 for complete, which also gates its separate rewards.
// It never inserts/reorders rows or modifies +0x0c.
func (s *NewCharacterPassStatus) SetExistingMissionProgress(tab BlitzMissionTab, id, count, target uint32, awarded bool) error {
	if target == 0 || target > 65535 || count > target || (awarded && count != target) {
		return fmt.Errorf("invalid 802 mission progress")
	}
	row, err := s.blitzMissionRow(tab, id)
	if err != nil {
		return err
	}
	var state uint32
	if tab == BlitzSeasonMission {
		if awarded {
			state = 1
		}
	} else if awarded {
		state = 2
	} else if count == target {
		state = 1
	}
	binary.LittleEndian.PutUint32(row[4:8], count)
	binary.LittleEndian.PutUint32(row[8:12], state)
	return nil
}
