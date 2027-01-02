package main

import (
	"bytes"
	"context"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func testEncodeWireStr(b []byte) []byte {
	out := make([]byte, 4+len(b))
	binary.LittleEndian.PutUint32(out[0:4], uint32(len(b)))
	copy(out[4:], b)
	return out
}

func TestAdventureWireSafetyAndProtocolContracts(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// ACK 1431 includes trailing empty length-prefixed string (0x143498c70).
	ack1431 := protocol.AdventureClubNameCheckAck("TestClub", 1)
	want1431 := append([]byte{1}, testEncodeWireStr([]byte("TestClub"))...)
	want1431 = append(want1431, 1, 0, 0, 0, 0)
	if !bytes.Equal(ack1431, want1431) {
		t.Fatalf("ACK 1431=%x want %x", ack1431, want1431)
	}

	// ACK 1452 returns 5 bytes [1,0,0,0,0].
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureExpeditionSet, []byte{1}, now)
	if err != nil || len(plan) != 1 || plan[0].Kind != 1 || plan[0].ID != protocol.CmdAdventureExpeditionSet ||
		!bytes.Equal(plan[0].Payload, []byte{1, 0, 0, 0, 0}) {
		t.Fatalf("CMD 1452=%+v err=%v want 5B [1 0 0 0 0]", plan, err)
	}

	// NOTI 1700 emits Kind 0 with 1-byte state.
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureExpeditionSync, nil, now)
	if err != nil || len(plan) != 1 || plan[0].Kind != 0 || plan[0].ID != protocol.CmdAdventureExpeditionSync ||
		len(plan[0].Payload) != 1 {
		t.Fatalf("CMD 1700=%+v err=%v want Kind 0 1B", plan, err)
	}

	// CMD 1876 prepends ACK 1876 [1].
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSync, nil, now)
	if err != nil || len(plan) == 0 || plan[0].Kind != 1 || plan[0].ID != protocol.CmdAradAdventureSync ||
		!bytes.Equal(plan[0].Payload, []byte{1}) {
		t.Fatalf("CMD 1876=%+v err=%v want leading ACK [1]", plan, err)
	}

	// ACK 1667 uses full EncodeClubFriendAddAck layout (0x1426ae340), never 1B.
	req1667 := make([]byte, 2)
	binary.LittleEndian.PutUint16(req1667, 0x9999)
	plan1667, err := ws.handleClubFriendAdd(req1667)
	if err != nil || len(plan1667) != 1 || plan1667[0].Kind != 1 || plan1667[0].ID != protocol.CmdClubFriendAdd ||
		len(plan1667[0].Payload) < 20 || plan1667[0].Payload[0] != 1 {
		t.Fatalf("CMD 1667=%+v err=%v want full ACK", plan1667, err)
	}

	// DecodeSquadSave rejects out-of-range APC ID and charIdx (> 0xFF).
	badAPC := make([]byte, protocol.SquadSaveBlobSize)
	badAPC[0x10] = 1
	binary.LittleEndian.PutUint32(badAPC[0x17:0x1b], 0x100)
	if _, _, err := protocol.DecodeSquadSave(badAPC); err == nil {
		t.Fatalf("expected DecodeSquadSave to reject apcID=0x100")
	}
	badChar := make([]byte, protocol.SquadSaveBlobSize)
	badChar[0x10] = 0
	binary.LittleEndian.PutUint32(badChar[0x27:0x2b], 0x100)
	if _, _, err := protocol.DecodeSquadSave(badChar); err == nil {
		t.Fatalf("expected DecodeSquadSave to reject charIdx=0x100")
	}

	// Club name collision across accounts is rejected.
	st, _, _ := loadAdventureClub(ctx, store, acctID, now)
	st.ClubName = "UniqueClub"
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatal(err)
	}
	if taken, err := isClubNameTakenByOtherAccount(store, acctID+1, "UniqueClub"); err != nil || !taken {
		t.Fatalf("expected UniqueClub taken by other account, got taken=%v err=%v", taken, err)
	}
	if taken, err := isClubNameTakenByOtherAccount(store, acctID, "UniqueClub"); err != nil || taken {
		t.Fatalf("expected UniqueClub NOT taken by same account, got taken=%v err=%v", taken, err)
	}
}

