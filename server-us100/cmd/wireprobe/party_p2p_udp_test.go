package main

import (
	"dfolan/internal/game/dnfpb"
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

func TestPartyP2PLoginAckCipherRotationsPortLearningAndKeepalive(t *testing.T) {
	// Include live timestamp unixSec=0x6B1E606C (rot=4, k0=0x00), all 8 LoginAckPayload
	// rotations, .data default 0xffffffff, and a custom key with k0=0xab != 0 (2048 fallback).
	timestamps := []uint32{
		0x6B1E6060, 0x6B1E6061, 0x6B1E6062, 0x6B1E6063,
		0x6B1E6064, 0x6B1E6065, 0x6B1E6066, 0x6B1E6067,
		0x6B1E606C,
	}
	testKeys := make([]uint32, 0, len(timestamps)+2)
	for _, ts := range timestamps {
		ack := dnfpb.LoginAckPayload(ts)
		testKeys = append(testKeys, binary.LittleEndian.Uint32(ack[4:8]))
	}
	testKeys = append(testKeys, dfoUDPInitLocalKey, 0x998805ab)

	for idx, clientLocalKey := range testKeys {
		mockClient, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("case %d ListenUDP mock client: %v", idx, err)
		}
		mockPort := uint16(mockClient.LocalAddr().(*net.UDPAddr).Port)

		resp, err := startPartyP2PResponder(0)
		if err != nil {
			mockClient.Close()
			t.Fatalf("case %d startPartyP2PResponder: %v", idx, err)
		}
		// Start with a wrong client port to assert dynamic loopback port learning.
		resp.SetClientUDPPort(5063)

		w := &worldSession{}
		w.setLoginCipherKey(clientLocalKey)
		const playerActor uint16 = 42
		peers := []p2pRegisteredPeer{
			{Slot: 1, ActorID: 0x4e51, CipherKey: peerP2PCipherKey(0x4e51)},
			{Slot: 2, ActorID: 0x4e52, CipherKey: peerP2PCipherKey(0x4e52)},
		}
		peerKeys := []uint32{peers[0].CipherKey, peers[1].CipherKey}
		if clientLocalKey == 0x998805ab {
			// Exercise 2048-state recovery fallback instead of pre-seeded playerKey.
			resp.SetSessionPeers(w, playerActor, peerP2PCipherKey(playerActor), peers)
		} else {
			resp.SetSessionPeers(w, playerActor, clientLocalKey, peers)
		}

		serverAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(resp.Port())}
		rx := make([]byte, 512)

		// 1. Client sends PING (kind=2, senderSlot=0, localActor=42) encrypted with clientLocalKey.
		// Responder must decode it, learn mockPort, and reply with ACK for BOTH AI peers.
		pingInner := buildP2PHandshakeInner(0, dfoP2PMsgPing, 1, playerActor)
		pingPkt := packUDPUnreliable(0, 1, pingInner, clientLocalKey)
		if _, err := mockClient.WriteToUDP(pingPkt, serverAddr); err != nil {
			mockClient.Close()
			resp.Close()
			t.Fatalf("case %d WriteToUDP PING: %v", idx, err)
		}
		ackFrom := make(map[uint16]bool)
		deadline := time.Now().Add(1500 * time.Millisecond)
		for len(ackFrom) < 2 {
			_ = mockClient.SetReadDeadline(deadline)
			n, _, err := mockClient.ReadFromUDP(rx)
			if err != nil {
				mockClient.Close()
				resp.Close()
				t.Fatalf("case %d (key=%#08x) waiting for ACKs: got=%v err=%v", idx, clientLocalKey, ackFrom, err)
			}
			frame, ok := unpackUDPPacket(rx[:n], peerKeys)
			if !ok || len(frame.Payload) < 8 {
				continue
			}
			if frame.Payload[4] == dfoP2PMsgAck {
				aiActor := binary.LittleEndian.Uint16(frame.Payload[6:8])
				ackFrom[aiActor] = true
			}
		}
		if gotPort := uint16(resp.clientUDPPort.Load()); gotPort != mockPort {
			mockClient.Close()
			resp.Close()
			t.Fatalf("case %d clientUDPPort=%d want learned %d", idx, gotPort, mockPort)
		}

		// 2. Client replies ACK (kind=2, senderSlot=0) encrypted with clientLocalKey -> responder sends CONFIRM and stops retries.
		clientAckInner := buildP2PHandshakeInner(0, dfoP2PMsgAck, 1, playerActor)
		clientAckPkt := packUDPUnreliable(0, 2, clientAckInner, clientLocalKey)
		if _, err := mockClient.WriteToUDP(clientAckPkt, serverAddr); err != nil {
			mockClient.Close()
			resp.Close()
			t.Fatalf("case %d WriteToUDP ACK: %v", idx, err)
		}
		confirmFrom := make(map[uint16]bool)
		deadline = time.Now().Add(1500 * time.Millisecond)
		for len(confirmFrom) < 2 {
			_ = mockClient.SetReadDeadline(deadline)
			n, _, err := mockClient.ReadFromUDP(rx)
			if err != nil {
				mockClient.Close()
				resp.Close()
				t.Fatalf("case %d (key=%#08x) waiting for CONFIRMs: got=%v err=%v", idx, clientLocalKey, confirmFrom, err)
			}
			frame, ok := unpackUDPPacket(rx[:n], peerKeys)
			if !ok || len(frame.Payload) < 8 {
				continue
			}
			if frame.Payload[4] == dfoP2PMsgConfirm {
				aiActor := binary.LittleEndian.Uint16(frame.Payload[6:8])
				confirmFrom[aiActor] = true
			}
		}

		// 3. PingMgr keepalive ping 0x0027 -> expects 0x0028 pongs from both peers.
		pingMgrInner := []byte{0x00, byte(dfoP2POpPing1), 0x00, 0x01, 0x02, 0x03, 0x04}
		kmPkt := packUDPUnreliable(0, 3, pingMgrInner, clientLocalKey)
		if _, err := mockClient.WriteToUDP(kmPkt, serverAddr); err != nil {
			mockClient.Close()
			resp.Close()
			t.Fatalf("case %d WriteToUDP PingMgr: %v", idx, err)
		}
		pongFrom := make(map[byte]bool)
		deadline = time.Now().Add(1500 * time.Millisecond)
		for len(pongFrom) < 2 {
			_ = mockClient.SetReadDeadline(deadline)
			n, _, err := mockClient.ReadFromUDP(rx)
			if err != nil {
				mockClient.Close()
				resp.Close()
				t.Fatalf("case %d (key=%#08x) waiting for PingMgr pongs: got=%v err=%v", idx, clientLocalKey, pongFrom, err)
			}
			frame, ok := unpackUDPPacket(rx[:n], peerKeys)
			if !ok || len(frame.Payload) < 3 {
				continue
			}
			if binary.LittleEndian.Uint16(frame.Payload[1:3]) == dfoP2POpPong1 {
				pongFrom[frame.SenderSlot] = true
			}
		}

		mockClient.Close()
		resp.Close()
	}
}

