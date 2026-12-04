package nudp

import (
	"net"
	"sync"
	"time"
)

const maxOutOfOrderWindow = 256

// Peer maintains reliable sequence ordering (NUDPPeer::ProcessIncomingReliable)
// and NAT endpoint state for a single UDP combat peer.
type Peer struct {
	mu sync.Mutex

	ID          uint16
	Addr        *net.UDPAddr
	RoomID      uint32
	NextRecvSeq uint32
	NextSendSeq uint32
	LastAcked   uint32
	LastSeen    time.Time
	ooo         map[uint32]Frame
}

// NewPeer initializes a peer state starting at sequence 1.
func NewPeer(id uint16, addr *net.UDPAddr, now time.Time) *Peer {
	return &Peer{
		ID:          id,
		Addr:        addr,
		NextRecvSeq: 1,
		NextSendSeq: 1,
		LastSeen:    now,
		ooo:         make(map[uint32]Frame),
	}
}

// ProcessIncomingReliable mirrors NUDPPeer::ProcessIncomingReliable:
//   - advances cumulative ACKs on incoming Ack field
//   - ignores duplicates (< NextRecvSeq) or frames beyond the reorder window
//   - buffers out-of-order reliable frames and drains contiguous runs in order
// Returns in-order frames ready for upper-layer dispatch and the current cumulative Ack.
func (p *Peer) ProcessIncomingReliable(f Frame, now time.Time) (ready []Frame, ack uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !now.IsZero() {
		p.LastSeen = now
	}
	if f.Ack > p.LastAcked {
		p.LastAcked = f.Ack
	}
	if f.Seq == 0 || f.Seq < p.NextRecvSeq {
		return nil, p.NextRecvSeq - 1
	}
	if f.Seq-p.NextRecvSeq >= maxOutOfOrderWindow {
		return nil, p.NextRecvSeq - 1
	}
	if _, exists := p.ooo[f.Seq]; !exists {
		p.ooo[f.Seq] = f
	}
	for {
		next, ok := p.ooo[p.NextRecvSeq]
		if !ok {
			break
		}
		delete(p.ooo, p.NextRecvSeq)
		ready = append(ready, next)
		p.NextRecvSeq++
	}
	return ready, p.NextRecvSeq - 1
}

// UpdateAddr updates the peer's NAT endpoint and last-seen timestamp.
func (p *Peer) UpdateAddr(addr *net.UDPAddr, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if addr != nil {
		p.Addr = addr
	}
	if !now.IsZero() {
		p.LastSeen = now
	}
}

// Endpoint returns the peer's current UDP address safely under lock.
func (p *Peer) Endpoint() *net.UDPAddr {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Addr
}

// Room returns the peer's current relay room ID safely under lock.
func (p *Peer) Room() uint32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.RoomID
}

// SetRoom updates the peer's relay room ID safely under lock.
func (p *Peer) SetRoom(roomID uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.RoomID = roomID
}

// LastSeenAt returns the peer's last activity timestamp safely under lock.
func (p *Peer) LastSeenAt() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.LastSeen
}
