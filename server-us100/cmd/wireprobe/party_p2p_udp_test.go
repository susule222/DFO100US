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
