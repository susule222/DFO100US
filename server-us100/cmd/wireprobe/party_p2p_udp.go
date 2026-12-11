package main

import (
	"encoding/binary"
	"math/bits"
	"net"
	"sync"
	"sync/atomic"
)

const (
	dfoUDPCRC32Poly  uint32 = 0x4DB89129
	dfoUDPDefaultKey uint32 = 0x04453eb5
	dfoUDPPreferPort        = 15063
	dfoUDPKindAck    byte   = 0
	dfoUDPKindRel    byte   = 1
	dfoUDPKindUnrel  byte   = 2
	dfoP2PMsgPing    byte   = 0
	dfoP2PMsgAck     byte   = 1
)

var dfoUDPCRC32Table = func() [256]uint32 {
	var t [256]uint32
	for i := 0; i < 256; i++ {
		c := uint32(i)
		for b := 0; b < 8; b++ {
			if c&1 != 0 {
				c = (c >> 1) ^ dfoUDPCRC32Poly
			} else {
				c >>= 1
			}
		}
		t[i] = c
	}
	return t
}()

// dfoUDPChecksum computes DFO_unpacked.exe 0x144e6a410 + 0x14016b300:
// reflected CRC32 (poly 0x4DB89129) over plaintext packet bytes, with
// low byte replaced by b3 ^ b2 ^ b1 ^ b0 ^ 0x18.
func dfoUDPChecksum(plaintext []byte) uint32 {
	crc := ^uint32(0)
	for _, b := range plaintext {
		crc = dfoUDPCRC32Table[byte(crc)^b] ^ (crc >> 8)
	}
	crc = ^crc
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], crc)
	b[0] = b[3] ^ b[2] ^ b[1] ^ b[0] ^ 0x18
	return binary.LittleEndian.Uint32(b[:])
}

// dfoUDPEncrypt applies 0x1447a6830 in place: b = ror8(b ^ byte(key), (key>>8)&7).
func dfoUDPEncrypt(buf []byte, key uint32) {
	rot := int((key >> 8) & 7)
	k0 := byte(key)
	for i, b := range buf {
		buf[i] = bits.RotateLeft8(b^k0, -rot)
	}
}

// dfoUDPDecrypt applies 0x1447a67f0 in place: b = rol8(b, (key>>8)&7) ^ byte(key).
func dfoUDPDecrypt(buf []byte, key uint32) {
	rot := int((key >> 8) & 7)
	k0 := byte(key)
	for i, b := range buf {
		buf[i] = bits.RotateLeft8(b, rot) ^ k0
	}
}

func peerP2PCipherKey(actorID uint16) uint32 {
	k := dfoUDPDefaultKey ^ (uint32(actorID) * 0x01010101)
	if k == 0 {
		return dfoUDPDefaultKey
	}
	return k
}

// packUDPUnreliable builds a direct UDP kind=2 datagram matching 0x1450aff30.
func packUDPUnreliable(senderSlot byte, seq uint32, inner []byte, key uint32) []byte {
	out := make([]byte, 8+len(inner)+4)
	out[0] = dfoUDPKindUnrel
	out[1] = senderSlot
	binary.LittleEndian.PutUint32(out[2:6], seq)
	binary.LittleEndian.PutUint16(out[6:8], uint16(len(inner)))
	copy(out[8:8+len(inner)], inner)
	sum := dfoUDPChecksum(out[:8+len(inner)])
	binary.LittleEndian.PutUint32(out[8+len(inner):], sum)
	dfoUDPEncrypt(out[8:8+len(inner)], key)
	return out
}

type unpackedUDPFrame struct {
	Kind       byte
	SenderSlot byte
	Seq        uint32
	Payload    []byte
	KeyUsed    uint32
}

// unpackUDPPacket decodes a client UDP datagram matching 0x1450afbd0, trying candidateKeys.
func unpackUDPPacket(raw []byte, candidateKeys []uint32) (unpackedUDPFrame, bool) {
	if len(raw) < 8 {
		return unpackedUDPFrame{}, false
	}
	kind := raw[0]
	senderSlot := raw[1]
	seq := binary.LittleEndian.Uint32(raw[2:6])
	payloadLen := int(binary.LittleEndian.Uint16(raw[6:8]))
	hdrLen := 8
	switch kind {
	case dfoUDPKindRel:
		if len(raw) < 9 {
			return unpackedUDPFrame{}, false
		}
		hdrLen = 9
		if raw[8] != 0 {
			if len(raw) < 10 {
				return unpackedUDPFrame{}, false
			}
			hdrLen = 10
		}
	case dfoUDPKindUnrel:
		hdrLen = 8
	default:
		return unpackedUDPFrame{}, false
	}
	if payloadLen <= 0 || hdrLen+payloadLen+4 > len(raw) {
		return unpackedUDPFrame{}, false
	}
	wireSum := binary.LittleEndian.Uint32(raw[hdrLen+payloadLen : hdrLen+payloadLen+4])
	scratch := make([]byte, hdrLen+payloadLen)
	for _, key := range candidateKeys {
		copy(scratch, raw[:hdrLen+payloadLen])
		dfoUDPDecrypt(scratch[hdrLen:], key)
		if dfoUDPChecksum(scratch) == wireSum {
			payload := make([]byte, payloadLen)
			copy(payload, scratch[hdrLen:])
			return unpackedUDPFrame{
				Kind:       kind,
				SenderSlot: senderSlot,
				Seq:        seq,
				Payload:    payload,
				KeyUsed:    key,
			}, true
		}
	}
	return unpackedUDPFrame{}, false
}

