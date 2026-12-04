package protocol

// NotiCreatureGrowth updates the pet in worn slot 26 without replacing
// its creature metadata object (v2.24 NOTI 102, 0x1434f7900).
const NotiCreatureGrowth uint16 = 102

// CreatureGrowth is the normal (not evolved) v2.24 NOTI 102 payload:
// u8 level, u8 isEvolved=0, u32 cumulative experience. The client locates
// the creature in Space 3 slot 26; unlike NOTI 105 it updates it in place.
func CreatureGrowth(level byte, exp uint32) []byte {
	return add32([]byte{level, 0}, exp)
}
