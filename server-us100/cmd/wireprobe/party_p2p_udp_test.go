package main

import (
	"encoding/binary"
	"net"
	"testing"
	"time"
)

func TestDFOUDPCRC32CipherAndLoopbackHandshake(t *testing.T) {
	// Verified directly against DFO_unpacked.exe initialized CRC32 table @ 0x14a3de570.
	if dfoUDPCRC32Table[1] != 0x7f11230a || dfoUDPCRC32Table[2] != 0x65536447 || dfoUDPCRC32Table[128] != 0x4db89129 {
		t.Fatalf("CRC32 table mismatch: [1]=%#x [2]=%#x [128]=%#x", dfoUDPCRC32Table[1], dfoUDPCRC32Table[2], dfoUDPCRC32Table[128])
	}

	// Cipher roundtrip (0x1447a6830 / 0x1447a67f0)
	key := peerP2PCipherKey(20001)
	orig := []byte{0x00, 0x00, 0x00, 0x01, 0x01, 0x01, 0x21, 0x4e}
	buf := append([]byte(nil), orig...)
	dfoUDPEncrypt(buf, key)
	dfoUDPDecrypt(buf, key)
	if string(buf) != string(orig) {
		t.Fatalf("UDP cipher roundtrip mismatch: got %x want %x", buf, orig)
	}

	// Start loopback responder on ephemeral port 0.
	resp, err := startPartyP2PResponder(0)
	if err != nil {
		t.Fatalf("startPartyP2PResponder: %v", err)
	}
	defer resp.Close()

	w := &worldSession{}
	const playerActor uint16 = 42
	const aiActor uint16 = 20001
	aiKey := peerP2PCipherKey(aiActor)
	resp.SetSessionPeers(w, playerActor, peerP2PCipherKey(playerActor), []p2pRegisteredPeer{
		{Slot: 1, ActorID: aiActor, CipherKey: aiKey},
	})

	clientConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP client: %v", err)
	}
	defer clientConn.Close()

	// Build a client-format kind=2 PING encrypted with aiKey (matching 0x1450a7113).
	var pingInner [8]byte
	pingInner[3] = 0 // playerSlot
	pingInner[4] = dfoP2PMsgPing
	pingInner[5] = 1 // connType=1
	binary.LittleEndian.PutUint16(pingInner[6:8], playerActor)
	pingPkt := packUDPUnreliable(0, 1, pingInner[:], aiKey)

	serverAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(resp.Port())}
	if _, err := clientConn.WriteToUDP(pingPkt, serverAddr); err != nil {
		t.Fatalf("WriteToUDP PING: %v", err)
	}

	_ = clientConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	rx := make([]byte, 512)
	n, _, err := clientConn.ReadFromUDP(rx)
	if err != nil {
		t.Fatalf("ReadFromUDP ACK: %v", err)
	}
	frame, ok := unpackUDPPacket(rx[:n], []uint32{aiKey})
	if !ok {
		t.Fatalf("failed to unpack/verify ACK datagram (%x)", rx[:n])
	}
	if frame.Kind != dfoUDPKindUnrel || frame.SenderSlot != 1 || len(frame.Payload) != 8 {
		t.Fatalf("unexpected ACK frame header: %+v", frame)
	}
	if frame.Payload[3] != 1 || frame.Payload[4] != dfoP2PMsgAck || frame.Payload[5] != 1 ||
		binary.LittleEndian.Uint16(frame.Payload[6:8]) != aiActor {
		t.Fatalf("unexpected ACK handshake payload: %x", frame.Payload)
	}
}

func packTestUDPReliable(senderSlot byte, seq uint32, inner []byte, key uint32) []byte {
	out := make([]byte, 9+len(inner)+4)
	out[0] = dfoUDPKindRel
	out[1] = senderSlot
	binary.LittleEndian.PutUint32(out[2:6], seq)
	binary.LittleEndian.PutUint16(out[6:8], uint16(len(inner)))
	out[8] = 0
	copy(out[9:9+len(inner)], inner)
	sum := dfoUDPChecksum(out[:9+len(inner)])
	binary.LittleEndian.PutUint32(out[9+len(inner):], sum)
	dfoUDPEncrypt(out[9:9+len(inner)], key)
	return out
}

