package main

import (
	"encoding/binary"
	"fmt"
	"math/bits"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	dfoUDPCRC32Poly       uint32 = 0x4DB89129
	dfoUDPDefaultKey      uint32 = 0x04453eb5
	dfoUDPInitLocalKey    uint32 = 0xffffffff
	dfoUDPPreferPort             = 15063
	dfoClientUDPPort             = 5063
	dfoUDPKindAck         byte   = 0
	dfoUDPKindRel         byte   = 1
	dfoUDPKindUnrel       byte   = 2
	dfoP2PMsgPing         byte   = 0
	dfoP2PMsgAck          byte   = 1
	dfoP2PMsgConfirm      byte   = 2
	dfoP2POpHandshake     uint16 = 0x0000
	dfoP2POpPing1         uint16 = 0x0027
	dfoP2POpPong1         uint16 = 0x0028
	dfoP2POpPing2         uint16 = 0x0029
	dfoP2POpPong2         uint16 = 0x002a
	dfoP2POpCinematicSkip uint16 = 0x00ac
	dfoP2POpCinematicStep uint16 = 0x00bb
	dfoP2POpCinematicFlag uint16 = 0x00bd
	dfoP2POpSceneSync     uint16 = 0x00c6
	dfoP2PMaxInnerOp      uint16 = 0x0102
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

// packUDPAck builds a direct UDP kind=0 ACK datagram matching 0x1450afb10 / 0x1450ac5d0:
// [0]=0, [1]=senderSlot, [2:4]=u16 LE len(5), [4:8]=u32 LE ackUpTo, [8]=0 (bitmapCount),
// [9:11]=u16 LE low 16 bits of dfoUDPChecksum(plaintext[0:9]); bytes [4:9] encrypted with key.
func packUDPAck(senderSlot byte, ackUpTo uint32, key uint32) []byte {
	out := make([]byte, 11)
	out[0] = dfoUDPKindAck
	out[1] = senderSlot
	binary.LittleEndian.PutUint16(out[2:4], 5)
	binary.LittleEndian.PutUint32(out[4:8], ackUpTo)
	out[8] = 0
	sum := uint16(dfoUDPChecksum(out[:9]))
	binary.LittleEndian.PutUint16(out[9:11], sum)
	dfoUDPEncrypt(out[4:9], key)
	return out
}

// nextUDPFrameLen returns the byte length of the next UDP frame at the head of raw,
// supporting concatenated multi-frame datagrams (0x1450a68d0).
func nextUDPFrameLen(raw []byte) (int, bool) {
	if len(raw) < 4 {
		return 0, false
	}
	switch raw[0] {
	case dfoUDPKindAck:
		l := int(binary.LittleEndian.Uint16(raw[2:4]))
		if l <= 0 || 4+l+2 > len(raw) {
			return 0, false
		}
		return 4 + l + 2, true
	case dfoUDPKindRel:
		if len(raw) < 9 {
			return 0, false
		}
		hdr := 9
		if raw[8] != 0 {
			if len(raw) < 10 {
				return 0, false
			}
			hdr = 10
		}
		l := int(binary.LittleEndian.Uint16(raw[6:8]))
		if l <= 0 || hdr+l+4 > len(raw) {
			return 0, false
		}
		return hdr + l + 4, true
	case dfoUDPKindUnrel:
		if len(raw) < 8 {
			return 0, false
		}
		l := int(binary.LittleEndian.Uint16(raw[6:8]))
		if l <= 0 || 8+l+4 > len(raw) {
			return 0, false
		}
		return 8 + l + 4, true
	default:
		return 0, false
	}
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
	LearnedKey bool
}

func isPlausibleP2PInnerPayload(payload []byte) bool {
	if len(payload) < 3 || payload[0] != 0 {
		return false
	}
	op := binary.LittleEndian.Uint16(payload[1:3])
	if op > dfoP2PMaxInnerOp {
		return false
	}
	if op == dfoP2POpHandshake {
		if len(payload) < 8 || payload[3] >= 8 || payload[4] > dfoP2PMsgConfirm || payload[5] > 3 {
			return false
		}
	}
	return true
}

// unpackUDPPacket decodes a client UDP datagram matching 0x1450afbd0, trying candidateKeys
// and falling back to an exhaustive 2048-state (rot, k0) search gated by both 32-bit CRC32
// and valid P2P inner header structure.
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
	for rot := 0; rot < 8; rot++ {
		for k0 := 0; k0 < 256; k0++ {
			key := (uint32(rot) << 8) | uint32(k0)
			copy(scratch, raw[:hdrLen+payloadLen])
			dfoUDPDecrypt(scratch[hdrLen:], key)
			if dfoUDPChecksum(scratch) == wireSum && isPlausibleP2PInnerPayload(scratch[hdrLen:]) {
				payload := make([]byte, payloadLen)
				copy(payload, scratch[hdrLen:])
				return unpackedUDPFrame{
					Kind:       kind,
					SenderSlot: senderSlot,
					Seq:        seq,
					Payload:    payload,
					KeyUsed:    key,
					LearnedKey: true,
				}, true
			}
		}
	}
	return unpackedUDPFrame{}, false
}