func TestAccountSharedSpace2ACrossCharAndMigration(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	ctx := context.Background()

	// Seed legacy per-character Space 0x2a balance.
	bag, err := inventory.ReadBag(ws.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if bag.Space2A == nil {
		bag.Space2A = map[uint32]uint32{}
	}
	bag.Space2A[10316361] = 7
	newState, err := inventory.SaveBag(ws.role.State, bag)
	if err != nil {
		t.Fatal(err)
	}
	saved, _, err := store.CommitCharacterEvent(ctx, acctID, ws.role.ID, ws.role.ConfigVersion, "seed-legacy-2a", "test", func(_ storage.Character) (json.RawMessage, json.RawMessage, error) {
		return newState, json.RawMessage(`{}`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ws.role = saved

	// Migrate legacy balance into us224_account_space2a.
	migrated, final, err := store.MigrateCharacterSpace2A(ctx, acctID, ws.role.ID, extractLegacySpace2A)
	if err != nil {
		t.Fatal(err)
	}
	if final[10316361] != 7 {
		t.Fatalf("migrated account Space2A[10316361]=%d want 7", final[10316361])
	}
	afterBag, _ := inventory.ReadBag(migrated.State)
	if afterBag.Space2A[10316361] != 0 {
		t.Fatalf("expected legacy per-character Space2A cleared, got %+v", afterBag.Space2A)
	}

	// Second character on the same account sees the exact same shared balance.
	st2, _ := json.Marshal(character.State{Level: 95, Advancement: 1})
	role2, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "HeroTwo",
		Profession:    0,
		ConfigVersion: ws.role.ConfigVersion,
		State:         st2,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	acct2A, err := store.AccountSpace2A(acctID)
	if err != nil || acct2A[10316361] != 7 {
		t.Fatalf("account Space2A mismatch: %+v err=%v", acct2A, err)
	}
	restore2, err := danjiSpaceRestorePayloadWithAccount(role2.State, acct2A)
	if err != nil {
		t.Fatal(err)
	}
	if row, ok := compatDecodeSpace2ARows(t, restore2)[2]; !ok || row != [2]uint32{10316361, 7} {
		t.Fatalf("alt character NOTI 13 Space 0x2a missing shared gem: ok=%v row=%+v", ok, row)
	}
}

func TestAdventureEconomyExploitGuardsAndDailyCaps(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// 1. CMD 1833 rejects empty party.
	emptyDispatch := make([]byte, protocol.AradAdventureSubjugDispatchSize)
	binary.LittleEndian.PutUint32(emptyDispatch[0:4], 1)
	binary.LittleEndian.PutUint32(emptyDispatch[4:8], 30001)
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugDispatch, emptyDispatch, now)
	if err != nil || len(plan) != 1 || plan[0].Payload[0] != 0 {
		t.Fatalf("expected empty-party CMD 1833 refusal, got plan=%+v err=%v", plan, err)
	}

	// 2. CMD 1833 dispatches valid party, refuses duplicate active member, and CMD 1835 refuses State==1.
	validDispatch := make([]byte, protocol.AradAdventureSubjugDispatchSize)
	binary.LittleEndian.PutUint32(validDispatch[0:4], 1)
	binary.LittleEndian.PutUint32(validDispatch[4:8], 30001)
	binary.LittleEndian.PutUint32(validDispatch[8:12], 1)
	binary.LittleEndian.PutUint32(validDispatch[12:16], uint32(ws.role.ID))
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugDispatch, validDispatch, now)
	if err != nil || len(plan) < 3 || plan[len(plan)-1].Payload[0] != 1 {
		t.Fatalf("valid CMD 1833 dispatch failed: plan=%+v err=%v", plan, err)
	}
	dupDispatch := append([]byte(nil), validDispatch...)
	binary.LittleEndian.PutUint32(dupDispatch[4:8], 30002)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugDispatch, dupDispatch, now)
	if err != nil || len(plan) != 1 || plan[0].Payload[0] != 0 {
		t.Fatalf("expected duplicate active party member refusal, got plan=%+v err=%v", plan, err)
	}
	claimReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(claimReq[0:4], 1)
	binary.LittleEndian.PutUint32(claimReq[4:8], 30001)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugClaim, claimReq, now.Add(5*time.Second))
	if err != nil || len(plan) != 1 || plan[0].Payload[0] != 0 {
		t.Fatalf("expected State==1 premature CMD 1835 refusal, got plan=%+v err=%v", plan, err)
	}

	// 3. Bag-full refusal preserves completed State==2 slot (no lost rewards).
	doneAt := now.Add(time.Duration(aradAdventureSlotDurationS+5) * time.Second)
	savedRules := ws.loot.BagRules
	ws.loot.BagRules.Slots = nil
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugClaim, claimReq, doneAt)
	ws.loot.BagRules = savedRules
	if err != nil || len(plan) != 1 || plan[0].Payload[0] != 0 {
		t.Fatalf("expected bag-full CMD 1835 refusal, got plan=%+v err=%v", plan, err)
	}
	st, _, _ := loadAdventureClub(ctx, store, acctID, doneAt)
	if st.AradTabs[0].Slots[0].State != 2 {
		t.Fatalf("expected completed slot preserved on bag-full refusal, got state=%d", st.AradTabs[0].Slots[0].State)
	}

	// 4. CMD 1805 and CMD 1453 are daily single-claim.
	stBefore, _, _ := loadAdventureClub(ctx, store, acctID, doneAt)
	if _, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureRewardClaim, nil, doneAt); err != nil {
		t.Fatal(err)
	}
	stAfter1, _, _ := loadAdventureClub(ctx, store, acctID, doneAt)
	if stAfter1.AdventureCoins <= stBefore.AdventureCoins {
		t.Fatalf("expected first CMD 1805 to award coins: %d -> %d", stBefore.AdventureCoins, stAfter1.AdventureCoins)
	}
	if _, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureRewardClaim, nil, doneAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	stAfter2, _, _ := loadAdventureClub(ctx, store, acctID, doneAt.Add(time.Minute))
	if stAfter2.AdventureCoins != stAfter1.AdventureCoins {
		t.Fatalf("repeat CMD 1805 doubled coins: %d -> %d", stAfter1.AdventureCoins, stAfter2.AdventureCoins)
	}

	if _, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureExpeditionRun, nil, doneAt); err != nil {
		t.Fatal(err)
	}
	stExp1, _, _ := loadAdventureClub(ctx, store, acctID, doneAt)
	if _, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureExpeditionRun, nil, doneAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	stExp2, _, _ := loadAdventureClub(ctx, store, acctID, doneAt.Add(time.Minute))
	if stExp2.AdventureCoins != stExp1.AdventureCoins {
		t.Fatalf("repeat CMD 1453 doubled coins: %d -> %d", stExp1.AdventureCoins, stExp2.AdventureCoins)
	}

	// 5. CMD 1794 refuses when no active battle exists.
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureBattleClaim, []byte{1, 0, 0, 0}, doneAt)
	if err != nil || len(plan) != 1 || plan[0].Payload[0] != 0 {
		t.Fatalf("expected CMD 1794 refusal without active battle, got plan=%+v err=%v", plan, err)
	}

	// 6. CMD 1802 refuses when fed == 0.
	zeroFeed := make([]byte, 12)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureAction2, zeroFeed, doneAt)
	if err != nil || len(plan) != 1 || plan[0].Payload[0] != 0 {
		t.Fatalf("expected CMD 1802 fed==0 refusal, got plan=%+v err=%v", plan, err)
	}

	// 7. Special Shop refresh is capped at once per DNF day after dismissal.
	stShop, _, _ := loadAdventureClub(ctx, store, acctID, doneAt)
	stShop.SpecialShopDismissed = true
	stShop.SpecialShopDayKey = adventureDayKey(doneAt)
	if err := saveAdventureClub(store, acctID, stShop); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureBattleStart, func() []byte {
		b := make([]byte, 12)
		binary.LittleEndian.PutUint32(b[0:4], 1)
		binary.LittleEndian.PutUint32(b[4:8], 1)
		return b
	}(), doneAt); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureBattleClaim, []byte{1, 0, 0, 0}, doneAt); err != nil {
		t.Fatal(err)
	}
	stShopAfter, _, _ := loadAdventureClub(ctx, store, acctID, doneAt)
	if !stShopAfter.SpecialShopDismissed {
		t.Fatalf("expected Special Shop to stay dismissed on same DNF day after dismissal")
	}

	// 8. Growth Capsule weekly reset, <=20 cap, and Lv.80 claim clamping.
	ws80, store80, acct80 := setupAdventureTestEnv(t, 80, 1)
	thu1 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	st80, _, _ := loadAdventureClub(ctx, store80, acct80, thu1)
	st80.GrowthCapsuleExp = adventureCapsuleExpPerUnit * 3
	st80.GrowthCapsuleClaimed = 19
	if err := saveAdventureClub(store80, acct80, st80); err != nil {
		t.Fatal(err)
	}
	plan, _, err = ws80.handleAdventureCommand(ctx, protocol.CmdAdventureCapsuleClaim, []byte{5}, thu1)
	if err != nil {
		t.Fatal(err)
	}
	st80After, _, _ := loadAdventureClub(ctx, store80, acct80, thu1)
	if st80After.GrowthCapsuleClaimed != 20 {
		t.Fatalf("expected multi-claim clamped to 20, got %d", st80After.GrowthCapsuleClaimed)
	}
	nextThu := thu1.AddDate(0, 0, 7)
	st80Reset, _, _ := loadAdventureClub(ctx, store80, acct80, nextThu)
	if st80Reset.GrowthCapsuleClaimed != 0 {
		t.Fatalf("expected GrowthCapsuleClaimed reset next Thursday, got %d", st80Reset.GrowthCapsuleClaimed)
	}
}

