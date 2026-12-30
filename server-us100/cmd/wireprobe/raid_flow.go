package main

import (
	"encoding/binary"
	"sync"
)

// Verified US100 v2.24.0.124 Raid Lobby command IDs (0x140038970 enum table /
// ACK 662 @ 0x14348d700 / ACK 883 @ 0x14348e540).
const (
	CmdRaidEntryCostInfo  uint16 = 650
	CmdRaidCreate         uint16 = 656
	CmdRaidLeave          uint16 = 657
	CmdRaidStart          uint16 = 658
	CmdRaidSetWaiting     uint16 = 659
	CmdRaidRejoin         uint16 = 660
	CmdRaidManagerWork    uint16 = 661
	CmdRaidModifyInfo     uint16 = 662
	CmdRaidRequestMembers uint16 = 882
	CmdRaidCheckRaidUser  uint16 = 883
)

type raidLobbyEntry struct {
	ID        uint32
	ChannelID uint16
	LeaderID  int64
	Started   bool
	Waiting   bool
	Members   []int64
}

type raidLobbyHub struct {
	mu     sync.Mutex
	nextID uint32
	raids  map[uint32]*raidLobbyEntry
	byChar map[int64]uint32
}

var (
	globalRaidLobbyOnce sync.Once
	globalRaidLobbyInst *raidLobbyHub
)

func globalRaidLobby() *raidLobbyHub {
	globalRaidLobbyOnce.Do(func() {
		globalRaidLobbyInst = &raidLobbyHub{
			nextID: 1,
			raids:  make(map[uint32]*raidLobbyEntry),
			byChar: make(map[int64]uint32),
		}
	})
	return globalRaidLobbyInst
}

func (h *raidLobbyHub) create(charID int64, channelID uint16) *raidLobbyEntry {
	h.leave(charID)
	h.mu.Lock()
	defer h.mu.Unlock()
	id := h.nextID
	h.nextID++
	if id == 0 {
		id = 1
		h.nextID = 2
	}
	e := &raidLobbyEntry{
		ID:        id,
		ChannelID: channelID,
		LeaderID:  charID,
		Waiting:   true,
		Members:   []int64{charID},
	}
	h.raids[id] = e
	h.byChar[charID] = id
	return e
}

func (h *raidLobbyHub) leave(charID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id, ok := h.byChar[charID]
	if !ok {
		return
	}
	delete(h.byChar, charID)
	e := h.raids[id]
	if e == nil {
		return
	}
	kept := e.Members[:0]
	for _, m := range e.Members {
		if m != charID {
			kept = append(kept, m)
		}
	}
	e.Members = kept
	if len(e.Members) == 0 {
		delete(h.raids, id)
	} else if e.LeaderID == charID {
		e.LeaderID = e.Members[0]
	}
}

func (h *raidLobbyHub) lookupByChar(charID int64) (*raidLobbyEntry, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id, ok := h.byChar[charID]
	if !ok {
		return nil, false
	}
	e, ok := h.raids[id]
	if !ok || e == nil {
		return nil, false
	}
	cp := *e
	cp.Members = append([]int64(nil), e.Members...)
	return &cp, true
}

func (h *raidLobbyHub) setWaiting(charID int64, waiting bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	id, ok := h.byChar[charID]
	if !ok || h.raids[id] == nil {
		return false
	}
	h.raids[id].Waiting = waiting
	return true
}

func (h *raidLobbyHub) start(charID int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	id, ok := h.byChar[charID]
	if !ok || h.raids[id] == nil {
		return false
	}
	h.raids[id].Started = true
	h.raids[id].Waiting = false
	return true
}

func isRaidLobbyCommand(cmdID uint16) bool {
	switch cmdID {
	case CmdRaidEntryCostInfo,
		CmdRaidCreate,
		CmdRaidLeave,
		CmdRaidStart,
		CmdRaidSetWaiting,
		CmdRaidRejoin,
		CmdRaidManagerWork,
		CmdRaidModifyInfo,
		CmdRaidRequestMembers,
		CmdRaidCheckRaidUser:
		return true
	}
	return false
}

// encodeRaidCheckUserAck encodes ACK 883 (0x14348e540):
// u8 ok + u32 raidID + u16 channelID + u8 state + u8 f1 + u8 f2 + u8 f3 = 11 bytes.
func encodeRaidCheckUserAck(raidID uint32, channelID uint16, state byte) []byte {
	var b [11]byte
	b[0] = 1
	binary.LittleEndian.PutUint32(b[1:5], raidID)
	binary.LittleEndian.PutUint16(b[5:7], channelID)
	b[7] = state
	return b[:]
}

func (w *worldSession) handleRaidLobbyCommand(cmdID uint16, p []byte) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 {
		return nil, nil
	}
	chID := uint16(w.channelCtx[1])
	hub := globalRaidLobby()

	switch cmdID {
	case CmdRaidCreate:
		hub.create(w.role.ID, chID)
		return []outboundPacket{{Name: "raid_create_ack", Kind: 1, ID: cmdID, Payload: []byte{1}}}, nil
	case CmdRaidLeave:
		hub.leave(w.role.ID)
		return []outboundPacket{{Name: "raid_leave_ack", Kind: 1, ID: cmdID, Payload: []byte{1}}}, nil
	case CmdRaidStart:
		hub.start(w.role.ID)
		return []outboundPacket{{Name: "raid_start_ack", Kind: 1, ID: cmdID, Payload: []byte{1}}}, nil
	case CmdRaidSetWaiting:
		waiting := true
		if len(p) >= 1 {
			waiting = p[0] != 0
		}
		hub.setWaiting(w.role.ID, waiting)
		return []outboundPacket{{Name: "raid_set_waiting_ack", Kind: 1, ID: cmdID, Payload: []byte{1}}}, nil
	case CmdRaidModifyInfo:
		// Verified ACK 662 (0x14348d700): u8 result only.
		return []outboundPacket{{Name: "raid_modify_info_ack", Kind: 1, ID: cmdID, Payload: []byte{1}}}, nil
	case CmdRaidCheckRaidUser:
		// Verified ACK 883 (0x14348e540): 11 bytes.
		if entry, ok := hub.lookupByChar(w.role.ID); ok {
			state := byte(1)
			if entry.Started {
				state = 2
			}
			return []outboundPacket{{Name: "raid_check_user_ack", Kind: 1, ID: cmdID, Payload: encodeRaidCheckUserAck(entry.ID, entry.ChannelID, state)}}, nil
		}
		return []outboundPacket{{Name: "raid_check_user_ack", Kind: 1, ID: cmdID, Payload: encodeRaidCheckUserAck(0, 0, 0)}}, nil
	default:
		return []outboundPacket{{Name: "raid_lobby_ack", Kind: 1, ID: cmdID, Payload: []byte{1}}}, nil
	}
}
