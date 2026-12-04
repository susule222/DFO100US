package protocol

import (
	"encoding/binary"
	"fmt"
)

type PixelMissionLane uint8

const (
	PixelDailyMission PixelMissionLane = iota + 1
	PixelWeeklyMission
	PixelLimitedMission
	PixelFieldMission
)

const (
	pixelTownPairCountOffset   = 0x08
	pixelTownTripleCountOffset = 0x710
	pixelPurchaseCountOffset   = 0x7a8
	pixelPurchaseRowsOffset    = 0x7aa
	pixelPurchaseCapacity      = 300
)

type PixelMissionRow struct {
	Progress uint16
	State    uint16 // Native nonzero hides claim controls; server state values are opaque.
}

func pixelMissionOffset(lane PixelMissionLane, index int) (int, error) {
	var start, limit int
	// Native readers are relative to this+0x5b8, the NOTI2157 copy.
	switch lane {
	case PixelDailyMission:
		start, limit = 0x51e, 10 // 0x140423D90
	case PixelWeeklyMission:
		start, limit = 0x546, 10 // 0x140423E00
	case PixelLimitedMission:
		start, limit = 0x56e, 20 // 0x140423DE0
	case PixelFieldMission:
		start, limit = 0x5be, 50 // 0x140423DC0
	}
	if index < 0 || index >= limit {
		return 0, fmt.Errorf("Pixel mission index outside native lane")
	}
	return start + 4*index, nil
}

func (s *PixelSnapshot) Mission(lane PixelMissionLane, index int) (PixelMissionRow, error) {
	off, err := pixelMissionOffset(lane, index)
	if err != nil {
		return PixelMissionRow{}, err
	}
	return PixelMissionRow{binary.LittleEndian.Uint16(s.raw[off:]), binary.LittleEndian.Uint16(s.raw[off+2:])}, nil
}

// ProjectMissionProgress overlays only the UI numerator (0x14042FE91).
// Do not rewind foreign/stale data or reinterpret a nonzero native state.
func (s *PixelSnapshot) ProjectMissionProgress(lane PixelMissionLane, index int, progress uint16) error {
	row, err := s.Mission(lane, index)
	if err != nil {
		return err
	}
	if !s.OpenRefreshEnabled() || progress < row.Progress || (row.State != 0 && progress != row.Progress) {
		return fmt.Errorf("Pixel mission progress conflicts with the active snapshot")
	}
	off, _ := pixelMissionOffset(lane, index)
	binary.LittleEndian.PutUint16(s.raw[off:], progress)
	return nil
}

// MarkCandidateKillReward uses the proven nonzero hide condition only in
// the isolated fixture. One is not asserted to be the original server enum.
func (s *PixelSnapshot) MarkCandidateKillReward() error {
	const goal = 1500
	if err := s.ProjectMissionProgress(PixelLimitedMission, 2, goal); err != nil {
		return err
	}
	off, _ := pixelMissionOffset(PixelLimitedMission, 2)
	if binary.LittleEndian.Uint16(s.raw[off+2:]) == 0 {
		binary.LittleEndian.PutUint16(s.raw[off+2:], 1)
	}
	return nil
}

type PixelPurchaseCounter struct{ Item, Count uint16 }

// PurchaseCounters follows 0x140423D40 and its shop-cap consumers
// 0x140452AD3 and 0x14044B578. These are not inventory or mission rewards.
func (s *PixelSnapshot) PurchaseCounters() ([]PixelPurchaseCounter, error) {
	n := int(binary.LittleEndian.Uint16(s.raw[pixelPurchaseCountOffset:]))
	if n > pixelPurchaseCapacity {
		return nil, fmt.Errorf("NOTI2157 exceeds the native purchase counter capacity")
	}
	rows := make([]PixelPurchaseCounter, n)
	seen := make(map[uint16]struct{}, n)
	for i := range rows {
		off := pixelPurchaseRowsOffset + 4*i
		key := binary.LittleEndian.Uint16(s.raw[off:])
		if _, exists := seen[key]; exists {
			return nil, fmt.Errorf("ambiguous Pixel shop purchase counter %d", key)
		}
		seen[key] = struct{}{}
		rows[i] = PixelPurchaseCounter{key, binary.LittleEndian.Uint16(s.raw[off+2:])}
	}
	return rows, nil
}

// ValidateTownRecords checks the native bounds without changing unknown
// triplet/pair roles or treating empty records as an initializer.
func (s *PixelSnapshot) ValidateTownRecords() error {
	if s.raw[pixelTownPairCountOffset] > 32 || s.raw[pixelTownTripleCountOffset] > 50 {
		return fmt.Errorf("NOTI2157 exceeds the native Pixel town array capacity")
	}
	_, err := s.PurchaseCounters()
	return err
}
