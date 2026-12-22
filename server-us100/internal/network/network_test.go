package network

import (
	"bytes"
	"context"
	"dfolan/internal/game/dnfpb"
	"dfolan/internal/game/wire"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func readServerFrameFrom(r io.Reader) (kind byte, id uint16, cipher []byte, raw []byte, err error) {
	hdr := make([]byte, wire.ServerHeaderSize)
	if _, err = io.ReadFull(r, hdr); err != nil {
		return
	}
	total := int(binary.LittleEndian.Uint32(hdr[3:7]))
	raw = make([]byte, total)
	copy(raw, hdr)
	if _, err = io.ReadFull(r, raw[wire.ServerHeaderSize:]); err != nil {
		return
	}
	if err = wire.ValidateServer(raw); err != nil {
		return
	}
	return raw[0], binary.LittleEndian.Uint16(raw[1:3]), raw[wire.ServerHeaderSize:], raw, nil
}

func TestDynamicHandshakeAndRouterEndToEnd(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	srv := NewServer(ServerConfig{
		ServerID:    12,
		ChannelID:   52,
		ChannelName: "US100 Dynamic",
		DynamicKeys: true,
		RegisterRoutes: func(s *Session, r *Router) {
			r.Use(func(next HandlerFunc) HandlerFunc {
				return func(s *Session, pkt Packet) error {
					return next(s, pkt)
				}
			})
			r.HandleCmd(dnfpb.CmdSelectCharacterList, func(s *Session, pkt Packet) error {
				return s.Send(KindCmd, dnfpb.CmdSelectCharacterList, []byte{0xde, 0xad, 0xbe, 0xef})
			})
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = srv.ServeAcceptLoop(ctx, ln)
	}()

	dialSession := func() []byte {
		conn, err := net.DialTimeout("tcp4", ln.Addr().String(), 3*time.Second)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

		kind, id, _, raw, err := readServerFrameFrom(conn)
		if err != nil {
			t.Fatalf("read NOTI 1 banner: %v", err)
		}
		if kind != KindNoti || id != dnfpb.NotiChannelInfo {
			t.Fatalf("unexpected banner header: kind=%d id=%d", kind, id)
		}
		pbBytes, err := wire.DecodeChannelInfoBanner(raw)
		if err != nil {
			t.Fatalf("DecodeChannelInfoBanner: %v", err)
		}
		info, err := dnfpb.DecodeChannelInfoPB(pbBytes)
		if err != nil {
			t.Fatalf("DecodeChannelInfoPB: %v", err)
		}
		if err := wire.ValidateSessionKeys(info.Keys); err != nil {
			t.Fatalf("invalid CSPRNG banner keys: %v", err)
		}
		if info.ServerID != 12 || info.ChannelID != 52 || info.ChannelName != "US100 Dynamic" {
			t.Fatalf("unexpected channel info: %+v", info)
		}

		// Step 1: CMD 1554 Precheck
		cPrecheck, err := wire.BuildClientFrame(info.Keys, KindCmd, dnfpb.CmdPrecheck, 1, []byte{1, 2, 3, 4})
		if err != nil {
			t.Fatalf("build CMD 1554: %v", err)
		}
		if _, err := conn.Write(cPrecheck); err != nil {
			t.Fatalf("write CMD 1554: %v", err)
		}
		k2, id2, c2, _, err := readServerFrameFrom(conn)
		if err != nil || k2 != KindCmd || id2 != dnfpb.CmdPrecheck {
			t.Fatalf("read ACK 1554: kind=%d id=%d err=%v", k2, id2, err)
		}
		ck, _ := wire.CipherKeys(info.Keys)
		p2, err := wire.DecryptPayload(ck, id2, c2)
		if err != nil || len(p2) < 4 || p2[0] != 1 || binary.LittleEndian.Uint32(p2[:4]) != 1 {
			t.Fatalf("ACK 1554 payload mismatch: %x err=%v", p2, err)
		}

		// Step 2: CMD 1 Login
		cLogin, err := wire.BuildClientFrame(info.Keys, KindCmd, dnfpb.CmdLogin, 2, []byte{0, 0, 0, 0})
		if err != nil {
			t.Fatalf("build CMD 1: %v", err)
		}
		if _, err := conn.Write(cLogin); err != nil {
			t.Fatalf("write CMD 1: %v", err)
		}
		k3, id3, c3, _, err := readServerFrameFrom(conn)
		if err != nil || k3 != KindCmd || id3 != dnfpb.CmdLogin {
			t.Fatalf("read ACK 1: kind=%d id=%d err=%v", k3, id3, err)
		}
		p3, err := wire.DecryptPayload(ck, id3, c3)
		if err != nil || len(p3) < 40 || p3[0] != 1 || p3[1] != 30 {
			t.Fatalf("ACK 1 payload mismatch: len=%d err=%v", len(p3), err)
		}
		unixTs := binary.LittleEndian.Uint32(p3[5:9])
		if unixTs < uint32(time.Now().Add(-time.Minute).Unix()) {
			t.Fatalf("stale ACK 1 timestamp: %d", unixTs)
		}

		// Step 3: Custom route CMD 8
		cRoster, err := wire.BuildClientFrame(info.Keys, KindCmd, dnfpb.CmdSelectCharacterList, 3, nil)
		if err != nil {
			t.Fatalf("build CMD 8: %v", err)
		}
		if _, err := conn.Write(cRoster); err != nil {
			t.Fatalf("write CMD 8: %v", err)
		}
		k4, id4, c4, _, err := readServerFrameFrom(conn)
		if err != nil || k4 != KindCmd || id4 != dnfpb.CmdSelectCharacterList {
			t.Fatalf("read ACK 8: kind=%d id=%d err=%v", k4, id4, err)
		}
		p4, err := wire.DecryptPayload(ck, id4, c4)
		if err != nil || len(p4) < 4 || p4[0] != 0xde || p4[3] != 0xef {
			t.Fatalf("ACK 8 payload mismatch: %x err=%v", p4, err)
		}
		return info.Keys
	}

	keysA := dialSession()
	keysB := dialSession()
	if string(keysA) == string(keysB) {
		t.Fatalf("expected unique per-session CSPRNG keys")
	}

	cancel()
	wg.Wait()

	snap := srv.Metrics().Snapshot()
	if snap.ConnectionsTotal != 2 || snap.ConnectionsActive != 0 || snap.FramesIn < 6 || snap.FramesOut < 8 {
		t.Fatalf("unexpected metrics snapshot: %+v", snap)
	}
}

func TestOutboundFilterAppliesToHandshakeAndSendBatch(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	srv := NewServer(ServerConfig{
		ServerID:    1,
		ChannelID:   1,
		ChannelName: "Filter Test",
		DynamicKeys: true,
		RegisterRoutes: func(s *Session, r *Router) {
			s.OutboundFilter = func(s *Session, kind byte, id uint16, payload []byte) (OutboundVerdict, []byte) {
				if kind == KindCmd && id == dnfpb.CmdPrecheck {
					return OutboundRewrite, []byte{1, 0xaa, 0, 0}
				}
				if kind == KindNoti && id == 9001 {
					return OutboundDrop, nil
				}
				if kind == KindNoti && id == 9002 {
					return OutboundRewrite, []byte{0xca, 0xfe}
				}
				return OutboundPass, nil
			}
			r.HandleCmd(dnfpb.CmdSelectCharacterList, func(s *Session, pkt Packet) error {
				return s.SendBatch([]OutboundPacket{
					{Name: "drop_me", Kind: KindNoti, ID: 9001, Payload: []byte{1, 2}},
					{Name: "rewrite_me", Kind: KindNoti, ID: 9002, Payload: []byte{3, 4}},
				}, nil)
			})
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = srv.ServeAcceptLoop(ctx, ln)
	}()

	conn, err := net.DialTimeout("tcp4", ln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	_, _, _, bannerRaw, err := readServerFrameFrom(conn)
	if err != nil {
		t.Fatalf("read banner: %v", err)
	}
	pbBytes, err := wire.DecodeChannelInfoBanner(bannerRaw)
	if err != nil {
		t.Fatalf("DecodeChannelInfoBanner: %v", err)
	}
	info, err := dnfpb.DecodeChannelInfoPB(pbBytes)
	if err != nil {
		t.Fatalf("DecodeChannelInfoPB: %v", err)
	}
	ck, _ := wire.CipherKeys(info.Keys)

	cPrecheck, _ := wire.BuildClientFrame(info.Keys, KindCmd, dnfpb.CmdPrecheck, 1, nil)
	if _, err := conn.Write(cPrecheck); err != nil {
		t.Fatalf("write precheck: %v", err)
	}
	_, id2, c2, _, err := readServerFrameFrom(conn)
	if err != nil || id2 != dnfpb.CmdPrecheck {
		t.Fatalf("read precheck ack: id=%d err=%v", id2, err)
	}
	p2, _ := wire.DecryptPayload(ck, id2, c2)
	if len(p2) < 4 || p2[0] != 1 || p2[1] != 0xaa {
		t.Fatalf("expected OutboundRewrite on handshake ACK 1554, got %x", p2)
	}

	cBatch, _ := wire.BuildClientFrame(info.Keys, KindCmd, dnfpb.CmdSelectCharacterList, 2, nil)
	if _, err := conn.Write(cBatch); err != nil {
		t.Fatalf("write batch trigger: %v", err)
	}
	k3, id3, c3, _, err := readServerFrameFrom(conn)
	if err != nil {
		t.Fatalf("read batch frame: %v", err)
	}
	if k3 != KindNoti || id3 != 9002 {
		t.Fatalf("expected dropped 9001 and delivered 9002, got kind=%d id=%d", k3, id3)
	}
	p3, _ := wire.DecryptPayload(ck, id3, c3)
	if len(p3) < 2 || p3[0] != 0xca || p3[1] != 0xfe {
		t.Fatalf("expected rewritten payload [cafe], got %x", p3)
	}

	_ = conn.Close()
	cancel()
	wg.Wait()
}

type countingWriter struct {
	writes int
	buf    bytes.Buffer
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.buf.Write(p)
}

func TestWritePreparedCoalescesBatch(t *testing.T) {
	pkts := []PreparedPacket{
		{ID: 1, Frame: []byte("frame-one-")},
		{ID: 2, Frame: []byte("frame-two-")},
		{ID: 3, Frame: []byte("frame-three")},
	}
	var cw countingWriter
	var seenIDs []uint16
	if err := WritePrepared(&cw, pkts, func(p PreparedPacket) {
		seenIDs = append(seenIDs, p.ID)
	}); err != nil {
		t.Fatalf("WritePrepared: %v", err)
	}
	if cw.writes != 1 {
		t.Fatalf("write syscalls = %d, want 1", cw.writes)
	}
	if got := cw.buf.String(); got != "frame-one-frame-two-frame-three" {
		t.Fatalf("coalesced payload = %q", got)
	}
	if len(seenIDs) != 3 || seenIDs[0] != 1 || seenIDs[2] != 3 {
		t.Fatalf("sent callback IDs = %v", seenIDs)
	}
}

func TestStaticBannerOverrideExtractsSessionKeys(t *testing.T) {
	keys := make([]byte, wire.ChannelBannerKeyBytes)
	for i := range keys {
		keys[i] = byte((i*7)%127 + 1)
	}
	banner, _, err := BuildChannelInfoFrame(5, 9, "Static Override", keys)
	if err != nil {
		t.Fatalf("BuildChannelInfoFrame: %v", err)
	}

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	srv := NewServer(ServerConfig{
		DynamicKeys:    false,
		BannerOverride: banner,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = srv.ServeAcceptLoop(ctx, ln)
	}()

	conn, err := net.DialTimeout("tcp4", ln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	if _, _, _, _, err := readServerFrameFrom(conn); err != nil {
		t.Fatalf("read static banner: %v", err)
	}
	cPrecheck, _ := wire.BuildClientFrame(keys, KindCmd, dnfpb.CmdPrecheck, 1, nil)
	if _, err := conn.Write(cPrecheck); err != nil {
		t.Fatalf("write precheck: %v", err)
	}
	_, id2, c2, _, err := readServerFrameFrom(conn)
	if err != nil || id2 != dnfpb.CmdPrecheck {
		t.Fatalf("read ACK 1554: id=%d err=%v", id2, err)
	}
	ck, _ := wire.CipherKeys(keys)
	p2, err := wire.DecryptPayload(ck, id2, c2)
	if err != nil || len(p2) < 4 || p2[0] != 1 {
		t.Fatalf("static override decrypt/payload mismatch: %x err=%v", p2, err)
	}

	_ = conn.Close()
	cancel()
	wg.Wait()
}

func TestHandshakeLoginAckCarriesChannelType(t *testing.T) {
	keys, err := wire.GenerateSessionKeys()
	if err != nil {
		t.Fatalf("GenerateSessionKeys: %v", err)
	}
	r := NewRouter()
	RegisterDefaultHandshake(r, func() time.Time { return time.Unix(1700000000, 0) })

	for _, chType := range []uint8{70, 8, 22} {
		clientConn, serverConn := net.Pipe()
		sess := &Session{
			Conn:         serverConn,
			Peer:         "pipe",
			ChannelType:  chType,
			Keys:         keys,
			WriteTimeout: time.Second,
		}
		done := make(chan error, 1)
		go func() {
			_, err := r.Dispatch(sess, Packet{Kind: KindCmd, ID: dnfpb.CmdLogin})
			done <- err
		}()
		_ = clientConn.SetDeadline(time.Now().Add(2 * time.Second))
		k, id, ct, _, err := readServerFrameFrom(clientConn)
		if err != nil {
			_ = clientConn.Close()
			_ = serverConn.Close()
			t.Fatalf("chType=%d read ACK 1: %v", chType, err)
		}
		if dErr := <-done; dErr != nil {
			_ = clientConn.Close()
			_ = serverConn.Close()
			t.Fatalf("chType=%d dispatch: %v", chType, dErr)
		}
		_ = clientConn.Close()
		_ = serverConn.Close()
		if k != KindCmd || id != dnfpb.CmdLogin {
			t.Fatalf("chType=%d unexpected frame kind=%d id=%d", chType, k, id)
		}
		ck, err := wire.CipherKeys(keys)
		if err != nil {
			t.Fatalf("CipherKeys: %v", err)
		}
		plain, err := wire.DecryptPayload(ck, id, ct)
		if err != nil || len(plain) < 40 {
			t.Fatalf("chType=%d decrypt ACK 1 failed: len=%d err=%v", chType, len(plain), err)
		}
		if plain[0] != 1 || plain[1] != 30 || plain[3] != chType || binary.LittleEndian.Uint32(plain[5:9]) != 1700000000 {
			t.Fatalf("chType=%d unexpected ACK 1 payload: %x", chType, plain[:12])
		}
	}
}
