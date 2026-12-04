package nudp

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"
)

func TestFrameSerializeDeserializeAndChecksum(t *testing.T) {
	f := Frame{
		Type:    TypeReliable,
		Flags:   0x01,
		PeerID:  42,
		Seq:     7,
		Ack:     5,
		Payload: []byte("dungeon-lockstep-tick"),
	}
	raw, err := f.MarshalBinary()
	if err != nil {
		t.Fatalf("MarshalBinary: %v", err)
	}
	decoded, err := Deserialize(raw)
	if err != nil {
		t.Fatalf("Deserialize: %v", err)
	}
	if decoded.PeerID != 42 || decoded.Seq != 7 || decoded.Ack != 5 || string(decoded.Payload) != "dungeon-lockstep-tick" {
		t.Fatalf("decoded mismatch: %+v", decoded)
	}

	raw[HeaderSize] ^= 0xff
	if _, err := Deserialize(raw); err == nil {
		t.Fatalf("expected checksum failure on corrupted payload")
	}
}

func TestPeerProcessIncomingReliableOrdering(t *testing.T) {
	p := NewPeer(1, nil, time.Now())
	// Receive seq 3 and seq 2 out of order first -> buffered, ack stays 0.
	if ready, ack := p.ProcessIncomingReliable(Frame{Type: TypeReliable, PeerID: 1, Seq: 3}, time.Now()); len(ready) != 0 || ack != 0 {
		t.Fatalf("expected buffering on seq 3, got ready=%d ack=%d", len(ready), ack)
	}
	if ready, ack := p.ProcessIncomingReliable(Frame{Type: TypeReliable, PeerID: 1, Seq: 2}, time.Now()); len(ready) != 0 || ack != 0 {
		t.Fatalf("expected buffering on seq 2, got ready=%d ack=%d", len(ready), ack)
	}
	// Receive seq 1 -> drains 1, 2, 3 and updates cumulative ack to 3.
	ready, ack := p.ProcessIncomingReliable(Frame{Type: TypeReliable, PeerID: 1, Seq: 1}, time.Now())
	if len(ready) != 3 || ack != 3 || ready[0].Seq != 1 || ready[1].Seq != 2 || ready[2].Seq != 3 {
		t.Fatalf("unexpected in-order drain: len=%d ack=%d ready=%+v", len(ready), ack, ready)
	}
}