func TestAdventureAchievementsWeeklySquadSocialAndLotus(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// 1. MainChallengeExtra is always 0 and CMD 1983 rejects invalid IDs.
	snap := ws.explorerAchievementSnapshot(ctx, explorerJobLevelFirst)
	if snap.MainChallengeExtra != 0 {
		t.Fatalf("MainChallengeExtra=%d want 0", snap.MainChallengeExtra)
	}
	badPin := make([]byte, 4)
	binary.LittleEndian.PutUint32(badPin, 999999)
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureMainChallengeSet, badPin, now)
	if err != nil || len(plan) != 1 || plan[0].Payload[0] != 0 {
		t.Fatalf("expected CMD 1983 refusal for invalid ID, got plan=%+v err=%v", plan, err)
	}

	// 2. Parent category 1 Claim-All claims child objectives and emits NOTI 2177.
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureAchievementClaim, explorerClaimRequest(1, 1), now)
	if err != nil || len(plan) < 2 || plan[0].Payload[0] != 1 {
		t.Fatalf("expected parent category 1 Claim-All success, got plan=%+v err=%v", plan, err)
	}
	var sawStage bool
	for _, p := range plan {
		if p.Kind == 0 && p.ID == protocol.NotiAdventureAchievementStage {
			sawStage = true
		}
	}
	if !sawStage {
		t.Fatalf("expected NOTI 2177 on achievement stage advance")
	}

	// 3. Weekly dungeon Markers[0..4] align with configured columns; CMD 783 ignores truncated input
	// and deduplicates repeated column IDs into 20 distinct markers.
	markers := buildDefaultWeeklyMarkers([5]byte{26, 24, 22, 19, 14})
	wantHead := []byte{26, 24, 22, 19, 14}
	for i, w := range wantHead {
		if markers[i][0] != w {
			t.Fatalf("marker[%d]=%d want %d", i, markers[i][0], w)
		}
	}
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureWeeklyConfig, []byte{10, 14}, now)
	if err != nil || len(plan) != 0 {
		t.Fatalf("expected truncated CMD 783 ignored silently, got plan=%+v err=%v", plan, err)
	}
	dupCols := []byte{10, 10, 14, 19, 22}
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureWeeklyConfig, dupCols, now)
	if err != nil || len(plan) != 1 || plan[0].ID != protocol.NotiAdventureOverview {
		t.Fatalf("expected deduplicated CMD 783 to push NOTI 1331, got plan=%+v err=%v", plan, err)
	}
	stW, _, _ := loadAdventureClub(ctx, store, acctID, now)
	seenCols := map[byte]bool{}
	for i, m := range stW.Markers {
		if seenCols[m[0]] {
			t.Fatalf("duplicate marker column %d at index %d: %+v", m[0], i, stW.Markers)
		}
		seenCols[m[0]] = true
	}

	// 4. CharOrder reorder & proficiency tier & PVF level-up ticket bounds & fatigue potion.
	st2, _ := json.Marshal(character.State{Level: 95, Advancement: 1, ProficiencyExp: 600_000_000})
	alt, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "AltSquad",
		Profession:    0,
		ConfigVersion: ws.role.ConfigVersion,
		State:         st2,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	chars, _ := store.Characters(ctx, acctID)
	reordered := applyCharOrderToChars(chars, []string{"AltSquad", "HeroOne"})
	if len(reordered) < 2 || reordered[0].Name != "AltSquad" {
		t.Fatalf("expected AltSquad first after applyCharOrderToChars, got %+v", reordered)
	}
	if tier := proficiencyTierFromExp(600_000_000); tier != 2 {
		t.Fatalf("proficiencyTierFromExp(600M)=%d want 2", tier)
	}
	if lv, mn, mx := levelUpTicketMinMaxSpec(10327296); lv != 1 || mn != 10 || mx != 29 {
		t.Fatalf("10327296 spec=(%d,%d,%d) want (1,10,29)", lv, mn, mx)
	}
	if lv, mn, mx := levelUpTicketMinMaxSpec(10327300); lv != 1 || mn != 90 || mx != 99 {
		t.Fatalf("10327300 spec=(%d,%d,%d) want (1,90,99)", lv, mn, mx)
	}
	if amt, ok := fatiguePotionAmount(nil, 10327350); !ok || amt != 16 {
		t.Fatalf("fatiguePotionAmount(10327350)=(%d,%v) want (16,true)", amt, ok)
	}

	// 5. Squad save validates duplicates/OOB, persists durable SquadCharIDs, loads AI teammate, and survives delete.
	dupSquad := make([]byte, protocol.SquadSaveBlobSize)
	dupSquad[0x10] = 0
	binary.LittleEndian.PutUint32(dupSquad[0x27:0x2b], 0)
	dupSquad[0x11] = 0
	binary.LittleEndian.PutUint32(dupSquad[0x2b:0x2f], 0)
	dupSquad[0x12] = 0
	binary.LittleEndian.PutUint32(dupSquad[0x2f:0x33], 0xFFFFFFFF)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdSquadSave, dupSquad, now)
	if err != nil || len(plan) != 1 || plan[0].Payload[0] != 0 {
		t.Fatalf("expected duplicate squad slot refusal, got plan=%+v err=%v", plan, err)
	}
	validSquad := make([]byte, protocol.SquadSaveBlobSize)
	validSquad[0x10] = 0
	binary.LittleEndian.PutUint32(validSquad[0x27:0x2b], 1)
	validSquad[0x11] = 0
	binary.LittleEndian.PutUint32(validSquad[0x2b:0x2f], 0xFFFFFFFF)
	validSquad[0x12] = 0
	binary.LittleEndian.PutUint32(validSquad[0x2f:0x33], 0xFFFFFFFF)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdSquadSave, validSquad, now)
	if err != nil || len(plan) != 3 || plan[2].ID != protocol.NotiSquadSync {
		t.Fatalf("valid squad save failed: plan=%+v err=%v", plan, err)
	}
	mates := ws.loadSquadAITeammates(ctx)
	if len(mates) != 1 || mates[0].Name != "AltSquad" || mates[0].Level != 95 {
		t.Fatalf("loadSquadAITeammates=%+v want [AltSquad Lv.95]", mates)
	}
	cleanupAdventureOnCharacterDelete(ctx, store, acctID, alt.ID, alt.Name, now)
	stAfterDel, _, _ := loadAdventureClub(ctx, store, acctID, now)
	if len(stAfterDel.SquadCharIDs) > 0 && stAfterDel.SquadCharIDs[0] != 0 {
		t.Fatalf("expected deleted alt cleared from SquadCharIDs, got %+v", stAfterDel.SquadCharIDs)
	}

	// 6. Real peer inspect via CMD 1395 and CMD 375 reads peer's actual persisted Explorer Club.
	hub := newWorldHub()
	ws.hub = hub
	peerAcct, err := store.DevelopmentAccount(ctx, "peer_inspector")
	if err != nil {
		t.Fatal(err)
	}
	peerClub, _, _ := loadAdventureClub(ctx, store, peerAcct, now)
	peerClub.ClubName = "PeerRealClub"
	peerClub.ClubLevel = 17
	if err := saveAdventureClub(store, peerAcct, peerClub); err != nil {
		t.Fatal(err)
	}
	peerRole := ws.role
	peerRole.AccountID = peerAcct
	peerRole.WireID = 2002
	peerWS := &worldSession{account: peerAcct, role: peerRole, level: 100, characters: ws.characters, hub: hub}
	hub.Register(ws)
	hub.Register(peerWS)

	req1395 := make([]byte, 2)
	binary.LittleEndian.PutUint16(req1395, 2002)
	plan1395, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureOverview, req1395, now)
	if err != nil || len(plan1395) < 2 ||
		plan1395[0].Kind != 1 || plan1395[0].ID != protocol.CmdAdventureOverview ||
		!bytes.Contains(plan1395[0].Payload, testEncodeWireStr([]byte("PeerRealClub"))) ||
		plan1395[1].Kind != 0 || plan1395[1].ID != protocol.NotiAdventureAchievementsOther {
		t.Fatalf("CMD 1395 real peer inspect missing PeerRealClub/NOTI 2176: err=%v plan=%+v", err, plan1395)
	}
	req375 := make([]byte, 4)
	binary.LittleEndian.PutUint16(req375[0:2], 2002)
	plan375, err := ws.handleExplorerClubInfo(req375)
	if err != nil || len(plan375) != 1 || plan375[0].ID != protocol.CmdExplorerClubInfo {
		t.Fatalf("CMD 375 real peer inspect failed: err=%v plan=%+v", err, plan375)
	}

	// 7. LotusPublicRanking preserves raw GBK club_name_raw.
	gbkName := []byte{0xc3, 0xb0, 0xcf, 0xd5, 0xcd, 0xc5}
	st, _, _ := loadAdventureClub(ctx, store, acctID, now)
	st.ClubName = ""
	st.ClubNameRaw = gbkName
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatal(err)
	}
	ver := strings.Repeat("a", 64)
	lotusSt := events.LotusInfiniteState{
		Best: events.LotusInfiniteBest{Score: 5, CharacterID: ws.role.ID, AchievedMS: 1234},
	}
	if err := store.Database().Put("us224_lotus_infinite_candidate", fmt.Sprintf("%s/1/%d", ver, acctID), lotusSt); err != nil {
		t.Fatal(err)
	}
	ranks, err := store.LotusPublicRanking(ctx, ver, "1", "")
	if err != nil || len(ranks) != 1 || ranks[0].AdventureName != string(gbkName) {
		t.Fatalf("LotusPublicRanking GBK mismatch: ranks=%+v err=%v", ranks, err)
	}
}

