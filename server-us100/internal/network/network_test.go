package network

import (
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
		if err != nil || len(p2) < 4 || binary.LittleEndian.Uint32(p2[:4]) != 0 {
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

	snap := srv.Metrics().Snapshot()
	if snap.ConnectionsTotal != 2 || snap.FramesIn < 6 || snap.FramesOut < 8 {
		t.Fatalf("unexpected metrics snapshot: %+v", snap)
	}
	cancel()
	wg.Wait()
}