// buildP2PHandshakeAckInner builds the 8-byte P2P handshake ACK (opcode=0, msgType=1).
func buildP2PHandshakeAckInner(senderSlot, connType byte, actorID uint16) []byte {
	var b [8]byte
	b[0] = 0
	b[1] = 0
	b[2] = 0
	b[3] = senderSlot
	b[4] = dfoP2PMsgAck
	b[5] = connType
	binary.LittleEndian.PutUint16(b[6:8], actorID)
	return b[:]
}

type p2pSessionPeers struct {
	playerActor uint16
	playerKey   uint32
	peers       []p2pRegisteredPeer
}

type p2pRegisteredPeer struct {
	Slot      byte
	ActorID   uint16
	CipherKey uint32
}

type partyP2PResponder struct {
	conn     *net.UDPConn
	port     uint16
	closed   atomic.Bool
	seq      atomic.Uint32
	mu       sync.RWMutex
	sessions map[*worldSession]p2pSessionPeers
}

var (
	globalP2POnce sync.Once
	globalP2PInst *partyP2PResponder
)

func globalPartyP2P() *partyP2PResponder {
	globalP2POnce.Do(func() {
		r, err := startPartyP2PResponder(dfoUDPPreferPort)
		if err != nil {
			globalP2PInst = &partyP2PResponder{sessions: make(map[*worldSession]p2pSessionPeers)}
			return
		}
		globalP2PInst = r
	})
	return globalP2PInst
}

func startPartyP2PResponder(preferPort int) (*partyP2PResponder, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: preferPort})
	if err != nil && preferPort != 0 {
		conn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	}
	if err != nil {
		return nil, err
	}
	var port uint16
	if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		port = uint16(ua.Port)
	}
	r := &partyP2PResponder{
		conn:     conn,
		port:     port,
		sessions: make(map[*worldSession]p2pSessionPeers),
	}
	go r.serve()
	return r, nil
}

func (r *partyP2PResponder) Port() uint16 {
	if r == nil {
		return 0
	}
	return r.port
}

func (r *partyP2PResponder) Close() error {
	if r == nil {
		return nil
	}
	r.closed.Store(true)
	if r.conn != nil {
		return r.conn.Close()
	}
	return nil
}

func (r *partyP2PResponder) SetSessionPeers(w *worldSession, playerActor uint16, playerKey uint32, peers []p2pRegisteredPeer) {
	if r == nil || w == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions == nil {
		r.sessions = make(map[*worldSession]p2pSessionPeers)
	}
	if len(peers) == 0 {
		delete(r.sessions, w)
		return
	}
	cp := make([]p2pRegisteredPeer, len(peers))
	copy(cp, peers)
	r.sessions[w] = p2pSessionPeers{
		playerActor: playerActor,
		playerKey:   playerKey,
		peers:       cp,
	}
}

func (r *partyP2PResponder) RemoveSession(w *worldSession) {
	if r == nil || w == nil {
		return
	}
	r.mu.Lock()
	delete(r.sessions, w)
	r.mu.Unlock()
}

func (r *partyP2PResponder) candidateKeysSnapshot() []uint32 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := make(map[uint32]bool, 4+len(r.sessions)*4)
	keys := make([]uint32, 0, 4+len(r.sessions)*4)
	add := func(k uint32) {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	add(dfoUDPDefaultKey)
	add(0)
	for _, s := range r.sessions {
		add(s.playerKey)
		for _, p := range s.peers {
			add(p.CipherKey)
		}
	}
	return keys
}

func (r *partyP2PResponder) matchingPeers(pingActor uint16, keyUsed uint32) []p2pRegisteredPeer {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []p2pRegisteredPeer
	for _, s := range r.sessions {
		if pingActor == 0 || s.playerActor == pingActor {
			out = append(out, s.peers...)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, s := range r.sessions {
		for _, p := range s.peers {
			if p.CipherKey == keyUsed {
				out = append(out, s.peers...)
				break
			}
		}
	}
	return out
}

func (r *partyP2PResponder) serve() {
	buf := make([]byte, 2048)
	for !r.closed.Load() {
		n, remote, err := r.conn.ReadFromUDP(buf)
		if err != nil {
			if r.closed.Load() {
				return
			}
			continue
		}
		if n < 8 || remote == nil {
			continue
		}
		r.handleDatagram(buf[:n], remote)
	}
}

func (r *partyP2PResponder) handleDatagram(datagram []byte, remote *net.UDPAddr) {
	frame, ok := unpackUDPPacket(datagram, r.candidateKeysSnapshot())
	if !ok || len(frame.Payload) < 8 {
		return
	}
	inner := frame.Payload
	// Handshake frame: [0]=0x00, [1:3]=opcode 0x0000, [3]=slot, [4]=msgType(0=PING), [5]=connType, [6:8]=actorID.
	if inner[0] != 0 || inner[1] != 0 || inner[2] != 0 || inner[4] != dfoP2PMsgPing {
		return
	}
	connType := inner[5]
	pingActor := binary.LittleEndian.Uint16(inner[6:8])
	peers := r.matchingPeers(pingActor, frame.KeyUsed)
	for _, p := range peers {
		ackInner := buildP2PHandshakeAckInner(p.Slot, connType, p.ActorID)
		seq := r.seq.Add(1)
		pkt := packUDPUnreliable(p.Slot, seq, ackInner, p.CipherKey)
		_, _ = r.conn.WriteToUDP(pkt, remote)
	}
}