func TestAdventureClubRosterFloorReconcilesLegacyLowLevelAccount(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	ctx := context.Background()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

	// Add 3 more Lv.100 characters and 1 Lv.94 character (mirroring Account 42).
	for i, spec := range []struct {
		name string
		prof byte
		lv   byte
	}{
		{"AltA", 12, 100},
		{"AltB", 9, 100},
		{"AltC", 10, 100},
		{"AltD", 2, 94},
	} {
		raw, _ := json.Marshal(character.State{Level: spec.lv, Advancement: 1, Awakening: 2})
		if _, err := store.CreateCharacter(ctx, storage.Character{
			AccountID:     acctID,
			Name:          spec.name,
			Profession:    spec.prof,
			ConfigVersion: ws.role.ConfigVersion,
			State:         raw,
		}, 20); err != nil {
			t.Fatalf("create alt %d: %v", i, err)
		}
	}

	chars, err := store.Characters(ctx, acctID)
	if err != nil {
		t.Fatal(err)
	}
	wantLv, wantExp, _ := seedAdventureClubFromChars(chars)
	if wantLv <= 2 {
		t.Fatalf("expected seeded roster level > 2, got lv=%d exp=%d", wantLv, wantExp)
	}

	// Simulate legacy account stuck at Club Level 2 / 98,213,180 EXP.
	st, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	st.ClubName = "2233"
	st.ClubLevel = 2
	st.ClubExp = 98_213_180
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatal(err)
	}

	reconciled, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	if reconciled.ClubLevel != wantLv || reconciled.ClubExp != wantExp {
		t.Fatalf("reconciled club=(lv=%d, exp=%d), want (lv=%d, exp=%d)", reconciled.ClubLevel, reconciled.ClubExp, wantLv, wantExp)
	}

	selPkts := ws.characterSelectAdventurePackets(now)
	if len(selPkts) < 1 || selPkts[0].ID != protocol.NotiAdventureOverview {
		t.Fatalf("missing characterSelectAdventurePackets NOTI 1331: %+v", selPkts)
	}

	// Monotonic check: if ClubLevel is already higher than roster floor, never downgrade.
	reconciled.ClubLevel = wantLv + 5
	reconciled.ClubExp = 12345
	if err := saveAdventureClub(store, acctID, reconciled); err != nil {
		t.Fatal(err)
	}
	kept, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	if kept.ClubLevel != wantLv+5 || kept.ClubExp != 12345 {
		t.Fatalf("loadAdventureClub downgraded club: got (lv=%d, exp=%d), want (lv=%d, exp=%d)", kept.ClubLevel, kept.ClubExp, wantLv+5, 12345)
	}
}

