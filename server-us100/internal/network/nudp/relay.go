package nudp

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// RelayStats summarizes live NUDP relay traffic.
type RelayStats struct {
	PacketsIn     uint64 `json:"packets_in"`
	PacketsOut    uint64 `json:"packets_out"`
	Relayed       uint64 `json:"relayed"`
	AcksSent      uint64 `json:"acks_sent"`
	InvalidFrames uint64 `json:"invalid_frames"`
	ActivePeers   int    `json:"active_peers"`
}

// Relay hosts the US100 UDP NAT-traversal / combat lockstep relay endpoint.
type Relay struct {
	conn net.PacketConn

	mu    sync.RWMutex
	peers map[uint16]*Peer

	packetsIn     atomic.Uint64
	packetsOut    atomic.Uint64
	relayed       atomic.Uint64
	acksSent      atomic.Uint64
	invalidFrames atomic.Uint64
}

// ListenAndStart binds a udp4 socket on addr and returns a running Relay.
func ListenAndStart(ctx context.Context, addr string) (*Relay, string, error) {
	pc, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return nil, "", err
	}
	r := NewRelay(pc)
	go r.Serve(ctx)
	return r, pc.LocalAddr().String(), nil
}

// NewRelay constructs a Relay bound to pc.
func NewRelay(pc net.PacketConn) *Relay {
	return &Relay{
		conn:  pc,
		peers: make(map[uint16]*Peer),
	}
}

// Addr returns the local socket address string.
func (r *Relay) Addr() string {
	if r.conn == nil {
		return ""
	}
	return r.conn.LocalAddr().String()
}

// Stats returns an immutable snapshot of relay counters and registered peer count.
func (r *Relay) Stats() RelayStats {
	r.mu.RLock()
	active := len(r.peers)
	r.mu.RUnlock()
	return RelayStats{
		PacketsIn:     r.packetsIn.Load(),
		PacketsOut:    r.packetsOut.Load(),
		Relayed:       r.relayed.Load(),
		AcksSent:      r.acksSent.Load(),
		InvalidFrames: r.invalidFrames.Load(),
		ActivePeers:   active,
	}
}

// Serve processes incoming UDP datagrams until ctx is canceled or conn closes.
func (r *Relay) Serve(ctx context.Context) error {
	go func() {
		<-ctx.Done()
		_ = r.conn.Close()
	}()

	buf := make([]byte, MaxDatagramSize)
	for {
		n, src, err := r.conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		r.packetsIn.Add(1)
		frame, err := Deserialize(buf[:n])
		if err != nil {
			r.invalidFrames.Add(1)
			continue
		}
		udpAddr, _ := src.(*net.UDPAddr)
		r.handleFrame(frame, src, udpAddr)
	}
}

func (r *Relay) getOrRegisterPeer(id uint16, addr *net.UDPAddr, now time.Time) *Peer {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.peers[id]
	if !ok {
		p = NewPeer(id, addr, now)
		r.peers[id] = p
		return p
	}
	p.UpdateAddr(addr, now)
	return p
}

func (r *Relay) handleFrame(frame Frame, src net.Addr, udpAddr *net.UDPAddr) {
	now := time.Now()
	sender := r.getOrRegisterPeer(frame.PeerID, udpAddr, now)

	switch frame.Type {
	case TypeRegister, TypePing:
		ackFrame := Frame{
			Type:   TypeAck,
			PeerID: frame.PeerID,
			Seq:    frame.Seq,
			Ack:    frame.Seq,
		}
		if raw, err := ackFrame.MarshalBinary(); err == nil {
			if _, err := r.conn.WriteTo(raw, src); err == nil {
				r.packetsOut.Add(1)
				r.acksSent.Add(1)
			}
		}
	case TypeReliable:
		ready, ack := sender.ProcessIncomingReliable(frame, now)
		ackFrame := Frame{
			Type:   TypeAck,
			PeerID: frame.PeerID,
			Ack:    ack,
		}
		if raw, err := ackFrame.MarshalBinary(); err == nil {
			if _, err := r.conn.WriteTo(raw, src); err == nil {
				r.packetsOut.Add(1)
				r.acksSent.Add(1)
			}
		}
		for _, inOrder := range ready {
			r.broadcastToOthers(inOrder)
		}
	case TypeUnreliable:
		r.broadcastToOthers(frame)
	}
}

func (r *Relay) broadcastToOthers(frame Frame) {
	raw, err := frame.MarshalBinary()
	if err != nil {
		return
	}
	r.mu.RLock()
	targets := make([]*Peer, 0, len(r.peers))
	for id, p := range r.peers {
		if id != frame.PeerID && p.Addr != nil {
			targets = append(targets, p)
		}
	}
	r.mu.RUnlock()

	for _, target := range targets {
		if _, err := r.conn.WriteTo(raw, target.Addr); err == nil {
			r.packetsOut.Add(1)
			r.relayed.Add(1)
		}
	}
}
