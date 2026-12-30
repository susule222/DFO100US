package channelrefresh

import (
	"bytes"
	"compress/zlib"
	"crypto/aes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestCurrentNativeDirectoryFixture(t *testing.T) {
	c, e := Load("../../configs/channel.local31.json")
	if e != nil {
		t.Fatal(e)
	}
	p, e := c.Directory("127.0.0.1:12345")
	if e != nil {
		t.Fatal(e)
	}
	f, e := os.ReadFile("../game/protocol/testdata/native_channel_directory31.json")
	if e != nil {
		t.Fatal(e)
	}
	var r struct {
		Payload string `json:"payload_hex"`
	}
	if e = json.Unmarshal(f, &r); e != nil {
		t.Fatal(e)
	}
	if hex.EncodeToString(p) != r.Payload {
		t.Fatal("current reader layout mismatch")
	}
}

func TestDirectoryNumberMatchesSourceChannel(t *testing.T) {
	c, err := Load("../../configs/channel.local31.json")
	if err != nil {
		t.Fatal(err)
	}
	// Native Cain enum0 is mapped to script server1 by144d989a9.
	if c.ServerKey != "first" || c.ServerID != 1 {
		t.Fatal("Cain source-server mapping drifted")
	}
	b, err := os.ReadFile("../game/protocol/testdata/native_channel_numbers31.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name string
		ID   uint32 `json:"channel_id"`
	}
	if err = json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint32{1, 23} {
		c.Channels[0].ID = id
		p, err := c.Directory("127.0.0.1:12345")
		if err != nil {
			t.Fatal(err)
		}
		name := string(bytes.TrimRight(p[28:48], "\x00"))
		matched := false
		for _, native := range cases {
			if native.Name == name && native.ID == id {
				matched = true
			}
		}
		if !matched {
			t.Fatal("directory name no longer extracts source channel", name, id)
		}
	}
}