func TestAdventureClubQuestAndLevelUpTicketGrantClubExp(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 50, 1)
	ctx := context.Background()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

	before, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}

	// Direct grant via quest EXP rate helper (matches quest_flow.go).
	questGain := uint64(50_000_000)
	pkts := ws.grantAdventureClubExp(ctx, questGain, now)
	var sawLevelExp, sawOverview bool
	for _, p := range pkts {
		if p.Kind == 0 && p.ID == protocol.NotiAdventureLevelExp {
			sawLevelExp = true
		}
		if p.Kind == 0 && p.ID == protocol.NotiAdventureOverview {
			sawOverview = true
		}
	}
	if !sawLevelExp || !sawOverview {
		t.Fatalf("grantAdventureClubExp missing NOTI 1337/1331: %+v", pkts)
	}
	afterQuest, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	wantQuestDelta := uint64(float64(questGain) * adventureExpRate)
	wantQLv, wantQExp := addAdventureClubExp(before.ClubLevel, before.ClubExp, wantQuestDelta)
	if afterQuest.ClubLevel != wantQLv || afterQuest.ClubExp != wantQExp {
		t.Fatalf("after quest grant=(lv=%d, exp=%d), want (lv=%d, exp=%d)", afterQuest.ClubLevel, afterQuest.ClubExp, wantQLv, wantQExp)
	}

	// Level-up ticket raw delta (ExpGain == 0, NewLevel > OldLevel path in consume_flow.go).
	rawDelta := adventureClubLevelDeltaRawExp(50, 60)
	if rawDelta == 0 {
		t.Fatal("expected positive adventureClubLevelDeltaRawExp(50, 60)")
	}
	ticketPkts := ws.grantAdventureClubRawExp(ctx, rawDelta, now)
	sawLevelExp, sawOverview = false, false
	for _, p := range ticketPkts {
		if p.Kind == 0 && p.ID == protocol.NotiAdventureLevelExp {
			sawLevelExp = true
		}
		if p.Kind == 0 && p.ID == protocol.NotiAdventureOverview {
			sawOverview = true
		}
	}
	if !sawLevelExp || !sawOverview {
		t.Fatalf("grantAdventureClubRawExp missing NOTI 1337/1331: %+v", ticketPkts)
	}
	afterTicket, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	wantTLv, wantTExp := addAdventureClubExp(afterQuest.ClubLevel, afterQuest.ClubExp, rawDelta)
	if afterTicket.ClubLevel != wantTLv || afterTicket.ClubExp != wantTExp {
		t.Fatalf("after ticket raw grant=(lv=%d, exp=%d), want (lv=%d, exp=%d)", afterTicket.ClubLevel, afterTicket.ClubExp, wantTLv, wantTExp)
	}
}

