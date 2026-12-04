package network

import (
	"context"
	"dfolan/internal/game/dnfpb"
	"dfolan/internal/game/wire"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultKeepAlive    = 30 * time.Second
	defaultWriteTimeout = 5 * time.Second
)

// TuneTCPConn configures TCP_NODELAY and TCP keepalive on TCP connections.
func TuneTCPConn(conn net.Conn, keepAlive time.Duration) error {
	tc, ok := conn.(*net.TCPConn)
	if !ok {
		return nil
	}
	if keepAlive <= 0 {
		keepAlive = defaultKeepAlive
	}
	var firstErr error
	if err := tc.SetNoDelay(true); err != nil {
		firstErr = err
	}
	if err := tc.SetKeepAlive(true); err != nil && firstErr == nil {
		firstErr = err
	}
	if err := tc.SetKeepAlivePeriod(keepAlive); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// ServerConfig configures US100 TCP session acceptance and framing behavior.
type ServerConfig struct {
	ServerID       uint32
	ChannelID      uint32
	ChannelName    string
	DynamicKeys    bool
	StaticKeys     []byte // used when DynamicKeys is false; optional CSPRNG fallback if nil
	BannerOverride []byte // optional explicit NOTI 1 frame override when DynamicKeys is false
	KeepAlive      time.Duration
	WriteTimeout   time.Duration
	ReadTimeout    time.Duration
	Metrics        *Metrics

	// RegisterRoutes allows injecting application routes onto the per-session router.
	RegisterRoutes func(s *Session, r *Router)
	// ShouldDecrypt decides per-frame whether plaintext decryption should be attempted.
	// If nil, every frame is decrypted.
	ShouldDecrypt func(frame wire.Frame) bool
	// PreDispatch runs before Router.Dispatch (e.g. plugin hooks or frame logging).
	// Returning false drops further dispatch for the frame.
	PreDispatch func(s *Session, pkt Packet) bool
	OnBannerSent func(s *Session, banner []byte)
	OnClose      func(s *Session, err error)
}

// Server accepts US100 TCP connections, performs socket tuning, sends the
// initial ChannelInfo banner with a live session key table, and drives the
// per-session packet dispatch loop.
type Server struct {
	cfg     ServerConfig
	metrics *Metrics
	nextID  atomic.Uint64
}

// NewServer constructs a US100 TCP Server from cfg.
func NewServer(cfg ServerConfig) *Server {
	if cfg.KeepAlive <= 0 {
		cfg.KeepAlive = defaultKeepAlive
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = defaultWriteTimeout
	}
	m := cfg.Metrics
	if m == nil {
		m = &Metrics{}
	}
	return &Server{
		cfg:     cfg,
		metrics: m,
	}
}

// Metrics returns the server's metrics collector.
func (srv *Server) Metrics() *Metrics {
	return srv.metrics
}

// ServeAcceptLoop accepts connections on ln until ctx is canceled or ln fails.
func (srv *Server) ServeAcceptLoop(ctx context.Context, ln net.Listener) error {
	var wg sync.WaitGroup
	defer wg.Wait()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			_ = srv.ServeConn(ctx, c)
		}(conn)
	}
}

// ServeConn handles one client connection end-to-end: tunes TCP options, issues
// session keys & NOTI 1 banner, and runs the session read/dispatch loop.
func (srv *Server) ServeConn(ctx context.Context, conn net.Conn) error {
	defer conn.Close()
	_ = TuneTCPConn(conn, srv.cfg.KeepAlive)

	var (
		banner []byte
		keys   []byte
		err    error
	)
	if srv.cfg.DynamicKeys || len(srv.cfg.BannerOverride) == 0 {
		keySeed := srv.cfg.StaticKeys
		if srv.cfg.DynamicKeys {
			keySeed = nil
		}
		banner, keys, err = BuildChannelInfoFrame(srv.cfg.ServerID, srv.cfg.ChannelID, srv.cfg.ChannelName, keySeed)
		if err != nil {
			return fmt.Errorf("build channel banner: %w", err)
		}
	} else {
		banner = append([]byte(nil), srv.cfg.BannerOverride...)
		pb, err := wire.DecodeChannelInfoBanner(banner)
		if err != nil {
			return fmt.Errorf("decode channel banner override: %w", err)
		}
		if len(srv.cfg.StaticKeys) == wire.ChannelBannerKeyBytes || len(srv.cfg.StaticKeys) == wire.SessionKeyBytes {
			keys = append([]byte(nil), srv.cfg.StaticKeys...)
		} else {
			info, err := dnfpb.DecodeChannelInfoPB(pb)
			if err != nil {
				return fmt.Errorf("decode channel banner protobuf: %w", err)
			}
			if err := wire.ValidateSessionKeys(info.Keys); err != nil {
				return fmt.Errorf("missing or invalid keys in static channel banner: %w", err)
			}
			keys = info.Keys
		}
	}

	sess := &Session{
		ID:           srv.nextID.Add(1),
		Conn:         conn,
		Peer:         conn.RemoteAddr().String(),
		ServerID:     srv.cfg.ServerID,
		ChannelID:    srv.cfg.ChannelID,
		ChannelName:  srv.cfg.ChannelName,
		Keys:         keys,
		WriteTimeout: srv.cfg.WriteTimeout,
		Metrics:      srv.metrics,
	}

	srv.metrics.ConnectionsTotal.Add(1)
	srv.metrics.ConnectionsActive.Add(1)
	defer func() {
		srv.metrics.ConnectionsActive.Add(-1)
	}()

	router := NewRouter()
	RegisterDefaultHandshake(router, nil)
	if srv.cfg.RegisterRoutes != nil {
		srv.cfg.RegisterRoutes(sess, router)
	}

	if err := sess.WriteRaw(banner); err != nil {
		if srv.cfg.OnClose != nil {
			srv.cfg.OnClose(sess, err)
		}
		return err
	}
	if srv.cfg.OnBannerSent != nil {
		srv.cfg.OnBannerSent(sess, banner)
	}

	var closeErr error
	for {
		if ctx.Err() != nil {
			closeErr = ctx.Err()
			break
		}
		if srv.cfg.ReadTimeout > 0 {
			_ = conn.SetReadDeadline(time.Now().Add(srv.cfg.ReadTimeout))
		}
		frame, err := wire.ReadClient(conn)
		if err != nil {
			closeErr = err
			break
		}
		srv.metrics.FramesIn.Add(1)
		srv.metrics.BytesIn.Add(uint64(len(frame.Raw)))

		shouldDecrypt := true
		if srv.cfg.ShouldDecrypt != nil {
			shouldDecrypt = srv.cfg.ShouldDecrypt(frame)
		}
		pkt := DecodeFrame(sess.Keys, frame, shouldDecrypt)
		if pkt.DecryptError != nil {
			srv.metrics.DecryptErrors.Add(1)
		} else if pkt.Decrypted && !pkt.Verified {
			srv.metrics.ChecksumMismatches.Add(1)
		}
		if srv.cfg.PreDispatch != nil && !srv.cfg.PreDispatch(sess, pkt) {
			continue
		}
		if _, err := router.Dispatch(sess, pkt); err != nil {
			srv.metrics.DispatchErrors.Add(1)
			closeErr = err
			break
		}
	}
	if srv.cfg.OnClose != nil {
		srv.cfg.OnClose(sess, closeErr)
	}
	return closeErr
}
