package dnfpb

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestChannelInfoRoundTrip(t *testing.T) {
	keys := bytes.Repeat([]byte{0x41}, 1024)
	orig := ChannelInfo{
		Accept:      1,
		Keys:        keys,
		ChannelName: "Sirocco 10",
		ServerID:    12,
		ChannelID:   52,
	}
	pb := orig.MarshalPB()
	got, err := DecodeChannelInfoPB(pb)
	if err != nil {
		t.Fatalf("DecodeChannelInfoPB: %v", err)
	}
	if got.Accept != orig.Accept || got.ChannelName != orig.ChannelName || got.ServerID != orig.ServerID || got.ChannelID != orig.ChannelID || !bytes.Equal(got.Keys, orig.Keys) {
		t.Fatalf("decoded mismatch: %+v != %+v", got, orig)
	}
}

func TestSkillInfoAndQuestList(t *testing.T) {
	sk := SkillInfoPB{
		Level: 100,
		Trees: [2]SkillTreePB{
			{SP: 1000, TP: 40, Skills: []SkillEntryPB{{Slot: 1, ID: 42, Level: 5, Commands: []uint16{1, 2}}}},
			{SP: 500, TP: 20},
		},
	}
	raw := sk.MarshalWire()
	pbLen := binary.LittleEndian.Uint32(raw[:4])
	if int(pbLen) != len(raw)-4 {
		t.Fatalf("SkillInfoPB wire length mismatch: %d vs %d", pbLen, len(raw)-4)
	}

	ql := AcceptableQuestListPB{Level: 100, QuestIDs: []uint32{101, 202}}
	qraw := ql.MarshalWire()
	qpbLen := binary.LittleEndian.Uint32(qraw[:4])
	if int(qpbLen) != len(qraw)-4 {
		t.Fatalf("AcceptableQuestListPB wire length mismatch: %d vs %d", qpbLen, len(qraw)-4)
	}
}

func TestCmdDecodersAndPrecheckLogin(t *testing.T) {
	// CMD 20 request: field 1 = 3
	sortPB := AppendUint32Field(nil, 1, 3)
	sortBuf := WrapLengthPrefixed(sortPB)
	for len(sortBuf)%8 != 0 {
		sortBuf = append(sortBuf, 0)
	}
	space, err := DecodeSortItemsSpace(sortBuf)
	if err != nil || space != 3 {
		t.Fatalf("DecodeSortItemsSpace: space=%d err=%v", space, err)
	}

	// CMD 18 request: field 2 = 2, field 3 = {1: 1, 2: 5, 3: 10001, 4: 2}, field 4 = 1
	entryPB := AppendUint32Field(nil, 1, 1)
	entryPB = AppendUint32Field(entryPB, 2, 5)
	entryPB = AppendUint32Field(entryPB, 3, 10001)
	entryPB = AppendUint32Field(entryPB, 4, 2)
	delPB := AppendUint32Field(nil, 2, 2)
	delPB = AppendBytesField(delPB, 3, entryPB)
	delPB = AppendUint32Field(delPB, 4, 1)
	delBuf := WrapLengthPrefixed(delPB)
	for len(delBuf)%8 != 0 {
		delBuf = append(delBuf, 0)
	}
	req, err := DecodeDeleteItemsReq(delBuf)
	if err != nil {
		t.Fatalf("DecodeDeleteItemsReq: %v", err)
	}
	if req.Space != 2 || req.Flag != 1 || len(req.Items) != 1 || req.Items[0].DeleteType != 1 || req.Items[0].Slot != 5 || req.Items[0].Template != 10001 || req.Items[0].Count != 2 {
		t.Fatalf("unexpected DeleteItemsReq: %+v", req)
	}

	if got := PrecheckResponse(1); len(got) != 4 || got[0] != 1 || binary.LittleEndian.Uint32(got) != 1 {
		t.Fatalf("PrecheckResponse mismatch: %x", got)
	}
	login := LoginAckPayload(1700000000)
	if len(login) != 40 || login[0] != 1 || login[1] != 30 || login[3] != 0 || binary.LittleEndian.Uint32(login[5:9]) != 1700000000 {
		t.Fatalf("LoginAckPayload mismatch: %x", login)
	}
	loginDMarket := LoginAckPayloadWithChannelType(1700000000, 70)
	if len(loginDMarket) != 40 || loginDMarket[0] != 1 || loginDMarket[1] != 30 || loginDMarket[2] != 0 || loginDMarket[3] != 70 || loginDMarket[4] != 0 || binary.LittleEndian.Uint32(loginDMarket[5:9]) != 1700000000 {
		t.Fatalf("LoginAckPayloadWithChannelType mismatch: %x", loginDMarket)
	}
}