func TestPartyP2PReliableFrameGetsAck(t *testing.T) {
	resp, err := startPartyP2PResponder(0)
	if err != nil {
		t.Fatalf("startPartyP2PResponder: %v", err)
	}
	defer resp.Close()

	w := &worldSession{}
	const playerActor uint16 = 42
	const aiActor uint16 = 20001
	aiKey := peerP2PCipherKey(aiActor)
	resp.SetSessionPeers(w, playerActor, peerP2PCipherKey(playerActor), []p2pRegisteredPeer{
		{Slot: 1, ActorID: aiActor, CipherKey: aiKey},
	})

	clientConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP client: %v", err)
	}
	defer clientConn.Close()

	payload := []byte{0, 5, 0, 0, 0, 0, 0, 0}
	relPkt := packTestUDPReliable(0, 7, payload, aiKey)
	serverAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(resp.Port())}
	if _, err := clientConn.WriteToUDP(relPkt, serverAddr); err != nil {
		t.Fatalf("WriteToUDP reliable: %v", err)
	}

	_ = clientConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	rx := make([]byte, 512)
	n, _, err := clientConn.ReadFromUDP(rx)
	if err != nil {
		t.Fatalf("ReadFromUDP ACK: %v", err)
	}
	if n != 11 {
		t.Fatalf("ACK len=%d want=11 (%x)", n, rx[:n])
	}
	if rx[0] != 0 || rx[1] != 1 || binary.LittleEndian.Uint16(rx[2:4]) != 5 {
		t.Fatalf("unexpected ACK header: %x", rx[:n])
	}
	plain := append([]byte(nil), rx[:9]...)
	dfoUDPDecrypt(plain[4:9], aiKey)
	if gotSeq := binary.LittleEndian.Uint32(plain[4:8]); gotSeq != 8 || plain[8] != 0 {
		t.Fatalf("unexpected decrypted ACK body: seq=%d bitmap=%d", gotSeq, plain[8])
	}
	if gotSum, wantSum := binary.LittleEndian.Uint16(rx[9:11]), uint16(dfoUDPChecksum(plain[:9])); gotSum != wantSum {
		t.Fatalf("ACK checksum=%#x want=%#x", gotSum, wantSum)
	}
}

func TestPartyP2PMultiFrameDatagramPing(t *testing.T) {
	resp, err := startPartyP2PResponder(0)
	if err != nil {
		t.Fatalf("startPartyP2PResponder: %v", err)
	}
	defer resp.Close()

	w := &worldSession{}
	const playerActor uint16 = 42
	const aiActor uint16 = 20001
	aiKey := peerP2PCipherKey(aiActor)
	resp.SetSessionPeers(w, playerActor, peerP2PCipherKey(playerActor), []p2pRegisteredPeer{
		{Slot: 1, ActorID: aiActor, CipherKey: aiKey},
	})

	clientConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP client: %v", err)
	}
	defer clientConn.Close()

	fakeAck := []byte{0, 0, 5, 0, 1, 2, 3, 4, 5, 0xaa, 0xbb}
	var pingInner [8]byte
	pingInner[3] = 0
	pingInner[4] = dfoP2PMsgPing
	pingInner[5] = 1
	binary.LittleEndian.PutUint16(pingInner[6:8], playerActor)
	pingPkt := packUDPUnreliable(0, 1, pingInner[:], aiKey)

	combined := append(fakeAck, pingPkt...)
	serverAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(resp.Port())}
	if _, err := clientConn.WriteToUDP(combined, serverAddr); err != nil {
		t.Fatalf("WriteToUDP combined: %v", err)
	}

	_ = clientConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	rx := make([]byte, 512)
	n, _, err := clientConn.ReadFromUDP(rx)
	if err != nil {
		t.Fatalf("ReadFromUDP REPLY: %v", err)
	}
	frame, ok := unpackUDPPacket(rx[:n], []uint32{aiKey})
	if !ok {
		t.Fatalf("failed to unpack multi-frame REPLY (%x)", rx[:n])
	}
	if frame.Kind != dfoUDPKindUnrel || frame.SenderSlot != 1 || len(frame.Payload) < 8 || frame.Payload[4] != dfoP2PMsgAck {
		t.Fatalf("unexpected multi-frame REPLY: %+v", frame)
	}
}

func TestPartyP2PPingFallbackSingleSession(t *testing.T) {
	resp, err := startPartyP2PResponder(0)
	if err != nil {
		t.Fatalf("startPartyP2PResponder: %v", err)
	}
	defer resp.Close()

	w := &worldSession{}
	const playerActor uint16 = 42
	const aiActor uint16 = 20001
	aiKey := peerP2PCipherKey(aiActor)
	resp.SetSessionPeers(w, playerActor, peerP2PCipherKey(playerActor), []p2pRegisteredPeer{
		{Slot: 1, ActorID: aiActor, CipherKey: aiKey},
	})

	clientConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP client: %v", err)
	}
	defer clientConn.Close()

	var pingInner [8]byte
	pingInner[3] = 0
	pingInner[4] = dfoP2PMsgPing
	pingInner[5] = 1
	binary.LittleEndian.PutUint16(pingInner[6:8], 0x9999)
	pingPkt := packUDPUnreliable(0, 1, pingInner[:], dfoUDPDefaultKey)

	serverAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(resp.Port())}
	if _, err := clientConn.WriteToUDP(pingPkt, serverAddr); err != nil {
		t.Fatalf("WriteToUDP fallback ping: %v", err)
	}

	_ = clientConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	rx := make([]byte, 512)
	n, _, err := clientConn.ReadFromUDP(rx)
	if err != nil {
		t.Fatalf("ReadFromUDP fallback REPLY: %v", err)
	}
	frame, ok := unpackUDPPacket(rx[:n], []uint32{aiKey})
	if !ok {
		t.Fatalf("failed to unpack fallback REPLY (%x)", rx[:n])
	}
	if frame.Kind != dfoUDPKindUnrel || frame.SenderSlot != 1 || len(frame.Payload) < 8 || frame.Payload[4] != dfoP2PMsgAck {
		t.Fatalf("unexpected fallback REPLY: %+v", frame)
	}
}