func TestPartyP2PSceneSync00C6RepliesForAllPeers(t *testing.T) {
	resp, err := startPartyP2PResponder(0)
	if err != nil {
		t.Fatalf("startPartyP2PResponder: %v", err)
	}
	defer resp.Close()

	w := &worldSession{}
	const playerActor uint16 = 42
	playerKey := peerP2PCipherKey(playerActor)
	peers := []p2pRegisteredPeer{
		{Slot: 1, ActorID: 20001, CipherKey: peerP2PCipherKey(20001)},
		{Slot: 2, ActorID: 20002, CipherKey: peerP2PCipherKey(20002)},
	}
	resp.SetSessionPeers(w, playerActor, playerKey, peers)

	clientConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP client: %v", err)
	}
	defer clientConn.Close()

	const wantSceneType uint32 = 3
	const wantMapID uint32 = 7001
	reqInner := buildP2PSceneSyncInner(0, wantSceneType, wantMapID)
	reqPkt := packTestUDPReliable(0, 11, reqInner, playerKey)
	serverAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(resp.Port())}
	if _, err := clientConn.WriteToUDP(reqPkt, serverAddr); err != nil {
		t.Fatalf("WriteToUDP 0x00C6: %v", err)
	}

	peerKeyMap := map[byte]uint32{
		1: peers[0].CipherKey,
		2: peers[1].CipherKey,
	}
	candidateKeys := []uint32{peers[0].CipherKey, peers[1].CipherKey}
	gotSlots := make(map[byte]bool, 2)
	deadline := time.Now().Add(2 * time.Second)
	rx := make([]byte, 512)
	for len(gotSlots) < len(peers) {
		_ = clientConn.SetReadDeadline(deadline)
		n, _, err := clientConn.ReadFromUDP(rx)
		if err != nil {
			t.Fatalf("ReadFromUDP 0x00C6 reply: got=%v err=%v", gotSlots, err)
		}
		if n > 0 && rx[0] == dfoUDPKindAck {
			continue
		}
		frame, ok := unpackUDPPacket(rx[:n], candidateKeys)
		if !ok {
			t.Fatalf("failed to unpack 0x00C6 reply (%x)", rx[:n])
		}
		if len(frame.Payload) != 13 {
			continue
		}
		op := binary.LittleEndian.Uint16(frame.Payload[1:3])
		if op != dfoP2POpSceneSync {
			continue
		}
		wantKey, known := peerKeyMap[frame.SenderSlot]
		if !known {
			t.Fatalf("unexpected sender slot %d", frame.SenderSlot)
		}
		if frame.KeyUsed != wantKey {
			t.Fatalf("slot %d encrypted with key %#08x want %#08x", frame.SenderSlot, frame.KeyUsed, wantKey)
		}
		slot := binary.LittleEndian.Uint16(frame.Payload[3:5])
		sceneType := binary.LittleEndian.Uint32(frame.Payload[5:9])
		mapID := binary.LittleEndian.Uint32(frame.Payload[9:13])
		if slot != uint16(frame.SenderSlot) || sceneType != wantSceneType || mapID != wantMapID {
			t.Fatalf("slot %d bad 0x00C6 payload: slot=%d sceneType=%d mapID=%d", frame.SenderSlot, slot, sceneType, mapID)
		}
		gotSlots[frame.SenderSlot] = true
	}
}

