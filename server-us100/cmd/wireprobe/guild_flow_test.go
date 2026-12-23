package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func guildTestString(s string) []byte {
	b := make([]byte, 4+len(s))
	binary.LittleEndian.PutUint32(b[:4], uint32(len(s)))
	copy(b[4:], s)
	return b
}

func newGuildTestSession(t *testing.T, gold uint32, items ...inventory.BagItem) (*worldSession, func()) {
	t.Helper()
	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{
		DBPath:   filepath.Join(t.TempDir(), "guild_test.db"),
		SkipSeed: true,
	})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	if err := st.Migrate(ctx); err != nil {
		st.Close()
		t.Fatalf("storage.Migrate: %v", err)
	}
	accID, err := st.RegisterAccount(ctx, "guildtester", "secret123")
	if err != nil {
		st.Close()
		t.Fatalf("RegisterAccount: %v", err)
	}
	bag := inventory.Bag{Version: "ordinary-bag-v1", Gold: gold, Items: items}
	stateRaw, err := json.Marshal(character.State{Level: 100, Advancement: 1, Awakening: 2})
	if err != nil {
		st.Close()
		t.Fatalf("marshal state: %v", err)
	}
	stateRaw, err = inventory.SaveBag(stateRaw, bag)
	if err != nil {
		st.Close()
		t.Fatalf("SaveBag: %v", err)
	}
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "HeroTester",
		Profession:    0,
		ConfigVersion: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		State:         stateRaw,
	}, 10)
	if err != nil {
		st.Close()
		t.Fatalf("CreateCharacter: %v", err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		st.Close()
		t.Fatalf("LoadBagRules: %v", err)
	}
	charSvc := &character.Service{Store: st}
	lootSvc := &loot.Service{
		Catalog: catalog.LootCatalog{
			Source: pvf.ArchiveSnapshot{Checksum: bagRules.Source},
			Items: map[uint32]catalog.LootItem{
				3037:     {ID: 3037, Kind: "stackable", StackableType: "[material]", StackLimit: 999999},
				10153534: {ID: 10153534, Kind: "stackable", StackableType: "[waste]", StackLimit: 999},
			},
		},
		BagRules: bagRules,
	}
	ws := &worldSession{
		account:    accID,
		role:       role,
		level:      100,
		characters: charSvc,
		loot:       lootSvc,
		channelCtx: [2]byte{1, 1},
	}
	return ws, func() { st.Close() }
}

func findPkt(pkts []outboundPacket, kind byte, id uint16) (outboundPacket, bool) {
	for _, p := range pkts {
		if p.Kind == kind && p.ID == id {
			return p, true
		}
	}
	return outboundPacket{}, false
}