func TestAradPartyExpAndLegacyOverrideHealingPreserveRealLevel(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	ctx := context.Background()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

	st30, _ := json.Marshal(character.State{Level: 30, Advancement: 1})
	ch30, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "MidChar",
		Profession:    0,
		ConfigVersion: ws.role.ConfigVersion,
		State:         st30,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	chars, err := store.Characters(ctx, acctID)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Seed stale legacy override {level: 1, exp: 150, bonus_power: 4260, promote_tier: 50} on Lv.100 char.
	st, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	st.AradCharOverrides = map[uint32]persistedAradCharOverride{
		uint32(ws.role.ID): {Level: 1, Exp: 150, BonusPower: 4260, PromoteTier: 50},
	}
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatal(err)
	}

	healed, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	ov100 := healed.AradCharOverrides[uint32(ws.role.ID)]
	wantMaxExp := aradExpForLevel(aradAdvGradeAdventure, aradAdvMaxLevel)
	if ov100.Level != aradAdvMaxLevel || ov100.Exp != wantMaxExp {
		t.Fatalf("stale Lv.100 override not healed: got (lv=%d, exp=%d), want (lv=%d, exp=%d)", ov100.Level, ov100.Exp, aradAdvMaxLevel, wantMaxExp)
	}
	if ov100.BonusPower != 4260 || ov100.PromoteTier != 50 {
		t.Fatalf("healing lost BonusPower/PromoteTier: got %+v", ov100)
	}

	// 2. grantAradPartyExp on a Lv.30 character without override adds EXP on top of Lv.30 base EXP.
	var parties [protocol.AradAdventurePartyBlobSize]byte
	binary.LittleEndian.PutUint32(parties[0:4], 1) // char
	binary.LittleEndian.PutUint32(parties[4:8], uint32(ch30.ID))
	grantAradPartyExp(&healed, chars, parties, 150)
	ov30 := healed.AradCharOverrides[uint32(ch30.ID)]
	wantExp30 := aradExpForLevel(aradAdvGradeAdventure, 30) + 150
	if ov30.Level != 30 || ov30.Exp != wantExp30 {
		t.Fatalf("grantAradPartyExp Lv.30 got (lv=%d, exp=%d), want (lv=30, exp=%d)", ov30.Level, ov30.Exp, wantExp30)
	}
}