func TestPartyP2PCinematicOpcodesMirroredForAllPeers(t *testing.T) {
	resp, err := startPartyP2PResponder(0)
	if err != nil {
		t.Fatalf("startPartyP2PResponder: %v", err)
	}
	defer resp.Close()

	w := &worldSession{}
	const playerActor uint16 = 10
	playerKey := peerP2PCipherKey(playerActor)
	peers := []p2pRegisteredPeer{
		{Slot: 1, ActorID: 20050, CipherKey: peerP2PCipherKey(20050)},
		{Slot: 2, ActorID: 20051, CipherKey: peerP2PCipherKey(20051)},
	}
	resp.SetSessionPeers(w, playerActor, playerKey, peers)

	clientConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP client: %v", err)
	}
	defer clientConn.Close()
	serverAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(resp.Port())}

	skipIn := []byte{0, 0xac, 0x00, 0x34, 0x12, 0x00, 0x00, 0x00}
	stepIn := []byte{0, 0xbb, 0x00, 0x34, 0x12, 0x00, 0x00, 0x00, 0x05, 0x00}
	flagIn := []byte{0, 0xbd, 0x00, 0x00, 0x01}

	cases := []struct {
		op      uint16
		payload []byte
		slotOff int
		wantLen int
	}{
		{dfoP2POpCinematicSkip, skipIn, 7, 8},
		{dfoP2POpCinematicStep, stepIn, 7, 10},
		{dfoP2POpCinematicFlag, flagIn, 3, 5},
	}

	candidateKeys := []uint32{peers[0].CipherKey, peers[1].CipherKey}
	rx := make([]byte, 512)
	for seq, tc := range cases {
		pkt := packUDPUnreliable(0, uint32(seq+1), tc.payload, playerKey)
		if _, err := clientConn.WriteToUDP(pkt, serverAddr); err != nil {
			t.Fatalf("op %#x WriteToUDP: %v", tc.op, err)
		}
		got := map[byte]bool{}
		deadline := time.Now().Add(2 * time.Second)
		for len(got) < len(peers) {
			_ = clientConn.SetReadDeadline(deadline)
			n, _, err := clientConn.ReadFromUDP(rx)
			if err != nil {
				t.Fatalf("op %#x ReadFromUDP: got=%v err=%v", tc.op, got, err)
			}
			frame, ok := unpackUDPPacket(rx[:n], candidateKeys)
			if !ok || len(frame.Payload) != tc.wantLen {
				continue
			}
			if gotOp := binary.LittleEndian.Uint16(frame.Payload[1:3]); gotOp != tc.op {
				continue
			}
			if frame.Payload[tc.slotOff] != frame.SenderSlot {
				t.Fatalf("op %#x slot byte=%d want %d", tc.op, frame.Payload[tc.slotOff], frame.SenderSlot)
			}
			got[frame.SenderSlot] = true
		}
	}
}
