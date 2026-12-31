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
	pkts, _ = ws.handleGuildCommand(protocol.CmdCheckGuildNameDouble, guildTestString("阿拉德先锋"))
	if p, _ := findPkt(pkts, 1, protocol.CmdCheckGuildNameDouble); p.Payload[0] != 0 {
		t.Fatalf("expected duplicate name rejected")
	}
	// Verify ACK 737 field order (binary-verified from DFO_unpacked.exe 0x1434c0150)
	pkts, _ = ws.handleGuildCommand(protocol.CmdReqGuildSearchForJoin, guildTestString("阿拉德先锋"))
	if p, ok := findPkt(pkts, 1, protocol.CmdReqGuildSearchForJoin); !ok || p.Payload[0] != 1 {
		t.Fatalf("ACK 737 failed: ok=%v", ok)
	} else {
		rest := p.Payload[5:] // skip ok + u32 id
		gName, rest, err := protocol.ReadGuildString(rest)
		if err != nil || gName != "阿拉德先锋" {
			t.Fatalf("ACK 737 name=%q err=%v", gName, err)
		}
		memCnt := binary.LittleEndian.Uint16(rest[:2])
		promo, rest, err := protocol.ReadGuildString(rest[2:])
		if err != nil || memCnt != 4 || promo != "活跃PVE公会 | Lv.25 | 自动加入" {
			t.Fatalf("ACK 737 memCnt=%d promo=%q err=%v", memCnt, promo, err)
		}
		weekly := binary.LittleEndian.Uint32(rest[:4])
		tagLen := int(rest[4])
		master, rest, err := protocol.ReadGuildString(rest[5+tagLen:])
		if err != nil || weekly < 4 || master != "先锋雷克斯" {
			t.Fatalf("ACK 737 weekly=%d master=%q err=%v", weekly, master, err)
		}
		lv := rest[0]
		createLo := binary.LittleEndian.Uint32(rest[5:9])
		createHi := binary.LittleEndian.Uint32(rest[9:13])
		maxMem := binary.LittleEndian.Uint32(rest[13:17])
		if lv != 25 || createLo == 0 || createHi != 0 || maxMem != 100 {
			t.Fatalf("ACK 737 tail mismatch: lv=%d createLo=%d createHi=%d maxMem=%d", lv, createLo, createHi, maxMem)
		}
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
	if p, ok := findPkt(pkts, 1, protocol.CmdBuyGuildContents); !ok || p.Payload[0] != 1 || p.Payload[1] != 1 || binary.LittleEndian.Uint32(p.Payload[2:6]) != 13 {
		t.Fatalf("ACK 753 failed: %+v", p)
	}
	donReq := make([]byte, 4)
	binary.LittleEndian.PutUint32(donReq, 100000)
	pkts, _ = ws.handleGuildCommand(protocol.CmdDonateGuildFund, donReq)
	if p, _ := findPkt(pkts, 1, protocol.CmdDonateGuildFund); p.Payload[0] != 1 {
		t.Fatalf("ACK 346 failed")
	}
	// Level up MUST fail when EXP is insufficient
	pkts, _ = ws.handleGuildCommand(protocol.CmdCallGuildLevelUp, nil)
	if p, _ := findPkt(pkts, 1, protocol.CmdCallGuildLevelUp); p.Payload[0] != 0 {
		t.Fatalf("expected ACK 73 rejected without enough EXP, got %x", p.Payload)
	}
	// Grant enough EXP & verify level up succeeds
	if gg, _, ok, _ := ws.guildStore().GetGuildByChar(ctx, ws.role.ID); ok {
		gg.Exp = gg.ExpMax()
		_ = ws.guildStore().SaveGuild(ctx, gg)
	}
	pkts, _ = ws.handleGuildCommand(protocol.CmdCallGuildLevelUp, nil)
	if p, _ := findPkt(pkts, 1, protocol.CmdCallGuildLevelUp); p.Payload[0] != 1 {
		t.Fatalf("ACK 73 failed with enough EXP: %x", p.Payload)
	}
	if rew := ws.onGuildDungeonClear(ctx); len(rew) != 2 {
		t.Fatalf("expected 2 guild dungeon reward packets, got %d", len(rew))
	}
	// Verify mileage history ACK 739 has recorded entries (buy + donate)
	pkts, _ = ws.handleGuildCommand(protocol.CmdReqGuildMileageHistory, nil)
	if p, ok := findPkt(pkts, 1, protocol.CmdReqGuildMileageHistory); !ok || p.Payload[0] != 1 || binary.LittleEndian.Uint32(p.Payload[1:5]) < 2 {
		t.Fatalf("ACK 739 mileage history missing entries: %x", p.Payload)
	}
	// Verify buff dedupe/extend (buy Type=1 contentID=3 twice -> single entry)
	buyBuff := make([]byte, 4)
	binary.LittleEndian.PutUint32(buyBuff, 3)
	_, _ = ws.handleGuildCommand(protocol.CmdBuyGuildContents, buyBuff)
	_, _ = ws.handleGuildCommand(protocol.CmdBuyGuildContents, buyBuff)
	if gg, _, ok, _ := ws.guildStore().GetGuildByChar(ctx, ws.role.ID); ok {
		type1 := 0
		for _, c := range gg.ActiveContents {
			if c.Type == 1 {
				type1++
			}
		}
		if type1 != 1 {
			t.Fatalf("expected guild EXP buff deduplicated to 1 entry, got %d", type1)
		}
	}
	if pct := ws.guildStore().ActiveGuildExpBonusPct(ctx, ws.role.ID, time.Now()); pct != 10 {
		t.Fatalf("expected active guild EXP buff pct=10, got %d", pct)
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
	binary.LittleEndian.PutUint32(joinReq, 1) // 阿拉德先锋 AI guild
	pkts, _ = ws.handleGuildCommand(protocol.CmdRequestJoinGuild, joinReq)
	if _, ok := findPkt(pkts, 0, protocol.NotiGuildEnter); !ok {
		t.Fatalf("expected immediate join to AI guild")
	}
	if _, _, ok, _ := ws.guildStore().GetGuildByChar(ctx, ws.role.ID); !ok {
		t.Fatalf("expected character persisted in 阿拉德先锋")
	}
	// Verify ACK 1446 uses dual-list format (guild count=1, char count=1)
	pkts, _ = ws.handleGuildCommand(protocol.CmdRequestAccountGuildList, nil)
	if p, ok := findPkt(pkts, 1, protocol.CmdRequestAccountGuildList); !ok || p.Payload[0] != 1 || p.Payload[1] != 1 {
		t.Fatalf("ACK 1446 unexpected payload: %x", p.Payload)
	}
	// Verify Grade 4 newbie permissions are enforced against destructive actions
	if p, _ := ws.handleGuildCommand(protocol.CmdBreakGuild, nil); p[0].Payload[0] != 0 {
		t.Fatalf("newbie must not disband AI guild")
	}
	if p, _ := ws.handleGuildCommand(protocol.CmdChangeGuildName, guildTestString("Hijacked")); p[0].Payload[0] != 0 {
		t.Fatalf("newbie must not rename guild")
	}
	if p, _ := ws.handleGuildCommand(protocol.CmdGuildMasterDelegate, guildTestString(ws.role.Name)); p[0].Payload[0] != 0 {
		t.Fatalf("newbie must not delegate master")
	}
	kickMaster := append([]byte{2}, guildTestString("VanguardRex")...)
	if p, _ := ws.handleGuildCommand(protocol.CmdGuildMemberSecede, kickMaster); p[0].Payload[0] != 0 {
		t.Fatalf("newbie must not kick master")
	}
	_ = time.Now()
}

func TestGuildCargoEquipmentPreservationAndRollback(t *testing.T) {
	ws, cleanup := newGuildTestSession(t, 500000)
	defer cleanup()
	ctx := context.Background()
	_ = ws.guildEntryPackets()
	// Give player a reinforced/amplified equipment item in slot 12
	_, err := ws.mutateGuildBag(ctx, "test:seed-equip", func(bag *inventory.Bag) error {
		bag.Equipment = append(bag.Equipment, inventory.BagEquipment{
			Slot:            12,
			Template:        100100,
			Durability:      35,
			Upgrade:         12,
			SeparateUpgrade: 8,
			AmplifyType:     2,
			AmplifyValue:    77,
			EnchantCard:     5555,
		})
		return nil
	})
	if err != nil {
		t.Fatalf("seed equip: %v", err)
	}
	_, _ = ws.handleGuildCommand(protocol.CmdCheckGuildNameDouble, guildTestString("EquipGuild"))
	_, _ = ws.handleGuildCommand(protocol.CmdRequestGuildCreatePermit, append([]byte{1}, guildTestString("test")...))

	// Push equipment from slot 12 (space 0) -> cargo slot 0
	pushReq := make([]byte, 13)
	pushReq[0] = 0
	binary.LittleEndian.PutUint16(pushReq[1:3], 12)
	binary.LittleEndian.PutUint32(pushReq[3:7], 100100)
	binary.LittleEndian.PutUint32(pushReq[7:11], 1)
	binary.LittleEndian.PutUint16(pushReq[11:13], 0)
	pkts, _ := ws.handleGuildCommand(protocol.CmdGuildCargoPushItem, pushReq)
	if p, ok := findPkt(pkts, 1, protocol.CmdGuildCargoPushItem); !ok || p.Payload[0] != 1 {
		t.Fatalf("cargo push equip failed: %+v", pkts)
	}
	// Pop back into bag & verify all attributes preserved!
	popReq := make([]byte, 11)
	binary.LittleEndian.PutUint16(popReq[0:2], 0)
	binary.LittleEndian.PutUint32(popReq[2:6], 100100)
	binary.LittleEndian.PutUint32(popReq[6:10], 1)
	popReq[10] = 0
	pkts, _ = ws.handleGuildCommand(protocol.CmdGuildCargoPopItem, popReq)
	if p, ok := findPkt(pkts, 1, protocol.CmdGuildCargoPopItem); !ok || p.Payload[0] != 1 {
		t.Fatalf("cargo pop equip failed: %+v", pkts)
	}
	bag, _ := inventory.ReadBag(ws.role.State)
	if len(bag.Equipment) != 1 || bag.Equipment[0].Upgrade != 12 || bag.Equipment[0].SeparateUpgrade != 8 || bag.Equipment[0].AmplifyValue != 77 || bag.Equipment[0].EnchantCard != 5555 {
		t.Fatalf("equipment stats lost after cargo roundtrip: %+v", bag.Equipment)
	}

	// Fill cargo capacity to 8 slots, then attempt pushing one more -> must fail AND keep equipment in player bag!
	g, _, _, _ := ws.guildStore().GetGuildByChar(ctx, ws.role.ID)
	for sl := uint16(0); uint32(sl) < g.CargoCapacity; sl++ {
		_, _, err := ws.guildStore().GuildCargoPush(ctx, g.ID, "HeroTester", 9000+uint32(sl), 1, sl)
		if err != nil {
			t.Fatalf("fill slot %d: %v", sl, err)
		}
	}
	eqSlot := bag.Equipment[0].Slot
	binary.LittleEndian.PutUint16(pushReq[1:3], eqSlot)
	pkts, _ = ws.handleGuildCommand(protocol.CmdGuildCargoPushItem, pushReq)
	if p, ok := findPkt(pkts, 1, protocol.CmdGuildCargoPushItem); !ok || p.Payload[0] != 0 {
		t.Fatalf("expected cargo push full error, got %+v", pkts)
	}
	bag2, _ := inventory.ReadBag(ws.role.State)
	if len(bag2.Equipment) != 1 || bag2.Equipment[0].Upgrade != 12 {
		t.Fatalf("item was lost on full cargo push! bag.Equipment=%+v", bag2.Equipment)
	}
}

func TestGuildInviteReplyNotifiesCaller(t *testing.T) {
	wsCaller, cleanup1 := newGuildTestSession(t, 500000)
	defer cleanup1()
	ctx := context.Background()
	st := wsCaller.guildStore()
	hub := newWorldHub()
	wsCaller.hub = hub
	hub.Register(wsCaller)

	acc2, err := st.RegisterAccount(ctx, "invitee", "secret123")
	if err != nil {
		t.Fatalf("RegisterAccount invitee: %v", err)
	}
	stateRaw, _ := json.Marshal(character.State{Level: 90})
	stateRaw, _ = inventory.SaveBag(stateRaw, inventory.Bag{Version: "ordinary-bag-v1"})
	role2, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     acc2,
		Name:          "InviteeOne",
		Profession:    0,
		ConfigVersion: wsCaller.role.ConfigVersion,
		State:         stateRaw,
	}, 10)
	if err != nil {
		t.Fatalf("CreateCharacter invitee: %v", err)
	}
	var pushed []outboundPacket
	wsTarget := &worldSession{
		account:    acc2,
		role:       role2,
		level:      90,
		characters: wsCaller.characters,
		loot:       wsCaller.loot,
		hub:        hub,
		channelCtx: [2]byte{1, 1},
		pushPacket: func(kind byte, id uint16, payload []byte) error {
			pushed = append(pushed, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
			return nil
		},
	}
	_ = wsTarget
	// Create guild for caller
	_, _ = wsCaller.handleGuildCommand(protocol.CmdCheckGuildNameDouble, guildTestString("CallerGuild"))
	_, _ = wsCaller.handleGuildCommand(protocol.CmdRequestGuildCreatePermit, append([]byte{1}, guildTestString("hi")...))
	g, _, _, _ := st.GetGuildByChar(ctx, wsCaller.role.ID)
	hub.SetPendingGuildInvite(role2.ID, pendingGuildInvite{
		GuildID:      g.ID,
		CallerCharID: wsCaller.role.ID,
		CallerName:   wsCaller.role.Name,
	})
	var callerPushed []outboundPacket
	wsCaller.pushPacket = func(kind byte, id uint16, payload []byte) error {
		callerPushed = append(callerPushed, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}
	// Decline invite -> caller should receive NOTI 148 with accepted=0
	_, _ = wsTarget.handleGuildCommand(protocol.CmdReplyGuildInvite, []byte{0})
	if p, ok := findPkt(callerPushed, 0, protocol.NotiReplyGuildInviteToCaller); !ok || p.Payload[0] != 0 {
		t.Fatalf("expected caller NOTI 148 decline, got %+v", callerPushed)
	}
	_ = pushed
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
