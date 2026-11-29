package dnfpb

// ChannelInfo encodes PB_ENUM_NOTIPACKET_CHANNELINFO (NOTI 1).
type ChannelInfo struct {
	Accept      uint64 // field 2
	Keys        []byte // field 3 (1024-byte 0x01..0x7f session key table)
	ChannelName string // field 4
	ServerID    uint32 // field 7
	ChannelID   uint32 // field 8
}

// MarshalPB encodes ChannelInfo into protobuf bytes matching DFO_unpacked.exe.
func (c ChannelInfo) MarshalPB() []byte {
	var pb []byte
	pb = AppendUint64Field(pb, 2, c.Accept)
	pb = AppendBytesField(pb, 3, c.Keys)
	pb = AppendStringField(pb, 4, c.ChannelName)
	pb = AppendUint32Field(pb, 7, c.ServerID)
	pb = AppendUint32Field(pb, 8, c.ChannelID)
	return pb
}

// DecodeChannelInfoPB parses a ChannelInfo protobuf message.
func DecodeChannelInfoPB(pb []byte) (ChannelInfo, error) {
	var out ChannelInfo
	err := DecodeFields(pb, func(f Field) error {
		switch {
		case f.Number == 2 && f.WireType == WireVarint:
			out.Accept = f.Varint
		case f.Number == 3 && f.WireType == WireBytes:
			out.Keys = append([]byte(nil), f.Bytes...)
		case f.Number == 4 && f.WireType == WireBytes:
			out.ChannelName = string(f.Bytes)
		case f.Number == 7 && f.WireType == WireVarint:
			out.ServerID = uint32(f.Varint)
		case f.Number == 8 && f.WireType == WireVarint:
			out.ChannelID = uint32(f.Varint)
		}
		return nil
	})
	return out, err
}

// SkillEntryPB encodes one entry of PB_ENUM_NOTIPACKET_SKILLINFO tree field 3.
type SkillEntryPB struct {
	Slot     uint16
	ID       uint16
	Level    uint16
	Commands []uint16
}

// SkillTreePB encodes one skill tree (field 2 repeated) inside PB_ENUM_NOTIPACKET_SKILLINFO.
type SkillTreePB struct {
	SP     uint32
	TP     uint32
	Flag   uint32
	Skills []SkillEntryPB
}

// SkillInfoPB encodes PB_ENUM_NOTIPACKET_SKILLINFO.
type SkillInfoPB struct {
	Level byte
	Trees [2]SkillTreePB
}

// MarshalWire encodes SkillInfoPB into u32len || protobuf bytes.
func (s SkillInfoPB) MarshalWire() []byte {
	body := AppendUint64Field(nil, 1, uint64(s.Level))
	for _, st := range s.Trees {
		tree := AppendUint32Field(nil, 1, st.SP)
		tree = AppendUint32Field(tree, 2, st.TP)
		tree = AppendUint32Field(tree, 4, st.Flag)
		for _, sk := range st.Skills {
			item := AppendUint64Field(nil, 1, uint64(sk.Slot))
			item = AppendUint64Field(item, 2, uint64(sk.ID))
			item = AppendUint64Field(item, 3, uint64(sk.Level))
			for _, cmd := range sk.Commands {
				item = AppendUint64Field(item, 4, uint64(cmd))
			}
			tree = AppendBytesField(tree, 3, item)
		}
		body = AppendBytesField(body, 2, tree)
	}
	return WrapLengthPrefixed(body)
}

// AcceptableQuestListPB encodes PB_ENUM_NOTIPACKET_ACCEPTABLE_QUEST_LIST (NOTI 21).
type AcceptableQuestListPB struct {
	Level    uint32
	Flag     uint32
	QuestIDs []uint32
}

// MarshalWire encodes AcceptableQuestListPB into u32len || protobuf bytes.
func (q AcceptableQuestListPB) MarshalWire() []byte {
	p := AppendUint32Field(nil, 2, q.Level)
	p = AppendUint32Field(p, 3, q.Flag)
	p = AppendPackedUint32(p, 4, q.QuestIDs)
	return WrapLengthPrefixed(p)
}