// buildP2PHandshakeInner builds an 8-byte P2P handshake frame (opcode=0, msgType in {0=PING, 1=ACK, 2=CONFIRM}).
func buildP2PHandshakeInner(senderSlot, msgType, connType byte, actorID uint16) []byte {
	var b [8]byte
	b[0] = 0
	b[1] = 0
	b[2] = 0
	b[3] = senderSlot
	b[4] = msgType
	b[5] = connType
	binary.LittleEndian.PutUint16(b[6:8], actorID)
	return b[:]
}

// buildP2PHandshakeAckInner builds the 8-byte P2P handshake ACK (opcode=0, msgType=1).
func buildP2PHandshakeAckInner(senderSlot, connType byte, actorID uint16) []byte {
	return buildP2PHandshakeInner(senderSlot, dfoP2PMsgAck, connType, actorID)
}

// buildP2PSceneSyncInner builds the 13-byte P2P scene/map sync frame (opcode=0x00C6)
// matching DFO_unpacked.exe sender 0x143f1b795..0x143f1b7e5 and receiver 0x1447c89e6..0x1447c8a54:
// [0]=0, [1:3]=u16 LE 0x00C6, [3:5]=u16 LE senderSlot, [5:9]=u32 LE sceneType, [9:13]=u32 LE mapID.
func buildP2PSceneSyncInner(senderSlot uint16, sceneType, mapID uint32) []byte {
	var b [13]byte
	b[0] = 0
	binary.LittleEndian.PutUint16(b[1:3], dfoP2POpSceneSync)
	binary.LittleEndian.PutUint16(b[3:5], senderSlot)
	binary.LittleEndian.PutUint32(b[5:9], sceneType)
	binary.LittleEndian.PutUint32(b[9:13], mapID)
	return b[:]
}

type p2pSessionPeers struct {
	session     *worldSession
	playerActor uint16
	playerSlot  byte
	playerKey   uint32
	clientAddr  *net.UDPAddr
	peers       []p2pRegisteredPeer
	gen         uint64
	confirmed   map[uint16]bool
}

type p2pRegisteredPeer struct {
	Slot      byte
	ActorID   uint16
	CipherKey uint32
	IsAI      bool
	Session   *worldSession
}

func cloneUDPAddr(a *net.UDPAddr) *net.UDPAddr {
	if a == nil {
		return nil
	}
	ipCopy := make(net.IP, len(a.IP))
	copy(ipCopy, a.IP)
	return &net.UDPAddr{IP: ipCopy, Port: a.Port, Zone: a.Zone}
}

type partyP2PResponder struct {
	conn          *net.UDPConn
	port          uint16
	clientUDPPort atomic.Uint32
	closed        atomic.Bool
	seq           atomic.Uint32
	gen           atomic.Uint64
	diagCount     atomic.Int32
	proactiveDiag atomic.Int32
	mu            sync.RWMutex
	sessions      map[*worldSession]p2pSessionPeers
	sinks         map[*worldSession]func(map[string]any)
	learnedKeys   []uint32
}

