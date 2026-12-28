package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/dnfpb"
	"dfolan/internal/game/protocol"
	"dfolan/internal/game/wire"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

// Run exactly the real wireprobe main, not a replacement router. The
// subprocess is used so flag registration and server lifetime are isolated.
func TestAuctionPilotGatewayProcess(t *testing.T) {
	if os.Getenv("DFOLAN_AUCTION_GATEWAY_CHILD") != "1" {
		t.Skip("wireprobe subprocess entry")
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{os.Args[0]}, os.Args[i+1:]...)
			flag.CommandLine = flag.NewFlagSet("wireprobe", flag.ExitOnError)
			main()
			return
		}
	}
	t.Fatal("wireprobe subprocess missing runner arguments")
}

type auctionGatewayProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
	addr string
}

func (p *auctionGatewayProcess) stop() {
	select {
	case <-p.done:
	default:
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

func startAuctionGateway(t *testing.T, cfgRoot, dir, dbPath string) *auctionGatewayProcess {
	t.Helper()
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	storeConfig := filepath.Join(dir, "storage.json")
	b, err := json.Marshal(storage.Config{DBPath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storeConfig, b, 0600); err != nil {
		t.Fatal(err)
	}
	cfg := func(name string) string { return filepath.Join(cfgRoot, "configs", name) }
	args := []string{
		"-game-listen", "127.0.0.1:0", "-output", dir, "-town-auction-pilot", "-dynamic-keys=true",
		"-account", "auction-local", "-require-account", "-character-storage", storeConfig,
		"-roster-v224", "-character-catalog", cfg("us100/characters.generated.json"),
		"-character-rules", cfg("character-probe.json"), "-select-probe-config", cfg("select-world-probe.json"),
		"-entry-basic-probe", "-town-catalog", cfg("us100/town.generated.json"),
		"-town-entry-probe", cfg("town-entry-probe.json"), "-world-catalog", cfg("us100/world.generated.json"),
		"-world-rules", cfg("world-probe.json"), "-dungeon-catalog", cfg("us100/dungeons.generated.json"),
		"-progression-catalog", cfg("us100/progression.generated.json"), "-progression-rules", cfg("us100/rules.experience.json"),
		"-loot-catalog", cfg("us100/loot.generated.json"), "-loot-rules", cfg("us100/rules.drop.json"),
		"-bag-rules", cfg("us100/rules.bag.json"), "-card-rules", cfg("us100/rules.cards.json"),
	}
	bin := os.Getenv("DFOLAN_AUCTION_GATEWAY_BINARY")
	runHelper := bin == ""
	if runHelper {
		bin, err = os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		args = append([]string{"-test.run=^TestAuctionPilotGatewayProcess$", "--"}, args...)
	}
	cmd := exec.Command(bin, args...)
	if runHelper {
		cmd.Env = append(os.Environ(), "DFOLAN_AUCTION_GATEWAY_CHILD=1")
	}
	cmd.Dir = cfgRoot
	logPath := filepath.Join(dir, "gateway.log")
	log, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &auctionGatewayProcess{cmd: cmd, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		p.stop()
		if !t.Failed() {
			return
		}
		for _, name := range []string{"gateway.log", "events.jsonl"} {
			data, _ := os.ReadFile(filepath.Join(dir, name))
			if len(data) > 4800 {
				data = data[len(data)-4800:]
			}
			t.Logf("%s %s:\n%s", filepath.Base(dir), name, data)
		}
	})
	readyPath := filepath.Join(dir, "ready.json")
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(readyPath)
		var ready struct {
			Address string `json:"address"`
			PID     int    `json:"pid"`
			Pilot   bool   `json:"town_auction_pilot"`
		}
		if json.Unmarshal(data, &ready) == nil {
			host, _, err := net.SplitHostPort(ready.Address)
			if err != nil || host != "127.0.0.1" || ready.PID != cmd.Process.Pid || !ready.Pilot {
				t.Fatalf("unexpected isolated gateway readiness: %+v", ready)
			}
			p.addr = ready.Address
			t.Logf("isolated wireprobe PID %d ready on %s", ready.PID, ready.Address)
			return p
		}
		select {
		case <-p.done:
			t.Fatal("isolated gateway exited before readiness")
		case <-time.After(30 * time.Millisecond):
		}
	}
	t.Fatal("timed out waiting for isolated gateway readiness")
	return nil
}

type auctionTCPPeer struct {
	conn net.Conn
	keys []byte
	seq  uint16
}

func (p *auctionTCPPeer) read(t *testing.T) (byte, uint16, []byte) {
	t.Helper()
	if err := p.conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	h := make([]byte, wire.ServerHeaderSize)
	if _, err := io.ReadFull(p.conn, h); err != nil {
		t.Fatal(err)
	}
	n := binary.LittleEndian.Uint32(h[3:])
	if n < wire.ServerHeaderSize || n > 2<<20 {
		t.Fatalf("server frame length %d out of bounds", n)
	}
	raw := append(h, make([]byte, int(n)-len(h))...)
	if _, err := io.ReadFull(p.conn, raw[wire.ServerHeaderSize:]); err != nil {
		t.Fatal(err)
	}
	if err := wire.ValidateServer(raw); err != nil {
		t.Fatal(err)
	}
	id := binary.LittleEndian.Uint16(h[1:])
	if p.keys == nil { // the ChannelInfo banner has its own codec
		return h[0], id, raw
	}
	plain, err := wire.DecryptPayload(p.keys, id, raw[wire.ServerHeaderSize:])
	if err != nil {
		t.Fatalf("server %d:%d decryption: %v", h[0], id, err)
	}
	return h[0], id, plain
}

func (p *auctionTCPPeer) write(t *testing.T, raw []byte) {
	t.Helper()
	if err := p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, err := p.conn.Write(raw); n != len(raw) || err != nil {
		t.Fatalf("client write %d/%d bytes: %v", n, len(raw), err)
	}
}

func (p *auctionTCPPeer) send(t *testing.T, id uint16, body []byte) []byte {
	t.Helper()
	p.seq++
	raw, err := wire.BuildClientFrame(p.keys, 1, id, p.seq, body)
	if err != nil {
		t.Fatal(err)
	}
	p.write(t, raw)
	return raw
}

func (p *auctionTCPPeer) expect(t *testing.T, kind byte, id uint16) []byte {
	t.Helper()
	for i := 0; i < 150; i++ {
		k, j, body := p.read(t)
		if k == kind && j == id {
			return body
		}
	}
	t.Fatalf("did not receive server frame %d:%d", kind, id)
	return nil
}

func (p *auctionTCPPeer) ack(t *testing.T, id uint16, success bool) []byte {
	t.Helper()
	body := p.expect(t, 1, id)
	if len(body) == 0 || (body[0] == 1) != success {
		t.Fatalf("ACK %d success=%v, payload=%x", id, success, body)
	}
	return body
}

func connectAuctionTCPPeer(t *testing.T, addr string, slot uint32) *auctionTCPPeer {
	t.Helper()
	conn, err := net.DialTimeout("tcp4", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	p := &auctionTCPPeer{conn: conn}
	k, id, raw := p.read(t)
	if k != 0 || id != dnfpb.NotiChannelInfo {
		t.Fatalf("unexpected banner %d:%d", k, id)
	}
	data, err := wire.DecodeChannelInfoBanner(raw)
	if err != nil {
		t.Fatal(err)
	}
	info, err := dnfpb.DecodeChannelInfoPB(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := wire.ValidateSessionKeys(info.Keys); err != nil {
		t.Fatal(err)
	}
	p.keys, err = wire.CipherKeys(info.Keys)
	if err != nil {
		t.Fatal(err)
	}
	p.send(t, dnfpb.CmdPrecheck, nil)
	p.ack(t, dnfpb.CmdPrecheck, true)
	p.send(t, dnfpb.CmdLogin, nil)
	p.ack(t, dnfpb.CmdLogin, true)
	selectRole := make([]byte, 16)
	binary.LittleEndian.PutUint32(selectRole, slot)
	p.send(t, 4, selectRole)
	p.ack(t, 4, true)
	// Entry inventory leaves the gateway before NOTI 183 and the auction's NOTI14 deltas.
	p.expect(t, 0, 13)
	auctionState := p.expect(t, 0, protocol.NotiAuctionState)
	if len(auctionState) < 1 || auctionState[0] != protocol.AuctionHallOpenSilent {
		t.Fatalf("entry NOTI 183 state = %x, want %d", auctionState, protocol.AuctionHallOpenSilent)
	}
	return p
}

func auctionTCPBagHasRow(t *testing.T, body []byte, slot uint16, item, amount uint32) {
	t.Helper()
	if len(body) < 3 || body[0] != 0 {
		t.Fatalf("malformed auction inventory update: %x", body)
	}
	count := int(binary.LittleEndian.Uint16(body[1:]))
	if count == 0 || len(body) < 3+count*0xb1 {
		t.Fatalf("malformed auction inventory update count=%d len=%d", count, len(body))
	}
	for i := 0; i < count; i++ {
		got := body[3+i*0xb1:]
		if binary.LittleEndian.Uint16(got) == slot &&
			binary.LittleEndian.Uint32(got[2:]) == item &&
			binary.LittleEndian.Uint32(got[6:]) == amount {
			return
		}
	}
	t.Fatalf("auction inventory update (%d rows) missing slot [%d,%d,%d]", count, slot, item, amount)
}

func auctionFixtureReceive(ids ...uint64) []byte {
	p := binary.LittleEndian.AppendUint32(nil, uint32(len(ids)))
	for _, id := range ids {
		p = binary.LittleEndian.AppendUint64(p, id)
	}
	return p
}

func auctionFixtureStateChange(mode uint16, ids ...uint64) []byte {
	p := binary.LittleEndian.AppendUint32(nil, uint32(len(ids)))
	for _, id := range ids {
		p = binary.LittleEndian.AppendUint64(p, id)
	}
	return binary.LittleEndian.AppendUint16(p, mode)
}

func auctionTCPBagRow(t *testing.T, body []byte, slot uint16, item, amount uint32) {
	t.Helper()
	if len(body) < 3+0xb1 || body[0] != 0 || binary.LittleEndian.Uint16(body[1:]) != 1 {
		t.Fatalf("malformed auction inventory update: %x", body)
	}
	if got := body[3:]; binary.LittleEndian.Uint16(got) != slot ||
		binary.LittleEndian.Uint32(got[2:]) != item || binary.LittleEndian.Uint32(got[6:]) != amount {
		t.Fatalf("auction inventory slot wanted [%d,%d,%d], received %x", slot, item, amount, got[:10])
	}
}

func (p *auctionTCPPeer) mailbox(t *testing.T) []protocol.AuctionMailboxAttachment {
	t.Helper()
	p.send(t, protocol.CmdAuctionMailboxOpen, nil)
	body := p.expect(t, 0, protocol.NotiAuctionMailbox)
	p.ack(t, protocol.CmdAuctionMailboxOpen, true)
	if len(body) < 6 || body[1] != 0 || body[0] > 64 {
		t.Fatalf("unexpected mailbox header: %x", body)
	}
	rows := make([]protocol.AuctionMailboxAttachment, 0, body[0])
	rest := body[2:]
	for i := 0; i < int(body[0]); i++ {
		if len(rest) < 12 {
			t.Fatal("short mailbox row")
		}
		id := binary.LittleEndian.Uint64(rest)
		a := uint64(binary.LittleEndian.Uint32(rest[8:]))
		if a > uint64(len(rest)-12) {
			t.Fatal("mailbox sender name outside payload")
		}
		rest = rest[12+a:]
		const layoutAfterName = 4 + 4 + 1 + 4 + 11 + 0xb1 + 4 + 8 + 1
		if len(rest) < layoutAfterName {
			t.Fatal("short mailbox attachment")
		}
		gold := binary.LittleEndian.Uint32(rest)
		item := binary.LittleEndian.Uint32(rest[4:])
		qty := binary.LittleEndian.Uint32(rest[9:])
		if id == 0 || binary.LittleEndian.Uint32(rest[26:]) != item || binary.LittleEndian.Uint32(rest[30:]) != qty {
			t.Fatal("mailbox attachment header differs from its inventory row")
		}
		rows = append(rows, protocol.AuctionMailboxAttachment{ID: id, Template: item, Count: qty, Gold: gold})
		rest = rest[layoutAfterName:]
	}
	return rows
}

func seedAuctionGatewayTCP(t *testing.T, cfgRoot, dbPath string) (storage.Config, int64, [2]storage.Character) {
	t.Helper()
	ctx := context.Background()
	cfg := storage.Config{DBPath: dbPath, SkipSeed: true}
	db, err := storage.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	professions, err := catalog.LoadCharacters(filepath.Join(cfgRoot, "configs", "us100", "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	prof := professions.Professions[0]
	state, err := json.Marshal(character.State{Level: 20, Attributes: prof.InitialAttributes, SourcePath: prof.Path, SourceSHA256: prof.RawSHA256})
	if err != nil {
		t.Fatal(err)
	}
	account := auctionFixtureAccount(t, db, "auction-local")
	var actors [2]storage.Character
	for i, bag := range []inventory.Bag{
		{Gold: 5, Items: []inventory.BagItem{{Slot: 121, Template: 3166, Amount: 20}}},
		{Gold: 500},
	} {
		bag.Version = "ordinary-bag-v1"
		raw, err := inventory.SaveBag(state, bag)
		if err != nil {
			t.Fatal(err)
		}
		actors[i], err = db.CreateCharacter(ctx, storage.Character{
			AccountID: account, Name: fmt.Sprintf("Auction%d", i), Profession: 0, ConfigVersion: professions.Source.Checksum, State: raw,
		}, 20)
		if err != nil {
			t.Fatal(err)
		}
	}
	return cfg, account, actors
}

func TestAuctionPilotGatewayTCP(t *testing.T) {
	ctx := context.Background()
	cfgRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "town-test.db")
	cfg, account, actors := seedAuctionGatewayTCP(t, cfgRoot, dbPath)
	first := startAuctionGateway(t, cfgRoot, filepath.Join(dir, "first"), dbPath)
	seller := connectAuctionTCPPeer(t, first.addr, 0)
	list := seller.send(t, 183, auctionFixtureList(3166, 20, 10))
	seller.ack(t, 183, true)
	auctionTCPBagRow(t, seller.expect(t, 0, 14), 121, 0xffffffff, 0)
	seller.write(t, list)
	seller.ack(t, 183, false)
	seller.send(t, 188, nil)
	own := seller.ack(t, 188, true)
	if len(own) < 3+protocol.AuctionRowSize || own[2] != 1 {
		t.Fatalf("expected one seller row: %x", own)
	}
	id := binary.LittleEndian.Uint64(own[3:])
	_ = seller.conn.Close()

	buyer := connectAuctionTCPPeer(t, first.addr, 1)
	buyer.send(t, 186, auctionFixtureSearch(3166))
	rows := buyer.ack(t, 186, true)
	if len(rows) < 7+protocol.AuctionRowSize || binary.LittleEndian.Uint16(rows[5:]) != 1 ||
		binary.LittleEndian.Uint64(rows[7:]) != id || binary.LittleEndian.Uint32(rows[7+0x10:]) != 200 {
		t.Fatalf("unexpected search result: %x", rows)
	}
	buyer.send(t, 334, auctionFixtureBuy(70, 7, id, 3166))
	buyer.ack(t, 334, true)
	auctionTCPBagRow(t, buyer.expect(t, 0, 14), 0, 0, 430)
	buyer.send(t, 1901, []byte{1, 10, 0, 0, 0})
	if ack := buyer.ack(t, 1901, false); len(ack) < 3 || !bytes.Equal(ack[:3], []byte{0, 19, 0}) {
		t.Fatalf("raid no-instance response: %x", ack)
	}
	_ = buyer.conn.Close()
	first.stop()

	// The second process has new keys and no in-memory state from the trade.
	// Both deliveries and remaining escrow must come from the same disk DB.
	second := startAuctionGateway(t, cfgRoot, filepath.Join(dir, "reopened"), dbPath)
	buyer = connectAuctionTCPPeer(t, second.addr, 1)
	bm := buyer.mailbox(t)
	if len(bm) != 1 || bm[0].Template != 3166 || bm[0].Count != 7 || bm[0].Gold != 0 {
		t.Fatalf("buyer attachment mismatch: %+v", bm)
	}
	// Mark read via CMD 134 mode=2 must NOT collect or delete the auction delivery.
	buyer.send(t, protocol.CmdMailboxStateChange, auctionFixtureStateChange(protocol.MailStateRead, bm[0].ID))
	buyer.ack(t, protocol.CmdMailboxStateChange, true)
	if still := buyer.mailbox(t); len(still) != 1 || still[0].ID != bm[0].ID {
		t.Fatalf("mark-read unexpectedly removed buyer attachment: %+v", still)
	}
	// Receive via verified US100 CMD 95, replay idempotently, then post-receive delete via CMD 134 mode=0.
	request := auctionFixtureReceive(bm[0].ID)
	buyer.send(t, protocol.CmdMailboxReceive, request)
	auctionTCPBagHasRow(t, buyer.expect(t, 0, 14), 121, 3166, 7)
	buyer.ack(t, protocol.CmdMailboxReceive, true)
	buyer.send(t, protocol.CmdMailboxReceive, request)
	buyer.ack(t, protocol.CmdMailboxReceive, true)
	buyer.send(t, protocol.CmdMailboxStateChange, auctionFixtureStateChange(protocol.MailStateDelete, bm[0].ID))
	buyer.ack(t, protocol.CmdMailboxStateChange, true)
	if m := buyer.mailbox(t); len(m) != 0 {
		t.Fatalf("claimed buyer attachments still visible: %+v", m)
	}
	_ = buyer.conn.Close()

	seller = connectAuctionTCPPeer(t, second.addr, 0)
	seller.send(t, 188, nil)
	r := seller.ack(t, 188, true)
	if len(r) < 3+protocol.AuctionRowSize || r[2] != 1 ||
		binary.LittleEndian.Uint32(r[3+0x08:]) != 0xffffffff ||
		binary.LittleEndian.Uint32(r[3+0x0c:]) != 130 ||
		r[3+0x1d] == 0 ||
		binary.LittleEndian.Uint32(r[3+0x20:]) != 3166 ||
		binary.LittleEndian.Uint32(r[3+0x108:]) != 13 {
		t.Fatalf("partial purchase did not leave 13 in native SellerRow: %x", r)
	}
	seller.send(t, 184, binary.LittleEndian.AppendUint64(nil, id))
	seller.ack(t, 184, true)
	sm := seller.mailbox(t)
	if len(sm) != 2 || sm[0].Gold != 70 || sm[0].Template != 0 || sm[1].Count != 13 || sm[1].Template != 3166 {
		t.Fatalf("seller attachments mismatch: %+v", sm)
	}
	seller.send(t, protocol.CmdMailboxReceive, auctionFixtureReceive(sm[0].ID, sm[1].ID))
	seller.ack(t, protocol.CmdMailboxReceive, true)
	seller.send(t, protocol.CmdMailboxStateChange, auctionFixtureStateChange(protocol.MailStateDelete, sm[0].ID, sm[1].ID))
	seller.ack(t, protocol.CmdMailboxStateChange, true)
	if m := seller.mailbox(t); len(m) != 0 {
		t.Fatalf("claimed seller attachments still visible: %+v", m)
	}
	_ = seller.conn.Close()
	second.stop()

	db, err := storage.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i, want := range [2][2]uint32{{75, 13}, {430, 7}} {
		role, err := db.LiveCharacter(account, actors[i].ID)
		if err != nil {
			t.Fatal(err)
		}
		b, err := inventory.ReadBag(role.State)
		if err != nil || b.Gold != want[0] || len(b.Items) != 1 || b.Items[0].Template != 3166 || b.Items[0].Amount != want[1] {
			t.Fatalf("committed role %d bag=%+v err=%v", i, b, err)
		}
		offers, err := db.TownAuctionOffers(ctx, account, role.ID, true, nil)
		if err != nil || len(offers) != 0 {
			t.Fatalf("closed offer still present: %+v err=%v", offers, err)
		}
	}
	t.Log("confirmed final disk balances: seller 75 gold + 13 materials; buyer 430 gold + 7 materials")
}
