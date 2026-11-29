package nudp

import (
	"context"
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

	if st := relay.Stats(); st.Relayed < 1 || st.ActivePeers != 2 {
		t.Fatalf("unexpected relay stats: %+v", st)
	}
}
