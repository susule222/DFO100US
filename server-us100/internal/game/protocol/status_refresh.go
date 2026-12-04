package protocol

// NotiBasePercentStatusRefresh is NOTI 33 (0x21 -> handler 0x1434db540 in DFO_unpacked.exe).
// Payload byte 0 == 100 (0x64) skips all popup/penalty branches at 0x1434db56d, sets BasePercent
// via vtable+0x1bc0, and calls GetLocalPlayer()->CalStatus(1) via vtable+0x1bb0.
const NotiBasePercentStatusRefresh uint16 = 33

// BasePercentStatusRefresh returns the NOTI 33 payload that triggers an immediate
// local CUser::CalStatus(1) recalculation with 100% base percent and no UI penalty.
func BasePercentStatusRefresh() []byte {
	return []byte{100}
}