func TestAdventureShopSpace2APreservesAccountCurrencies(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	ctx := context.Background()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

	// Pre-populate account-shared Space 0x2A balances (Arad Rubies).
	// ev4189CoinItem is a per-character capsule coin stored in Bag, so granting 2 yields slot 1 = 2
	// while the account-shared Arad Space 0x2A currencies at slots 2/3 must remain intact (6 and 4).
	if _, err := store.UpdateAccountSpace2A(acctID, map[uint32]int64{
		10316361: 6,
		10316410: 4,
	}); err != nil {
		t.Fatal(err)
	}

	// Ensure ev4189CoinItem is routed through the non-Arad Space2A branch in deliverAdventureShopItem.
	pkts, applied, err := ws.deliverAdventureShopItem(ctx, ev4189CoinItem, 2, nil, now)
	if err != nil || !applied {
		t.Fatalf("deliverAdventureShopItem(ev4189CoinItem) applied=%v err=%v", applied, err)
	}
	var space2APkt []byte
	for _, p := range pkts {
		if p.Name == "adventure_shop_space2a" && p.Kind == 0 && p.ID == 14 {
			space2APkt = p.Payload
			break
		}
	}
	if len(space2APkt) == 0 {
		t.Fatalf("missing adventure_shop_space2a packet: %+v", pkts)
	}
	rows := compatDecodeSpace2ARows(t, space2APkt)
	var sawRuby1, sawRuby2, sawEvCoin bool
	for _, row := range rows {
		switch row[0] {
		case 10316361:
			sawRuby1 = row[1] == 6
		case 10316410:
			sawRuby2 = row[1] == 4
		case ev4189CoinItem:
			sawEvCoin = row[1] == 2
		}
	}
	if !sawRuby1 || !sawRuby2 || !sawEvCoin {
		t.Fatalf("adventure_shop_space2a wiped account currencies: rows=%+v", rows)
	}
}
