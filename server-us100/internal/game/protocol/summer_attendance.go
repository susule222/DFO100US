package protocol

const (
	EventIDSummerAttendance   uint16 = 612
	NotiSummerAttendanceState uint16 = 2130
)

// SummerAttendanceStatus mirrors the raw 16-byte structure read by NOTI 2130
// (0x1405df860). The client computes (online + properClears*60), updates the
// native countdown and refreshes window 0x53b. Byte 11 is ABI padding.
func SummerAttendanceStatus(online, properClears uint32, claimed bool, weekly, total byte, milestones uint32) []byte {
	p := add32(nil, online)
	p = add32(p, properClears)
	b := byte(0)
	if claimed {
		b = 1
	}
	p = append(p, b, weekly, total, 0)
	return add32(p, milestones)
}
