// Package dnfpb provides the unified US100 (Protobuf 3.1.0) wire codec and
// message definitions matching PacketHeaders.pb, NotiPackets.pb, and CmdPackets.pb.
package dnfpb

import (
	"encoding/binary"
	"fmt"
)

// Protobuf wire types.
const (
	WireVarint  byte = 0
	WireFixed64 byte = 1
	WireBytes   byte = 2
	WireFixed32 byte = 5
)

// Field represents one decoded protobuf field emitted by DecodeFields.
type Field struct {
	Number   uint32
	WireType byte
	Varint   uint64
	Bytes    []byte
	Fixed32  uint32
	Fixed64  uint64
}

// AppendVarint encodes a base-128 varint onto b.
func AppendVarint(b []byte, v uint64) []byte {
	return binary.AppendUvarint(b, v)
}

// AppendTag encodes a protobuf field tag onto b.
func AppendTag(b []byte, field uint32, wireType byte) []byte {
	return binary.AppendUvarint(b, uint64(field)<<3|uint64(wireType&7))
}

// AppendUint64Field unconditionally appends a varint field (proto2/C++ proto3.1 explicit presence).
func AppendUint64Field(b []byte, field uint32, v uint64) []byte {
	b = AppendTag(b, field, WireVarint)
	return binary.AppendUvarint(b, v)
}

// AppendUint32Field unconditionally appends a uint32 varint field.
func AppendUint32Field(b []byte, field uint32, v uint32) []byte {
	return AppendUint64Field(b, field, uint64(v))
}

// AppendBytesField unconditionally appends a length-delimited byte field.
func AppendBytesField(b []byte, field uint32, v []byte) []byte {
	b = AppendTag(b, field, WireBytes)
	b = binary.AppendUvarint(b, uint64(len(v)))
	return append(b, v...)
}

// AppendStringField unconditionally appends a length-delimited string field.
func AppendStringField(b []byte, field uint32, s string) []byte {
	b = AppendTag(b, field, WireBytes)
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

// AppendPackedUint32 appends a packed repeated varint field when vals is non-empty.
func AppendPackedUint32(b []byte, field uint32, vals []uint32) []byte {
	if len(vals) == 0 {
		return b
	}
	var packed []byte
	for _, v := range vals {
		packed = binary.AppendUvarint(packed, uint64(v))
	}
	return AppendBytesField(b, field, packed)
}

// WrapLengthPrefixed prepends a 4-byte little-endian protobuf byte count.
func WrapLengthPrefixed(pb []byte) []byte {
	out := make([]byte, 4+len(pb))
	binary.LittleEndian.PutUint32(out[:4], uint32(len(pb)))
	copy(out[4:], pb)
	return out
}

// UnwrapLengthPrefixed strips a 4-byte little-endian protobuf byte count and verifies
// optional block-cipher zero-padding when align > 0.
func UnwrapLengthPrefixed(raw []byte, align int) ([]byte, error) {
	if len(raw) < 4 {
		return nil, fmt.Errorf("length-prefixed protobuf too short: %d", len(raw))
	}
	if align > 0 && len(raw)%align != 0 {
		return nil, fmt.Errorf("length-prefixed protobuf size %d not aligned to %d", len(raw), align)
	}
	pbLen := int(binary.LittleEndian.Uint32(raw[:4]))
	if pbLen <= 0 || 4+pbLen > len(raw) {
		return nil, fmt.Errorf("invalid protobuf length %d in %d bytes", pbLen, len(raw))
	}
	for i, b := range raw[4+pbLen:] {
		if b != 0 {
			return nil, fmt.Errorf("nonzero cipher padding at offset %d", 4+pbLen+i)
		}
	}
	return raw[4 : 4+pbLen], nil
}

// ReadVarint decodes an unsigned varint starting at off.
func ReadVarint(b []byte, off int) (uint64, int, error) {
	if off < 0 || off >= len(b) {
		return 0, off, fmt.Errorf("truncated varint")
	}
	v, n := binary.Uvarint(b[off:])
	if n <= 0 {
		return 0, off, fmt.Errorf("malformed varint at offset %d", off)
	}
	return v, off + n, nil
}

// SkipField advances off past a protobuf field of the given wireType.
func SkipField(b []byte, off int, wireType byte) (int, error) {
	switch wireType {
	case WireVarint:
		_, next, err := ReadVarint(b, off)
		return next, err
	case WireFixed64:
		if off+8 > len(b) {
			return off, fmt.Errorf("truncated fixed64 field")
		}
		return off + 8, nil
	case WireBytes:
		ln, next, err := ReadVarint(b, off)
		if err != nil || ln > uint64(len(b)-next) {
			return off, fmt.Errorf("truncated length-delimited field")
		}
		return next + int(ln), nil
	case WireFixed32:
		if off+4 > len(b) {
			return off, fmt.Errorf("truncated fixed32 field")
		}
		return off + 4, nil
	default:
		return off, fmt.Errorf("unsupported protobuf wire type %d", wireType)
	}
}

// DecodeFields iterates over all top-level protobuf fields in pb and passes each to fn.
func DecodeFields(pb []byte, fn func(Field) error) error {
	off := 0
	for off < len(pb) {
		tag, next, err := ReadVarint(pb, off)
		if err != nil {
			return err
		}
		off = next
		f := Field{
			Number:   uint32(tag >> 3),
			WireType: byte(tag & 7),
		}
		switch f.WireType {
		case WireVarint:
			val, n2, err := ReadVarint(pb, off)
			if err != nil {
				return err
			}
			f.Varint = val
			off = n2
		case WireFixed64:
			if off+8 > len(pb) {
				return fmt.Errorf("truncated fixed64 for field %d", f.Number)
			}
			f.Fixed64 = binary.LittleEndian.Uint64(pb[off : off+8])
			off += 8
		case WireBytes:
			ln, n2, err := ReadVarint(pb, off)
			if err != nil || ln > uint64(len(pb)-n2) {
				return fmt.Errorf("truncated bytes for field %d", f.Number)
			}
			f.Bytes = pb[n2 : n2+int(ln)]
			off = n2 + int(ln)
		case WireFixed32:
			if off+4 > len(pb) {
				return fmt.Errorf("truncated fixed32 for field %d", f.Number)
			}
			f.Fixed32 = binary.LittleEndian.Uint32(pb[off : off+4])
			off += 4
		default:
			return fmt.Errorf("unsupported protobuf wire type %d for field %d", f.WireType, f.Number)
		}
		if err := fn(f); err != nil {
			return err
		}
	}
	return nil
}
