package main

import (
	"context"
	"dfolan/internal/game/dnfpb"
	"dfolan/internal/game/wire"
	"dfolan/internal/network"
	"dfolan/internal/network/nudp"
	"dfolan/internal/network/webauth"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestRefactoredUS100NetworkCoreIntegration(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Verify TCP core dynamic CSPRNG handshake without legacy .bin fixtures.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("tcp listen: %v", err)
	}
	defer ln.Close()

	srv := network.NewServer(network.ServerConfig{
		ServerID:    1,
		ChannelID:   1,
		ChannelName: "LAN Local",
		DynamicKeys: true,
	})
	go srv.ServeAcceptLoop(ctx, ln)

	conn, err := net.DialTimeout("tcp4", ln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatalf("tcp dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	readSrv := func() (byte, uint16, []byte) {
		hdr := make([]byte, wire.ServerHeaderSize)
		if _, err := io.ReadFull(conn, hdr); err != nil {
			t.Fatalf("read server header: %v", err)
		}
		total := int(binary.LittleEndian.Uint32(hdr[3:7]))
		raw := make([]byte, total)
		copy(raw, hdr)
		if _, err := io.ReadFull(conn, raw[wire.ServerHeaderSize:]); err != nil {
			t.Fatalf("read server body: %v", err)
		}
		if err := wire.ValidateServer(raw); err != nil {
			t.Fatalf("ValidateServer: %v", err)
		}
		return raw[0], binary.LittleEndian.Uint16(raw[1:3]), raw
	}

	kind, id, bannerRaw := readSrv()
	if kind != network.KindNoti || id != dnfpb.NotiChannelInfo {
		t.Fatalf("expected NOTI 1 banner, got kind=%d id=%d", kind, id)
	}
	pbBytes, err := wire.DecodeChannelInfoBanner(bannerRaw)
	if err != nil {
		t.Fatalf("DecodeChannelInfoBanner: %v", err)
	}
	chInfo, err := dnfpb.DecodeChannelInfoPB(pbBytes)
	if err != nil {
		t.Fatalf("DecodeChannelInfoPB: %v", err)
	}
	if err := wire.ValidateSessionKeys(chInfo.Keys); err != nil {
		t.Fatalf("ValidateSessionKeys: %v", err)
	}

	// Send CMD 1554 and CMD 1 using session CSPRNG keys.
	c1554, err := wire.BuildClientFrame(chInfo.Keys, network.KindCmd, dnfpb.CmdPrecheck, 1, nil)
	if err != nil {
		t.Fatalf("BuildClientFrame 1554: %v", err)
	}
	if _, err := conn.Write(c1554); err != nil {
		t.Fatalf("write CMD 1554: %v", err)
	}
	k2, id2, r2 := readSrv()
	if k2 != network.KindCmd || id2 != dnfpb.CmdPrecheck {
		t.Fatalf("expected ACK 1554, got kind=%d id=%d", k2, id2)
	}
	ck, _ := wire.CipherKeys(chInfo.Keys)
	p2, err := wire.DecryptPayload(ck, id2, r2[wire.ServerHeaderSize:])
	if err != nil || len(p2) < 4 || p2[0] != 1 || binary.LittleEndian.Uint32(p2[:4]) != 1 {
		t.Fatalf("invalid ACK 1554 payload: %x err=%v", p2, err)
	}

	c1, err := wire.BuildClientFrame(chInfo.Keys, network.KindCmd, dnfpb.CmdLogin, 2, nil)
	if err != nil {
		t.Fatalf("BuildClientFrame 1: %v", err)
	}
	if _, err := conn.Write(c1); err != nil {
		t.Fatalf("write CMD 1: %v", err)
	}
	k3, id3, r3 := readSrv()
	if k3 != network.KindCmd || id3 != dnfpb.CmdLogin {
		t.Fatalf("expected ACK 1, got kind=%d id=%d", k3, id3)
	}
	p3, err := wire.DecryptPayload(ck, id3, r3[wire.ServerHeaderSize:])
	if err != nil || len(p3) < 40 || p3[0] != 1 {
		t.Fatalf("invalid ACK 1 payload: len=%d err=%v", len(p3), err)
	}

	// 2. Verify NUDP subsystem binds & processes pings cleanly.
	relay, udpAddr, err := nudp.ListenAndStart(ctx, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("nudp ListenAndStart: %v", err)
	}
	rUDP, _ := net.ResolveUDPAddr("udp4", udpAddr)
	uc, err := net.DialUDP("udp4", nil, rUDP)
	if err != nil {
		t.Fatalf("udp dial: %v", err)
	}
	defer uc.Close()
	_ = uc.SetDeadline(time.Now().Add(2 * time.Second))
	ping, _ := nudp.Frame{Type: nudp.TypePing, PeerID: 7, Seq: 1}.MarshalBinary()
	if _, err := uc.Write(ping); err != nil {
		t.Fatalf("udp write: %v", err)
	}
	buf := make([]byte, nudp.MaxDatagramSize)
	n, err := uc.Read(buf)
	if err != nil {
		t.Fatalf("udp read: %v", err)
	}
	if pong, err := nudp.Deserialize(buf[:n]); err != nil || pong.Type != nudp.TypeAck || pong.PeerID != 7 || pong.Ack != 1 {
		t.Fatalf("unexpected udp pong: %+v err=%v", pong, err)
	}
	// On Windows the reader can observe the datagram before WriteTo returns
	// to the relay and it increments AcksSent. Check eventual accounting.
	for until := time.Now().Add(time.Second); relay.Stats().AcksSent == 0; {
		if !time.Now().Before(until) {
			t.Fatalf("UDP acknowledgement not counted: %+v", relay.Stats())
		}
		time.Sleep(time.Millisecond)
	}

	// 3. Verify HTTP/RSA WebAuth /GetPCSessionKey.php issues valid keys.
	waSrv, waAddr, err := webauth.ListenAndStart(ctx, "127.0.0.1:0", nil)
	if err != nil {
		t.Fatalf("webauth ListenAndStart: %v", err)
	}
	resp, err := http.Get("http://" + waAddr + "/GetPCSessionKey.php?account=integration")
	if err != nil {
		t.Fatalf("HTTP GetPCSessionKey.php: %v", err)
	}
	defer resp.Body.Close()
	var issued webauth.IssuedSession
	if err := json.NewDecoder(resp.Body).Decode(&issued); err != nil {
		t.Fatalf("decode webauth JSON: %v", err)
	}
	encBytes, _ := base64.StdEncoding.DecodeString(issued.SessionKey)
	waKeys, err := waSrv.KeyPair().DecryptPKCS1v15Chunked(encBytes)
	if err != nil {
		t.Fatalf("RSA decrypt: %v", err)
	}
	if err := wire.ValidateSessionKeys(waKeys); err != nil {
		t.Fatalf("webauth session keys invalid: %v", err)
	}
}

func TestBuildPrecheckAckMatchesStaticFixture(t *testing.T) {
	ack := network.BuildPrecheckAck()
	if len(ack) < 4 || ack[0] != 1 {
		t.Fatalf("BuildPrecheckAck byte 0 = %v, want 1", ack)
	}
	raw, err := os.ReadFile("../../runtime/precheck_ok.bin")
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatalf("read precheck_ok.bin: %v", err)
	}
	if err := wire.ValidateServer(raw); err != nil {
		t.Fatalf("ValidateServer(precheck_ok.bin): %v", err)
	}
	staticKey := make([]byte, wire.SessionKeyBytes)
	for i := range staticKey {
		staticKey[i] = byte(i%127 + 1)
	}
	plain, err := wire.DecryptPayload(staticKey, dnfpb.CmdPrecheck, raw[wire.ServerHeaderSize:])
	if err != nil {
		t.Fatalf("decrypt precheck_ok.bin: %v", err)
	}
	if len(plain) == 0 || ack[0] != plain[0] {
		t.Fatalf("BuildPrecheckAck byte 0 (%d) != precheck_ok.bin byte 0 (%x)", ack[0], plain)
	}
}
