package protocol

import (
	"encoding/binary"
	"testing"
)

func TestExtendedEventNotiLayouts(t *testing.T) {
	p511 := Ev511MusicFestivalStatus(15, 11, 1<<11, 1, 7, 1, 11, 22)
	if len(p511) != 20 {
		t.Fatalf("NOTI 2132 len=%d, want 20", len(p511))
	}
	if binary.LittleEndian.Uint16(p511[0:2]) != 15 ||
		binary.LittleEndian.Uint16(p511[2:4]) != 11 ||
		binary.LittleEndian.Uint32(p511[4:8]) != 1<<11 ||
		p511[8] != 1 ||
		binary.LittleEndian.Uint16(p511[9:11]) != 7 ||
		p511[11] != 1 ||
		binary.LittleEndian.Uint32(p511[12:16]) != 11 ||
		binary.LittleEndian.Uint32(p511[16:20]) != 22 {
		t.Fatalf("unexpected NOTI 2132 bytes: %x", p511)
	}

	vbAdd := VariousBuffAdd([]VariousBuffEntry{{BuffIndex: 357, Param0: 0, Param1: 0, Overlap: 0}})
	if len(vbAdd) != 17 || vbAdd[0] != 1 ||
		binary.LittleEndian.Uint32(vbAdd[1:5]) != 357 ||
		binary.LittleEndian.Uint32(vbAdd[5:9]) != 0 ||
		binary.LittleEndian.Uint32(vbAdd[9:13]) != 0 ||
		binary.LittleEndian.Uint32(vbAdd[13:17]) != 0 {
		t.Fatalf("unexpected NOTI 473 bytes: %x", vbAdd)
	}

	vbRem := VariousBuffRemove([]uint32{357, 358})
	if len(vbRem) != 9 || vbRem[0] != 2 ||
		binary.LittleEndian.Uint32(vbRem[1:5]) != 357 ||
		binary.LittleEndian.Uint32(vbRem[5:9]) != 358 {
		t.Fatalf("unexpected NOTI 474 bytes: %x", vbRem)
	}

	s511 := Ev511MusicFestivalSchedule(1, 30, 60)
	if len(s511) != 9 || s511[0] != 1 || binary.LittleEndian.Uint32(s511[1:5]) != 30 || binary.LittleEndian.Uint32(s511[5:9]) != 60 {
		t.Fatalf("unexpected NOTI 2133 bytes: %x", s511)
	}

	last := [8]byte{0, 2, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	p514 := Ev514ValentineStatus(4, 18, 1, 2, last, 0x05)
	if len(p514) != 38 {
		t.Fatalf("NOTI 2168 len=%d, want 38", len(p514))
	}
	if binary.LittleEndian.Uint16(p514[0:2]) != 4 ||
		binary.LittleEndian.Uint16(p514[2:4]) != 18 ||
		p514[4] != 1 || p514[5] != 2 || p514[7] != 2 ||
		p514[14] != 0xff || p514[22] != 1 || p514[23] != 0 || p514[24] != 1 {
		t.Fatalf("unexpected NOTI 2168 bytes: %x", p514)
	}

	p620 := Ev620WeeklyTimeStatus(7200, 0, 1, 0x03)
	if len(p620) != 8 || binary.LittleEndian.Uint32(p620[0:4]) != 7200 || p620[4] != 0 || p620[5] != 1 || p620[6] != 0x03 {
		t.Fatalf("unexpected NOTI 2162 bytes: %x", p620)
	}
	if b := Ev320DailyGiftStatus(true); len(b) != 1 || b[0] != 1 {
		t.Fatalf("unexpected NOTI 1340 claimed bytes: %x", b)
	}
	cmd599 := make([]byte, 17)
	binary.LittleEndian.PutUint32(cmd599[13:17], 1)
	if kind599, err := DecodeEv599AttendanceWarCommand(cmd599); err != nil || kind599 != 1 {
		t.Fatalf("DecodeEv599AttendanceWarCommand=(%d,%v), want (1,nil)", kind599, err)
	}

	cmd := make([]byte, 18)
	binary.LittleEndian.PutUint32(cmd[13:17], 1)
	cmd[17] = 3
	act, arg, err := DecodeEv514ValentineCommand(cmd)
	if err != nil || act != 1 || arg != 3 {
		t.Fatalf("DecodeEv514ValentineCommand=(%d,%d,%v), want (1,3,nil)", act, arg, err)
	}
	if _, _, err := DecodeEv514ValentineCommand(cmd[:17]); err == nil {
		t.Fatalf("expected error for short CMD 1964 payload")
	}

	var p518In [32]uint32
	p518In[0] = 1
	p518In[31] = 2
	p518 := Ev518HimanStellaStatus(p518In)
	if len(p518) != 128 || binary.LittleEndian.Uint32(p518[0:4]) != 1 || binary.LittleEndian.Uint32(p518[124:128]) != 2 {
		t.Fatalf("unexpected NOTI 2213 len/bytes: %d", len(p518))
	}

	var prog519, made519 [9]uint32
	prog519[3] = 150
	made519[3] = 1
	p519 := Ev519PresentMintaiStatus(prog519, made519)
	if len(p519) != 72 || binary.LittleEndian.Uint32(p519[12:16]) != 150 || binary.LittleEndian.Uint32(p519[48:52]) != 1 {
		t.Fatalf("unexpected NOTI 2224 len/bytes: %d", len(p519))
	}

	p599 := Ev599AttendanceWarStatus(1800, 3600, true, false, -1)
	if len(p599) != 14 ||
		binary.LittleEndian.Uint32(p599[0:4]) != 1800 ||
		binary.LittleEndian.Uint32(p599[4:8]) != 3600 ||
		p599[8] != 1 || p599[9] != 0 ||
		int32(binary.LittleEndian.Uint32(p599[10:14])) != -1 {
		t.Fatalf("unexpected NOTI 2169 bytes: %x", p599)
	}

	p615 := Ev615JarShopStatus([4]uint32{0, 0x05, 0x0a, 0x10}, true, 7, 0x03)
	if len(p615) != 28 ||
		binary.LittleEndian.Uint32(p615[0:4]) != 0 ||
		binary.LittleEndian.Uint32(p615[4:8]) != 0x05 ||
		binary.LittleEndian.Uint32(p615[8:12]) != 0x0a ||
		binary.LittleEndian.Uint32(p615[12:16]) != 0x10 ||
		p615[16] != 1 ||
		p615[17] != 0 || p615[18] != 0 || p615[19] != 0 ||
		binary.LittleEndian.Uint32(p615[20:24]) != 7 ||
		binary.LittleEndian.Uint32(p615[24:28]) != 0x03 {
		t.Fatalf("unexpected NOTI 2151 bytes: %x", p615)
	}

	p616 := Ev616EpicDropBuffStatus([6]uint16{0, 2, 1, 3, 4, 5}, 4, 31)
	if len(p616) != 32 ||
		binary.LittleEndian.Uint16(p616[0:2]) != 0 ||
		binary.LittleEndian.Uint16(p616[2:4]) != 2 ||
		binary.LittleEndian.Uint16(p616[4:6]) != 1 ||
		binary.LittleEndian.Uint16(p616[6:8]) != 3 ||
		binary.LittleEndian.Uint16(p616[8:10]) != 4 ||
		binary.LittleEndian.Uint16(p616[10:12]) != 5 ||
		p616[24] != 4 ||
		p616[25] != 0 || p616[26] != 0 || p616[27] != 0 ||
		binary.LittleEndian.Uint32(p616[28:32]) != 31 {
		t.Fatalf("unexpected NOTI 2152 bytes: %x", p616)
	}

	var prog878 [20]uint32
	var claimed878 [20]bool
	prog878[16] = 5
	claimed878[16] = true
	p878 := Ev878Birthday17thStatus(1, prog878, claimed878)
	if len(p878) != 164 ||
		binary.LittleEndian.Uint32(p878[0:4]) != 1 ||
		binary.LittleEndian.Uint32(p878[4+16*8:8+16*8]) != 5 ||
		p878[8+16*8] != 1 {
		t.Fatalf("unexpected NOTI 2270 len/bytes: %d", len(p878))
	}

	n1871Ok := Ev500UpgradeNotice(true, 0x1234, 13)
	if len(n1871Ok) != 5 || n1871Ok[0] != 1 ||
		binary.LittleEndian.Uint16(n1871Ok[1:3]) != 0x1234 ||
		binary.LittleEndian.Uint16(n1871Ok[3:5]) != 13 {
		t.Fatalf("unexpected NOTI 1871 success bytes: %x", n1871Ok)
	}
	n1871Fail := Ev500UpgradeNotice(false, 0x1234, 12)
	if len(n1871Fail) != 5 || n1871Fail[0] != 0 ||
		binary.LittleEndian.Uint16(n1871Fail[1:3]) != 0x1234 ||
		binary.LittleEndian.Uint16(n1871Fail[3:5]) != 12 {
		t.Fatalf("unexpected NOTI 1871 fail bytes: %x", n1871Fail)
	}

	n2253On := Ev500AuraEffect(true, 0x1234)
	if len(n2253On) != 3 || n2253On[0] != 1 || binary.LittleEndian.Uint16(n2253On[1:3]) != 0x1234 {
		t.Fatalf("unexpected NOTI 2253 on bytes: %x", n2253On)
	}
	n2253Off := Ev500AuraEffect(false, 0x1234)
	if len(n2253Off) != 3 || n2253Off[0] != 0 || binary.LittleEndian.Uint16(n2253Off[1:3]) != 0x1234 {
		t.Fatalf("unexpected NOTI 2253 off bytes: %x", n2253Off)
	}

	n1872 := Ev502NewbiePartyStatus(0, 12, 34, 2, 15, true, false)
	if len(n1872) != 19 ||
		n1872[0] != 0 ||
		binary.LittleEndian.Uint32(n1872[1:5]) != 12 ||
		binary.LittleEndian.Uint32(n1872[5:9]) != 34 ||
		binary.LittleEndian.Uint32(n1872[9:13]) != 2 ||
		binary.LittleEndian.Uint32(n1872[13:17]) != 15 ||
		n1872[17] != 1 || n1872[18] != 0 {
		t.Fatalf("unexpected NOTI 1872 bytes: %x", n1872)
	}

	n1610 := Ev413FriendInfo(3, 7, -1, 50)
	if len(n1610) != 16 ||
		binary.LittleEndian.Uint32(n1610[0:4]) != 3 ||
		binary.LittleEndian.Uint32(n1610[4:8]) != 7 ||
		int32(binary.LittleEndian.Uint32(n1610[8:12])) != -1 ||
		int32(binary.LittleEndian.Uint32(n1610[12:16])) != 50 {
		t.Fatalf("unexpected NOTI 1610 bytes: %x", n1610)
	}
}
