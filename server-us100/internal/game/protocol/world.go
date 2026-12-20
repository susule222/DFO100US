package protocol

import (
	"encoding/binary"
	"fmt"
)

type PositionRequest struct {
	X, Y   uint16
	Motion byte
	Speed  uint16
}

func DecodePositionRequest(p []byte) (PositionRequest, error) {
	var r PositionRequest
	if len(p) < 7 {
		return r, fmt.Errorf("short position request")
	}
	if e := padding(p[7:], 8); e != nil {
		return r, e
	}
	r.X = binary.LittleEndian.Uint16(p)
	r.Y = binary.LittleEndian.Uint16(p[2:])
	r.Motion = p[4]
	r.Speed = binary.LittleEndian.Uint16(p[5:])
	return r, nil
}

// AreaChangeRequest is the current native 146d07599..146d07676 sequence.
// The three flag meanings remain separate from destination authorization.
const (
	// CmdSeriaReturnTown is CMD/ACK 1418 (0x58a), emitted when walking into
	// Seria's Room's bottom exit trigger. Handler 0x1434b7270 reads u8(1) + u32le(town)
	// and initiates CMD 36 with Flag=5, TailFlags=[0, 0] to exit Seria's Room.
	CmdSeriaReturnTown uint16 = 1418

	// AreaChangeFlagSeriaWarp is the native CMD 36 flag (0x05) emitted by
	// Seria's Room's right-side Warp Gate ("传送阵") UI menu and by ACK 1418 return exit.
	AreaChangeFlagSeriaWarp byte = 5

	// AreaChangeTailSeriaWarpSameTown is CMD 36 TailFlags[0] (writer 0x144e0be50, field +0x18)
	// sent by the Seria's Room Warp Gate ("传送阵") menu when the chosen destination is in the
	// same town as the room (live: 38/1 -> 38/0 艾尔文防线 sends 6; other towns send 5).
	AreaChangeTailSeriaWarpSameTown byte = 6
)

// IsSeriaWarpTail reports whether a CMD 36 TailFlags[0] byte identifies a
// Seria's Room Warp Gate ("传送阵") selection (5 = other town, 6 = same town).
func IsSeriaWarpTail(b byte) bool {
	return b == AreaChangeFlagSeriaWarp || b == AreaChangeTailSeriaWarpSameTown
}

// AreaChangeRequest holds the decoded CMD 36 body emitted by client writer
// 0x144e0be50: u32 town, u32 area, u16 x, u16 y, u8 flag (+0x14), u32 prevTown,
// u16 prevArea, u8 tailFlags[0] (+0x18), u8 tailFlags[1].
type AreaChangeRequest struct {
	Town, Area   uint32
	X, Y         uint16
	Flag         byte
	PreviousTown uint32
	PreviousArea uint16
	TailFlags    [2]byte
}

func DecodeAreaChangeRequest(p []byte) (AreaChangeRequest, error) {
	var r AreaChangeRequest
	if len(p) < 21 {
		return r, fmt.Errorf("short area request")
	}
	if e := padding(p[21:], 8); e != nil {
		return r, e
	}
	r.Town = binary.LittleEndian.Uint32(p)
	r.Area = binary.LittleEndian.Uint32(p[4:])
	r.X = binary.LittleEndian.Uint16(p[8:])
	r.Y = binary.LittleEndian.Uint16(p[10:])
	r.Flag = p[12]
	r.PreviousTown = binary.LittleEndian.Uint32(p[13:])
	r.PreviousArea = binary.LittleEndian.Uint16(p[17:])
	copy(r.TailFlags[:], p[19:21])
	return r, nil
}

// UserArea is NOTI23 (145311b76..145311bba). It updates a known actor's
// placement; destination map loading for the local actor also uses NOTI24.
func UserArea(town, area uint32, user AreaUser) ([]byte, error) {
	if user.ActorServerID == 0 || user.ActorServerID == 65535 {
		return nil, fmt.Errorf("invalid actor identity")
	}
	p := add32(add32(add16(nil, user.ActorServerID), town), area)
	p = add16(add16(p, user.X), user.Y)
	return append(p, user.Flags[0], user.Flags[1]), nil
}

// SET_USER_AREA success handler 145296b40 takes its early return when success
// is nonzero. A failure additionally reads the destination town/area.
func AreaChangeSuccess() []byte { return []byte{1} }

func AreaChangeFailure(code uint16, town, area uint32) ([]byte, error) {
	if code == 0 {
		return nil, fmt.Errorf("missing native area refusal code")
	}
	return add32(add32(add16([]byte{0}, code), town), area), nil
}

// SeriaReturnTownSuccess encodes ACK 1418 (0x58a, handler 0x1434b7270):
// u8(1) + u32le(town) instructing the client which town entry in its Seria
// return list to transition into via CMD 36.
func SeriaReturnTownSuccess(town uint32) []byte {
	return add32([]byte{1}, town)
}

// SeriaReturnTownRefused encodes ACK 1418 failure (u8(0) + u16(code)).
func SeriaReturnTownRefused(code uint16) []byte {
	return Refusal(code)
}

const NotiUserMove uint16 = 22

// UserMove encodes NOTI 22 (0x143528ec0):
// u16 actorID + u16 x + u16 y + u8 motion + u16 speed (defaults to 100).
func UserMove(actor, x, y uint16, motion byte, speed uint16) ([]byte, error) {
	if actor == 0 || actor == 65535 {
		return nil, fmt.Errorf("invalid move actor")
	}
	if speed == 0 {
		speed = 100
	}
	p := make([]byte, 9)
	binary.LittleEndian.PutUint16(p[0:2], actor)
	binary.LittleEndian.PutUint16(p[2:4], x)
	binary.LittleEndian.PutUint16(p[4:6], y)
	p[6] = motion
	binary.LittleEndian.PutUint16(p[7:9], speed)
	return p, nil
}

// CmdAuraTeleport is CMD/ACK 462 (0x1ce, sender 0x14284bac0, handler 0x14284b400).
const CmdAuraTeleport uint16 = 462

// AuraTeleportRequest holds the decoded 18-byte CMD 462 payload:
// u32 targetActorID, u32 targetNPCID, u32 town, u8 area, u16 x, u16 y, u8 mode.
type AuraTeleportRequest struct {
	TargetActorID uint32
	TargetNPCID   uint32
	Town          uint32
	Area          byte
	X, Y          uint16
	Mode          byte
}

func DecodeAuraTeleportRequest(p []byte) (AuraTeleportRequest, error) {
	var r AuraTeleportRequest
	if len(p) < 18 {
		return r, fmt.Errorf("short aura teleport request: %d bytes", len(p))
	}
	if e := padding(p[18:], 16); e != nil {
		return r, e
	}
	r.TargetActorID = binary.LittleEndian.Uint32(p[0:4])
	r.TargetNPCID = binary.LittleEndian.Uint32(p[4:8])
	r.Town = binary.LittleEndian.Uint32(p[8:12])
	r.Area = p[12]
	r.X = binary.LittleEndian.Uint16(p[13:15])
	r.Y = binary.LittleEndian.Uint16(p[15:17])
	r.Mode = p[17]
	return r, nil
}

// AuraTeleportSuccess encodes ACK 462 success (u8(1)).
func AuraTeleportSuccess() []byte { return []byte{1} }

// AuraTeleportFailure encodes ACK 462 failure (u8(0) + u16(code) + u32(extra)).
func AuraTeleportFailure(code uint16, extra uint32) []byte {
	return add32(add16([]byte{0}, code), extra)
}