func TestCurrentClientHasEligibleAutoEntryChannel(t *testing.T) {
	c, err := Load("../../configs/channel.local34.json")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../game/protocol/testdata/native_channel_eligibility34.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Kind     uint32
		Eligible bool
	}
	if err = json.Unmarshal(b, &rows); err != nil {
		t.Fatal(err)
	}
	eligible := map[uint32]bool{}
	for _, r := range rows {
		eligible[r.Kind] = r.Eligible
	}
	count := 0
	for _, ch := range c.Channels {
		if eligible[ch.Type] {
			count++
			if ch.ID != 10 || ch.Area != "[granfloris]" || ch.SourceValues[0] != 5 {
				t.Fatal("source channel identity/rules changed")
			}
		}
	}
	if count != 1 {
		t.Fatal("missing unambiguous current auto-entry channel", count)
	}
	p, err := c.Directory("127.0.0.2:12345")
	if err != nil || !bytes.Contains(p, []byte("127.0.0.2")) {
		t.Fatal("auto-entry endpoint missing", err)
	}
}
func TestNativeChannelHandshakeAndDeadline(t *testing.T) {
	c, e := Load("../../configs/channel.local28.json")
	if e != nil {
		t.Fatal(e)
	}
	d, _ := c.Directory("127.0.0.1:12345")
	server, client := net.Pipe()
	defer client.Close()
	done := make(chan error, 1)
	go func() { defer server.Close(); done <- handle(server, c.Script(), d) }()
	client.SetDeadline(time.Now().Add(2 * time.Second))
	send := func(id byte, p []byte) {
		t.Helper()
		b := frame(id, p)
		b[0] = 0
		if _, e = client.Write(b); e != nil {
			t.Fatal(e)
		}
	}
	recv := func(id byte) []byte {
		t.Helper()
		h := make([]byte, 11)
		if _, e = io.ReadFull(client, h); e != nil {
			t.Fatal(e)
		}
		if h[1] != id || h[10] != 1 {
			t.Fatal("wrong channel stage")
		}
		n := binary.LittleEndian.Uint32(h[2:])
		if n < 11 || n > 131083 {
			t.Fatal("bad frame length")
		}
		b := make([]byte, int(n)-11)
		if _, e = io.ReadFull(client, b); e != nil {
			t.Fatal(e)
		}
		return b
	}
	send(11, bytes.Repeat([]byte{'0'}, 32))
	ack := recv(12)
	if len(ack) != 36 {
		t.Fatal("bad key reply")
	}
	decode := func(b []byte) []byte {
		t.Helper()
		z, e := zlib.NewReader(bytes.NewReader(b))
		if e != nil {
			t.Fatal(e)
		}
		p, e := io.ReadAll(z)
		z.Close()
		if e != nil {
			t.Fatal(e)
		}
		a, _ := aes.NewCipher(ack[4:20])
		for i := 0; i < len(p); i += 16 {
			a.Decrypt(p[i:], p[i:])
		}
		return bytes.TrimRight(p, "\x00")
	}
	send(9, nil)
	if !bytes.Equal(decode(recv(10)), c.Script()) {
		t.Fatal("script did not survive transport")
	}
	send(1, nil)
	if !bytes.Equal(decode(recv(3)), bytes.TrimRight(d, "\x00")) {
		t.Fatal("directory did not survive transport")
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}

func TestDirectoryWithDistinctEndpoints(t *testing.T) {
	c, err := Load("../../configs/us100/channel.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Channels) < 2 {
		t.Fatalf("expected multiple US100 channels, got %d", len(c.Channels))
	}
	endpoints := map[uint32]string{}
	var normalCount, dmarketCount, specialCount, raidCount, pvpCount, freePvpCount int
	for i, ch := range c.Channels {
		switch {
		case ch.Type == 22:
			normalCount++
		case ch.Type == 70 && ch.Area == "[AvatarMarket]":
			dmarketCount++
		case ch.Type == 63 && ch.Area == "[oculus]",
			ch.Type == 72 && ch.Area == "[MTRangeOfExile]",
			ch.Type == 73 && ch.Area == "[black_purgatory]",
			ch.Type == 80 && ch.Area == "[noblesse_code]":
			specialCount++
		case ch.Type == 50 && ch.Area == "[Prey_sainthorn]",
			ch.Type == 67 && ch.Area == "[none]",
			ch.Type == 76 && ch.Area == "[none]",
			ch.Type == 82 && ch.Area == "[none]":
			raidCount++
		case ch.Type == 8 && ch.Area == "[none]":
			pvpCount++
		case ch.Type == 13 && ch.Area == "[none]":
			freePvpCount++
		default:
			t.Fatalf("US100 channel %d (%s) has unexpected Type %d Area %q", ch.ID, ch.Name, ch.Type, ch.Area)
		}
		endpoints[ch.ID] = net.JoinHostPort("127.0.0.2", strconv.Itoa(2000+i))
	}
	if normalCount == 0 || dmarketCount == 0 || specialCount == 0 || raidCount == 0 || pvpCount == 0 || freePvpCount == 0 {
		t.Fatalf("expected normal, dmarket, special, raid, pvp, and freepvp channels, got normal=%d dmarket=%d special=%d raid=%d pvp=%d freepvp=%d", normalCount, dmarketCount, specialCount, raidCount, pvpCount, freePvpCount)
	}
	d, err := c.DirectoryWithEndpoints(endpoints, "127.0.0.2:19999")
	if err != nil {
		t.Fatal(err)
	}
	if got := binary.LittleEndian.Uint32(d[24:28]); int(got) != len(c.Channels) {
		t.Fatalf("channel count mismatch: got %d want %d", got, len(c.Channels))
	}
	for i, ch := range c.Channels {
		off := 28 + i*48
		ip := string(bytes.TrimRight(d[off+28:off+44], "\x00"))
		port := binary.LittleEndian.Uint32(d[off+44 : off+48])
		wantPort := uint32(2000 + i)
		if ip != "127.0.0.2" || port != wantPort {
			t.Fatalf("channel %d endpoint got %s:%d want 127.0.0.2:%d", ch.ID, ip, port, wantPort)
		}
	}
	// Deduplicated [dungeon] blocks: [granfloris] appears twice in Channels but once in Script.
	script := c.Script()
	if n := bytes.Count(script, []byte("`[granfloris]` `格兰之森`")); n != 1 {
		t.Fatalf("expected 1 [granfloris] dungeon block, got %d", n)
	}
	for _, want := range []string{"装扮市场 1", "决斗场第6季 1", "自由决斗场 1"} {
		if !bytes.Contains(script, []byte("`"+want+"`")) {
			t.Fatalf("expected special channel %q in script", want)
		}
	}
}

func TestInGameRefreshSkipsScript(t *testing.T) {
	c, err := Load("../../configs/us100/channel.json")
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.Directory("127.0.0.2:12345")
	if err != nil {
		t.Fatal(err)
	}
	server, client := net.Pipe()
	defer client.Close()
	done := make(chan error, 1)
	go func() { defer server.Close(); done <- handle(server, c.Script(), d) }()
	client.SetDeadline(time.Now().Add(2 * time.Second))
	send := func(id byte, p []byte) {
		b := frame(id, p)
		b[0] = 0
		if _, err := client.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	recv := func(id byte) []byte {
		h := make([]byte, 11)
		if _, err := io.ReadFull(client, h); err != nil {
			t.Fatal(err)
		}
		if h[1] != id {
			t.Fatalf("unexpected reply %d, want %d", h[1], id)
		}
		n := binary.LittleEndian.Uint32(h[2:])
		b := make([]byte, int(n)-11)
		if _, err := io.ReadFull(client, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	send(11, bytes.Repeat([]byte{'0'}, 32))
	ack := recv(12)
	// In-game refresh skips cmd 9 and immediately sends cmd 1.
	send(1, nil)
	enc := recv(3)
	z, err := zlib.NewReader(bytes.NewReader(enc))
	if err != nil {
		t.Fatal(err)
	}
	p, err := io.ReadAll(z)
	z.Close()
	if err != nil {
		t.Fatal(err)
	}
	a, _ := aes.NewCipher(ack[4:20])
	for i := 0; i < len(p); i += 16 {
		a.Decrypt(p[i:], p[i:])
	}
	if !bytes.Equal(bytes.TrimRight(p, "\x00"), bytes.TrimRight(d, "\x00")) {
		t.Fatal("in-game directory refresh mismatch")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestLANAndWildcardEndpoints(t *testing.T) {
	c, err := Load("../../configs/us100/channel.json")
	if err != nil {
		t.Fatal(err)
	}
	// Explicit LAN IP must be accepted (no longer restricted to loopback).
	d, err := c.Directory("192.168.1.50:12345")
	if err != nil {
		t.Fatalf("LAN endpoint rejected: %v", err)
	}
	ip := string(bytes.TrimRight(d[28+28:28+44], "\x00"))
	port := binary.LittleEndian.Uint32(d[28+44 : 28+48])
	if ip != "192.168.1.50" || port != 12345 {
		t.Fatalf("got %s:%d, want 192.168.1.50:12345", ip, port)
	}
	// Wildcard 0.0.0.0 must resolve to per-connection advertise host (never emit 0.0.0.0 to clients).
	d2, err := c.DirectoryWithEndpointsForHost(nil, "0.0.0.0:23456", "10.0.0.8")
	if err != nil {
		t.Fatalf("wildcard endpoint failed: %v", err)
	}
	ip2 := string(bytes.TrimRight(d2[28+28:28+44], "\x00"))
	port2 := binary.LittleEndian.Uint32(d2[28+44 : 28+48])
	if ip2 != "10.0.0.8" || port2 != 23456 {
		t.Fatalf("got %s:%d, want 10.0.0.8:23456", ip2, port2)
	}
	// Default fallback for 0.0.0.0 without advertise host is 127.0.0.1.
	d3, err := c.Directory("0.0.0.0:34567")
	if err != nil {
		t.Fatalf("wildcard default fallback failed: %v", err)
	}
	ip3 := string(bytes.TrimRight(d3[28+28:28+44], "\x00"))
	if ip3 != "127.0.0.1" {
		t.Fatalf("got %s, want 127.0.0.1", ip3)
	}
}

func TestArenaChannelSourceValuesLevelRange(t *testing.T) {
	c, err := Load("../../configs/us100/channel.json")
	if err != nil {
		t.Fatal(err)
	}
	wantByID := map[uint32]struct {
		chType uint32
		values []int32
	}{
		71: {chType: 8, values: []int32{0, 0, 29, 0, 1, 1, 110, 0, 0, 0, 0}},
		72: {chType: 13, values: []int32{0, 0, 29, 4, 1, 1, 110, 0, 0, 0, 0}},
	}
	found := 0
	for _, ch := range c.Channels {
		want, ok := wantByID[ch.ID]
		if !ok {
			continue
		}
		found++
		if ch.Type != want.chType {
			t.Fatalf("channel %d type got %d, want %d", ch.ID, ch.Type, want.chType)
		}
		if len(ch.SourceValues) != len(want.values) {
			t.Fatalf("channel %d SourceValues len got %d, want %d", ch.ID, len(ch.SourceValues), len(want.values))
		}
		for i, v := range want.values {
			if ch.SourceValues[i] != v {
				t.Fatalf("channel %d SourceValues[%d] got %d, want %d (full=%v)", ch.ID, i, ch.SourceValues[i], v, ch.SourceValues)
			}
		}
		// DFO_unpacked.exe (0x142ff73c2..0x142ff748d): MinLevel = SourceValues[5], MaxLevel = SourceValues[6].
		if ch.SourceValues[5] != 1 || ch.SourceValues[6] != 110 {
			t.Fatalf("channel %d level range got [%d,%d], want [1,110]", ch.ID, ch.SourceValues[5], ch.SourceValues[6])
		}
	}
	if found != len(wantByID) {
		t.Fatalf("found %d arena channels, want %d", found, len(wantByID))
	}
}

func TestSpecialAndRaidChannelsAndLiveCounts(t *testing.T) {
	c, err := Load("../../configs/us100/channel.json")
	if err != nil {
		t.Fatal(err)
	}
	wantSpecial := map[uint32]uint32{
		90: 70, // Avatar Market
		91: 63, // Oculus
		92: 72, // Mountain of Exile
		93: 73, // Black Purgatory
		94: 80, // Noblesse Code
		81: 50, // Prey Raid
		82: 67, // Siroco Raid
		83: 76, // Ozma Raid
		84: 82, // Bakal Raid
	}
	seen := map[uint32]uint32{}
	for _, ch := range c.Channels {
		seen[ch.ID] = ch.Type
	}
	for id, wantType := range wantSpecial {
		if got, ok := seen[id]; !ok || got != wantType {
			t.Fatalf("channel %d expected type %d, got ok=%v type=%d", id, wantType, ok, got)
		}
	}
	dir, err := c.DirectoryWithEndpointsAndCounts(nil, "127.0.0.1:7000", "127.0.0.1", func(chID uint32) uint32 {
		if chID == 71 {
			return 42
		}
		if chID == 90 {
			return 999 // clamped to MaxUsers
		}
		return 0
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, ch := range c.Channels {
		off := 28 + i*48
		gotUsers := binary.LittleEndian.Uint32(dir[off+24 : off+28])
		switch ch.ID {
		case 71:
			if gotUsers != 42 {
				t.Fatalf("ch 71 live users=%d want 42", gotUsers)
			}
		case 90:
			if gotUsers != c.MaxUsers {
				t.Fatalf("ch 90 users=%d want clamped MaxUsers=%d", gotUsers, c.MaxUsers)
			}
		default:
			if gotUsers != 0 {
				t.Fatalf("ch %d users=%d want 0", ch.ID, gotUsers)
			}
		}
	}
}