func TestPartyP2PProactiveThreeWayHandshake(t *testing.T) {
	mockClient, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP mock client: %v", err)
	}
	defer mockClient.Close()
	mockPort := uint16(mockClient.LocalAddr().(*net.UDPAddr).Port)

	resp, err := startPartyP2PResponder(0)
	if err != nil {
		t.Fatalf("startPartyP2PResponder: %v", err)
	}
	defer resp.Close()
	resp.SetClientUDPPort(mockPort)

	w := &worldSession{}
	const playerActor uint16 = 42
	peers := []p2pRegisteredPeer{
		{Slot: 1, ActorID: 20001, CipherKey: peerP2PCipherKey(20001)},
		{Slot: 2, ActorID: 20002, CipherKey: peerP2PCipherKey(20002)},
	}
	keys := []uint32{peers[0].CipherKey, peers[1].CipherKey}
	resp.SetSessionPeers(w, playerActor, peerP2PCipherKey(playerActor), peers)

	serverAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(resp.Port())}
	rx := make([]byte, 512)
	pingSeen := make(map[uint16]bool)
	confirmSeen := make(map[uint16]bool)

	deadline := time.Now().Add(1500 * time.Millisecond)
	for len(pingSeen) < 2 {
		_ = mockClient.SetReadDeadline(deadline)
		n, _, err := mockClient.ReadFromUDP(rx)
		if err != nil {
			t.Fatalf("waiting for proactive PINGs: seen=%v err=%v", pingSeen, err)
		}
		frame, ok := unpackUDPPacket(rx[:n], keys)
		if !ok {
			t.Fatalf("failed to unpack proactive PING: %x", rx[:n])
		}
		if frame.Kind != dfoUDPKindUnrel || len(frame.Payload) < 8 || frame.Payload[4] != dfoP2PMsgPing || frame.Payload[5] != 1 {
			t.Fatalf("unexpected proactive PING frame: %+v payload=%x", frame, frame.Payload)
		}
		aiActor := binary.LittleEndian.Uint16(frame.Payload[6:8])
		var peer p2pRegisteredPeer
		for _, p := range peers {
			if p.ActorID == aiActor {
				peer = p
				break
			}
		}
		if peer.ActorID == 0 || frame.SenderSlot != peer.Slot || frame.Payload[3] != peer.Slot || frame.KeyUsed != peer.CipherKey {
			t.Fatalf("mismatched peer metadata in PING: frame=%+v aiActor=%d", frame, aiActor)
		}
		if pingSeen[aiActor] {
			continue
		}
		pingSeen[aiActor] = true

		ackInner := buildP2PHandshakeInner(0, dfoP2PMsgAck, 1, playerActor)
		ackPkt := packUDPUnreliable(0, uint32(len(pingSeen)), ackInner, peer.CipherKey)
		if _, err := mockClient.WriteToUDP(ackPkt, serverAddr); err != nil {
			t.Fatalf("WriteToUDP ACK for %d: %v", aiActor, err)
		}
	}

	deadline = time.Now().Add(1500 * time.Millisecond)
	for len(confirmSeen) < 2 {
		_ = mockClient.SetReadDeadline(deadline)
		n, _, err := mockClient.ReadFromUDP(rx)
		if err != nil {
			t.Fatalf("waiting for CONFIRM: seen=%v err=%v", confirmSeen, err)
		}
		frame, ok := unpackUDPPacket(rx[:n], keys)
		if !ok {
			t.Fatalf("failed to unpack CONFIRM: %x", rx[:n])
		}
		if frame.Kind != dfoUDPKindUnrel || len(frame.Payload) < 8 {
			t.Fatalf("unexpected frame while waiting for CONFIRM: %+v", frame)
		}
		if frame.Payload[4] == dfoP2PMsgPing {
			continue
		}
		if frame.Payload[4] != dfoP2PMsgConfirm || frame.Payload[5] != 1 {
			t.Fatalf("expected CONFIRM msgType=2 connType=1, got %x", frame.Payload)
		}
		aiActor := binary.LittleEndian.Uint16(frame.Payload[6:8])
		confirmSeen[aiActor] = true
	}

	// Verify retries stop once all peers are confirmed.
	_ = mockClient.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	n, _, err := mockClient.ReadFromUDP(rx)
	if err == nil {
		t.Fatalf("expected no further proactive packets after CONFIRM, got %x", rx[:n])
	}
	if netErr, ok := err.(net.Error); !ok || !netErr.Timeout() {
		t.Fatalf("expected timeout after CONFIRM, got %v", err)
	}
}