var (
	globalP2POnce sync.Once
	globalP2PInst *partyP2PResponder
)

func globalPartyP2P() *partyP2PResponder {
	globalP2POnce.Do(func() {
		r, err := startPartyP2PResponder(dfoUDPPreferPort)
		if err != nil {
			globalP2PInst = &partyP2PResponder{
				sessions: make(map[*worldSession]p2pSessionPeers),
				sinks:    make(map[*worldSession]func(map[string]any)),
			}
			return
		}
		globalP2PInst = r
	})
	return globalP2PInst
}

func startPartyP2PResponder(preferPort int) (*partyP2PResponder, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: preferPort})
	if err != nil && preferPort != 0 {
		conn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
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
		sinks:    make(map[*worldSession]func(map[string]any)),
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

// SetClientUDPPort sets the client's local UDP listen port (e.g. 5063) for proactive P2P PINGs.
func (r *partyP2PResponder) SetClientUDPPort(port uint16) {
	if r == nil {
		return
	}
	r.clientUDPPort.Store(uint32(port))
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
	cp := make([]p2pRegisteredPeer, len(peers))
	for i, p := range peers {
		p.IsAI = true
		cp[i] = p
	}
	r.SetSessionPeersEx(w, playerActor, 0, playerKey, cp)
}

func (r *partyP2PResponder) SetSessionPeersEx(w *worldSession, playerActor uint16, playerSlot byte, playerKey uint32, peers []p2pRegisteredPeer) {
	if r == nil || w == nil {
		return
	}
	r.mu.Lock()
	if r.sessions == nil {
		r.sessions = make(map[*worldSession]p2pSessionPeers)
	}
	if len(peers) == 0 {
		delete(r.sessions, w)
		r.mu.Unlock()
		return
	}
	cp := make([]p2pRegisteredPeer, len(peers))
	copy(cp, peers)
	hasAI := false
	for _, p := range cp {
		if p.IsAI {
			hasAI = true
			break
		}
	}
	var prevAddr *net.UDPAddr
	if old, ok := r.sessions[w]; ok {
		prevAddr = old.clientAddr
	}
	gen := r.gen.Add(1)
	r.sessions[w] = p2pSessionPeers{
		session:     w,
		playerActor: playerActor,
		playerSlot:  playerSlot,
		playerKey:   playerKey,
		clientAddr:  prevAddr,
		peers:       cp,
		gen:         gen,
		confirmed:   make(map[uint16]bool, len(cp)),
	}
	r.mu.Unlock()

	if hasAI && r.conn != nil && !r.closed.Load() && (prevAddr != nil || r.clientUDPPort.Load() > 0) {
		go r.driveProactiveHandshakes(w, gen)
	}
}

func (r *partyP2PResponder) setSessionAddr(w *worldSession, addr *net.UDPAddr) {
	if r == nil || w == nil || addr == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.sessions[w]; ok {
		if s.clientAddr == nil || s.clientAddr.String() != addr.String() {
			s.clientAddr = cloneUDPAddr(addr)
			r.sessions[w] = s
		}
	}
}

func (r *partyP2PResponder) sessionAddr(w *worldSession) *net.UDPAddr {
	if r == nil || w == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if s, ok := r.sessions[w]; ok && s.clientAddr != nil {
		return cloneUDPAddr(s.clientAddr)
	}
	return nil
}

func (r *partyP2PResponder) unconfirmedPeersSnapshot(w *worldSession, gen uint64) ([]p2pRegisteredPeer, *net.UDPAddr, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.sessions[w]
	if !ok || s.gen != gen {
		return nil, nil, false
	}
	var pending []p2pRegisteredPeer
	for _, p := range s.peers {
		if p.IsAI && !s.confirmed[p.ActorID] {
			pending = append(pending, p)
		}
	}
	var target *net.UDPAddr
	if s.clientAddr != nil {
		target = cloneUDPAddr(s.clientAddr)
	} else if len(r.sessions) == 1 && r.clientUDPPort.Load() > 0 {
		target = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(r.clientUDPPort.Load())}
	}
	return pending, target, true
}