func TestGuildFlowEndToEnd(t *testing.T) {
	ws, cleanup := newGuildTestSession(t, 1000000, inventory.BagItem{Slot: 9, Template: 3037, Amount: 50})
	defer cleanup()
	ctx := context.Background()

	// 1. Entry seeds 4 AI guilds without crashing.
	_ = ws.guildEntryPackets()
	if got := len(ws.guildStore().ListGuilds(ctx)); got != 4 {
		t.Fatalf("expected 4 seeded AI guilds, got %d", got)
	}

	// 2. Search / Recommend / Ranking before joining
	pkts, err := ws.handleGuildCommand(protocol.CmdSearchGuildList, []byte{1})
	if err != nil {
		t.Fatalf("CmdSearchGuildList: %v", err)
	}
	if p, ok := findPkt(pkts, 1, protocol.CmdSearchGuildList); !ok || p.Payload[0] != 1 || p.Payload[6] != 4 {
		t.Fatalf("unexpected ACK 1445: ok=%v payload=%x", ok, p.Payload)
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdReqRecommendGuild, nil)
	if p, ok := findPkt(pkts, 1, protocol.CmdReqRecommendGuild); !ok || p.Payload[0] != 1 || p.Payload[1] != 4 {
		t.Fatalf("unexpected ACK 754: ok=%v", ok)
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdSearchGuildRanking, []byte{1})
	if p, ok := findPkt(pkts, 1, protocol.CmdSearchGuildRanking); !ok || len(p.Payload) != 6+4*0x44 {
		t.Fatalf("unexpected ACK 1499 len=%d", len(p.Payload))
	}

	// 3. Create Guild flow: CMD 156 -> CMD 731 -> CMD 733
	pkts, _ = ws.handleGuildCommand(protocol.CmdCheckGuildNameDouble, guildTestString("AradVanguard"))
	if p, _ := findPkt(pkts, 1, protocol.CmdCheckGuildNameDouble); p.Payload[0] != 0 {
		t.Fatalf("expected duplicate name rejected")
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdCheckGuildNameDouble, guildTestString("星辰公会"))
	if p, _ := findPkt(pkts, 1, protocol.CmdCheckGuildNameDouble); p.Payload[0] != 1 {
		t.Fatalf("expected unique UTF-8 name accepted")
	}
	_, _ = ws.handleGuildCommand(protocol.CmdCheckGuildCreatePromoteMsg, guildTestString("Welcome!"))
	cmd733 := append([]byte{1}, guildTestString("Daily dungeons!")...)
	pkts, err = ws.handleGuildCommand(protocol.CmdRequestGuildCreatePermit, cmd733)
	if err != nil {
		t.Fatalf("CmdRequestGuildCreatePermit: %v", err)
	}
	for _, want := range []struct {
		k  byte
		id uint16
	}{
		{1, protocol.CmdRequestGuildCreatePermit},
		{0, protocol.NotiGuildCreate},
		{0, 2},
		{0, protocol.NotiGuildInfo},
		{0, protocol.NotiGuildMemberInfo},
		{0, protocol.NotiGuildMemberCoin},
		{0, 14},
	} {
		if _, ok := findPkt(pkts, want.k, want.id); !ok {
			t.Fatalf("missing packet kind=%d id=%d on guild create (got %+v)", want.k, want.id, pkts)
		}
	}
	bag, _ := inventory.ReadBag(ws.role.State)
	if bag.Gold != 700000 {
		t.Fatalf("expected 300k deducted (700000 left), got %d", bag.Gold)
	}

	// 4. Member list, Grade list, Joined ranking, Member score
	pkts, _ = ws.handleGuildCommand(protocol.CmdGuildAllMemberList, nil)
	if p, ok := findPkt(pkts, 1, protocol.CmdGuildAllMemberList); !ok || p.Payload[0] != 1 {
		t.Fatalf("ACK 140 failed")
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdGuildAllMemberGrade, nil)
	if p, ok := findPkt(pkts, 1, protocol.CmdGuildAllMemberGrade); !ok || p.Payload[0] != 1 {
		t.Fatalf("ACK 1447 failed")
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdGetJoinedGuildRankingInfo, nil)
	if p, ok := findPkt(pkts, 1, protocol.CmdGetJoinedGuildRankingInfo); !ok || len(p.Payload) != 1+0x74 {
		t.Fatalf("ACK 1498 failed")
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdGetGuildMemberRankingScore, nil)
	if p, ok := findPkt(pkts, 1, protocol.CmdGetGuildMemberRankingScore); !ok || len(p.Payload) != 1+0x7c {
		t.Fatalf("ACK 1500 failed")
	}

	// 5. Notice, Memo, GradeName, Mark, Rename
	pkts, _ = ws.handleGuildCommand(protocol.CmdNotifyMessageToGuild, guildTestString("Raid at 8PM"))
	if _, ok := findPkt(pkts, 0, protocol.NotiGuildMessageToMember); !ok {
		t.Fatalf("missing NOTI 141")
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdWriteGuildMemberMemo, guildTestString("Main DPS"))
	if _, ok := findPkt(pkts, 0, protocol.NotiGuildMemberMemo); !ok {
		t.Fatalf("missing NOTI 197")
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdChangeGuildGradeName, append([]byte{1}, guildTestString("Officer")...))
	if p, _ := findPkt(pkts, 1, protocol.CmdChangeGuildGradeName); p.Payload[0] != 1 {
		t.Fatalf("ACK 741 failed")
	}
	markReq := make([]byte, 4)
	binary.LittleEndian.PutUint32(markReq, 0x00020004)
	pkts, _ = ws.handleGuildCommand(protocol.CmdChangeGuildMark, markReq)
	if _, ok := findPkt(pkts, 0, protocol.NotiGuildMarkChange); !ok {
		t.Fatalf("missing NOTI 60")
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdChangeGuildName, guildTestString("Starlight"))
	if _, ok := findPkt(pkts, 0, protocol.NotiChangeGuildNameToMembers); !ok {
		t.Fatalf("missing NOTI 218")
	}

	// 6. Invite Town AI (CMD 151) & Guild Chat (CMD 17 type=4)
	st := ws.aiState()
	st.mu.Lock()
	mgr := ws.ensureTownAILocked()
	ai := mgr.EnsureAreaPopulation(1, 0, 500, 300, [][4]int32{{0, 0, 1000, 600}}, false, nil)[0]
	st.mu.Unlock()
	cmd151 := append([]byte{1}, guildTestString(ai.Name)...)
	pkts, _ = ws.handleGuildCommand(protocol.CmdCallGuildInvite, cmd151)
	if _, ok := findPkt(pkts, 0, protocol.NotiGuildEnter); !ok {
		t.Fatalf("expected NOTI 58 when inviting Town AI")
	}
	if _, ok := findPkt(pkts, 0, protocol.NotiChat); !ok {
		t.Fatalf("expected AI greeting in guild chat")
	}
	chatReq := []byte{protocol.ChatTypeGuild, 0, 0, 0, 0, 0, 0}
	chatReq = append(chatReq, guildTestString("hello guild!")...)
	pkts, err = ws.handleChat(chatReq)
	if err != nil {
		t.Fatalf("handleChat guild: %v", err)
	}
	if _, ok := findPkt(pkts, 0, protocol.NotiChat); !ok {
		t.Fatalf("expected NOTI 12 echo/reply for guild chat")
	}

	// 7. Buy Guild Content (ID 13 = 10 coins for 300 mileage), Donate, Level Up, Dungeon Clear Reward
	buyReq := make([]byte, 4)
	binary.LittleEndian.PutUint32(buyReq, 13)
	pkts, _ = ws.handleGuildCommand(protocol.CmdBuyGuildContents, buyReq)
	if p, ok := findPkt(pkts, 1, protocol.CmdBuyGuildContents); !ok || p.Payload[0] != 1 || p.Payload[1] != 13 {
		t.Fatalf("ACK 753 failed: %+v", p)
	}
	donReq := make([]byte, 4)
	binary.LittleEndian.PutUint32(donReq, 100000)
	pkts, _ = ws.handleGuildCommand(protocol.CmdDonateGuildFund, donReq)
	if p, _ := findPkt(pkts, 1, protocol.CmdDonateGuildFund); p.Payload[0] != 1 {
		t.Fatalf("ACK 346 failed")
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdCallGuildLevelUp, nil)
	if p, _ := findPkt(pkts, 1, protocol.CmdCallGuildLevelUp); p.Payload[0] != 1 {
		t.Fatalf("ACK 73 failed")
	}
	if rew := ws.onGuildDungeonClear(ctx); len(rew) != 2 {
		t.Fatalf("expected 2 guild dungeon reward packets, got %d", len(rew))
	}

	// 8. Guild Cargo push / move / upgrade / history / pop
	pushReq := make([]byte, 13)
	pushReq[0] = 0
	binary.LittleEndian.PutUint16(pushReq[1:3], 9)
	binary.LittleEndian.PutUint32(pushReq[3:7], 3037)
	binary.LittleEndian.PutUint32(pushReq[7:11], 20)
	binary.LittleEndian.PutUint16(pushReq[11:13], 0)
	pkts, _ = ws.handleGuildCommand(protocol.CmdGuildCargoPushItem, pushReq)
	if p, ok := findPkt(pkts, 1, protocol.CmdGuildCargoPushItem); !ok || p.Payload[0] != 1 {
		t.Fatalf("ACK 247 failed")
	}
	if _, ok := findPkt(pkts, 0, protocol.NotiGuildCargo); !ok {
		t.Fatalf("missing NOTI 237 after push")
	}
	moveReq := make([]byte, 12)
	binary.LittleEndian.PutUint16(moveReq[0:2], 0)
	binary.LittleEndian.PutUint16(moveReq[6:8], 2)
	pkts, _ = ws.handleGuildCommand(protocol.CmdGuildCargoMoveItem, moveReq)
	if p, ok := findPkt(pkts, 1, protocol.CmdGuildCargoMoveItem); !ok || p.Payload[0] != 1 {
		t.Fatalf("ACK 249 failed")
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdUpgradeGuildCargo, nil)
	if p, ok := findPkt(pkts, 1, protocol.CmdUpgradeGuildCargo); !ok || p.Payload[0] != 1 {
		t.Fatalf("ACK 265 failed")
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdGuildCargoHistory, nil)
	if p, ok := findPkt(pkts, 1, protocol.CmdGuildCargoHistory); !ok || binary.LittleEndian.Uint32(p.Payload[1:5]) < 3 {
		t.Fatalf("ACK 262 history missing entries")
	}
	popReq := make([]byte, 11)
	binary.LittleEndian.PutUint16(popReq[0:2], 2)
	binary.LittleEndian.PutUint32(popReq[2:6], 3037)
	binary.LittleEndian.PutUint32(popReq[6:10], 10)
	popReq[10] = 0
	pkts, _ = ws.handleGuildCommand(protocol.CmdGuildCargoPopItem, popReq)
	if p, ok := findPkt(pkts, 1, protocol.CmdGuildCargoPopItem); !ok || p.Payload[0] != 1 {
		t.Fatalf("ACK 248 failed: %+v", pkts)
	}

	// 9. Leave & auto-join AI guild
	selfLeave := make([]byte, 5)
	selfLeave[0] = 1
	pkts, _ = ws.handleGuildCommand(protocol.CmdReqGuildSecede, selfLeave)
	if _, ok := findPkt(pkts, 0, protocol.NotiGuildSecedeToUser); !ok {
		t.Fatalf("missing NOTI 151 on self leave")
	}
	joinReq := make([]byte, 4)
	binary.LittleEndian.PutUint32(joinReq, 1) // AradVanguard AI guild
	pkts, _ = ws.handleGuildCommand(protocol.CmdRequestJoinGuild, joinReq)
	if _, ok := findPkt(pkts, 0, protocol.NotiGuildEnter); !ok {
		t.Fatalf("expected immediate join to AI guild")
	}
	if _, _, ok, _ := ws.guildStore().GetGuildByChar(ctx, ws.role.ID); !ok {
		t.Fatalf("expected character persisted in AradVanguard")
	}
	_ = time.Now()
}

func TestGuildCommandsAlwaysRetainBody(t *testing.T) {
	cmds := []uint16{
		protocol.CmdGuildInfo,
		protocol.CmdGuildAllMemberList,
		protocol.CmdRequestGuildCreatePermit,
		protocol.CmdSearchGuildList,
		protocol.CmdGuildCargo,
		protocol.CmdGuildCargoPushItem,
		protocol.CmdGuildCargoPopItem,
		protocol.CmdBuyGuildContents,
		protocol.CmdDonateGuildFund,
	}
	seen := map[uint16]int{}
	for _, cmd := range cmds {
		if !observedGameRequest(cmd) {
			t.Fatalf("expected observedGameRequest(%d) = true", cmd)
		}
		for i := 0; i < BodySampleLimit+5; i++ {
			if !retainRequestBody(cmd, seen) {
				t.Fatalf("retainRequestBody(%d) dropped body at occurrence %d", cmd, i+1)
			}
		}
	}
}