func TestRelayPeerToPeerLoopback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	relay, addr, err := ListenAndStart(ctx, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenAndStart: %v", err)
	}
	rAddr, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}

	c1, err := net.DialUDP("udp4", nil, rAddr)
	if err != nil {
		t.Fatalf("dial peer 1: %v", err)
	}
	defer c1.Close()
	c2, err := net.DialUDP("udp4", nil, rAddr)
	if err != nil {
		t.Fatalf("dial peer 2: %v", err)
	}
	defer c2.Close()
	_ = c1.SetDeadline(time.Now().Add(3 * time.Second))
	_ = c2.SetDeadline(time.Now().Add(3 * time.Second))

	for idx, conn := range []*net.UDPConn{c1, c2} {
		reg, _ := Frame{Type: TypeRegister, PeerID: uint16(idx + 1), Seq: 1}.MarshalBinary()
		if _, err := conn.Write(reg); err != nil {
			t.Fatalf("register peer %d: %v", idx+1, err)
		}
		buf := make([]byte, MaxDatagramSize)
		n, err := conn.Read(buf)
		if err != nil {
			t.Fatalf("read register ack %d: %v", idx+1, err)
		}
		ackF, err := Deserialize(buf[:n])
		if err != nil || ackF.Type != TypeAck {
			t.Fatalf("expected TypeAck, got %+v err=%v", ackF, err)
		}
	}

	msg, _ := Frame{Type: TypeReliable, PeerID: 1, Seq: 1, Payload: []byte("skill-sync")}.MarshalBinary()
	if _, err := c1.Write(msg); err != nil {
		t.Fatalf("write reliable: %v", err)
	}

	buf1 := make([]byte, MaxDatagramSize)
	n1, err := c1.Read(buf1)
	if err != nil {
		t.Fatalf("peer1 ack read: %v", err)
	}
	if a1, err := Deserialize(buf1[:n1]); err != nil || a1.Type != TypeAck || a1.Ack != 1 {
		t.Fatalf("unexpected ack on peer1: %+v err=%v", a1, err)
	}

	buf2 := make([]byte, MaxDatagramSize)
	n2, err := c2.Read(buf2)
	if err != nil {
		t.Fatalf("peer2 relay read: %v", err)
	}
	relayed, err := Deserialize(buf2[:n2])
	if err != nil || relayed.PeerID != 1 || string(relayed.Payload) != "skill-sync" {
		t.Fatalf("unexpected relayed frame on peer2: %+v err=%v", relayed, err)
	}

	// WriteTo can make a packet readable before the relay goroutine resumes
	// and increments Relayed. Preserve both assertions without racing that step.
	for until := time.Now().Add(time.Second); ; {
		st := relay.Stats()
		if st.Relayed >= 1 && st.ActivePeers == 2 {
			break
		}
		if !time.Now().Before(until) {
			t.Fatalf("unexpected relay stats: %+v", st)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRelayRoomIsolationAndIdleEviction(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	relay, addr, err := ListenAndStart(ctx, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenAndStart: %v", err)
	}
	rAddr, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}

	dial := func() *net.UDPConn {
		c, err := net.DialUDP("udp4", nil, rAddr)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		return c
	}
	c1 := dial()
	defer c1.Close()
	c2 := dial()
	defer c2.Close()
	c3 := dial()
	defer c3.Close()

	registerRoom := func(c *net.UDPConn, peerID uint16, roomID uint32) {
		var roomPayload [4]byte
		binary.LittleEndian.PutUint32(roomPayload[:], roomID)
		reg, _ := Frame{Type: TypeRegister, PeerID: peerID, Seq: 1, Payload: roomPayload[:]}.MarshalBinary()
		if _, err := c.Write(reg); err != nil {
			t.Fatalf("register peer %d: %v", peerID, err)
		}
		buf := make([]byte, MaxDatagramSize)
		if _, err := c.Read(buf); err != nil {
			t.Fatalf("read register ack %d: %v", peerID, err)
		}
	}

	// Peers 1 and 2 share room 10; peer 3 is in room 20.
	registerRoom(c1, 1, 10)
	registerRoom(c2, 2, 10)
	registerRoom(c3, 3, 20)

	msg, _ := Frame{Type: TypeUnreliable, PeerID: 1, Seq: 1, Payload: []byte("room10-only")}.MarshalBinary()
	if _, err := c1.Write(msg); err != nil {
		t.Fatalf("write unreliable: %v", err)
	}

	buf2 := make([]byte, MaxDatagramSize)
	n2, err := c2.Read(buf2)
	if err != nil {
		t.Fatalf("peer 2 expected same-room relay: %v", err)
	}
	if got, err := Deserialize(buf2[:n2]); err != nil || string(got.Payload) != "room10-only" {
		t.Fatalf("unexpected peer 2 payload: %+v err=%v", got, err)
	}

	_ = c3.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	buf3 := make([]byte, MaxDatagramSize)
	if n3, err := c3.Read(buf3); err == nil {
		t.Fatalf("peer 3 in room 20 should not receive room 10 traffic (got %d bytes)", n3)
	}

	// Evict all idle peers when cutoff exceeds LastSeen.
	if evicted := relay.EvictIdlePeers(time.Now().Add(10*time.Minute), 5*time.Minute); evicted != 3 {
		t.Fatalf("EvictIdlePeers evicted %d want 3", evicted)
	}
	if st := relay.Stats(); st.ActivePeers != 0 {
		t.Fatalf("expected 0 active peers after eviction, got %d", st.ActivePeers)
	}
}