func (r *partyP2PResponder) markPeersConfirmed(target *worldSession, peers []p2pRegisteredPeer) {
	if len(peers) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for w, s := range r.sessions {
		if target != nil && w != target {
			continue
		}
		if s.confirmed == nil {
			s.confirmed = make(map[uint16]bool, len(s.peers))
		}
		changed := false
		for _, p := range peers {
			for _, sp := range s.peers {
				if sp.ActorID == p.ActorID && sp.CipherKey == p.CipherKey {
					s.confirmed[p.ActorID] = true
					changed = true
					break
				}
			}
		}
		if changed {
			r.sessions[w] = s
		}
	}
}

func (r *partyP2PResponder) driveProactiveHandshakes(w *worldSession, gen uint64) {
	delays := []time.Duration{
		40 * time.Millisecond,
		80 * time.Millisecond,
		130 * time.Millisecond,
		250 * time.Millisecond,
		500 * time.Millisecond,
		1000 * time.Millisecond,
		1500 * time.Millisecond,
		1500 * time.Millisecond,
	}
	for _, d := range delays {
		time.Sleep(d)
		if r.closed.Load() || r.conn == nil {
			return
		}
		pending, target, active := r.unconfirmedPeersSnapshot(w, gen)
		if !active || len(pending) == 0 {
			return
		}
		if target == nil {
			continue
		}
		sent := 0
		for _, p := range pending {
			pingInner := buildP2PHandshakeInner(p.Slot, dfoP2PMsgPing, 1, p.ActorID)
			pkt := packUDPUnreliable(p.Slot, r.seq.Add(1), pingInner, p.CipherKey)
			if _, err := r.conn.WriteToUDP(pkt, target); err == nil {
				sent++
			}
		}
		if sinks := r.sinksSnapshot(); len(sinks) > 0 && r.proactiveDiag.Add(1) <= 60 {
			ev := map[string]any{
				"kind":   "party_p2p_proactive_ping",
				"target": target.String(),
				"peers":  len(pending),
				"sent":   sent,
			}
			for _, fn := range sinks {
				fn(ev)
			}
		}
	}
}

func peersForKey(peers []p2pRegisteredPeer, keyUsed uint32) []p2pRegisteredPeer {
	var matched []p2pRegisteredPeer
	for _, p := range peers {
		if p.CipherKey == keyUsed {
			matched = append(matched, p)
		}
	}
	if len(matched) > 0 {
		return matched
	}
	return peers
}

func (r *partyP2PResponder) RemoveSession(w *worldSession) {
	if r == nil || w == nil {
		return
	}
	r.mu.Lock()
	delete(r.sessions, w)
	delete(r.sinks, w)
	r.mu.Unlock()
}

func (r *partyP2PResponder) SetSessionEventSink(w *worldSession, fn func(map[string]any)) {
	if r == nil || w == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if fn == nil {
		delete(r.sinks, w)
		return
	}
	if r.sinks == nil {
		r.sinks = make(map[*worldSession]func(map[string]any))
	}
	r.sinks[w] = fn
}

func (r *partyP2PResponder) sinksSnapshot() []func(map[string]any) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.sinks) == 0 {
		return nil
	}
	out := make([]func(map[string]any), 0, len(r.sinks))
	for _, fn := range r.sinks {
		if fn != nil {
			out = append(out, fn)
		}
	}
	return out
}

func (r *partyP2PResponder) addLearnedKey(key uint32) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range r.learnedKeys {
		if k == key {
			return
		}
	}
	if len(r.learnedKeys) >= 16 {
		copy(r.learnedKeys, r.learnedKeys[1:])
		r.learnedKeys[len(r.learnedKeys)-1] = key
		return
	}
	r.learnedKeys = append(r.learnedKeys, key)
}

func (r *partyP2PResponder) candidateKeysSnapshot() []uint32 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := make(map[uint32]bool, 12+len(r.learnedKeys)+len(r.sessions)*4)
	keys := make([]uint32, 0, 12+len(r.learnedKeys)+len(r.sessions)*4)
	add := func(k uint32) {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	for _, s := range r.sessions {
		add(s.playerKey)
		for _, p := range s.peers {
			add(p.CipherKey)
		}
	}
	for _, k := range r.learnedKeys {
		add(k)
	}
	add(dfoUDPDefaultKey)
	add(dfoUDPInitLocalKey)
	for rot := uint32(0); rot < 8; rot++ {
		add(rot << 8)
	}
	return keys
}

func (r *partyP2PResponder) sessionsSnapshot() []p2pSessionPeers {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.sessions) == 0 {
		return nil
	}
	out := make([]p2pSessionPeers, 0, len(r.sessions))
	for _, s := range r.sessions {
		out = append(out, s)
	}
	return out
}

func matchSessionForFrame(sessions []p2pSessionPeers, frame udpDecodedSessionHint) *p2pSessionPeers {
	if len(sessions) == 0 {
		return nil
	}
	if frame.hasActor && frame.actorID != 0 {
		for i := range sessions {
			if sessions[i].playerActor == frame.actorID {
				return &sessions[i]
			}
		}
	}
	for i := range sessions {
		if sessions[i].playerKey == frame.keyUsed {
			return &sessions[i]
		}
		for _, p := range sessions[i].peers {
			if p.CipherKey == frame.keyUsed {
				return &sessions[i]
			}
		}
	}
	if len(sessions) == 1 {
		return &sessions[0]
	}
	return nil
}

type udpDecodedSessionHint struct {
	keyUsed  uint32
	hasActor bool
	actorID  uint16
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

func matchSessionByAddr(sessions []p2pSessionPeers, remote *net.UDPAddr) *p2pSessionPeers {
	if remote == nil || len(sessions) == 0 {
		return nil
	}
	rs := remote.String()
	for i := range sessions {
		if sessions[i].clientAddr != nil && sessions[i].clientAddr.String() == rs {
			return &sessions[i]
		}
	}
	return nil
}

func (r *partyP2PResponder) relayToRealPeers(src *p2pSessionPeers, datagram []byte, remote *net.UDPAddr) int {
	if src == nil || r.conn == nil || len(datagram) == 0 {
		return 0
	}
	relayed := 0
	remV4 := remote.IP.To4()
	for _, p := range src.peers {
		if p.IsAI || p.Session == nil || p.Session == src.session {
			continue
		}
		dst := r.sessionAddr(p.Session)
		if dst == nil && p.Session.remoteIP != ([4]byte{}) {
			// Only use default port fallback across distinct IPs to avoid self-echo on localhost.
			if remV4 == nil || remV4[0] != p.Session.remoteIP[0] || remV4[1] != p.Session.remoteIP[1] ||
				remV4[2] != p.Session.remoteIP[2] || remV4[3] != p.Session.remoteIP[3] {
				dst = &net.UDPAddr{
					IP:   net.IPv4(p.Session.remoteIP[0], p.Session.remoteIP[1], p.Session.remoteIP[2], p.Session.remoteIP[3]),
					Port: dfoClientUDPPort,
				}
			}
		}
		if dst == nil {
			continue
		}
		if _, err := r.conn.WriteToUDP(datagram, dst); err == nil {
			relayed++
		}
	}
	return relayed
}

func filterAIPeers(peers []p2pRegisteredPeer) []p2pRegisteredPeer {
	var out []p2pRegisteredPeer
	for _, p := range peers {
		if p.IsAI {
			out = append(out, p)
		}
	}
	return out
}

func (r *partyP2PResponder) handleDatagram(datagram []byte, remote *net.UDPAddr) {
	keys := r.candidateKeysSnapshot()
	sessions := r.sessionsSnapshot()
	var (
		frames     int
		decoded    int
		pings      int
		acksIn     int
		confirms   int
		keepalives int
		sceneSyncs int
		replies    int
		acks       int
		relayed    int
		firstKind  byte
		firstSlot  byte
		firstKey   uint32
		hasKey     bool
	)
	if len(datagram) > 0 {
		firstKind = datagram[0]
	}
	if len(datagram) > 1 {
		firstSlot = datagram[1]
	}

	// If sender is already known by exact UDP addr, relay the whole raw datagram
	// (including kind=0 ACKs) to real human peers right away.
	knownSrc := matchSessionByAddr(sessions, remote)
	relayedOnce := false
	if knownSrc != nil {
		relayed += r.relayToRealPeers(knownSrc, datagram, remote)
		relayedOnce = true
	}

	rest := datagram
	for len(rest) > 0 {
		flen, ok := nextUDPFrameLen(rest)
		if !ok {
			break
		}
		chunk := rest[:flen]
		rest = rest[flen:]
		frames++
		if chunk[0] == dfoUDPKindAck {
			continue
		}
		frame, ok := unpackUDPPacket(chunk, keys)
		if !ok {
			continue
		}
		decoded++
		if len(sessions) == 1 && remote.Port > 0 && uint16(remote.Port) != uint16(r.clientUDPPort.Load()) {
			r.SetClientUDPPort(uint16(remote.Port))
		}
		if frame.LearnedKey {
			r.addLearnedKey(frame.KeyUsed)
			keys = r.candidateKeysSnapshot()
		}
		if !hasKey {
			firstKey = frame.KeyUsed
			hasKey = true
		}

		inner := frame.Payload
		var innerOp uint16
		hasHeader := len(inner) >= 3 && inner[0] == 0
		if hasHeader {
			innerOp = binary.LittleEndian.Uint16(inner[1:3])
		}
		isHandshake := hasHeader && innerOp == dfoP2POpHandshake && len(inner) >= 8
		var pingActor uint16
		if isHandshake {
			pingActor = binary.LittleEndian.Uint16(inner[6:8])
		}
		targetSess := knownSrc
		if targetSess == nil {
			targetSess = matchSessionForFrame(sessions, udpDecodedSessionHint{
				keyUsed:  frame.KeyUsed,
				hasActor: isHandshake,
				actorID:  pingActor,
			})
		}
		if targetSess == nil {
			continue
		}
		if remote != nil && (targetSess.clientAddr == nil || targetSess.clientAddr.String() != remote.String()) {
			r.setSessionAddr(targetSess.session, remote)
			targetSess.clientAddr = cloneUDPAddr(remote)
		}
		if !relayedOnce {
			relayed += r.relayToRealPeers(targetSess, datagram, remote)
			relayedOnce = true
		}

		targetPeers := filterAIPeers(targetSess.peers)
		if len(targetPeers) == 0 {
			continue
		}
		// If the packet happened to be encrypted with a specific peer key rather than
		// the local g_localCipherKey, keep per-peer filtering; when encrypted with the
		// local slot-0 key (normal DFO.exe behavior), reply on behalf of all AI peers.
		if frame.KeyUsed != targetSess.playerKey {
			if matched := peersForKey(targetPeers, frame.KeyUsed); len(matched) < len(targetPeers) {
				targetPeers = matched
			}
		}

		if frame.Kind == dfoUDPKindRel {
			for _, p := range targetPeers {
				ackPkt := packUDPAck(p.Slot, frame.Seq+1, p.CipherKey)
				if _, err := r.conn.WriteToUDP(ackPkt, remote); err == nil {
					acks++
				}
			}
		}

		if !hasHeader {
			continue
		}

		switch innerOp {
		case dfoP2POpPing1, dfoP2POpPing2:
			keepalives++
			pongOp := dfoP2POpPong1
			if innerOp == dfoP2POpPing2 {
				pongOp = dfoP2POpPong2
			}
			var pong [3]byte
			binary.LittleEndian.PutUint16(pong[1:3], pongOp)
			for _, p := range targetPeers {
				pkt := packUDPUnreliable(p.Slot, r.seq.Add(1), pong[:], p.CipherKey)
				if _, err := r.conn.WriteToUDP(pkt, remote); err == nil {
					replies++
				}
			}
		case dfoP2POpSceneSync:
			if len(inner) < 13 {
				continue
			}
			sceneType := binary.LittleEndian.Uint32(inner[5:9])
			mapID := binary.LittleEndian.Uint32(inner[9:13])
			sceneSyncs++
			for _, p := range targetPeers {
				syncInner := buildP2PSceneSyncInner(uint16(p.Slot), sceneType, mapID)
				pkt := packUDPUnreliable(p.Slot, r.seq.Add(1), syncInner, p.CipherKey)
				if _, err := r.conn.WriteToUDP(pkt, remote); err == nil {
					replies++
				}
			}
		case dfoP2POpCinematicSkip:
			if len(inner) < 8 {
				continue
			}
			for _, p := range targetPeers {
				buf := make([]byte, 8)
				copy(buf, inner[:8])
				buf[7] = p.Slot
				pkt := packUDPUnreliable(p.Slot, r.seq.Add(1), buf, p.CipherKey)
				if _, err := r.conn.WriteToUDP(pkt, remote); err == nil {
					replies++
				}
			}
		case dfoP2POpCinematicStep:
			if len(inner) < 10 {
				continue
			}
			for _, p := range targetPeers {
				buf := make([]byte, 10)
				copy(buf, inner[:10])
				buf[7] = p.Slot
				pkt := packUDPUnreliable(p.Slot, r.seq.Add(1), buf, p.CipherKey)
				if _, err := r.conn.WriteToUDP(pkt, remote); err == nil {
					replies++
				}
			}
		case dfoP2POpCinematicFlag:
			if len(inner) < 5 {
				continue
			}
			for _, p := range targetPeers {
				buf := make([]byte, 5)
				copy(buf, inner[:5])
				buf[3] = p.Slot
				pkt := packUDPUnreliable(p.Slot, r.seq.Add(1), buf, p.CipherKey)
				if _, err := r.conn.WriteToUDP(pkt, remote); err == nil {
					replies++
				}
			}
		case dfoP2POpHandshake:
			if !isHandshake {
				continue
			}
			msgType := inner[4]
			connType := inner[5]
			if connType == 0 {
				connType = 1
			}
			switch msgType {
			case dfoP2PMsgPing:
				pings++
				for _, p := range targetPeers {
					ackInner := buildP2PHandshakeInner(p.Slot, dfoP2PMsgAck, connType, p.ActorID)
					pkt := packUDPUnreliable(p.Slot, r.seq.Add(1), ackInner, p.CipherKey)
					if _, err := r.conn.WriteToUDP(pkt, remote); err == nil {
						replies++
					}
				}
			case dfoP2PMsgAck:
				acksIn++
				for _, p := range targetPeers {
					confirmInner := buildP2PHandshakeInner(p.Slot, dfoP2PMsgConfirm, connType, p.ActorID)
					pkt := packUDPUnreliable(p.Slot, r.seq.Add(1), confirmInner, p.CipherKey)
					if _, err := r.conn.WriteToUDP(pkt, remote); err == nil {
						confirms++
						replies++
					}
				}
				r.markPeersConfirmed(targetSess.session, targetPeers)
			case dfoP2PMsgConfirm:
				confirms++
				r.markPeersConfirmed(targetSess.session, targetPeers)
			}
		}
	}

	if sinks := r.sinksSnapshot(); len(sinks) > 0 && r.diagCount.Add(1) <= 200 {
		ev := map[string]any{
			"kind":        "party_p2p_udp",
			"remote":      remote.String(),
			"bytes":       len(datagram),
			"frames":      frames,
			"decoded":     decoded,
			"pings":       pings,
			"acks_in":     acksIn,
			"confirms":    confirms,
			"keepalives":  keepalives,
			"scene_syncs": sceneSyncs,
			"replies":     replies,
			"acks":        acks,
			"relayed":     relayed,
			"first_kind":  firstKind,
			"first_slot":  firstSlot,
			"key":         fmt.Sprintf("%08x", firstKey),
		}
		for _, fn := range sinks {
			fn(ev)
		}
	}
}
