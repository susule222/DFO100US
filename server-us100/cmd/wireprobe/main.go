// wireprobe is the US100 (DFO v2.24.0.124) game gateway built on the refactored core network framework.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"dfolan/internal/admin"
	"dfolan/internal/catalog"
	"dfolan/internal/channelrefresh"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/dnfpb"
	"dfolan/internal/game/protocol"
	"dfolan/internal/game/wire"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/network"
	"dfolan/internal/network/nudp"
	"dfolan/internal/network/webauth"
	"dfolan/internal/pluginhost"
	"dfolan/internal/progression"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"dfolan/internal/world"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// selectAck answers specific command ids the client sends while it is still on
// the character select screen (development knob, see -select-ack).
var selectAck = map[uint16]int{}

// v2.24 ENUM_CMDPACKET_SAVE_CHARACTER_OPTION / ENUM_NOTIPACKET_CHARACTER_OPTION.
// The native reader at 1437920d0 requires exactly 512 bytes after the u32.
// This is a character preference table, not skill ownership, levels or SP.
const characterOptionsTable = "character_options_v224"
const characterOptionSize = 512

// US v2.24 CMD197 and NOTI173 (not the 2.38 account-options message).
// Slider control 143 reads/writes option 87. The getter returns zero until
// the client's general-option reader has initialized its manager.
const generalOptionBytes = 219 * 2
const uiSizeIndex = 87
const (
	// Binary-verified DFO.exe v2.24.0.124 account option indices mirrored by NOTI 376.
	// Legacy NOTI 376 rows left with 0xFFFF in CharacterOption[96..102] skip migration
	// and write 0xFFFF back into these slots; ApplyOption(0x44, 0xFFFF) writes -0.01f
	// to g_fMySkillEffectAlpha (0x14947874c), making all own skill effects invisible.
	generalOptionCutsceneIndex       = 0x0d // 13, default 1
	generalOptionMySkillOpacityIndex = 0x44 // 68, default 100
	generalOptionPartyCutsceneIndex  = 0x61 // 97, default 1 (0x143794afb)
)
const generalOptionsTable = "account_game_options_v224"

func validGeneralOptions(table []byte) bool {
	if len(table) != generalOptionBytes {
		return false
	}
	size := binary.LittleEndian.Uint16(table[uiSizeIndex*2:])
	return size <= 100 || size == 0x7fff
}

func saveGeneralOptions(store *storage.Store, account int64, body []byte) error {
	if len(body) != 448 || binary.LittleEndian.Uint32(body) != generalOptionBytes ||
		!validGeneralOptions(body[4:442]) || !bytes.Equal(body[442:], []byte{0, 0, 0, 0, 0, 0}) {
		return fmt.Errorf("invalid v2.24 general options")
	}
	key := strconv.FormatInt(account, 10)
	return store.Database().Mutate(func(tx *db100.Tx) error {
		var previous []byte
		ok, err := tx.Get(generalOptionsTable, key, &previous)
		if err != nil || (ok && bytes.Equal(previous, body[4:442])) {
			return err
		}
		return tx.Put(generalOptionsTable, key, body[4:442])
	})
}

func generalOptionsOnEntry(store *storage.Store, account int64) ([]byte, error) {
	var table []byte
	ok, err := store.Database().Get(generalOptionsTable, strconv.FormatInt(account, 10), &table)
	if err != nil {
		return nil, err
	}
	if !ok {
		// Native sentinel: no server override, obtain defaults from this client.
		// Still send NOTI173: otherwise even reopening the panel reads zero.
		table = bytes.Repeat([]byte{0xff, 0x7f}, generalOptionBytes/2)
	}
	if !validGeneralOptions(table) {
		return nil, fmt.Errorf("invalid stored v2.24 general options")
	}
	if ok {
		repaired := append([]byte(nil), table...)
		dirty := false
		if val44 := binary.LittleEndian.Uint16(repaired[generalOptionMySkillOpacityIndex*2:]); val44 > 100 && val44 != 0x7fff {
			binary.LittleEndian.PutUint16(repaired[generalOptionMySkillOpacityIndex*2:], 100)
			dirty = true
		}
		if binary.LittleEndian.Uint16(repaired[generalOptionCutsceneIndex*2:]) == 0xffff {
			binary.LittleEndian.PutUint16(repaired[generalOptionCutsceneIndex*2:], 1)
			dirty = true
		}
		if binary.LittleEndian.Uint16(repaired[generalOptionPartyCutsceneIndex*2:]) == 0xffff {
			binary.LittleEndian.PutUint16(repaired[generalOptionPartyCutsceneIndex*2:], 1)
			dirty = true
		}
		if dirty {
			key := strconv.FormatInt(account, 10)
			_ = store.Database().Mutate(func(tx *db100.Tx) error {
				return tx.Put(generalOptionsTable, key, repaired)
			})
			table = repaired
		}
	}
	p := append(binary.LittleEndian.AppendUint32(nil, generalOptionBytes), table...)
	// Two separate length-prefixed auxiliary option blocks. No data supplied:
	// leave their initialized client contents alone; do not populate hotkeys.
	return append(p, 0, 0, 0, 0, 0, 0, 0, 0), nil
}

const (
	characterOptionsAuraMigratedTable = "character_options_aura_v1"
	// characterOptionMySkillOpacityIndex is CharacterOption[96] (0x60, byte offset 192).
	// DFO.exe NOTI 376 (0x1437921af..0x143792290) reads opt[96] and migration flag opt[97].
	// When opt[97] != 0 (including 0xFFFF from an uninitialized table), it skips migrating
	// from AccountOption[0x44], writes opt[96] to AccountOption[0x44], and calls
	// ApplyOption(0x44, val) (0x1437894b7), which stores int16(val)*0.01f into
	// g_fMySkillEffectAlpha (0x14947874c). Leaving opt[96]=0xFFFF sets alpha=-0.01f and
	// hides all own attack skill effects (including Dark Knight and Creator).
	characterOptionMySkillOpacityIndex         = 96
	characterOptionMySkillOpacityMigratedIndex = 97
	// characterOptionShowAuraIndex is CharacterOption[98] (0x62, byte offset 196),
	// mapped to optiongrapic.xui checkbox ID="121" (EventSharingControl="auraeffect").
	// DFO_unpacked.exe CTownUser::UpdateAura (0x143beefc8 -> 0x14378dc80 -> 0x143783e00)
	// checks (CharacterOption[98] == 1) and stores it in [CTownUser+0x22fc]; both
	// RenderAuraBack (0x143bf9550) and RenderAuraFront (0x143bf9a20) gate on it.
	// OptionManager::ctor (0x1450fc2f0) fills all 512 bytes with 0xFF and NOTI 376
	// (0x143792295) does not normalize 0xFFFF to 1, so leaving NOTI 376 unset or 0xFFFF
	// hides all auras in both Town and the Avatar Window preview mannequin.
	characterOptionShowAuraIndex = 98
	// Cutscene/effect pairs migrated by 0x14378e760..0x14378e96b:
	// opt[99]/opt[100] <-> AccountOption[0x0d], opt[101]/opt[102] <-> AccountOption[0x61].
	characterOptionCutsceneIndex              = 99
	characterOptionCutsceneMigratedIndex      = 100
	characterOptionPartyCutsceneIndex         = 101
	characterOptionPartyCutsceneMigratedIndex = 102
)

func characterOptionKey(account, role int64) string {
	return fmt.Sprintf("%d/%d", account, role)
}

func defaultCharacterOptionsTable() []byte {
	table := bytes.Repeat([]byte{0xff}, characterOptionSize)
	binary.LittleEndian.PutUint16(table[characterOptionMySkillOpacityIndex*2:], 100)
	binary.LittleEndian.PutUint16(table[characterOptionMySkillOpacityMigratedIndex*2:], 1)
	binary.LittleEndian.PutUint16(table[characterOptionShowAuraIndex*2:], 1)
	binary.LittleEndian.PutUint16(table[characterOptionCutsceneIndex*2:], 1)
	binary.LittleEndian.PutUint16(table[characterOptionCutsceneMigratedIndex*2:], 1)
	binary.LittleEndian.PutUint16(table[characterOptionPartyCutsceneIndex*2:], 1)
	binary.LittleEndian.PutUint16(table[characterOptionPartyCutsceneMigratedIndex*2:], 1)
	return table
}

func saveCharacterOptions(store *storage.Store, account, role int64, p []byte) error {
	if len(p) != 520 || binary.LittleEndian.Uint32(p) != characterOptionSize ||
		!bytes.Equal(p[516:], []byte{0, 0, 0, 0}) {
		return fmt.Errorf("invalid v2.24 character preference size or padding")
	}
	if _, err := store.LiveCharacter(account, role); err != nil {
		return err
	}
	key := characterOptionKey(account, role)
	return store.Database().Mutate(func(tx *db100.Tx) error {
		var old []byte
		ok, err := tx.Get(characterOptionsTable, key, &old)
		if err != nil {
			return err
		}
		if !ok || !bytes.Equal(old, p[4:516]) {
			if err := tx.Put(characterOptionsTable, key, p[4:516]); err != nil {
				return err
			}
		}
		var migrated bool
		mok, err := tx.Get(characterOptionsAuraMigratedTable, key, &migrated)
		if err != nil {
			return err
		}
		if !mok || !migrated {
			return tx.Put(characterOptionsAuraMigratedTable, key, true)
		}
		return nil
	})
}

func loadCharacterOptions(store *storage.Store, account, role int64) ([]byte, error) {
	key := characterOptionKey(account, role)
	var saved []byte
	ok, err := store.Database().Get(characterOptionsTable, key, &saved)
	if err != nil {
		return nil, err
	}
	if !ok {
		return append(binary.LittleEndian.AppendUint32(nil, characterOptionSize), defaultCharacterOptionsTable()...), nil
	}
	if len(saved) != characterOptionSize {
		return nil, fmt.Errorf("invalid stored v2.24 preference size")
	}
	table := append([]byte(nil), saved...)
	var migrated bool
	mok, err := store.Database().Get(characterOptionsAuraMigratedTable, key, &migrated)
	if err != nil {
		return nil, err
	}
	auraVal := binary.LittleEndian.Uint16(table[characterOptionShowAuraIndex*2:])
	needAuraRepair := auraVal == 0xffff || ((!mok || !migrated) && auraVal == 0)
	needRepair := needAuraRepair
	if needAuraRepair {
		binary.LittleEndian.PutUint16(table[characterOptionShowAuraIndex*2:], 1)
	}
	if binary.LittleEndian.Uint16(table[characterOptionMySkillOpacityIndex*2:]) > 100 {
		binary.LittleEndian.PutUint16(table[characterOptionMySkillOpacityIndex*2:], 100)
		binary.LittleEndian.PutUint16(table[characterOptionMySkillOpacityMigratedIndex*2:], 1)
		needRepair = true
	} else if binary.LittleEndian.Uint16(table[characterOptionMySkillOpacityMigratedIndex*2:]) == 0xffff {
		binary.LittleEndian.PutUint16(table[characterOptionMySkillOpacityMigratedIndex*2:], 1)
		needRepair = true
	}
	if binary.LittleEndian.Uint16(table[characterOptionCutsceneIndex*2:]) > 1 {
		binary.LittleEndian.PutUint16(table[characterOptionCutsceneIndex*2:], 1)
		binary.LittleEndian.PutUint16(table[characterOptionCutsceneMigratedIndex*2:], 1)
		needRepair = true
	} else if binary.LittleEndian.Uint16(table[characterOptionCutsceneMigratedIndex*2:]) == 0xffff {
		binary.LittleEndian.PutUint16(table[characterOptionCutsceneMigratedIndex*2:], 1)
		needRepair = true
	}
	if binary.LittleEndian.Uint16(table[characterOptionPartyCutsceneIndex*2:]) > 1 {
		binary.LittleEndian.PutUint16(table[characterOptionPartyCutsceneIndex*2:], 1)
		binary.LittleEndian.PutUint16(table[characterOptionPartyCutsceneMigratedIndex*2:], 1)
		needRepair = true
	} else if binary.LittleEndian.Uint16(table[characterOptionPartyCutsceneMigratedIndex*2:]) == 0xffff {
		binary.LittleEndian.PutUint16(table[characterOptionPartyCutsceneMigratedIndex*2:], 1)
		needRepair = true
	}
	if needRepair {
		_ = store.Database().Mutate(func(tx *db100.Tx) error {
			if err := tx.Put(characterOptionsTable, key, table); err != nil {
				return err
			}
			return tx.Put(characterOptionsAuraMigratedTable, key, true)
		})
	} else if !mok || !migrated {
		_ = store.Database().Mutate(func(tx *db100.Tx) error {
			return tx.Put(characterOptionsAuraMigratedTable, key, true)
		})
	}
	return append(binary.LittleEndian.AppendUint32(nil, characterOptionSize), table...), nil
}

// Target equipment is a per-character display list, never an item grant or move.
const targetEquipmentTable = "character_target_equipment_v224"

var targetSlots = [...]uint32{12, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 25}

type targetList [12]uint32

func (v targetList) payload() []byte {
	b := make([]byte, 4, 52) // NOTI2304 reads a u32 followed by 12 template IDs.
	for _, id := range v {
		b = binary.LittleEndian.AppendUint32(b, id)
	}
	return b
}
func updateGuideTargets(store *storage.Store, account, role int64, p []byte) (targetList, error) {
	var v targetList
	if len(p) != 112 || p[110] != 0 || p[111] != 0 {
		return v, fmt.Errorf("unexpected guide record size or padding")
	}
	op := p[13] // 1: single, 2: batch, 3: remove. Not a count.
	if op < 1 || op > 3 {
		return v, fmt.Errorf("unknown guide operation %d", op)
	}
	changes := map[int]uint32{}
	for i := 0; i < 12; i++ {
		slot := binary.LittleEndian.Uint32(p[14+4*i:])
		id := binary.LittleEndian.Uint32(p[62+4*i:])
		if slot == 0 && id == 0 {
			continue
		}
		if (op != 2 && i != 0) || (op == 3 && id != 0) || (op != 3 && (id == 0 || id > 0x7fffffff)) {
			return v, fmt.Errorf("invalid guide change")
		}
		index := -1
		for j, k := range targetSlots {
			if k == slot {
				index = j
				break
			}
		}
		if index < 0 {
			return v, fmt.Errorf("unknown guide slot %d", slot)
		}
		if _, dup := changes[index]; dup {
			return v, fmt.Errorf("duplicate guide slot")
		}
		changes[index] = id
	}
	if len(changes) == 0 {
		return v, fmt.Errorf("empty guide change")
	}
	if _, err := store.LiveCharacter(account, role); err != nil {
		return v, err
	}
	key := characterOptionKey(account, role)
	err := store.Database().Mutate(func(tx *db100.Tx) error {
		ok, e := tx.Get(targetEquipmentTable, key, &v)
		if e != nil {
			return e
		}
		before := v
		for j, id := range changes {
			v[j] = id
		}
		if ok && v == before {
			return nil
		}
		return tx.Put(targetEquipmentTable, key, v)
	})
	return v, err
}

// (r)cerashop.etc 014bd4a5f517d8ff45806ab72f8710b62f49503446101cf5c4f27fcb24ea90f1.
// Sealed stackable 590005784, PVF raw SHA a3f6b451b5d4e98103c511dbe7588f6a4e6c972a0ca3406430d1ebd1a9eb6775.
var neoShopSale = storage.CashSale{Product: 3400149, Template: 590005784, Quantity: 1, Cera: 3980}

func neoShopOrder(p []byte) bool {
	return len(p) == 24 && bytes.Equal(p[:6], []byte{0, 0, 1, 0, 255, 255}) && binary.LittleEndian.Uint32(p[6:]) == neoShopSale.Product && bytes.Equal(p[10:], make([]byte, 14))
}
func neoShopAck(product uint32, reason uint16) []byte {
	// v2.24 ACK64 reader consumes distinct success and failure layouts.
	if reason != 0 {
		b := append(protocol.Refusal(reason), 0)
		for _, v := range []uint32{0xffffffff, product, 1, 1, 0} {
			b = binary.LittleEndian.AppendUint32(b, v)
		}
		return b
	}
	b := []byte{1, 0}
	for _, v := range []uint32{0xffffffff, product, 1, 1, 0} {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	b = binary.LittleEndian.AppendUint16(b, 0)
	b = binary.LittleEndian.AppendUint32(b, 0xffffffff)
	return binary.LittleEndian.AppendUint32(b, 0)
}
func shopBagDelivery(src catalog.LootCatalog, rules inventory.BagRules) storage.CashDelivery {
	return func(role storage.Character, sale storage.CashSale) (json.RawMessage, json.RawMessage, error) {
		if sale != neoShopSale || role.ConfigVersion != "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69" || role.ConfigVersion != src.Source.Checksum || rules.Source != role.ConfigVersion {
			return nil, nil, fmt.Errorf("unsupported sale/source")
		}
		b, e := inventory.ReadBag(role.State)
		if e != nil {
			return nil, nil, e
		}
		// Separate unopened instances, stored in the configured consumable range. Never change world drop tables.
		slots := rules.Slots["[throw]"]
		if slots[0] == 0 || slots[1] < slots[0] {
			return nil, nil, fmt.Errorf("no consumable bag")
		}
		local := catalog.LootCatalog{Source: src.Source, Items: map[uint32]catalog.LootItem{sale.Template: {ID: sale.Template, Kind: "stackable", StackableType: "[usable cera package]", StackLimit: 1}}}
		rules.Slots = map[string][2]uint16{"[usable cera package]": slots}
		rules.SlotAliases = nil
		b, slot, e := b.Add(local, rules, sale.Template, sale.Quantity)
		if e != nil {
			return nil, nil, e
		}
		state, e := inventory.SaveBag(role.State, b)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{"slot": slot, "template": sale.Template, "quantity": sale.Quantity})
		return state, receipt, e
	}
}

func main() {
	fixture := flag.String("fixture", "", "optional override server banner fixture to send instead of dynamic ChannelInfo")
	dir := flag.String("output", "runtime/wireprobe", "capture directory")
	gameListen := flag.String("game-listen", "0.0.0.0:0", "game TCP listen address (IPv4 host:port)")
	channelListen := flag.String("channel-listen", "", "optional override for channel-refresh listen address (IPv4 host:port)")
	advertiseHost := flag.String("advertise-host", "", "optional IPv4 address advertised in channel directory when listening on 0.0.0.0")
	responseFile := flag.String("responses", "", "optional JSON override mapping command IDs to response fixture paths")
	dynamicKeys := flag.Bool("dynamic-keys", true, "generate per-session CSPRNG 1024-byte US100 session keys instead of static keys")
	nudpListen := flag.String("nudp-listen", "", "optional US100 NUDP combat relay UDP listen address (e.g. 127.0.0.1:0)")
	webauthListen := flag.String("webauth-listen", "", "optional US100 HTTP/RSA /GetPCSessionKey.php listen address (e.g. 127.0.0.1:0)")
	characterStorage := flag.String("character-storage", "", "enable experimental persisted character handling with this local storage config")
	characterCatalog := flag.String("character-catalog", "configs/characters.generated.json", "PVF-derived profession catalog")
	characterRules := flag.String("character-rules", "configs/character-probe.json", "explicit local bootstrap settings")
	selectProbeConfig := flag.String("select-probe-config", "", "opt in to current-build SELECT parser experiment; does not initialize a town")
	entryBasicProbe := flag.Bool("entry-basic-probe", false, "send experimental current-build minimum actor info after SELECT; does not initialize a town")
	townCatalogFile := flag.String("town-catalog", "", "PVF-derived town-area catalog for the entry experiment")
	townProbeFile := flag.String("town-entry-probe", "", "opt in to experimental town entry using this separate spawn policy")
	worldCatalogFile := flag.String("world-catalog", "", "enable source-backed town transitions and saved positions")
	worldRulesFile := flag.String("world-rules", "configs/world-probe.json", "separate world movement policy")
	entryAdditionProbe := flag.Bool("entry-addition-probe", false, "send current-build source attributes; optional inventory and skills remain pending")
	entryAdditionMarker := flag.Bool("entry-addition-marker", false, "send the mode-1 addition with per-field markers for US100 field mapping (semantic recovery only)")
	entryAppearanceProbe := flag.Bool("entry-appearance-probe", false, "fill the mode-1 23-byte block from the catalog appearance list (semantic recovery only)")
	entryStatProbe := flag.Bool("entry-stat-probe", false, "send the mode-6 45-byte block probe (semantic recovery only; the block target object also carries scene state, so this must stay off for playable runs)")
	entryStatMarker := flag.Bool("entry-stat-marker", false, "send the mode-6 block with distinctive values in the four consumed u32 slots (semantic recovery only)")
	entryStub := flag.Bool("entry-addition-stub", false, "send the mode-1 entry with a key that matches no actor: the client then leaves its loading state without applying any unrecovered field (playable runs use this)")
	injectWatch := flag.String("inject-watch", "", "recovery only: when this file's contents change, send them as a kind-0 id-2 packet to the current session")
	injectWatchDir := flag.String("inject-watch-dir", "", "recovery only: watch this directory for inject-<id>.bin files and send each change as that command id")
	entryRamp := flag.Bool("entry-addition-ramp", false, "recovery only: send the mode-1 entry with a byte ramp in its 23-byte block, inside the entry sequence where the client settles its stats")
	entryLong := flag.Int("entry-addition-long", 0, "recovery only: send the mode-1 entry with this many byte-ramp tail bytes, to measure how far the client reads and whether the loading completes")
	entryNone := flag.Bool("entry-addition-none", false, "recovery only: send the mode-1 entry with every appearance slot marked none, the correct block for a character without equipment")
	entryNoneLong := flag.Int("entry-addition-none-long", 0, "recovery only: none-appearance entry plus this many byte-ramp tail bytes, to expose the sections the client reads after the experience pair")
	questCatalogFile := flag.String("quest-catalog", "", "enable source quest accept/abandon persistence; objectives and rewards are separate")
	vaultRulesFile := flag.String("vault-rules", "", "source vault capacity and empty-state initialization")
	fatigueRulesFile := flag.String("fatigue-rules", "", "separate persisted fatigue and rollover policy")
	dungeonCatalogFile := flag.String("dungeon-catalog", "", "source dungeon layouts and first-room loading experiment")
	pvfSourceFile := flag.String("pvf-source", "", "optional inner PVF archive for on-demand dungeon loading")
	halloweenBundle := flag.String("legacy-halloween-bundle", "", "optional candidate source-rule/dungeon bundle; no default activation")
	spacetimeBundle := flag.String("legacy-spacetime-bundle", "", "isolated spacetime entry candidate; does not advertise the event")
	spacetimeStage := flag.Int("legacy-spacetime-stage", 0, "explicit candidate timeline stage (1..3)")
	spacetimeWeeklyStages := flag.Bool("legacy-spacetime-weekly-stages", false, "unlock three candidate stories per week in the paired client window; excludes manual stage")
	spacetimeFinaleReceipt := flag.String("legacy-spacetime-finale-client-receipt", "", "opt in to the native isolated Spacetime Traveler and finale with its matching client candidate")
	spacetimeTerminalProof := flag.String("legacy-spacetime-terminal-drop-proof", "", "opt in to one-roll Spacetime terminal candidate with the pair's static asset audit")
	lotusBundle := flag.String("legacy-lotus-bundle", "", "isolated Lotus normal mode candidate; does not advertise the event")
	lotusRankBind := flag.String("legacy-lotus-rank-listen", "", "optional isolated Lotus ranking HTTP address (IPv4 loopback only)")
	lotusRankReceipt := flag.String("legacy-lotus-rank-receipt", "", "paired isolated Lotus ranking client receipt")
	lotusInfiniteLabPath := flag.String("legacy-lotus-infinite-lab", "", "pinned disposable mode-2 EXE used as the result-branch proof")
	lotusStockFinishPlugin := flag.Bool("legacy-lotus-stock-finish-plugin", false, "use the direct local stock-image peer only with the verified mapped result branch")
	wisdomProfile := flag.String("legacy-wisdom-preview", "", "isolated 4165 room/client profile; loopback only, always uses a fresh disposable database")
	legacyBatchSchedulePath := flag.String("legacy-batch-schedule", "", "private event windows for an isolated --legacy-wisdom-preview batch; never uses launcher GM")
	legacyPassMailBundle := flag.String("legacy-pass-mail-bundle", "", "audited 516/802 attachment archive for the disposable batch inbox; does not activate either pass")
	legacyBatchValidateOnly := flag.Bool("legacy-batch-validate-only", false, "validate combined preview startup and exit before opening any listeners")
	legacyBatchNativeTrace := flag.Bool("legacy-batch-native-trace", false, "record bounded typed facts from authenticated legacy batch client traffic")
	pixelNativeSelfObservation := flag.Bool("legacy-pixel-native-self", false, "sample only the owned local Pixel player actor in a private V224 preview")
	wisdomNativeArcadeObservation := flag.Bool("legacy-wisdom-native-arcade", false, "sample the owned local 4165 terminal room 100000222 in a private V224 preview")
	legacyLiveEnable := flag.Bool("legacy-live-enable", false, "allow the paired legacy event suite to run alongside live launcher GM and persisted storage")
	legacyClientDir := flag.String("legacy-client-dir", "", "optional installed client root for verifying paired legacy client assets")
	halloweenDailyCandidate := flag.Bool("legacy-halloween-daily-candidate", false, "isolated Halloween wisp/claim server path; does not advertise native event")
	halloweenCalendarReceipt := flag.String("legacy-halloween-calendar-receipt", "", "explicit isolated Chinese Halloween client receipt for the calendar/NPC flag")
	progressionCatalogFile := flag.String("progression-catalog", "", "current-source experience and growth catalog")
	progressionRulesFile := flag.String("progression-rules", "configs/us100/rules.experience.json", "experience progression formula policy")
	lootCatalogFile := flag.String("loot-catalog", "", "current gold/ordinary stackable source projection; equipment pending")
	lootRulesFile := flag.String("loot-rules", "configs/us100/rules.drop.json", "drop and gold formula policy")
	bagRulesFile := flag.String("bag-rules", "configs/us100/rules.bag.json", "bag slot and missing stack limit policy")
	cardRulesFile := flag.String("card-rules", "configs/us100/rules.cards.json", "free-card reward policy")
	learningFile := flag.String("skill-catalog", "", "current PVF learning metadata; enables manual learning and persisted skill slots")
	channelRefreshFile := flag.String("channel-refresh-config", "", "separate local channel directory service for native refresh")
	equipmentRewardFile := flag.String("quest-equipment-catalog", "", "source basic-equipment metadata for atomic quest rewards")
	fameCatalogFile := flag.String("fame-catalog", "", "source PVF fame metadata catalog (.json or .json.gz)")
	wearRulesFile := flag.String("equipment-wear-rules", "", "current-client equipment slots and persistent wear handling")
	soloPartyBootstrap := flag.Bool("solo-party-bootstrap", false, "initialize the owned actor in the current solo party roster")
	accountOptionsFile := flag.String("account-options", "", "sparse current-client account option overrides; other defaults remain client-owned")
	tutorialRoutesFile := flag.String("tutorial-routes", "", "source per-job starting route table")
	tutorialDungeonsFile := flag.String("tutorial-dungeons", "", "source starting-route dungeon catalog")
	gateSetFile := flag.String("gate-set", "configs/us100/gate-set.json", "which optional packets the dungeon gate sends (JSON); see cmd/wireprobe/gate_set.go")
	boosterCatalogFile := flag.String("booster-catalog", "", "source PVF booster/selection/package catalog (JSON or .json.gz)")
	accountName := flag.String("account", "probe", "account the gateway serves")
	requireAccount := flag.Bool("require-account", false, "require an existing database and pre-created account instead of auto-creating")
	gmDir := flag.String("launcher-gm", "", "optional local desktop GM inbox and room drop policy")
	pluginsDir := flag.String("plugins-dir", "", "optional directory of external server DLL plugins (*.dll)")
	rosterV224 := flag.Bool("roster-v224", true, "encode the roster list with the US100 (2.24) row layout")
	rosterPad := flag.Int("roster-pad", 0, "extra bytes to insert after each roster row name (layout experiment)")
	rosterCounter := flag.Int("roster-counter-first", 0, "first u32 of the 848 counter response (development knob)")
	selectAckSpec := flag.String("select-ack", "", "answer these command ids on the select screen with an Ok body, e.g. 217:8,480:8")
	noRoster := flag.Bool("no-roster", false, "do not answer GET_USERINFO with the roster (development knob)")
	rosterDelay := flag.Int("roster-delay", 0, "seconds to wait before answering GET_USERINFO (development knob)")
	userInfoReply := flag.String("userinfo-reply", "", "kind:id to answer GET_USERINFO with, e.g. 1:8 (development knob; default 0:2)")
	rosterEquip := flag.String("roster-equip", "", "attach this appearance entry to every roster row, slot:item, e.g. 12:1000 (development knob)")
	rosterRepeat := flag.Int("roster-repeat", 0, "re-send the GET_USERINFO reply this many times in the same connection (development knob)")
	rosterRepeatDelayMS := flag.Int("roster-repeat-delay", 4000, "milliseconds between repeated replies")
	rosterMarkers := flag.Bool("roster-markers", false, "fill unknown roster fields with distinct markers (semantic recovery only)")
	rosterLayoutProbe := flag.Bool("roster-layout-probe", false, "send explicit post-name roster bytes per row to bisect the portrait field (semantic recovery only)")
	townAuctionPilot := flag.Bool("town-auction-pilot", false, "enable the isolated fixed-price material market and its dedicated mailbox")
	townAuctionAI := flag.Bool("town-auction-ai", false, "enable AI dummy auction sellers/buyers and full auction hall rules (requires -town-auction-pilot)")
	flag.Parse()
	if *legacyClientDir != "" {
		legacyClientDirOverride = *legacyClientDir
	}
	legacyLiveModeOverride = *legacyLiveEnable
	if *legacyBatchNativeTrace && (*legacyBatchSchedulePath == "" || *wisdomProfile == "" ||
		(!*legacyLiveEnable && (*gmDir != "" || *pluginsDir != "" || *injectWatch != "" || *injectWatchDir != ""))) {
		log.Fatal("native batch trace requires an isolated profile and schedule, with no GM, plugins or injection watches")
	}
	if *pixelNativeSelfObservation && (!*legacyBatchNativeTrace || (!*legacyLiveEnable && (*channelRefreshFile != "" || *requireAccount))) {
		log.Fatal("Pixel native self observation requires a direct private batch and its bounded trace")
	}
	if *wisdomNativeArcadeObservation && (!*legacyBatchNativeTrace || (!*legacyLiveEnable && (*channelRefreshFile != "" || *requireAccount))) {
		log.Fatal("Wisdom native arcade observation requires a direct private batch and its bounded trace")
	}
	if *legacyBatchValidateOnly && (*legacyBatchSchedulePath == "" || *wisdomProfile == "" || *gmDir != "" ||
		*pluginsDir != "" || *injectWatch != "" || *injectWatchDir != "") {
		log.Fatal("batch validation requires an isolated profile and schedule, with no GM, plugins or injection watches")
	}
	if *lotusInfiniteLabPath != "" && (*legacyBatchSchedulePath == "" || *wisdomProfile == "" || *lotusRankBind == "" || *lotusRankReceipt == "") {
		log.Fatal("Lotus infinite laboratory requires combined preview, its schedule, and the paired loopback ranking endpoint")
	}
	if *lotusStockFinishPlugin && (*lotusInfiniteLabPath == "" || (!*legacyLiveEnable && (*gmDir != "" || *pluginsDir != "" ||
		*injectWatch != "" || *injectWatchDir != "" || *channelRefreshFile != "" || *requireAccount))) {
		log.Fatal("Lotus stock-image plugin requires the pinned result artifact and a direct disposable preview, with no shared services")
	}
	if *legacyPassMailBundle != "" && (*legacyBatchSchedulePath == "" || *wisdomProfile == "" ||
		(!*legacyLiveEnable && (*gmDir != "" || *pluginsDir != "" || *injectWatch != "" || *injectWatchDir != ""))) {
		log.Fatal("historical pass mail requires the disposable combined preview and no GM, plugins or injection watches")
	}
	explicitFlags := map[string]bool{}
	flag.Visit(func(f *flag.Flag) {
		explicitFlags[f.Name] = true
	})
	if !explicitFlags["dynamic-keys"] && (*fixture != "" || *responseFile != "") {
		*dynamicKeys = false
	}
	if *townAuctionPilot {
		host, _, splitErr := net.SplitHostPort(*gameListen)
		ip := net.ParseIP(host)
		if !*dynamicKeys || *characterStorage == "" || splitErr != nil || ip == nil || !(ip.IsLoopback() || ip.IsUnspecified()) {
			log.Fatal("-town-auction-pilot requires dynamic keys, persisted character storage and a loopback or wildcard -game-listen")
		}
		if !*legacyLiveEnable && (*wisdomProfile != "" || *legacyPassMailBundle != "") {
			log.Fatal("-town-auction-pilot cannot be combined with isolated legacy preview mailbox flags")
		}
	}
	if *rosterEquip != "" {
		var slot, item int
		if _, err := fmt.Sscanf(*rosterEquip, "%d:%d", &slot, &item); err == nil && slot >= 0 && slot < 24 {
			character.RosterEquipment = []protocol.Equipment{{Slot: byte(slot), Item: uint32(item)}}
			log.Printf("roster equip knob: slot=%d item=%d applied to every row", slot, item)
		} else {
			log.Fatalf("invalid -roster-equip %q (want slot:item)", *rosterEquip)
		}
	}
	if *injectWatch != "" {
		go watchInject(*injectWatch)
	}
	if *injectWatchDir != "" {
		go watchInjectDir(*injectWatchDir)
	}
	gateSet, gateSetRead, e := loadGateSet(*gateSetFile)
	if e != nil {
		log.Fatal(e)
	}
	if gateSetRead {
		log.Printf("gate set: read %s -> minimal_gate=%v gate_ack=%v enter_select=%v candidate_list=%v user_area=%v party_preload=%v enter_select_state=%d reference_order=%v",
			*gateSetFile, gateSet.MinimalGate, gateSet.GateAck, gateSet.EnterSelect, gateSet.CandidateList,
			gateSet.UserAreaSelect, gateSet.PartyPreload, gateSet.EnterSelectState, gateSet.ReferenceOrder)
	} else {
		cwd, cwdErr := os.Getwd()
		if cwdErr != nil {
			cwd = "?"
		}
		log.Printf("gate set: %s NOT FOUND (working dir %s) -> using defaults minimal_gate=%v candidate_list=%v; pass an absolute path if that is not intended",
			*gateSetFile, cwd, gateSet.MinimalGate, gateSet.CandidateList)
	}
	var accountOptionsPayload []byte
	if *accountOptionsFile != "" {
		data, err := os.ReadFile(*accountOptionsFile)
		if err != nil {
			log.Fatal(err)
		}
		var overrides map[uint16]uint16
		if err = json.Unmarshal(data, &overrides); err != nil {
			log.Fatal(err)
		}
		accountOptionsPayload, err = protocol.AccountOptions(overrides)
		if err != nil {
			log.Fatal(err)
		}
	}
	gameHost, _, gameListenError := net.SplitHostPort(*gameListen)
	if gameListenError != nil || net.ParseIP(gameHost) == nil || net.ParseIP(gameHost).To4() == nil {
		log.Fatal("game-listen must be an explicit IPv4 address")
	}
	if *advertiseHost != "" {
		ip := net.ParseIP(*advertiseHost)
		if ip == nil || ip.To4() == nil || ip.To4().IsUnspecified() || len(ip.To4().String()) > 15 {
			log.Fatal("advertise-host must be a non-unspecified IPv4 address")
		}
	}
	if *channelListen != "" {
		chHost, _, chErr := net.SplitHostPort(*channelListen)
		if chErr != nil || net.ParseIP(chHost) == nil || net.ParseIP(chHost).To4() == nil {
			log.Fatal("channel-listen must be an explicit IPv4 host:port")
		}
	}
	if *entryBasicProbe && (*selectProbeConfig == "" || (*characterStorage == "" && *wisdomProfile == "")) {
		log.Fatal("entry basic probe requires persisted characters and SELECT probe configuration")
	}
	var townCatalog catalog.TownArea
	var townPolicy struct {
		X     uint16  `json:"x"`
		Y     uint16  `json:"y"`
		Flags [3]byte `json:"flags"`
	}
	if *townProbeFile != "" {
		if !*entryBasicProbe || *townCatalogFile == "" {
			log.Fatal("town probe requires basic actor and town catalog")
		}
		var e error
		townCatalog, e = catalog.LoadTownArea(*townCatalogFile)
		if e != nil {
			log.Fatal(e)
		}
		b, e := os.ReadFile(*townProbeFile)
		if e != nil {
			log.Fatal(e)
		}
		if e = json.Unmarshal(b, &townPolicy); e != nil {
			log.Fatal(e)
		}
		if !townCatalog.Allows(255, townPolicy.X, townPolicy.Y) {
			log.Fatal("spawn policy lies outside source walkable rectangles")
		}
	}
	var selectProbe *protocol.SelectProbeState
	if *selectProbeConfig != "" {
		b, e := os.ReadFile(*selectProbeConfig)
		if e != nil {
			log.Fatal(e)
		}
		selectProbe = new(protocol.SelectProbeState)
		if e = json.Unmarshal(b, selectProbe); e != nil {
			log.Fatal(e)
		}
		if _, e = protocol.SelectProbeSuccess(*selectProbe); e != nil {
			log.Fatal(e)
		}
	}
	var characters *character.Service
	var worldService *world.Service
	var wearService *inventory.WearService
	var questService *quest.Service
	var vaultService *inventory.VaultService
	var fatigueService *character.FatigueService
	var developmentAccount int64
	var dungeonCatalog *catalog.DungeonCatalog
	var halloween *halloweenRuntime
	var spacetime *spacetimeRuntime
	var lotus *lotusRuntime
	var wisdom *wisdomRuntime
	var progressionService *character.ProgressionService
	var lootService *loot.Service
	var ticketCatalog *catalog.TicketCatalog
	var legacyPreviewEventsPath string
	legacyPreviewPolicy, err := loadLegacyBatchSchedule(*legacyBatchSchedulePath, *wisdomProfile != "")
	if err != nil {
		log.Fatal(err)
	}
	if *wisdomProfile != "" {
		if !*legacyLiveEnable {
			if e := validateWisdomPreviewIsolation(*gameListen, *characterStorage, *requireAccount); e != nil {
				log.Fatal(e)
			}
			if *gmDir != "" || (*advertiseHost != "" && *advertiseHost != "127.0.0.1") ||
				(*channelRefreshFile != "" && *channelListen == "") ||
				!wisdomPreviewOptionalLoopback(*channelListen, *webauthListen, *nudpListen) {
				log.Fatal("Wisdom preview disallows a shared GM inbox and external companion listeners")
			}
		}
		var e error
		wisdom, e = loadWisdomPreviewWithOptions(*wisdomProfile, *legacyClientDir, *legacyLiveEnable)
		if e != nil {
			log.Fatalf("Wisdom isolated profile: %v", e)
		}
	}
	if *characterStorage != "" || wisdom != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var cfg storage.Config
		var e error
		if wisdom != nil && !*legacyLiveEnable {
			cfg, e = newWisdomPreviewStorage()
			if e == nil && *legacyBatchSchedulePath != "" {
				legacyPreviewEventsPath, e = writeLegacyBatchSchedule(cfg, legacyPreviewPolicy)
			}
			if e == nil {
				*dir = filepath.Join(filepath.Dir(cfg.DBPath), "wire")
				log.Printf("Wisdom preview uses a fresh isolated store: %s", cfg.DBPath)
			}
		} else {
			cfg, e = storage.LoadConfig(*characterStorage)
		}
		if e != nil {
			log.Fatal(e)
		}
		if *requireAccount {
			cfg.RequireExisting = true
			cfg.SkipSeed = true
		}
		s, e := storage.Open(ctx, cfg)
		if e != nil {
			log.Fatal(e)
		}
		defer s.Close()
		if e = s.Migrate(ctx); e != nil {
			log.Fatal(e)
		}
		if e = s.MigrateTutorial(ctx); e != nil {
			log.Fatal(e)
		}
		// The account cera ledger backs the balance sent in SELECT.
		if e = s.MigrateGrants(ctx); e != nil {
			log.Fatal(e)
		}
		data, e := catalog.LoadCharacters(*characterCatalog)
		if e != nil {
			log.Fatal(e)
		}
		b, e := os.ReadFile(*characterRules)
		if e != nil {
			log.Fatal(e)
		}
		var rules character.Rules
		if e = json.Unmarshal(b, &rules); e != nil {
			log.Fatal(e)
		}
		characters, e = character.New(s, data, rules)
		if e != nil {
			log.Fatal(e)
		}
		protocol.RosterRowPad = *rosterPad
		protocol.RosterCounterFirst = uint32(*rosterCounter)
		for _, part := range strings.Split(*selectAckSpec, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			idText, lenText, _ := strings.Cut(part, ":")
			id, e1 := strconv.Atoi(strings.TrimSpace(idText))
			n, e2 := strconv.Atoi(strings.TrimSpace(lenText))
			if e1 != nil || e2 != nil || id <= 0 {
				continue
			}
			if n < 1 {
				n = 1
			}
			selectAck[uint16(id)] = n
		}
		if len(selectAck) > 0 {
			log.Printf("select ack overrides: %v", selectAck)
		}
		if *rosterV224 {
			// The US100 (2.24.0.124) client parses a different roster row than
			// the 2.38 reference build; the layouts are not interchangeable.
			characters.V224 = true
		}
		if *rosterMarkers {
			// Semantic-recovery mode: every unknown roster field carries a
			// distinct marker. Not for gameplay.
			characters.RosterMarkers = true
		}
		if *rosterLayoutProbe {
			// Semantic-recovery mode: explicit post-name bytes per row to
			// bisect which byte drives the character-select portrait.
			characters.RosterLayoutProbe = true
		}
		if *learningFile != "" {
			characters.Learning, e = character.LoadLearningCatalog(*learningFile, data.Source.Checksum)
			if e != nil {
				log.Fatal(e)
			}
			if e = s.MigrateCharacterEvents(ctx); e != nil {
				log.Fatal(e)
			}
		}
		if *requireAccount {
			var found bool
			developmentAccount, found, e = s.FindAccount(ctx, *accountName)
			if e != nil {
				log.Fatal(e)
			}
			if !found {
				log.Fatalf("account %q does not exist in database (create an account in the launcher first)", *accountName)
			}
		} else {
			var found bool
			developmentAccount, found, e = s.FindAccount(ctx, *accountName)
			if e != nil {
				log.Fatal(e)
			}
			if !found {
				developmentAccount, e = s.DevelopmentAccount(ctx, *accountName)
				if e != nil {
					log.Fatal(e)
				}
			}
		}
	}
	if *entryAdditionProbe && !*entryBasicProbe {
		log.Fatal("addition requires a basic actor")
	}
	if *fatigueRulesFile != "" {
		if characters == nil || selectProbe == nil {
			log.Fatal("fatigue requires persisted characters and SELECT")
		}
		var e error
		fatigueService, e = character.LoadFatigueService(characters.Store, *fatigueRulesFile)
		if e != nil {
			log.Fatal(e)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		e = characters.Store.MigrateFatigue(ctx)
		cancel()
		if e != nil {
			log.Fatal(e)
		}
	}
	if *worldCatalogFile != "" {
		if characters == nil || *townProbeFile == "" {
			log.Fatal("world requires persisted characters and a spawn policy")
		}
		data, e := catalog.LoadWorld(*worldCatalogFile)
		if e != nil {
			log.Fatal(e)
		}
		b, e := os.ReadFile(*worldRulesFile)
		if e != nil {
			log.Fatal(e)
		}
		var rules world.Rules
		if e = json.Unmarshal(b, &rules); e != nil {
			log.Fatal(e)
		}
		if data.Source.Checksum != characters.Catalog.Source.Checksum {
			log.Fatal("world/character source versions differ")
		}
		worldService = &world.Service{Store: characters.Store, Catalog: data, Rules: rules}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		e = characters.Store.MigrateWorld(ctx)
		cancel()
		if e != nil {
			log.Fatal(e)
		}
	}
	var dungeonPVF *pvfDungeonResolver
	if *dungeonCatalogFile != "" {
		if worldService == nil {
			log.Fatal("dungeons require world sessions")
		}
		data, e := catalog.LoadDungeons(*dungeonCatalogFile)
		if e != nil {
			log.Fatal(e)
		}
		if data.Source.Checksum != worldService.Catalog.Source.Checksum {
			log.Fatal("dungeon/world source versions differ")
		}
		dungeonCatalog = &data
		dungeonPVF = newPVFDungeonResolver(*pvfSourceFile, *dir, *dungeonCatalogFile, *lootCatalogFile)
		if dungeonPVF != nil {
			log.Printf("pvf dungeon fallback: configured (%s)", dungeonPVF.path)
		}
	}
	if *halloweenBundle != "" {
		if dungeonCatalog == nil {
			log.Fatal("Halloween candidate requires the regular dungeon source")
		}
		var err error
		halloween, err = loadHalloweenRuntime(*halloweenBundle, dungeonCatalog.Source.Checksum)
		if err != nil {
			log.Fatalf("Halloween candidate: %v", err)
		}
	}
	if *spacetimeWeeklyStages && (*spacetimeStage != 0 || *spacetimeFinaleReceipt == "") {
		log.Fatal("weekly Spacetime stages require a matched client receipt and exclude a manual stage")
	}
	if *spacetimeBundle != "" || *spacetimeStage != 0 || *spacetimeWeeklyStages {
		if *spacetimeBundle == "" || dungeonCatalog == nil {
			log.Fatal("spacetime candidate requires its bundle and the regular dungeon source")
		}
		var err error
		stage := *spacetimeStage
		if *spacetimeWeeklyStages {
			stage = 1 // source loader validates stage range; runtime derives the actual stage
		}
		spacetime, err = loadSpacetimeRuntime(*spacetimeBundle, dungeonCatalog.Source.Checksum, stage)
		if err != nil {
			log.Fatalf("spacetime candidate: %v", err)
		}
	}
	if *halloweenDailyCandidate {
		if halloween == nil || halloween.wispTemplate != catalog.LegacyHalloweenWispTemplate {
			log.Fatal("Halloween daily candidate requires the matching source wisp bundle")
		}
		halloween.dailyCandidate = true
	}
	if *halloweenCalendarReceipt != "" {
		if halloween == nil || !halloween.dailyCandidate {
			log.Fatal("Halloween calendar requires the Halloween source bundle and daily candidate")
		}
		var err error
		halloween.clientCalendar, err = loadHalloweenClientCalendar(*halloweenCalendarReceipt)
		if err != nil {
			log.Fatalf("Halloween client calendar: %v", err)
		}
	}
	if *progressionCatalogFile != "" {
		if characters == nil || dungeonCatalog == nil {
			log.Fatal("progression requires source characters and dungeon sessions")
		}
		data, e := catalog.LoadProgression(*progressionCatalogFile)
		if e != nil {
			log.Fatal(e)
		}
		rules, e := progression.LoadRules(*progressionRulesFile)
		if e != nil {
			log.Fatal(e)
		}
		if data.Source.Checksum != characters.Catalog.Source.Checksum || data.Source.Checksum != dungeonCatalog.Source.Checksum {
			log.Fatal("progression source version mismatch")
		}
		progressionService = &character.ProgressionService{Store: characters.Store, Catalog: data, Professions: characters.Catalog, Rules: rules}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		e = characters.Store.MigrateCharacterEvents(ctx)
		cancel()
		if e != nil {
			log.Fatal(e)
		}
	}
	var tutorialRoutes *catalog.TutorialCatalog
	var tutorialDungeons *catalog.DungeonCatalog
	if *tutorialRoutesFile != "" {
		if dungeonCatalog == nil || characters == nil {
			log.Fatal("starting routes require source dungeons and persisted characters")
		}
		if *tutorialDungeonsFile == "" {
			log.Fatal("starting routes require their own dungeon catalog")
		}
		routes, e := catalog.LoadTutorialRoutes(*tutorialRoutesFile, characters.Catalog.Source.Checksum)
		if e != nil {
			log.Fatal(e)
		}
		data, e := catalog.LoadDungeons(*tutorialDungeonsFile)
		if e != nil {
			log.Fatal(e)
		}
		if data.Source.Checksum != characters.Catalog.Source.Checksum {
			log.Fatal("starting-route dungeon source version differs")
		}
		tutorialRoutes, tutorialDungeons = routes, &data
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		e = characters.Store.MigrateBirth(ctx)
		cancel()
		if e != nil {
			log.Fatal(e)
		}
	}
	if *lootCatalogFile != "" {
		if progressionService == nil {
			log.Fatal("loot requires progression and owned dungeon sessions")
		}
		c, e := catalog.LoadLoot(*lootCatalogFile)
		if e != nil {
			log.Fatal(e)
		}
		r, e := loot.LoadRules(*lootRulesFile)
		if e != nil {
			log.Fatal(e)
		}
		bag, e := inventory.LoadBagRules(*bagRulesFile)
		if e != nil {
			log.Fatal(e)
		}
		tables, e := loot.Parse(c)
		if e != nil {
			log.Fatal(e)
		}
		if c.Source.Checksum != characters.Catalog.Source.Checksum || bag.Source != c.Source.Checksum {
			log.Fatal("loot source mismatch")
		}
		lootService = &loot.Service{Store: characters.Store, Catalog: c, Rules: r, BagRules: bag, Tables: tables}
		boosterPath := *boosterCatalogFile
		if boosterPath == "" {
			for _, cand := range []string{
				filepath.Join(filepath.Dir(*lootCatalogFile), "boosters.generated.json.gz"),
				filepath.Join("configs", "us100", "boosters.generated.json.gz"),
			} {
				if _, statErr := os.Stat(cand); statErr == nil {
					boosterPath = cand
					break
				}
			}
		}
		if boosterPath != "" {
			bc, be := catalog.LoadBoosters(boosterPath)
			if be != nil {
				log.Fatal(be)
			}
			lootService.Boosters = bc
			registerInventoryLookups(bc, nil)
			log.Printf("booster catalog: loaded %d boxes from %s", len(bc.Boxes), boosterPath)
		}
		if tc, tp := loadTicketCatalog(*lootCatalogFile, boosterPath); tc != nil {
			ticketCatalog = tc
			log.Printf("ticket catalog: loaded %d entries from %s", len(tc.Tickets), tp)
		}
		cards, e := loot.LoadCardRules(*cardRulesFile)
		if e != nil {
			log.Fatal(e)
		}
		lootService.CardPolicy = &cards
	}
	if *lotusBundle != "" {
		if lootService == nil || worldService == nil {
			log.Fatal("Lotus candidate requires the matching game world and loot catalog")
		}
		var err error
		lotus, err = loadLotusRuntimeWithMode(*lotusBundle, lootService.Catalog, *legacyLiveEnable)
		if err != nil {
			log.Fatalf("Lotus candidate: %v", err)
		}
	}
	if wisdom != nil && (worldService == nil || lootService == nil ||
		worldService.Catalog.Source.Checksum != wisdom.source || lootService.Catalog.Source.Checksum != wisdom.source) {
		log.Fatal("Wisdom isolated preview requires the same source game world and loot")
	}
	titleBookCatalog := catalog.LoadTitleBookCatalogBestEffort(*questCatalogFile)
	expertJobCatalog := catalog.LoadExpertJobCatalogBestEffort(*questCatalogFile)
	if expertJobCatalog != nil {
		log.Printf("expert job catalog: loaded %d jobs, %d item meta entries", len(expertJobCatalog.Jobs), len(expertJobCatalog.ItemMeta))
	}
	monsterCollectionCatalog := catalog.LoadMonsterCollectionCatalogBestEffort(*questCatalogFile)
	if monsterCollectionCatalog != nil {
		log.Printf("monster collection catalog: loaded %d groups, %d collections, %d pieces", len(monsterCollectionCatalog.Groups), len(monsterCollectionCatalog.Collections), len(monsterCollectionCatalog.Pieces))
	}
	epicPieceCatalog := catalog.LoadEpicPieceCatalogBestEffort(*questCatalogFile)
	if epicPieceCatalog != nil {
		log.Printf("epic piece catalog: loaded %d pieces, %d recipes", len(epicPieceCatalog.Pieces), len(epicPieceCatalog.Recipes))
		if lootService != nil {
			lootService.EpicPieces = epicPieceCatalog
		}
	}
	responses := map[uint16][]byte{}
	if *questCatalogFile != "" {
		if worldService == nil {
			log.Fatal("quests require world character sessions")
		}
		data, e := catalog.LoadQuests(*questCatalogFile)
		if e != nil {
			log.Fatal(e)
		}
		if data.Source.Checksum != characters.Catalog.Source.Checksum {
			log.Fatal("quest/character source versions differ")
		}
		questService = &quest.Service{Store: characters.Store, Catalog: data, Professions: characters.Catalog, Progression: progressionService, Learning: characters.Learning}
		if *equipmentRewardFile != "" {
			if lootService == nil {
				log.Fatal("quest inventory requires the shared bag catalog")
			}
			equipment, e := inventory.LoadEquipmentCatalog(*equipmentRewardFile, data.Source.Checksum)
			if e != nil {
				log.Fatal(e)
			}
			if *fameCatalogFile != "" {
				if ferr := equipment.LoadFameFile(*fameCatalogFile); ferr != nil {
					log.Fatal(ferr)
				}
			}
			log.Printf("fame catalog: loaded %d entries", equipment.FameEntryCount())
			if *spacetimeTerminalProof != "" {
				if spacetime == nil || *spacetimeFinaleReceipt == "" {
					log.Fatal("Spacetime terminal-drop candidate requires the explicit source bundle and paired client receipt")
				}
				equipment, e = spacetime.configureTerminalDrops(equipment, lootService.BagRules)
				if e != nil {
					log.Fatalf("Spacetime terminal-drop candidate: %v", e)
				}
			} else if spacetime != nil && *spacetimeFinaleReceipt != "" &&
				len(spacetime.sourceDrops.Equipment) == 244 && len(spacetime.sourceDrops.Stackable) == 14 {
				if nextEq, te := spacetime.configureTerminalDrops(equipment, lootService.BagRules); te != nil {
					log.Printf("warning: spacetime terminal drops disabled: %v", te)
				} else {
					equipment = nextEq
					log.Printf("spacetime terminal drops: configured %d routes", len(spacetime.terminalDrops.tables))
				}
			}
			questService.Inventory = &inventory.Awarder{Catalog: lootService.Catalog, Rules: lootService.BagRules, Equipment: equipment}
			if lootService.Boosters != nil && lootService.Boosters.DNL != nil {
				questService.DNL = &dnlQuestBridge{store: characters.Store, cat: lootService.Boosters.DNL}
			}
			if *wearRulesFile != "" {
				rules, err := inventory.LoadWearRules(*wearRulesFile, data.Source.Checksum)
				if err != nil {
					log.Fatal(err)
				}
				wearService = &inventory.WearService{Store: characters.Store, Catalog: equipment, Professions: characters.Catalog, BagRules: lootService.BagRules, Rules: rules, DisjointMeta: lookupDisjointMeta, ExpertJob: expertJobCatalog}
			}
			// The same source equipment catalog backs quest rewards,
			// monster gear drops, and Adventurer Fame calculations.
			lootService.Equipment = equipment
			characters.Equipment = equipment
			registerInventoryLookups(lootService.Boosters, equipment)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		e = characters.Store.MigrateQuests(ctx)
		if e == nil {
			e = characters.Store.MigrateQuestObjectives(ctx)
		}
		if e == nil && progressionService != nil {
			e = characters.Store.MigrateQuestRewards(ctx)
		}
		cancel()
		if e != nil {
			log.Fatal(e)
		}
	}
	if wisdom != nil && wisdom.entry != nil {
		if dungeonCatalog == nil || dungeonCatalog.Gates == nil || dungeonCatalog.Source.Checksum != wisdom.source ||
			fatigueService == nil || questService == nil || questService.Index().Entries[uint32(catalog.WisdomDungeonQuest)] == nil {
			log.Fatal("Wisdom historical admission requires the paired ordinary dungeon, fatigue and episode quest catalogs")
		}
		gate := worldService.Catalog.Areas[catalog.AreaKey(78, 0)]
		if gate.Kind != "[dungeon gate]" || gate.Worldmap != catalog.WisdomDungeonWorldmap {
			log.Fatal("Wisdom historical admission requires the resolved Elrox dungeon gate")
		}
	}
	if *spacetimeTerminalProof != "" && (spacetime == nil || spacetime.terminalDrops == nil) {
		log.Fatal("Spacetime terminal-drop candidate requires shared quest and equipment services")
	}
	if *spacetimeFinaleReceipt != "" {
		if spacetime == nil || spacetime.prize.Box != catalog.SpacetimeFinalReward || questService == nil ||
			questService.Index().Entries[uint32(catalog.SpacetimeIntroQuestID)] != nil || questService.Index().Entries[uint32(catalog.SpacetimeFinalQuestID)] != nil {
			log.Fatal("Spacetime finale requires its prize, ordinary quest service, and two unused quest IDs")
		}
		var err error
		spacetime.client, err = loadSpacetimeClientWindow(*spacetimeFinaleReceipt)
		if err != nil {
			log.Fatalf("Spacetime finale client candidate: %v", err)
		}
		if *spacetimeWeeklyStages {
			if !spacetime.hasWeeklyWindow() {
				log.Fatal("Spacetime client window ends before the third weekly stage can open")
			}
			spacetime.weeklyStages = true
		}
	}
	if *spacetimeTerminalProof != "" {
		if err := spacetime.verifyTerminalDropProof(*spacetimeTerminalProof); err != nil {
			log.Fatalf("Spacetime terminal drop asset proof: %v", err)
		}
	}
	if *legacyBatchSchedulePath != "" {
		if err := validateLegacyBatchWindows(legacyPreviewPolicy, wisdom, halloween, *halloweenCalendarReceipt,
			spacetime, *spacetimeFinaleReceipt, lotus); err != nil {
			log.Fatalf("legacy batch preview: %v", err)
		}
	}
	var legacyPassMailFlows []storage.LegacyPassFlow
	if *legacyPassMailBundle != "" {
		if wisdom == nil || !wisdom.combinedClient || !legacyPassMailPairedPVF(wisdom.clientDigest) ||
			(legacyPreviewEventsPath == "" && !(*legacyLiveEnable && *legacyBatchSchedulePath != "")) || lootService == nil ||
			lootService.BagRules.Source != wisdom.source || lootService.Catalog.Source.Checksum != wisdom.source {
			log.Fatal("historical pass mail requires the audited combined client and authored bag source")
		}
		legacyPassMailFlows, err = loadLegacyPassMailBundle(*legacyPassMailBundle, wisdom.source)
		if err != nil {
			log.Fatal(err)
		}
	}
	if *lotusInfiniteLabPath != "" {
		if wisdom == nil || !wisdom.combinedClient || wisdom.pixelOpen == nil || lotus == nil ||
			!legacyPreviewPolicy.Lotus.Enabled || !events.ValidLotusInfiniteMode(lotus.rules.Infinite) ||
			!sameLegacyPreviewFile(*lotusRankReceipt, wisdom.clientReceipt) {
			log.Fatal("Lotus infinite laboratory requires the same staged client receipt and known infinite rules")
		}
		if err := loadLotusRankReceipt(*lotusRankReceipt, *lotusRankBind); err != nil {
			log.Fatal(err)
		}
		lab, err := loadLotusNativeFinishLab(*lotusInfiniteLabPath)
		if err != nil {
			log.Fatal(err)
		}
		lotus.infiniteLab = lab
	}
	if *vaultRulesFile != "" {
		if characters == nil {
			log.Fatal("vault initialization requires characters")
		}
		rules, e := inventory.LoadVaultRules(*vaultRulesFile)
		if e != nil {
			log.Fatal(e)
		}
		var vaultLootCat *catalog.LootCatalog
		if lootService != nil {
			vaultLootCat = &lootService.Catalog
		}
		vaultService = &inventory.VaultService{Store: characters.Store, Rules: rules, Catalog: vaultLootCat}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		e = characters.Store.MigrateVault(ctx)
		cancel()
		if e != nil {
			log.Fatal(e)
		}
	}
	if *responseFile != "" {
		b, err := os.ReadFile(*responseFile)
		if err != nil {
			log.Fatal(err)
		}
		paths := map[uint16]string{}
		if err = json.Unmarshal(b, &paths); err != nil {
			log.Fatal(err)
		}
		for id, path := range paths {
			b, err := os.ReadFile(path)
			if err != nil {
				log.Fatal(err)
			}
			if err = wire.ValidateServer(b); err != nil {
				log.Fatal(err)
			}
			responses[id] = b
		}
	}
	if *legacyBatchValidateOnly {
		if characters == nil || worldService == nil || lootService == nil || !gateSet.EnterSelect || !gateSet.GateAck ||
			legacyPreviewEventsPath == "" || wisdom.pixelOpen == nil {
			log.Fatal("combined preflight requires the source world, gated selection, and paired 617 startup")
		}
		if saved, e := events.Load(legacyPreviewEventsPath); e != nil || saved.SummerAttendance != legacyPreviewPolicy.SummerAttendance ||
			saved.HalloweenForest != legacyPreviewPolicy.HalloweenForest || saved.Spacetime != legacyPreviewPolicy.Spacetime || saved.Lotus != legacyPreviewPolicy.Lotus {
			log.Fatal("private batch clocks failed readback")
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"mode": "legacy_batch_preflight_only", "listeners_started": false,
			"source": wisdom.source, "client_receipt": wisdom.clientReceipt, "candidate_calendar_policy": true,
			"candidate_historical_wisdom": true, "candidate_pixel_open": true, "candidate_lotus_infinite_lab": lotus != nil && lotus.infiniteLab.verified,
			"lotus_mode2_requires_local_peer_image":    true,
			"lotus_mode2_requires_stock_mapped_branch": *lotusStockFinishPlugin,
			"candidate_pixel_native_self_reader":       *pixelNativeSelfObservation,
			"candidate_pixel_native_scene_reader":      *pixelNativeSelfObservation && wisdom.pixelOpen.encounters != nil,
			"candidate_wisdom_native_arcade_reader":    *wisdomNativeArcadeObservation && wisdom.arcade != nil,
			"candidate_pixel_material_evidence":        wisdom.pixelOpen.material != (catalog.PixelGoblinMaterial{}),
			"candidate_pixel_fatigue_potion":           wisdom.pixelOpen.potion.Path != "",
			"candidate_pixel_mission_mail":             wisdom.pixelOpen.missionMail != nil,
			"candidate_pixel_witnessed_ko":             wisdom.pixelOpen.koHold > 0,
			"candidate_welcome_mining_atomic":          wisdom.mining != nil && legacyPreviewPolicy.Extra.SeriaWelcomeEnabled,
			"candidate_welcome_mining_mail":            wisdom.miningMail != nil && spacetime != nil && legacyPreviewPolicy.Extra.SeriaWelcomeEnabled,
			"candidate_wisdom_arcade_evidence":         wisdom.arcade != nil,
			"candidate_wisdom_witnessed_wave_ack":      wisdom.arcade != nil,
			"candidate_wisdom_quest_mail":              wisdom.questMail != nil,
			"candidate_pass_mail_sources":              len(legacyPassMailFlows),
			"candidate_pixel_world_settlement":         wisdom.pixelOpen.encounters != nil,
			"candidate_summer_native_window":           legacyPreviewPolicy.SummerAttendance.Enabled && wisdom.summerWindow.matches(legacyPreviewPolicy.SummerAttendance),
			"all_eight_native_complete":                false, "gameplay_verified": false})
		return
	}
	if err := os.MkdirAll(*dir, 0700); err != nil {
		log.Fatal(err)
	}
	var raw []byte
	if *fixture != "" {
		var err error
		raw, err = os.ReadFile(*fixture)
		if err != nil {
			log.Fatal(err)
		}
		if err = wire.ValidateServer(raw); err != nil {
			log.Fatal(err)
		}
	}
	l, err := net.Listen("tcp4", *gameListen)
	if err != nil {
		log.Fatal(err)
	}
	defer l.Close()
	var gm gmSessions
	var adminSvc *admin.Service
	if characters != nil && questService != nil && questService.Inventory != nil && lootService != nil {
		adminSvc = &admin.Service{
			Store:       characters.Store,
			Awarder:     questService.Inventory,
			Characters:  characters,
			Progression: progressionService,
			Quests:      questService,
		}
	}
	eventsPath := legacyPreviewEventsPath
	if eventsPath != "" {
		if lootService == nil || characters == nil {
			log.Fatal("legacy batch schedule requires the isolated source world")
		}
		lootService.EventsPath = eventsPath
		if fatigueService != nil {
			fatigueService.EventsPath = eventsPath
		}
		if progressionService != nil {
			progressionService.EventsPath = eventsPath
			progressionService.Fatigue = fatigueService
		}
	}
	if *gmDir != "" {
		if adminSvc == nil {
			log.Fatal("launcher GM requires source inventory")
		}
		eventsPath = filepath.Join(*gmDir, "events.json")
		lootService.AbyssPath = filepath.Join(*gmDir, "abyss.json")
		lootService.GlobalDropPath = filepath.Join(*gmDir, "global_drop.json")
		lootService.EventsPath = eventsPath
		if fatigueService != nil {
			fatigueService.EventsPath = eventsPath
		}
		if progressionService != nil {
			progressionService.EventsPath = eventsPath
			progressionService.Fatigue = fatigueService
		}
		drain := func() {
			if err := admin.DrainAndNotify(*gmDir, adminSvc, developmentAccount, gm.committed); err != nil {
				log.Print("launcher GM: ", err)
			}
		}
		drain()
		go func() {
			for range time.Tick(time.Second) {
				drain()
			}
		}()
	}
	if (*lotusRankBind == "") != (*lotusRankReceipt == "") {
		log.Fatal("Lotus rank candidate requires both its loopback bind and paired receipt")
	}
	if *lotusRankBind != "" {
		if lotus == nil || characters == nil {
			log.Fatal("Lotus rank candidate requires the matching Lotus bundle and store")
		}
		rank, rankListener, err := startLotusRankCandidate(*lotusRankBind, *lotusRankReceipt, lotus.source, eventsPath, characters.Store)
		if err != nil {
			log.Fatalf("Lotus rank candidate: %v", err)
		}
		defer rank.Close()
		go func() {
			if err := rank.Serve(rankListener); err != nil && err != http.ErrServerClosed {
				log.Printf("Lotus rank candidate listener: %v", err)
			}
		}()
	}
	evLogger, err := newAsyncEventLogger(filepath.Join(*dir, "events.jsonl"))
	if err != nil {
		log.Fatal(err)
	}
	defer evLogger.Close()
	event := evLogger.Log
	if characters != nil && characters.Store != nil {
		if werr := characters.Store.Database().EnableWAL(300*time.Millisecond, 2*time.Second); werr != nil {
			log.Printf("db100 WAL enable failed (using sync flush): %v", werr)
		}
	}
	var pluginBackend *wirePluginBackend
	var pluginHost *pluginhost.Host
	var loadedPlugins []pluginhost.PluginMeta
	if *pluginsDir != "" {
		var storeRef *storage.Store
		if characters != nil {
			storeRef = characters.Store
		}
		pluginBackend = newWirePluginBackend(storeRef, adminSvc, developmentAccount, &gm, event)
		var perr error
		pluginHost, perr = pluginhost.New(*pluginsDir, *dir, pluginBackend)
		if perr != nil {
			log.Fatalf("pluginhost init failed: %v", perr)
		}
		defer pluginHost.Close()
		var loadErrs []error
		loadedPlugins, loadErrs = pluginHost.LoadDir()
		for _, le := range loadErrs {
			log.Printf("plugin load error: %v", le)
		}
		if len(loadedPlugins) > 0 {
			pluginHost.StartTickLoop(time.Second)
		}
		event(map[string]any{
			"kind":        "plugins_initialized",
			"plugins_dir": *pluginsDir,
			"loaded":      len(loadedPlugins),
			"errors":      len(loadErrs),
		})
	}
	type channelListener struct {
		listener net.Listener
		serverID uint32
		id       uint32
		chType   uint32
		name     string
		banner   []byte
	}
	bannerKeys := make([]byte, channelBannerKeyBytes)
	for i := range bannerKeys {
		bannerKeys[i] = byte(i%127 + 1)
	}
	defaultKeys := bannerKeys[:wire.SessionKeyBytes]
	netMetrics := &network.Metrics{}
	handshakeRouter := network.NewRouter()
	network.RegisterDefaultHandshake(handshakeRouter, time.Now)

	subCtx, cancelSub := context.WithCancel(context.Background())
	defer cancelSub()
	nudpAddr := ""
	if *nudpListen != "" {
		_, addr, ne := nudp.ListenAndStart(subCtx, *nudpListen)
		if ne != nil {
			log.Fatalf("nudp listen failed: %v", ne)
		}
		nudpAddr = addr
		event(map[string]any{"kind": "nudp_ready", "address": nudpAddr})
	}
	globalPartyP2P().SetClientUDPPort(dfoClientUDPPort)
	webauthAddr := ""
	if *webauthListen != "" {
		_, addr, we := webauth.ListenAndStart(subCtx, *webauthListen, nil)
		if we != nil {
			log.Fatalf("webauth listen failed: %v", we)
		}
		webauthAddr = addr
		event(map[string]any{"kind": "webauth_ready", "address": webauthAddr})
	}

	listeners := []channelListener{{listener: l, serverID: 1, id: 1, chType: 22, name: "LAN Local", banner: raw}}
	channelRefreshAddr := ""
	channelEndpoints := map[string]string{}
	if *channelRefreshFile != "" {
		cfg, e := channelrefresh.Load(*channelRefreshFile)
		if e != nil {
			log.Fatal(e)
		}
		if *channelListen != "" {
			cfg.Listen = *channelListen
		}
		if *advertiseHost != "" {
			cfg.Advertise = *advertiseHost
		}
		endpoints := make(map[uint32]string, len(cfg.Channels))
		listeners = nil
		for i, ch := range cfg.Channels {
			var ln net.Listener
			if i == 0 {
				ln = l
			} else {
				ln, e = net.Listen("tcp4", net.JoinHostPort(gameHost, "0"))
				if e != nil {
					log.Fatal(e)
				}
				defer ln.Close()
			}
			var banner []byte
			if !*dynamicKeys {
				var be error
				banner, be = buildChannelInfoFrame(cfg.ServerID, ch.ID, ch.Name, bannerKeys)
				if be != nil {
					log.Fatal(be)
				}
			}
			endpoints[ch.ID] = ln.Addr().String()
			channelEndpoints[strconv.FormatUint(uint64(ch.ID), 10)] = ln.Addr().String()
			listeners = append(listeners, channelListener{listener: ln, serverID: cfg.ServerID, id: ch.ID, chType: ch.Type, name: ch.Name, banner: banner})
		}
		cl, e := channelrefresh.ServeWithEndpointsAndCounts(cfg, endpoints, l.Addr().String(), globalWorldHub().ChannelUserCount, event)
		if e != nil {
			log.Fatal(e)
		}
		defer cl.Close()
		channelRefreshAddr = cl.Addr().String()
		event(map[string]any{"kind": "channel_refresh_ready", "address": channelRefreshAddr, "game_address": l.Addr().String(), "channels": channelEndpoints})
	}
	readyInfo := map[string]any{
		"address":            l.Addr().String(),
		"pid":                os.Getpid(),
		"account":            *accountName,
		"account_id":         developmentAccount,
		"fixture_bytes":      len(raw),
		"dynamic_keys":       *dynamicKeys,
		"launcher_gm":        *gmDir != "",
		"town_auction_pilot": *townAuctionPilot,
		"town_auction_ai":    *townAuctionPilot && (*townAuctionAI || (*legacyLiveEnable && !explicitFlags["town-auction-ai"])),
		"online_item_grants": *gmDir != "",
		"character_gm":       *gmDir != "",
		"avatar_gm":          *gmDir != "",
	}
	if nudpAddr != "" {
		readyInfo["nudp_address"] = nudpAddr
	}
	if webauthAddr != "" {
		readyInfo["webauth_address"] = webauthAddr
	}
	if channelRefreshAddr != "" {
		readyInfo["channel_refresh_address"] = channelRefreshAddr
		readyInfo["channels"] = channelEndpoints
	}
	if *advertiseHost != "" {
		readyInfo["advertise_host"] = *advertiseHost
	}
	if len(loadedPlugins) > 0 {
		readyInfo["server_plugins"] = loadedPlugins
	}
	ready, _ := json.Marshal(readyInfo)
	if err = os.WriteFile(filepath.Join(*dir, "ready.json"), ready, 0600); err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(ready))
	var aiPolicyPath string
	if *gmDir != "" {
		aiPolicyPath = filepath.Join(*gmDir, "ai_policy.json")
	}
	townAuctionAIEnabled := *townAuctionPilot && (*townAuctionAI || (*legacyLiveEnable && !explicitFlags["town-auction-ai"]))
	var auctionAIMarket *townAuctionAIMarket
	if characters != nil && characters.Store != nil {
		globalDMarket().BindStore(characters.Store)
		dmCtx, dmCancel := context.WithCancel(subCtx)
		defer dmCancel()
		startDMarketAIWorker(dmCtx, characters.Store, globalDMarket())
	}
	if townAuctionAIEnabled && characters != nil && characters.Store != nil {
		auctionAIMarket = newTownAuctionAIMarket(characters.Store, lootService, characters.Equipment)
		auctionAIMarket.SetPolicyPath(aiPolicyPath)
		aiCtx, aiCancel := context.WithCancel(subCtx)
		defer aiCancel()
		startTownAuctionAIWorker(aiCtx, auctionAIMarket)
		log.Printf("town auction AI dummy market active (items=%d, 5%% commission, 1%% deposit)", len(auctionAIMarket.catalog.items))
	}
	var townAuctionRoleWriters sync.Map // one gateway session may mutate a pilot role at a time
	serveConn := func(c net.Conn, serverID uint32, chID uint32, chType uint32, chName string, chRaw []byte) {
		defer c.Close()
		var pilotRole int64
		releasePilotRole := func() {
			if pilotRole != 0 {
				townAuctionRoleWriters.Delete(pilotRole)
				pilotRole = 0
			}
		}
		defer releasePilotRole()
		_ = network.TuneTCPConn(c, 30*time.Second)
		channelCtx := [2]byte{byte(serverID), byte(chID)}
		peer := c.RemoteAddr().String()
		keys := make([]byte, wire.SessionKeyBytes)
		usingDynamicKeys := *dynamicKeys
		if *dynamicKeys || len(chRaw) == 0 {
			var seed []byte
			if !*dynamicKeys {
				seed = bannerKeys
			}
			banner, fullKeys, be := network.BuildChannelInfoFrame(serverID, chID, chName, seed)
			if be != nil {
				event(map[string]any{"kind": "banner_build_error", "peer": peer, "error": be.Error()})
				return
			}
			chRaw = banner
			copy(keys, fullKeys[:wire.SessionKeyBytes])
		} else {
			copy(keys, defaultKeys)
			if pbBytes, decErr := wire.DecodeChannelInfoBanner(chRaw); decErr == nil {
				if info, pbErr := dnfpb.DecodeChannelInfoPB(pbBytes); pbErr == nil && len(info.Keys) >= wire.SessionKeyBytes {
					copy(keys, info.Keys[:wire.SessionKeyBytes])
				}
			}
		}
		netMetrics.ConnectionsTotal.Add(1)
		netMetrics.ConnectionsActive.Add(1)
		defer netMetrics.ConnectionsActive.Add(-1)

		bootstrapped := false
		var bootstrappedAtomic atomic.Bool
		// Per-command body sample counters for this connection.
		bodySamples := map[uint16]int{}
		// Per-command counters for unimplemented high-frequency frames that
		// are not retained as samples; only a periodic summary is logged.
		throttledCalls := map[uint16]int{}
		questRefusals := map[questRefusalKey]int{}
		var selectedCharacterID int64
		acceptedReplies := map[uint16]bool{}
		var selectedBasic []byte
		var selectedAddition []byte
		var worldState *worldSession
		var readPixelNativePeer pixelLocalSceneReader
		var readWisdomNativePeer wisdomLocalRoomReader
		var skillState skillSession
		var equipmentState equipmentSession
		var disjointState disjointSession
		var extractionState soulExtractionSession
		if worldService != nil {
			worldState = &worldSession{service: worldService, account: developmentAccount, flags: townPolicy.Flags, dungeons: dungeonCatalog, dungeonPVF: dungeonPVF, tutorials: tutorialRoutes, tutorialDungeons: tutorialDungeons, professions: characters.Catalog, fatigue: fatigueService, characters: characters, vaults: vaultService, quests: questService, titleBook: titleBookCatalog, expertJob: expertJobCatalog, monsterCollection: monsterCollectionCatalog, epicPiece: epicPieceCatalog, progression: progressionService, loot: lootService, soloPartyBootstrap: *soloPartyBootstrap, channelCtx: channelCtx, channelType: chType, gateSet: gateSet, eventsPath: eventsPath, aiPolicyPath: aiPolicyPath, lastSyncedAISig: events.LoadAIPolicyBestEffort(aiPolicyPath).Signature(), halloween: halloween, spacetime: spacetime, lotus: lotus, wisdom: wisdom, townAuctionEnabled: *townAuctionPilot, townAuctionAI: auctionAIMarket, hub: globalWorldHub(), conn: c, localIP: parseIPv4OrLoopback(c.LocalAddr()), remoteIP: parseIPv4OrLoopback(c.RemoteAddr()), ai: &worldAIState{}}
			worldState.legacyBatchPreview = legacyPreviewEventsPath != "" || (*legacyLiveEnable && *legacyBatchSchedulePath != "")
			if *legacyLiveEnable && *legacyBatchSchedulePath != "" {
				ov := legacyPreviewPolicy
				worldState.legacyScheduleOverlay = &ov
			}
			if worldState.legacyBatchPreview && lotus != nil && lotus.infiniteLab.verified {
				var e error
				if *lotusStockFinishPlugin {
					e = verifyLoopbackLotusPluginPeer(c)
				} else {
					e = verifyLoopbackLotusPeer(c, lotusFinishImageSHA)
				}
				worldState.lotusLabPeerVerified = e == nil
				if e != nil {
					log.Printf("Lotus unlimited preview denied to unverified peer: %v", e)
				}
			}
			if worldState.legacyBatchPreview && *pixelNativeSelfObservation {
				reader, closeReader, err := bindPixelNativeScene(c)
				if err == nil {
					readPixelNativePeer = reader
					defer closeReader()
					defer worldState.stopPixelNativeSelfTap()
				}
			}
			if worldState.legacyBatchPreview && *wisdomNativeArcadeObservation {
				reader, closeReader, err := bindWisdomNativeArcade(c)
				if err == nil {
					readWisdomNativePeer = reader
					defer closeReader()
					defer worldState.stopWisdomNativeArcadeTap()
				}
			}
			worldState.summerMailboxCandidate = worldState.legacyBatchPreview && legacyPreviewPolicy.SummerAttendance.Enabled
			worldState.legacyPassMailFlows = legacyPassMailFlows
			defer func() {
				if worldState.role.ID != 0 {
					disconnectCtx, disconnectCancel := context.WithTimeout(context.Background(), 2*time.Second)
					worldState.onSocialDisconnect(disconnectCtx)
					disconnectCancel()
				}
				globalWorldHub().Unregister(worldState)
				globalPartyP2P().RemoveSession(worldState)
				if worldState.role.ID != 0 {
					_ = worldState.tickInteractiveEvents(time.Now(), nil, nil)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				if err := worldState.stopWisdom(ctx); err != nil {
					log.Printf("Wisdom candidate session cleanup: %v", err)
				}
				if err := worldState.stopLotusWorldLab(ctx, time.Now()); err != nil {
					log.Printf("Lotus laboratory session cleanup: %v", err)
				}
			}()
		}
		netSess := &network.Session{
			Conn:         c,
			Peer:         peer,
			ServerID:     serverID,
			ChannelID:    chID,
			ChannelType:  uint8(chType),
			ChannelName:  chName,
			Keys:         keys,
			WriteTimeout: 5 * time.Second,
			Metrics:      netMetrics,
		}
		writeRawLocked := func(raw []byte) error {
			return netSess.WriteRaw(raw)
		}
		writeBatchLocked := func(prepared []preparedPacket, sent func(preparedPacket)) error {
			netPrepared := make([]network.PreparedPacket, len(prepared))
			for i, p := range prepared {
				netPrepared[i] = network.PreparedPacket{
					Name:    p.Name,
					Kind:    p.Kind,
					ID:      p.ID,
					Payload: p.Payload,
					Frame:   p.Raw,
				}
			}
			return netSess.WriteBatch(netPrepared, func(np network.PreparedPacket) {
				if sent != nil {
					sent(preparedPacket{
						outboundPacket: outboundPacket{
							Name:    np.Name,
							Kind:    np.Kind,
							ID:      np.ID,
							Payload: np.Payload,
						},
						Raw: np.Frame,
					})
				}
			})
		}
		sendPayloadRaw := func(kind byte, id uint16, payload []byte) error {
			e := netSess.SendDirect(kind, id, payload)
			if e != nil {
				event(map[string]any{"kind": "response_write_error", "peer": peer, "error": e.Error()})
			}
			return e
		}
		if worldState != nil {
			worldState.pushPacket = sendPayloadRaw
		}
		var pluginSessionID uint64
		var cachedSnap atomic.Value
		buildSessionSnap := func() pluginhost.SessionSnapshot {
			snap := pluginhost.SessionSnapshot{
				SessionID:    pluginSessionID,
				ServerID:     serverID,
				ChannelID:    chID,
				AccountID:    developmentAccount,
				CharacterID:  selectedCharacterID,
				Bootstrapped: bootstrapped,
				PeerAddr:     peer,
				ChannelName:  chName,
			}
			if worldState != nil && selectedCharacterID != 0 && worldState.role.ID == selectedCharacterID {
				snap.WireID = worldState.role.WireID
				snap.Level = worldState.level
				snap.TownID = uint16(worldState.state.Position.Town)
				snap.AreaID = uint16(worldState.state.Position.Area)
				snap.PosX = worldState.state.Position.X
				snap.PosY = worldState.state.Position.Y
				snap.InDungeon = worldState.activeDungeon != nil
				snap.CharName = worldState.role.Name
			}
			return snap
		}
		publishSnap := func() pluginhost.SessionSnapshot {
			snap := buildSessionSnap()
			cachedSnap.Store(snap)
			return snap
		}
		// sessionSnap is safe for concurrent calls from plugin tick goroutines
		// because it reads the atomically published value copy.
		sessionSnap := func() pluginhost.SessionSnapshot {
			if v, ok := cachedSnap.Load().(pluginhost.SessionSnapshot); ok {
				return v
			}
			return pluginhost.SessionSnapshot{
				SessionID:   pluginSessionID,
				ServerID:    serverID,
				ChannelID:   chID,
				AccountID:   developmentAccount,
				PeerAddr:    peer,
				ChannelName: chName,
			}
		}
		if pluginHost != nil && pluginHost.HasServerPacketHooks() {
			netSess.OutboundFilter = func(_ *network.Session, kind byte, id uint16, payload []byte) (network.OutboundVerdict, []byte) {
				verdict := pluginHost.OnServerPacket(publishSnap(), pluginhost.PacketView{
					PacketID: id,
					Kind:     kind,
					Verified: true,
					Payload:  payload,
				})
				if verdict == pluginhost.ActionBlock {
					event(map[string]any{"kind": "plugin_blocked_server_packet", "peer": peer, "type": kind, "id": id, "bytes": len(payload)})
					return network.OutboundDrop, nil
				}
				return network.OutboundPass, payload
			}
		}
		sendPayload := func(kind byte, id uint16, payload []byte) error {
			e := netSess.Send(kind, id, payload)
			if e != nil {
				event(map[string]any{"kind": "response_write_error", "peer": peer, "error": e.Error()})
			}
			return e
		}
		sendOutboundBatch := func(plan []outboundPacket) error {
			if len(plan) == 0 {
				return nil
			}
			if len(plan) == 1 {
				return sendPayload(plan[0].Kind, plan[0].ID, plan[0].Payload)
			}
			batch := make([]network.OutboundPacket, len(plan))
			for i, p := range plan {
				batch[i] = network.OutboundPacket{
					Name:    p.Name,
					Kind:    p.Kind,
					ID:      p.ID,
					Payload: p.Payload,
				}
			}
			e := netSess.SendBatch(batch, nil)
			if e != nil {
				event(map[string]any{"kind": "response_write_error", "peer": peer, "error": e.Error()})
			}
			return e
		}
		sendPlanLogged := func(plan []outboundPacket) bool {
			if sendOutboundBatch(plan) != nil {
				return false
			}
			for _, p := range plan {
				event(map[string]any{"kind": p.Name, "id": p.ID, "character_id": selectedCharacterID})
			}
			return true
		}
		publishSnap()
		if pluginBackend != nil && pluginHost != nil {
			pluginSessionID = pluginBackend.register(sendPayloadRaw, sessionSnap)
			publishSnap()
			defer func() {
				pluginHost.OnSessionClose(publishSnap())
				pluginBackend.unregister(pluginSessionID)
			}()
			pluginHost.OnSessionOpen(publishSnap())
		}
		event(map[string]any{"kind": "accept", "peer": peer, "server_id": serverID, "channel_id": chID, "channel_name": chName, "local": c.LocalAddr().String()})
		if *injectWatch != "" {
			// Layout recovery: publish this session's sender so a watched
			// file can push candidate packets without a client restart.
			injectSender.Store(sendPayload)
			event(map[string]any{"kind": "inject_watch_ready", "path": *injectWatch})
		}
		if err := writeRawLocked(chRaw); err != nil {
			event(map[string]any{"kind": "write_error", "error": err.Error()})
			return
		}
		event(map[string]any{"kind": "server_frame", "peer": peer, "channel_id": chID, "hex": hex.EncodeToString(chRaw)})
		if worldState != nil {
			aiMoveStop := make(chan struct{})
			defer close(aiMoveStop)
			go func() {
				ticker := time.NewTicker(300 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-aiMoveStop:
						return
					case nowTick := <-ticker.C:
						if !bootstrappedAtomic.Load() {
							continue
						}
						if sendOutboundBatch(worldState.tickTownAIMovement(nowTick)) != nil {
							return
						}
					}
				}
			}()
		}
		connReader := bufio.NewReaderSize(c, 32*1024)
		var notice chan struct{}
		var input <-chan gmInput
		var eventTickC <-chan time.Time
		var mailTickC <-chan time.Time
		if *gmDir != "" {
			notice = make(chan struct{}, 1)
			defer gm.bind(notice, 0, 0)
		}
		if *gmDir != "" || worldState != nil {
			stop := make(chan struct{})
			defer close(stop)
			input = gmReadFrames(connReader, stop)
		}
		if worldState != nil {
			eventTick := time.NewTicker(30 * time.Second)
			defer eventTick.Stop()
			eventTickC = eventTick.C
			mailTick := time.NewTicker(5 * time.Second)
			defer mailTick.Stop()
			mailTickC = mailTick.C
		}
		for {
			publishSnap()
			var frame wire.Frame
			var err error
			if input == nil {
				frame, err = wire.ReadClient(connReader)
			} else {
				select {
				case <-notice:
					if selectedCharacterID != 0 {
						if err := worldState.syncGrantedBag(developmentAccount, selectedCharacterID, sendPayload, event); err != nil {
							event(map[string]any{"kind": "gm_inventory_update_error", "character_id": selectedCharacterID, "error": err.Error()})
							return
						}
					}
					continue
				case tickNow := <-eventTickC:
					if selectedCharacterID != 0 && bootstrapped && worldState != nil {
						if err := worldState.tickInteractiveEvents(tickNow, sendPayload, event); err != nil {
							event(map[string]any{"kind": "interactive_event_tick_error", "character_id": selectedCharacterID, "error": err.Error()})
							return
						}
					}
					continue
				case tickNow := <-mailTickC:
					if selectedCharacterID != 0 && bootstrapped && worldState != nil {
						if err := worldState.pushNewMailIfAny(tickNow, sendPayload, event); err != nil {
							event(map[string]any{"kind": "mailbox_poll_notify_error", "character_id": selectedCharacterID, "error": err.Error()})
							return
						}
					}
					continue
				case in, ok := <-input:
					if !ok {
						return
					}
					frame, err = in.frame, in.err
				}
			}
			if err != nil {
				event(map[string]any{"kind": "close", "peer": peer, "error": err.Error()})
				return
			}
			netMetrics.FramesIn.Add(1)
			netMetrics.BytesIn.Add(uint64(len(frame.Raw)))
			entry := map[string]any{"kind": "client_frame", "peer": peer, "type": frame.Type, "id": frame.ID, "bytes": len(frame.Raw)}
			var plaintext []byte
			verified := false
			// An implemented command always retains its body. Everything
			// else is sampled up to a per-command cap, so the wire format
			// of a feature this build does not implement is captured by
			// ordinary play rather than guessed at from another build.
			//
			// A parameterless command is a bare 13-byte header. The client
			// writes no fields, so there is no ciphertext at all; bodies are
			// padded to 16, so any command that carries data arrives as 29
			// bytes or more. command_layouts36.json lists 7 (leave game),
			// 42 and 69 (dungeon exit), 63, 67, 120 and 1301 (village
			// return) as body 0. Demanding 14 bytes before verifying made
			// every one of them fail the checksum gate unread, which is why
			// the escape menu did nothing: the frame is complete, its
			// payload is simply empty, and the checksum then covers only
			// the two header bytes.
			retained := false
			characterPreference := frame.Type == 1 && frame.ID == 439
			targetPreference := frame.Type == 1 && frame.ID == 2065
			openChild := frame.Type == 1 && frame.ID == 160
			openRuneBox := frame.Type == 1 && frame.ID == 27
			openPackage := frame.Type == 1 && frame.ID == 510
			shopBuy := frame.Type == 1 && frame.ID == 64
			adventureCmd := frame.Type == 1 && isAdventureCommand(frame.ID)
			auctionCmd := frame.Type == 1 && protocol.IsAuctionCommand(frame.ID)
			auctionUIUsage := frame.Type == 1 && frame.ID == 585 && *townAuctionPilot
			generalPreference := frame.Type == 1 && frame.ID == 197
			openDanji := frame.Type == 1 && frame.ID == 2052
			sortItems := frame.Type == 1 && frame.ID == 20
			deleteItems := frame.Type == 1 && frame.ID == protocol.CmdDeleteItem
			expandInven := frame.Type == 1 && frame.ID == protocol.CmdExpandInventory
			useLevelUpTicket := frame.Type == 1 && frame.ID == protocol.CmdUseLevelUpTicket
			useIncreaseStatus := frame.Type == 1 && frame.ID == protocol.CmdUseIncreaseStatus
			shouldRetain := openChild || openRuneBox || openPackage || shopBuy || adventureCmd || auctionCmd || auctionUIUsage || targetPreference || characterPreference || generalPreference || openDanji || sortItems || deleteItems || expandInven || useLevelUpTicket || useIncreaseStatus || retainRequestBody(frame.ID, bodySamples)
			wantPluginDecrypt := pluginHost != nil && pluginHost.HasClientPacketHooks()
			if len(frame.Raw) >= wire.ClientHeaderSize && (shouldRetain || wantPluginDecrypt) {
				if shouldRetain {
					retained = true
					entry["hex"] = hex.EncodeToString(frame.Raw)
				}
				if p, ok, e := wire.DecryptClientFrame(keys, frame); e == nil {
					plaintext = p
					verified = ok
					if !verified {
						netMetrics.ChecksumMismatches.Add(1)
					}
					if shouldRetain {
						entry["plain_hex"] = hex.EncodeToString(p)
						entry["checksum_ok"] = verified
						if !openChild && !openRuneBox && !openPackage && !shopBuy && !adventureCmd && !auctionCmd && !targetPreference && !characterPreference && !generalPreference && !openDanji && !sortItems && !deleteItems && !expandInven && !useLevelUpTicket && !useIncreaseStatus && !observedGameRequest(frame.ID) {
							entry["unimplemented_sample"] = true
						}
					}
				} else {
					netMetrics.DecryptErrors.Add(1)
					if shouldRetain {
						entry["decode_error"] = e.Error()
					}
				}
			}
			// 节流：未实现且未被保留正文的高频命令（如 465 NGS 上报）不再逐条
			// 写事件，改为每 5000 次记一条计数汇总，防止 events.jsonl 无限膨胀。
			if retained || observedGameRequest(frame.ID) {
				event(entry)
			} else if !observedGameRequest(frame.ID) {
				throttledCalls[frame.ID]++
				if throttledCalls[frame.ID]%5000 == 0 {
					event(map[string]any{"kind": "throttled_client_frames", "peer": peer, "id": frame.ID, "total": throttledCalls[frame.ID]})
				}
			}
			if pluginHost != nil && pluginHost.HasClientPacketHooks() {
				verdict := pluginHost.OnClientPacket(publishSnap(), pluginhost.PacketView{
					PacketID: frame.ID,
					Kind:     frame.Type,
					Verified: verified,
					Payload:  plaintext,
					RawLen:   uint32(len(frame.Raw)),
				})
				if verdict == pluginhost.ActionHandled || verdict == pluginhost.ActionBlock {
					event(map[string]any{"kind": "plugin_intercepted_client_packet", "peer": peer, "type": frame.Type, "id": frame.ID, "action": verdict})
					continue
				}
			}
			if frame.Type == 1 && (frame.ID == 1200 || frame.ID == 1201) && characters != nil && bootstrapped && verified {
				plan, err := worldState.claimNeo(frame.ID, plaintext, developmentAccount, selectedCharacterID, characters.Store, lootService, wearService)
				if err != nil {
					event(map[string]any{"kind": "neo_claim_refused", "id": frame.ID, "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, frame.ID, protocol.Refusal(4)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if openDanji {
				if !verified || !bootstrapped || characters == nil || worldState == nil || lootService == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				saved, plan, code, err := openDanjiPotWithFatigue(ctx, characters.Store, fatigueService, developmentAccount, worldState.role, lootService.Catalog, lootService.BagRules, frame.Raw, plaintext, nil)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "danji_open_refused", "character_id": selectedCharacterID, "code": code, "reason": err.Error()})
					if sendPayload(1, 2052, protocol.Refusal(code)) != nil {
						return
					}
					continue
				}
				worldState.role = saved
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if expandInven {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				plan, err := worldState.expandInventory(plaintext, frame.Raw)
				if err != nil {
					event(map[string]any{"kind": "expand_inventory_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if useLevelUpTicket {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				plan, err := worldState.useLevelUpTicket(plaintext, frame.Raw)
				if err != nil {
					event(map[string]any{"kind": "levelup_ticket_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, protocol.CmdUseLevelUpTicket, protocol.LevelUpTicketRefused(3)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if useIncreaseStatus {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				plan, err := worldState.useIncreaseStatusItem(plaintext, frame.Raw)
				if err != nil {
					event(map[string]any{"kind": "increase_status_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, protocol.CmdUseIncreaseStatus, protocol.IncreaseStatusRefused(3)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdRequestEventGift {
				if !verified || !bootstrapped || characters == nil || worldState == nil || lootService == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, err := worldState.handleEventGiftCommand(ctx, plaintext, time.Now())
				cancel()
				if err != nil {
					event(map[string]any{"kind": "event_gift_refused", "id": frame.ID, "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, frame.ID, protocol.RequestEventGiftRefused(0x12)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdNPCShopBuybackList {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				plan, err := worldState.handleNPCShopBuybackList()
				if err != nil {
					event(map[string]any{"kind": "npc_shop_buyback_list_error", "character_id": selectedCharacterID, "reason": err.Error()})
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdNPCShopBuyback {
				if !verified || !bootstrapped || characters == nil || worldState == nil || lootService == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, code, err := worldState.handleNPCShopBuyback(ctx, frame.Raw, plaintext)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "npc_shop_buyback_refused", "character_id": selectedCharacterID, "code": code, "reason": err.Error()})
					if sendPayload(1, protocol.CmdNPCShopBuyback, protocol.NPCShopBuybackRefused(code)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdNPCShopSell {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, code, err := worldState.handleNPCShopSell(ctx, wearService, frame.Raw, plaintext, time.Now())
				if err == nil {
					plan = append(plan, worldState.pruneBuffEnhancementAndNotify(ctx)...)
				}
				cancel()
				if err != nil {
					event(map[string]any{"kind": "npc_shop_sell_refused", "character_id": selectedCharacterID, "code": code, "reason": err.Error()})
					if sendPayload(1, protocol.CmdNPCShopSell, protocol.NPCShopSellRefused(code)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdRepairEquipment {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, code, err := worldState.handleRepairEquipment(ctx, wearService, frame.Raw, plaintext, time.Now())
				cancel()
				if err != nil {
					event(map[string]any{"kind": "repair_equipment_refused", "character_id": selectedCharacterID, "code": code, "reason": err.Error()})
					if sendPayload(1, protocol.CmdRepairEquipment, protocol.RepairEquipmentRefused(code)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdDecreaseDurability {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, err := worldState.handleDecreaseDurability(ctx, frame.Raw, plaintext, time.Now())
				cancel()
				if err != nil {
					event(map[string]any{"kind": "decrease_durability_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, protocol.CmdDecreaseDurability, protocol.DecreaseDurabilityRefused()) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdUnsealMagicSeal {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, err := worldState.handleUnsealMagicSeal(ctx, frame.Raw, plaintext)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "magic_seal_unseal_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					continue
				}
				plan = append(plan, worldState.onInteractiveEventEquipUpgrade(time.Now())...)
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdNPCShopLimits {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				plan, npcID, err := worldState.handleNPCShopLimits(plaintext, time.Now())
				if err != nil {
					event(map[string]any{"kind": "npc_shop_limits_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					continue
				}
				for _, p := range plan {
					if sendPayload(p.Kind, p.ID, p.Payload) != nil {
						return
					}
					event(map[string]any{"kind": p.Name, "id": p.ID, "character_id": selectedCharacterID, "npc_id": npcID})
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdNPCShopBuy {
				if !verified || !bootstrapped || characters == nil || worldState == nil || lootService == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, code, err := worldState.handleNPCShopBuy(ctx, wearService, frame.Raw, plaintext, time.Now())
				cancel()
				if err != nil {
					event(map[string]any{"kind": "npc_shop_buy_refused", "character_id": selectedCharacterID, "code": code, "reason": err.Error()})
					if sendPayload(1, protocol.CmdNPCShopBuy, protocol.NPCShopBuyRefused(code)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdRecoverStamina {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, code, err := worldState.handleRecoverStamina(ctx, frame.Raw)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "stamina_recovery_refused", "character_id": selectedCharacterID, "code": code, "reason": err.Error()})
					if sendPayload(1, protocol.CmdRecoverStamina, protocol.StaminaRecoveryRefused(code)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && (frame.ID == protocol.CmdMailSendSingle || frame.ID == protocol.CmdMailboxReceive || frame.ID == protocol.CmdMailboxOpen || frame.ID == protocol.CmdMailboxStateChange || frame.ID == protocol.CmdMailSendMulti) {
				if !verified || !bootstrapped || selectedCharacterID == 0 || worldState == nil || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					event(map[string]any{"kind": "live_mailbox_refused", "id": frame.ID, "reason": "unverified or no active character"})
					ref := mailRefusalPacket(frame.ID, fmt.Errorf("no active character"))
					if sendPayload(ref.Kind, ref.ID, ref.Payload) != nil {
						return
					}
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, err := worldState.handleLiveMailbox(ctx, frame.ID, plaintext, time.Now())
				cancel()
				if err != nil {
					event(map[string]any{"kind": "live_mailbox_refused", "id": frame.ID, "character_id": selectedCharacterID, "code": mailErrCode(err), "reason": err.Error()})
					ref := mailRefusalPacket(frame.ID, err)
					if sendPayload(ref.Kind, ref.ID, ref.Payload) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdEv514Valentine {
				if !verified || !bootstrapped || characters == nil || worldState == nil || lootService == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, err := worldState.handleEv514ValentineCommand(ctx, plaintext, time.Now())
				cancel()
				if err != nil {
					event(map[string]any{"kind": "event_514_command_refused", "id": frame.ID, "character_id": selectedCharacterID, "reason": err.Error()})
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdEv599AttendanceWar {
				if !verified || !bootstrapped || characters == nil || worldState == nil || lootService == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, err := worldState.handleEv599AttendanceWarCommand(ctx, plaintext, time.Now())
				cancel()
				if err != nil {
					event(map[string]any{"kind": "event_599_command_refused", "id": frame.ID, "character_id": selectedCharacterID, "reason": err.Error()})
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdEv320DailyGift {
				if !verified || !bootstrapped || characters == nil || worldState == nil || lootService == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, err := worldState.handleEv320DailyGiftCommand(ctx, time.Now())
				cancel()
				if err != nil {
					event(map[string]any{"kind": "event_320_command_refused", "id": frame.ID, "character_id": selectedCharacterID, "reason": err.Error()})
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && (frame.ID == protocol.CmdEventAction || frame.ID == protocol.CmdEventQuery) {
				inWorldReady := verified && bootstrapped && characters != nil && worldState != nil && lootService != nil && selectedCharacterID != 0 && worldState.role.ID == selectedCharacterID && worldState.role.AccountID == developmentAccount
				charSelectPassReady := verified && bootstrapped && characters != nil && worldState != nil && selectedCharacterID == 0 && worldState.account == developmentAccount && frame.ID == protocol.CmdEventQuery
				if !inWorldReady && !charSelectPassReady {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, err := worldState.handleEventCommand(ctx, frame.ID, plaintext, time.Now())
				cancel()
				if *legacyBatchNativeTrace {
					worldState.emitLegacyNativeTrace(event, frame.ID, plaintext, plan, err)
				}
				if err != nil {
					event(map[string]any{"kind": "event_command_refused", "id": frame.ID, "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, frame.ID, protocol.EventCommandRefused(frame.ID, 2, 0)) != nil {
						return
					}
					continue
				}
				netPlan := make([]network.OutboundPacket, len(plan))
				for i, p := range plan {
					netPlan[i] = network.OutboundPacket{
						Name:    p.Name,
						Kind:    p.Kind,
						ID:      p.ID,
						Payload: p.Payload,
					}
				}
				if e := netSess.SendBatch(netPlan, func(p network.PreparedPacket) {
					event(map[string]any{"kind": p.Name, "id": p.ID, "character_id": selectedCharacterID})
				}); e != nil {
					event(map[string]any{"kind": "event_command_reply_write_failed", "id": frame.ID, "character_id": selectedCharacterID, "error": e.Error()})
					return
				}
				if readPixelNativePeer != nil {
					for _, response := range plan {
						if response.Name == "event_617_candidate_refresh_ack" {
							worldState.startPixelNativeSceneTap(readPixelNativePeer, time.Now(), event)
							break
						}
					}
				}
				if selectedCharacterID != 0 && worldState != nil {
					if err := worldState.pushNewMailIfAny(time.Now(), sendPayload, event); err != nil {
						event(map[string]any{"kind": "mailbox_notify_error", "character_id": selectedCharacterID, "error": err.Error()})
						return
					}
				}
				continue
			}
			if frame.Type == 1 && protocol.IsDNLCommand(frame.ID) {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, err := worldState.handleDNLCommand(ctx, frame.ID, plaintext)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "dnl_command_refused", "id": frame.ID, "character_id": selectedCharacterID, "reason": err.Error()})
					if frame.ID != protocol.CmdDNLTutorialSave {
						if sendPayload(1, frame.ID, protocol.DNLRefuse(1)) != nil {
							return
						}
					}
					continue
				}
				netPlan := make([]network.OutboundPacket, len(plan))
				for i, p := range plan {
					netPlan[i] = network.OutboundPacket{
						Name:    p.Name,
						Kind:    p.Kind,
						ID:      p.ID,
						Payload: p.Payload,
					}
				}
				if e := netSess.SendBatch(netPlan, func(p network.PreparedPacket) {
					event(map[string]any{"kind": p.Name, "id": p.ID, "character_id": selectedCharacterID})
				}); e != nil {
					event(map[string]any{"kind": "dnl_command_reply_write_failed", "id": frame.ID, "character_id": selectedCharacterID, "error": e.Error()})
					return
				}
				continue
			}
			if deleteItems {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				saved, plan, space, code, deletedItems, applied, err := deleteInventoryItemsDetailed(ctx, characters.Store, developmentAccount, worldState.role, frame.Raw, plaintext)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "delete_items_refused", "character_id": selectedCharacterID, "space": space, "code": code, "reason": err.Error()})
					if sendPayload(1, protocol.CmdDeleteItem, protocol.DeleteItemsRefused(space, code)) != nil {
						return
					}
					continue
				}
				if space == 1 && wornCloneAppearanceChanged(worldState.role.State, saved.State) &&
					worldState.activeDungeon == nil && !worldState.selectingDungeon &&
					saved.WireID != 0 && saved.WireID != 0xffff && saved.Name != "" {
					if appearanceBody, aerr := characters.EntryBasicProbeWithDisguise(saved, worldState.channelCtx, worldState.disguiseType, worldState.disguiseIndex); aerr == nil {
						plan = append(plan, outboundPacket{"town_appearance_updated", 0, 2, appearanceBody})
					}
				}
				worldState.role = saved
				plan = append(plan, worldState.checkTitleBookAfterDelete(deletedItems, applied)...)
				ctxPrune, cancelPrune := context.WithTimeout(context.Background(), 5*time.Second)
				plan = append(plan, worldState.pruneBuffEnhancementAndNotify(ctxPrune)...)
				cancelPrune()
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if sortItems {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				prevSortState := worldState.role.State
				var prevSortVaultItems []inventory.VaultItem
				var sortSpace byte
				if sortReq, serr := protocol.DecodeSortItems(plaintext); serr == nil {
					sortSpace = sortReq.Space
					if protocol.IsVaultSpace(sortSpace) && vaultService != nil {
						prevSortVaultItems, _ = vaultService.VaultItemsInSpace(ctx, worldState.role, sortSpace)
					}
				}
				saved, plan, space, err := sortInventoryWithVaults(ctx, characters.Store, vaultService, developmentAccount, worldState.role, frame.Raw, plaintext)
				if err != nil {
					cancel()
					event(map[string]any{"kind": "sort_items_refused", "character_id": selectedCharacterID, "space": space, "reason": err.Error()})
					if sendPayload(1, 20, protocol.SortItemsRefused(space, 2)) != nil {
						return
					}
					continue
				}
				worldState.role = saved
				plan = append(plan, worldState.syncBuffEnhancementAfterSort(ctx, prevSortState, prevSortVaultItems, sortSpace)...)
				cancel()
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && (frame.ID == protocol.CmdSortLock || frame.ID == protocol.CmdSortUnlock) {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				saved, plan, err := setSortLockWithVaults(ctx, characters.Store, vaultService, developmentAccount, worldState.role, frame.Raw, plaintext, frame.ID == protocol.CmdSortLock)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "sort_lock_refused", "id": frame.ID, "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, frame.ID, protocol.SortLockRefused(4)) != nil {
						return
					}
					continue
				}
				worldState.role = saved
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdBuffEnhancementRegister {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, err := worldState.handleBuffEnhancementRegister(ctx, frame.Raw, plaintext)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "buff_enhancement_register_error", "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, protocol.CmdBuffEnhancementRegister, protocol.BuffEnhancementRegisterRefused(1)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdBuffEnhancementInspect {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, err := worldState.handleBuffEnhancementInspect(ctx, plaintext)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "buff_enhancement_inspect_error", "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, protocol.CmdBuffEnhancementInspect, protocol.BuffEnhancementInspectSuccess(0, 0, nil)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && (frame.ID == protocol.CmdItemLock || frame.ID == protocol.CmdItemUnlock || frame.ID == protocol.CmdItemCancelUnlock || frame.ID == protocol.CmdItemUnlockNow) {
				if !verified || !bootstrapped || characters == nil || worldState == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				saved, plan, err := handleItemLockWithVaults(ctx, characters.Store, vaultService, developmentAccount, worldState.role, frame.ID, frame.Raw, plaintext)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "item_lock_refused", "id": frame.ID, "character_id": selectedCharacterID, "reason": err.Error()})
					refusal := protocol.Refusal(0x13)
					if frame.ID == protocol.CmdItemUnlock {
						refusal = protocol.ItemUnlockRefused(0x13, 0)
					}
					if sendPayload(1, frame.ID, refusal) != nil {
						return
					}
					continue
				}
				worldState.role = saved
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.ID == 19 && bootstrapped && verified && wearService != nil {
				plan, e := equipmentState.handle(wearService, worldState, plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "equipment_move_refused", "reason": e.Error()})
					r, _ := protocol.DecodeItemMove(plaintext)
					if e = sendPayload(1, 19, protocol.ItemMoveRefused(r)); e != nil {
						return
					}
					continue
				}
				plan = append(plan, worldState.checkTitleBookServerConditions(context.Background())...)
				prepared, e := preparePackets(keys, plan)
				if e != nil {
					event(map[string]any{"kind": "equipment_encode_error", "error": e.Error()})
					return
				}
				if e = writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "character_id": worldState.role.ID, "id": p.ID, "plain_hex": hex.EncodeToString(p.Payload)})
				}); e != nil {
					event(map[string]any{"kind": "equipment_write_error", "error": e.Error()})
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == 26 && bootstrapped && verified && wearService != nil {
				plan, e := disjointState.handle(wearService, worldState, plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "disjoint_refused", "character_id": selectedCharacterID, "reason": e.Error()})
					code := uint16(4)
					if strings.Contains(e.Error(), "bag category is full") {
						code = 22
					}
					if sendPayload(1, 26, protocol.DisjointRefused(code)) != nil {
						return
					}
					continue
				}
				prepared, e := preparePackets(keys, plan)
				if e != nil {
					event(map[string]any{"kind": "disjoint_encode_error", "error": e.Error()})
					return
				}
				if e = writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "character_id": worldState.role.ID, "id": p.ID, "plain_hex": hex.EncodeToString(p.Payload)})
				}); e != nil {
					event(map[string]any{"kind": "disjoint_write_error", "error": e.Error()})
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdExpertExtraction && bootstrapped && verified && worldState != nil && worldState.role.ID == selectedCharacterID {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, e := extractionState.handle(ctx, wearService, lootService, worldState, plaintext, frame.Raw)
				cancel()
				if e != nil {
					event(map[string]any{"kind": "soul_extraction_refused", "character_id": selectedCharacterID, "reason": e.Error()})
					if sendPayload(1, protocol.CmdExpertExtraction, soulExtractionRefusal(e)) != nil {
						return
					}
					continue
				}
				if len(plan) == 0 {
					continue
				}
				prepared, e := preparePackets(keys, plan)
				if e != nil {
					event(map[string]any{"kind": "soul_extraction_encode_error", "error": e.Error()})
					return
				}
				if e = writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "character_id": selectedCharacterID, "id": p.ID})
				}); e != nil {
					event(map[string]any{"kind": "soul_extraction_write_error", "error": e.Error()})
					return
				}
				continue
			}
			if frame.Type == 1 && (frame.ID == protocol.CmdExpertJobCraft || frame.ID == protocol.CmdExpertJobEnchantCraft || frame.ID == protocol.CmdExpertJobGiveUp || frame.ID == protocol.CmdExpertJobRepair || frame.ID == protocol.CmdExpertJobRepairSelf || frame.ID == protocol.CmdExpertJobUpgrade || frame.ID == protocol.CmdPersonalShopOpen || frame.ID == protocol.CmdPersonalShopEnter || frame.ID == protocol.CmdPersonalShopClose || frame.ID == protocol.CmdPersonalDisassemble || frame.ID == protocol.CmdPersonalEnchant || frame.ID == protocol.CmdExpertJobAction) && bootstrapped && verified && worldState != nil && worldState.role.ID == selectedCharacterID {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				var plan []outboundPacket
				var errCode uint16
				var e error
				switch frame.ID {
				case protocol.CmdExpertJobCraft:
					plan, errCode, e = worldState.handleExpertJobCraft(ctx, plaintext, frame.Raw)
				case protocol.CmdExpertJobEnchantCraft:
					plan, errCode, e = worldState.handleExpertJobEnchantCraft(ctx, plaintext, frame.Raw)
				case protocol.CmdExpertJobGiveUp:
					plan, errCode, e = worldState.handleExpertJobGiveUp(ctx, frame.Raw)
				case protocol.CmdExpertJobRepair:
					plan, errCode, e = worldState.handleExpertJobRepair(ctx, frame.Raw, false)
				case protocol.CmdExpertJobRepairSelf:
					plan, errCode, e = worldState.handleExpertJobRepair(ctx, frame.Raw, true)
				case protocol.CmdExpertJobUpgrade:
					plan, errCode, e = worldState.handleExpertJobUpgrade(ctx, frame.Raw)
				case protocol.CmdPersonalShopOpen:
					plan, errCode, e = worldState.handlePersonalShopOpen(ctx, plaintext)
				case protocol.CmdPersonalShopEnter:
					plan, errCode, e = worldState.handlePersonalShopEnter(ctx, plaintext)
				case protocol.CmdPersonalShopClose:
					plan, errCode, e = worldState.handlePersonalShopClose()
				case protocol.CmdPersonalDisassemble:
					plan, errCode, e = worldState.handlePersonalDisassemble(ctx, wearService, plaintext, frame.Raw)
				case protocol.CmdPersonalEnchant:
					plan, errCode, e = worldState.handlePersonalEnchant(ctx, plaintext, frame.Raw)
				case protocol.CmdExpertJobAction:
					plan, errCode, e = worldState.handleExpertJobAction(plaintext)
				}
				cancel()
				if e != nil {
					event(map[string]any{"kind": "expert_job_refused", "character_id": selectedCharacterID, "id": frame.ID, "code": errCode, "reason": e.Error()})
					if frame.ID != protocol.CmdPersonalShopClose {
						if sendPayload(1, frame.ID, protocol.ExpertJobCraftRefusal(errCode)) != nil {
							return
						}
					}
					continue
				}
				if len(plan) == 0 {
					continue
				}
				if frame.ID == protocol.CmdPersonalEnchant && plan[0].ID == protocol.CmdPersonalEnchant && len(plan[0].Payload) >= 2 && plan[0].Payload[0] == 1 && plan[0].Payload[1] == 1 {
					plan = append(plan, worldState.onInteractiveEventEquipUpgrade(time.Now())...)
				}
				if frame.ID == protocol.CmdPersonalDisassemble {
					ctxPrune, cancelPrune := context.WithTimeout(context.Background(), 5*time.Second)
					plan = append(plan, worldState.pruneBuffEnhancementAndNotify(ctxPrune)...)
					cancelPrune()
				}
				prepared, e := preparePackets(keys, plan)
				if e != nil {
					event(map[string]any{"kind": "expert_job_encode_error", "id": frame.ID, "error": e.Error()})
					return
				}
				if e = writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "character_id": selectedCharacterID, "id": p.ID})
				}); e != nil {
					event(map[string]any{"kind": "expert_job_write_error", "id": frame.ID, "error": e.Error()})
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdFatigueExpress && bootstrapped && verified && worldState != nil && worldState.role.ID == selectedCharacterID {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, enabled, err := worldState.toggleFatigueExpress(ctx, plaintext, time.Now())
				cancel()
				if err != nil {
					event(map[string]any{"kind": "fatigue_express_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, protocol.CmdFatigueExpress, protocol.FatigueExpressAck(false, 1)) != nil {
						return
					}
					continue
				}
				for _, p := range plan {
					if sendPayload(p.Kind, p.ID, p.Payload) != nil {
						return
					}
					event(map[string]any{"kind": p.Name, "id": p.ID, "character_id": selectedCharacterID, "enabled": enabled})
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdUpgradeItem && bootstrapped && verified && characters != nil && worldState != nil && worldState.role.ID == selectedCharacterID {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				saved, plan, res, err := handleUpgradeItem(ctx, characters.Store, wearService, ticketCatalog, developmentAccount, worldState.role, frame.Raw, plaintext, nil)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "upgrade_item_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, protocol.CmdUpgradeItem, protocol.Refusal(4)) != nil {
						return
					}
					continue
				}
				worldState.role = saved
				plan = append(plan, worldState.onInteractiveEventEquipUpgrade(time.Now())...)
				if eqTpl := equipmentTemplateAt(saved.State, res.TargetSpace, res.TargetSlot); eqTpl != 0 {
					plan = append(plan, worldState.checkTitleBookAfterUpgrade(eqTpl, res.Outcome, res.OldLevel, res.NewLevel)...)
				}
				for _, p := range plan {
					if sendPayload(p.Kind, p.ID, p.Payload) != nil {
						return
					}
					event(map[string]any{"kind": p.Name, "id": p.ID, "character_id": selectedCharacterID, "mode": res.Mode, "old": res.OldLevel, "new": res.NewLevel, "outcome": res.Outcome})
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdPurifyItem && bootstrapped && verified && characters != nil && worldState != nil && worldState.role.ID == selectedCharacterID {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				saved, plan, err := handlePurifyItem(ctx, characters.Store, wearService, ticketCatalog, developmentAccount, worldState.role, frame.Raw, plaintext, nil)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "purify_item_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, protocol.CmdPurifyItem, protocol.Refusal(4)) != nil {
						return
					}
					continue
				}
				worldState.role = saved
				plan = append(plan, worldState.onInteractiveEventEquipUpgrade(time.Now())...)
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdInvestAmplifyOption && bootstrapped && verified && characters != nil && worldState != nil && worldState.role.ID == selectedCharacterID {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				saved, plan, err := handleInvestAmplifyOption(ctx, characters.Store, wearService, ticketCatalog, developmentAccount, worldState.role, frame.Raw, plaintext, nil)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "invest_amplify_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, protocol.CmdInvestAmplifyOption, protocol.Refusal(4)) != nil {
						return
					}
					continue
				}
				worldState.role = saved
				plan = append(plan, worldState.onInteractiveEventEquipUpgrade(time.Now())...)
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdSeparateUpgrade && bootstrapped && verified && characters != nil && worldState != nil && worldState.role.ID == selectedCharacterID {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				saved, plan, res, err := handleSeparateUpgrade(ctx, characters.Store, wearService, ticketCatalog, developmentAccount, worldState.role, frame.Raw, plaintext, nil)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "separate_upgrade_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, protocol.CmdSeparateUpgrade, protocol.Refusal(4)) != nil {
						return
					}
					continue
				}
				worldState.role = saved
				plan = append(plan, worldState.onInteractiveEventEquipUpgrade(time.Now())...)
				if eqTpl := equipmentTemplateAt(saved.State, res.TargetSpace, res.TargetSlot); eqTpl != 0 {
					plan = append(plan, worldState.checkTitleBookAfterUpgrade(eqTpl, res.Outcome, res.OldLevel, res.NewLevel)...)
				}
				for _, p := range plan {
					if sendPayload(p.Kind, p.ID, p.Payload) != nil {
						return
					}
					event(map[string]any{"kind": p.Name, "id": p.ID, "character_id": selectedCharacterID, "old": res.OldLevel, "new": res.NewLevel, "outcome": res.Outcome})
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdRemodelItem && bootstrapped && verified && characters != nil && worldState != nil && worldState.role.ID == selectedCharacterID {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				saved, plan, res, err := handleRemodelItem(ctx, characters.Store, wearService, developmentAccount, worldState.role, frame.Raw, plaintext, nil)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "remodel_item_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, protocol.CmdRemodelItem, protocol.Refusal(4)) != nil {
						return
					}
					continue
				}
				worldState.role = saved
				plan = append(plan, worldState.onInteractiveEventEquipUpgrade(time.Now())...)
				if eqTpl := equipmentTemplateAt(saved.State, res.TargetSpace, res.TargetSlot); eqTpl != 0 {
					plan = append(plan, worldState.checkTitleBookAfterUpgrade(eqTpl, res.Outcome, res.OldLevel, res.NewLevel)...)
				}
				for _, p := range plan {
					if sendPayload(p.Kind, p.ID, p.Payload) != nil {
						return
					}
					event(map[string]any{"kind": p.Name, "id": p.ID, "character_id": selectedCharacterID, "old": res.OldLevel, "new": res.NewLevel, "outcome": res.Outcome})
				}
				continue
			}
			if frame.Type == 1 && (frame.ID == protocol.CmdOpenAccountVault || frame.ID == protocol.CmdUpgradeAccountVault) && bootstrapped && verified && characters != nil && vaultService != nil && worldState != nil && worldState.role.ID == selectedCharacterID {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				av, err := vaultService.UpgradeAccount(ctx, developmentAccount, 0)
				cancel()
				if err != nil {
					event(map[string]any{"kind": "account_vault_upgrade_refused", "id": frame.ID, "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, frame.ID, protocol.Refusal(15)) != nil {
						return
					}
					continue
				}
				if avPayload, encErr := vaultService.AccountVaultRestorePayload(context.Background(), developmentAccount); encErr == nil && len(avPayload) > 0 {
					if sendPayload(0, 13, avPayload) != nil {
						return
					}
				}
				if sendPayload(1, frame.ID, protocol.AccountVaultAckSuccess()) != nil {
					return
				}
				event(map[string]any{"kind": "account_vault_upgraded", "id": frame.ID, "character_id": selectedCharacterID, "slots": av.Slots})
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdAuraAvatarEmblemMove && bootstrapped && verified && characters != nil && worldState != nil && worldState.role.ID == selectedCharacterID {
				plan, errCode, err := worldState.handleAuraAvatarEmblemMove(plaintext, frame.Raw)
				if err != nil {
					event(map[string]any{"kind": "aura_emblem_move_refused", "character_id": selectedCharacterID, "code": errCode, "reason": err.Error()})
					if sendPayload(1, protocol.CmdAuraAvatarEmblemMove, protocol.Refusal(errCode)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdEquipmentTextureChange && bootstrapped && verified && characters != nil && worldState != nil && worldState.role.ID == selectedCharacterID {
				plan, errCode, err := worldState.handleEquipmentTextureChange(wearService, plaintext, frame.Raw)
				if err != nil {
					event(map[string]any{"kind": "equipment_texture_change_refused", "character_id": selectedCharacterID, "code": errCode, "reason": err.Error()})
					if sendPayload(1, protocol.CmdEquipmentTextureChange, protocol.Refusal(errCode)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdAvatarOptionChange && bootstrapped && verified && characters != nil && worldState != nil && worldState.role.ID == selectedCharacterID {
				plan, errCode, err := worldState.handleAvatarOptionChange(plaintext, frame.Raw)
				if err != nil {
					event(map[string]any{"kind": "avatar_option_change_refused", "character_id": selectedCharacterID, "code": errCode, "reason": err.Error()})
					if sendPayload(1, protocol.CmdAvatarOptionChange, protocol.Refusal(errCode)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdRenameCreature && bootstrapped && verified && characters != nil && worldState != nil && worldState.role.ID == selectedCharacterID {
				plan, errCode, err := worldState.handleRenameCreature(plaintext, frame.Raw)
				if err != nil {
					event(map[string]any{"kind": "rename_creature_refused", "character_id": selectedCharacterID, "code": errCode, "reason": err.Error()})
					if sendPayload(1, protocol.CmdRenameCreature, protocol.Refusal(errCode)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdServerMessageCheck && bootstrapped && verified && characters != nil && worldState != nil && worldState.role.ID == selectedCharacterID {
				plan, err := worldState.handleServerMessageCheck(plaintext)
				if err != nil {
					event(map[string]any{"kind": "server_message_check_refused", "character_id": selectedCharacterID, "reason": err.Error()})
					if sendPayload(1, protocol.CmdServerMessageCheck, protocol.ServerMessageCheckFailure(4, 0)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdServerMessageSend && bootstrapped && verified && characters != nil && worldState != nil && worldState.role.ID == selectedCharacterID {
				plan, errCode, err := worldState.handleServerMessageSend(plaintext, frame.Raw)
				if err != nil {
					event(map[string]any{"kind": "server_message_send_refused", "character_id": selectedCharacterID, "code": errCode, "reason": err.Error()})
					if sendPayload(1, protocol.CmdServerMessageSend, protocol.Refusal(errCode)) != nil {
						return
					}
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				continue
			}
			if frame.Type != 1 {
				event(map[string]any{"kind": "unsupported_client_type", "type": frame.Type})
				continue
			}
			if openRuneBox {
				if !verified || !bootstrapped || characters == nil || worldState == nil || lootService == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				var slot uint16
				if len(plaintext) >= 2 {
					slot = binary.LittleEndian.Uint16(plaintext)
				}
				saved, plan, box, award, destSlot, applied, err := openCmd27Item(
					context.Background(),
					characters.Store,
					lootService,
					developmentAccount,
					worldState.role,
					frame.Raw,
					plaintext,
					nil,
				)
				if err != nil {
					code := cmd27ErrorCode(err)
					event(map[string]any{"kind": "cmd27_pot_refused", "slot": slot, "box": box, "code": code, "reason": err.Error()})
					if sendPayload(1, 27, protocol.Refusal(code)) != nil {
						return
					}
					continue
				}
				saved.WireID = worldState.role.WireID
				worldState.role = saved
				if applied {
					plan = append(plan, worldState.checkTitleBookAfterItemUse(box, 1)...)
					plan = append(plan, worldState.checkTitleBookServerConditions(context.Background())...)
				}
				for _, pkt := range plan {
					if sendPayload(pkt.Kind, pkt.ID, pkt.Payload) != nil {
						return
					}
				}
				event(map[string]any{"kind": "cmd27_pot_settled", "box": box, "award": award, "slot": slot, "dest_slot": destSlot, "applied": applied})
				continue
			}

			if openChild {
				if !verified || !bootstrapped || characters == nil || worldState == nil || lootService == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				var slot uint16
				if len(plaintext) >= 2 {
					slot = binary.LittleEndian.Uint16(plaintext)
				}
				isWisdom := worldState.wisdomTicketBoxAt(slot) != 0
				if isLotus := worldState.lotusBoxAt(slot); isWisdom || isLotus || worldState.spacetimeBoxAt(slot) {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					var plan []outboundPacket
					var boxErr error
					if isWisdom {
						plan, boxErr = worldState.openWisdomTicketBox(ctx, frame.Raw, plaintext, time.Now())
					} else if isLotus {
						plan, boxErr = worldState.openLotusFinalBox(ctx, plaintext, time.Now())
					} else {
						plan, boxErr = worldState.openSpacetimeAura(ctx, plaintext, time.Now())
					}
					cancel()
					if boxErr != nil {
						event(map[string]any{"kind": "legacy_event_box_refused", "slot": slot, "reason": boxErr.Error()})
						if sendPayload(1, 160, protocol.Refusal(4)) != nil {
							return
						}
						continue
					}
					for _, pkt := range plan {
						if sendPayload(pkt.Kind, pkt.ID, pkt.Payload) != nil {
							return
						}
					}
					continue
				}
				saved, plan, box, award, quantity, applied, err := openBoosterBox(
					context.Background(),
					characters.Store,
					fatigueService,
					lootService,
					developmentAccount,
					worldState.role,
					frame.Raw,
					plaintext,
					nil,
				)
				if err != nil {
					event(map[string]any{"kind": "child_box_refused", "slot": slot, "reason": err.Error()})
					if sendPayload(1, 160, protocol.Refusal(4)) != nil {
						return
					}
					continue
				}
				saved.WireID = worldState.role.WireID
				worldState.role = saved
				if applied {
					plan = append(plan, worldState.checkTitleBookAfterItemUse(box, 1)...)
					plan = append(plan, worldState.checkTitleBookServerConditions(context.Background())...)
				}
				for _, pkt := range plan {
					if sendPayload(pkt.Kind, pkt.ID, pkt.Payload) != nil {
						return
					}
				}
				if applied {
					for _, pkt := range worldState.skillStyleLicensePackets(context.Background()) {
						if sendPayload(pkt.Kind, pkt.ID, pkt.Payload) != nil {
							return
						}
						event(map[string]any{"kind": pkt.Name, "id": pkt.ID, "character_id": selectedCharacterID})
					}
				}
				event(map[string]any{"kind": "child_box_settled", "box": box, "award": award, "quantity": quantity, "slot": slot, "applied": applied})
				continue
			}

			if openPackage {
				if !verified || !bootstrapped || characters == nil || worldState == nil || lootService == nil || selectedCharacterID == 0 || worldState.role.ID != selectedCharacterID || worldState.role.AccountID != developmentAccount {
					continue
				}
				if len(plaintext) != 8 || !bytes.Equal(plaintext[2:], make([]byte, 6)) {
					if sendPayload(1, 510, protocol.Refusal(4)) != nil {
						return
					}
					continue
				}
				slot := binary.LittleEndian.Uint16(plaintext)
				if saved, plan, result, applied, handled, err := tryCeraEventOpen(context.Background(), characters.Store, fatigueService,
					lootService, developmentAccount, worldState.role, 510, frame.Raw, plaintext, nil); handled {
					if err != nil {
						event(map[string]any{"kind": "package_open_refused", "character_id": selectedCharacterID, "slot": slot, "reason": err.Error()})
						code := uint16(4)
						if err.Error() == "bag category is full" || err.Error() == "avatar bag is full" {
							code = 22
						}
						if sendPayload(1, 510, protocol.Refusal(code)) != nil {
							return
						}
						continue
					}
					saved.WireID = worldState.role.WireID
					worldState.role = saved
					for _, pkt := range plan {
						if sendPayload(pkt.Kind, pkt.ID, pkt.Payload) != nil {
							return
						}
					}
					event(map[string]any{"kind": "activity_shop_package_opened", "character_id": selectedCharacterID, "box": result.Box, "slot": slot, "applied": applied})
					continue
				}
				if saved, plan, box, applied, handled, err := openPackageBox510(context.Background(), characters.Store, fatigueService,
					lootService, developmentAccount, worldState.role, frame.Raw, slot, nil); handled {
					if err != nil {
						event(map[string]any{"kind": "package_open_refused", "character_id": selectedCharacterID, "slot": slot, "box": box, "reason": err.Error()})
						code := uint16(4)
						if err.Error() == "bag category is full" || err.Error() == "avatar bag is full" {
							code = 22
						}
						if sendPayload(1, 510, protocol.Refusal(code)) != nil {
							return
						}
						continue
					}
					saved.WireID = worldState.role.WireID
					worldState.role = saved
					if applied {
						plan = append(plan, worldState.checkTitleBookAfterItemUse(box, 1)...)
						plan = append(plan, worldState.checkTitleBookServerConditions(context.Background())...)
					}
					for _, pkt := range plan {
						if sendPayload(pkt.Kind, pkt.ID, pkt.Payload) != nil {
							return
						}
					}
					event(map[string]any{"kind": "package_open_settled", "character_id": selectedCharacterID, "box": box, "slot": slot, "applied": applied})
					continue
				}
				key := fmt.Sprintf("open510/%x", sha256.Sum256(frame.Raw))
				role, applied, err := characters.Store.CommitCharacterEvent(context.Background(), developmentAccount, selectedCharacterID, lootService.Catalog.Source.Checksum, key, "US224-neo-cera-package-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
					if current.ConfigVersion != "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69" || lootService.BagRules.Source != current.ConfigVersion {
						return nil, nil, fmt.Errorf("package source mismatch")
					}
					b, e := inventory.ReadBag(current.State)
					if e != nil {
						return nil, nil, e
					}
					found := false
					for i, it := range b.Items {
						if it.Slot == slot && it.Template == neoShopSale.Template && it.Amount == 1 {
							b.Items = append(b.Items[:i], b.Items[i+1:]...)
							found = true
							break
						}
					}
					if !found {
						return nil, nil, fmt.Errorf("slot does not hold the sealed Neo package")
					}
					// Exact (template, qty=1) pairs from US 00_pkg.stk [package data].
					items := [...]uint32{590005785, 590005786, 590005787, 590005788, 590005789, 590005790, 590005791, 590005792}
					for _, id := range items {
						b, _, e = b.Add(lootService.Catalog, lootService.BagRules, id, 1)
						if e != nil {
							return nil, nil, e
						}
					}
					if _, e = protocol.US224InventoryRestoreWithExpansion(b.ExpandedSlots, b.Rows()); e != nil {
						return nil, nil, e
					}
					state, e := inventory.SaveBag(current.State, b)
					if e != nil {
						return nil, nil, e
					}
					receipt, e := json.Marshal(map[string]any{"slot": slot, "source": neoShopSale.Template, "contents": items})
					return state, receipt, e
				})
				if err != nil {
					event(map[string]any{"kind": "package_open_refused", "character_id": selectedCharacterID, "slot": slot, "reason": err.Error()})
					code := uint16(4)
					if err.Error() == "bag category is full" {
						code = 22
					}
					if sendPayload(1, 510, protocol.Refusal(code)) != nil {
						return
					}
					continue
				}
				role.WireID = worldState.role.WireID
				worldState.role = role
				b, e := inventory.ReadBag(role.State)
				if e != nil {
					return
				}
				body, e := space0RestorePayload(characters.Store, developmentAccount, b)
				if e != nil {
					return
				}
				// ACK510 removes one from the old slot. Do not repeat that
				// client-side decrement when resending the authoritative list.
				if applied && sendPayload(1, 510, binary.LittleEndian.AppendUint16([]byte{1}, slot)) != nil {
					return
				}
				if sendPayload(0, 13, body) != nil {
					return
				}
				event(map[string]any{"kind": "package_open_settled", "character_id": selectedCharacterID, "slot": slot, "applied": applied})
				continue
			}

			if shopBuy {
				if !verified || !bootstrapped || selectedCharacterID == 0 || characters == nil || worldState == nil || worldState.role.ID != selectedCharacterID {
					continue
				}
				var product uint32
				if len(plaintext) >= 10 {
					product = binary.LittleEndian.Uint32(plaintext[6:])
				}
				isNeo := neoShopOrder(plaintext)
				checkoutMode, lines, parseErr := premiumOrderWithMode(plaintext)
				if (!isNeo && parseErr != nil) || lootService == nil {
					event(map[string]any{"kind": "shop_buy_refused", "product": product, "mode": checkoutMode, "reason": fmt.Sprint(parseErr)})
					if sendPayload(1, 64, cartAckMode(product, 20, 0, 1, checkoutMode)) != nil {
						return
					}
					continue
				}
				order := fmt.Sprintf("buy64/%d/%x", selectedCharacterID, sha256.Sum256(frame.Raw))
				var applied bool
				var e error
				var delivery json.RawMessage
				if isNeo {
					var receipt storage.CashReceipt
					receipt, applied, e = characters.Store.CompleteCashSale(context.Background(), developmentAccount, selectedCharacterID, order, neoShopSale, shopBagDelivery(lootService.Catalog, lootService.BagRules))
					delivery = receipt.Delivery
					lines = []storage.CartLine{{Product: product}}
				} else {
					var receipt storage.CartReceipt
					receipt, applied, e = characters.Store.CompletePremiumCart(context.Background(), developmentAccount, selectedCharacterID, order, lines, premiumDeliveryWithBoosters(lootService.Catalog, lootService.BagRules, lootService.Boosters))
					delivery = receipt.Delivery
				}
				if e != nil {
					reason := uint16(20)
					switch e.Error() {
					case "insufficient CERA", "insufficient gold", "insufficient mileage":
						reason = 11
					case "bag category is full", "avatar bag is full",
						"creature bag is full", "creature artifact bag is full", "creature consumable bag is full",
						"insignia bag is full", "flag gem bag is full",
						"talisman bag is full", "rune bag is full":
						reason = 4
					}
					event(map[string]any{"kind": "shop_buy_refused", "product": product, "mode": checkoutMode, "reason": e.Error(), "character_id": selectedCharacterID, "lines": len(lines)})
					for i, l := range lines {
						if sendPayload(1, 64, cartAckMode(l.Product, reason, i, len(lines), checkoutMode)) != nil {
							return
						}
					}
					continue
				}
				latest, e := characters.Store.LiveCharacter(developmentAccount, selectedCharacterID)
				if e != nil {
					return
				}
				bag, e := inventory.ReadBag(latest.State)
				if e != nil {
					return
				}
				inv, e := protocol.US224InventoryUpdate(bag.Rows())
				if e != nil {
					return
				}
				var mileageAdded int64
				var mileageSpent int64
				var mileageTotal uint64
				if applied {
					var ceraSpent int64
					if isNeo {
						ceraSpent = neoShopSale.Cera
					} else {
						for _, l := range lines {
							ceraSpent += l.Cera
							mileageSpent += l.Mileage
						}
					}
					if ceraSpent > 0 {
						if ev := worldState.eventPolicy(); ev.Mileage.Enabled && ev.Mileage.ShopRebatePercent > 0 {
							rebate := ceraSpent * int64(ev.Mileage.ShopRebatePercent) / 100
							if rebate < 1 {
								rebate = 1
							}
							mileageAdded, mileageTotal, _ = characters.Store.AddAccountMileage(context.Background(), developmentAccount, rebate, "", 0)
						}
					}
				}
				bal, mileage, e := characters.Store.AccountBalances(context.Background(), developmentAccount)
				if e != nil {
					return
				}
				funds := fundsPayload(bal)
				latest.WireID = worldState.role.WireID
				worldState.role = latest
				worldState.lastSyncedCera = bal
				worldState.lastSyncedMileage = mileage
				event(map[string]any{"kind": "shop_buy_committed", "product": product, "mode": checkoutMode, "character_id": selectedCharacterID, "delivery": delivery, "applied": applied, "lines": len(lines), "mileage_rebate": mileageAdded, "mileage_spent": mileageSpent, "mileage_total": mileage})
				if sendPayload(0, 14, inv) != nil || sendPayload(0, 53, funds) != nil {
					return
				}
				if mileageAdded > 0 {
					prevMileage := mileageTotal - uint64(mileageAdded)
					daily := worldState.dailyMileage(context.Background(), time.Now())
					if sendPayload(0, protocol.NotiMileageUpdate, protocol.MileageUpdate(protocol.MileageReasonShop, clampU32(prevMileage), clampU32(mileageTotal), daily)) != nil {
						return
					}
				} else if mileageSpent > 0 {
					daily := worldState.dailyMileage(context.Background(), time.Now())
					if sendPayload(0, protocol.NotiMileageRestore, protocol.MileageRestore(clampU32(mileage), daily)) != nil {
						return
					}
				}
				for _, l := range lines {
					if isAccountEventSpace2AItem(l.Template) {
						var acctSpace2A map[uint32]uint32
						if characters != nil && characters.Store != nil && developmentAccount != 0 {
							acctSpace2A, _ = characters.Store.AccountSpace2A(developmentAccount)
						}
						if djInv, djErr := danjiSpaceUpdatePayloadForWithAccount(bag, acctSpace2A, l.Template); djErr == nil {
							if sendPayload(0, 14, djInv) != nil {
								return
							}
						}
						break
					}
				}
				hasAvatar := false
				hasCreature := false
				hasInsignia := false
				hasTalisman := false
				for _, l := range lines {
					if l.Kind == "avatar" {
						hasAvatar = true
					}
					if inventory.IsCreatureTemplate(l.Template) || inventory.IsCreatureArtifactTemplate(l.Template) || inventory.IsCreatureStackableTemplate(l.Template) {
						hasCreature = true
					}
					if inventory.IsInsigniaTemplate(l.Template) || inventory.IsFlagGemTemplate(l.Template) {
						hasInsignia = true
					}
					if inventory.IsTalismanTemplate(l.Template) || inventory.IsRuneTemplate(l.Template) {
						hasTalisman = true
					}
				}
				if hasAvatar {
					if avInv, aerr := inventory.AvatarPayload(latest.State); aerr == nil {
						if sendPayload(0, 13, avInv) != nil {
							return
						}
					}
				}
				if hasCreature {
					if ciPayload, cerr := inventory.CreatureInfoPayload(latest.State); cerr == nil && len(ciPayload) > 0 {
						if sendPayload(0, protocol.NotiCreatureInfo, ciPayload) != nil {
							return
						}
					}
					if crInv, cerr := inventory.CreaturePayload(latest.State); cerr == nil {
						if sendPayload(0, 13, crInv) != nil {
							return
						}
					}
				}
				if hasInsignia {
					if insInv, ierr := inventory.InsigniaPayload(latest.State); ierr == nil {
						if sendPayload(0, 13, insInv) != nil {
							return
						}
					}
				}
				if hasTalisman {
					if talInv, terr := inventory.TalismanPayload(latest.State); terr == nil {
						if sendPayload(0, 13, talInv) != nil {
							return
						}
					}
				}
				hasExpand := false
				for _, l := range lines {
					if _, ok := inventoryExpandTarget(l.Template); ok {
						hasExpand = true
						break
					}
				}
				if hasExpand && bag.ExpandedSlots > 0 {
					if sendPayload(0, 66, protocol.InventoryExpandNoti(bag.ExpandedSlots)) != nil {
						return
					}
					event(map[string]any{"kind": "inventory_expanded", "id": 66, "character_id": selectedCharacterID, "expanded_slots": bag.ExpandedSlots})
				}
				if vaultService != nil {
					for _, l := range lines {
						if vkind, vtarget, ok := vaultUpgradeTarget(l.Template); ok {
							vctx, vcancel := context.WithTimeout(context.Background(), 5*time.Second)
							vpkts, verr := applyVaultUpgrade(vctx, vaultService, developmentAccount, latest, vkind, vtarget, applied)
							vcancel()
							if verr != nil {
								event(map[string]any{"kind": "shop_vault_upgrade_error", "product": l.Product, "template": l.Template, "reason": verr.Error()})
								continue
							}
							for _, vp := range vpkts {
								if sendPayload(vp.Kind, vp.ID, vp.Payload) != nil {
									return
								}
								event(map[string]any{"kind": vp.Name, "id": vp.ID, "character_id": selectedCharacterID, "product": l.Product, "template": l.Template})
							}
						}
					}
				}
				changed := map[byte]bool{}
				for _, l := range lines {
					if term, ok := l.Contract(); ok {
						changed[term.Kind] = true
					}
				}
				if len(changed) > 0 {
					entries, err := characters.Store.NeoPremiumSeconds(developmentAccount)
					if err != nil {
						event(map[string]any{"kind": "shop_premium_refresh_error", "reason": err.Error()})
					}
					for _, v := range entries {
						if changed[v.Kind] && sendPayload(0, 66, binary.LittleEndian.AppendUint64([]byte{2, 0, v.Kind}, v.Seconds)) != nil {
							return
						}
					}
				}
				hasCharSlotExpand := false
				for _, l := range lines {
					if _, ok := characterSlotExpandStep(l.Template); ok {
						hasCharSlotExpand = true
						break
					}
				}
				if hasCharSlotExpand {
					if totalSlots, capErr := characters.AccountMaxCharacters(developmentAccount); capErr == nil {
						if sendPayload(0, 66, protocol.CharacterSlotExpandNoti(byte(totalSlots))) != nil {
							return
						}
						event(map[string]any{"kind": "character_slots_expanded", "id": 66, "character_id": selectedCharacterID, "total_slots": totalSlots})
					}
				}
				for i, l := range lines {
					if sendPayload(1, 64, cartAckMode(l.Product, 0, i, len(lines), checkoutMode)) != nil {
						return
					}
				}
				for _, pkt := range worldState.skillStyleLicensePackets(context.Background()) {
					if sendPayload(pkt.Kind, pkt.ID, pkt.Payload) != nil {
						return
					}
					event(map[string]any{"kind": pkt.Name, "id": pkt.ID, "character_id": selectedCharacterID})
				}
				// Purchase is already committed. Refresh the same authoritative
				// counters as character entry, without granting or consuming FP.
				if changed[storage.NeoPremiumPlusKind] && fatigueService != nil {
					fp, ferr := fatigueService.State(context.Background(), developmentAccount, selectedCharacterID, time.Now())
					if ferr == nil {
						var update []byte
						update, ferr = protocol.Fatigue(fp.Used, fp.Limit, fp.UsedMax)
						if ferr == nil && sendPayload(0, 36, update) != nil {
							return
						}
					}
					if ferr != nil {
						event(map[string]any{"kind": "shop_fatigue_refresh_error", "reason": ferr.Error()})
					}
				}
				continue
			}

			if auctionCmd {
				if !bootstrapped || !verified || characters == nil || selectedCharacterID == 0 || worldState == nil || worldState.role.ID != selectedCharacterID {
					event(map[string]any{"kind": "auction_command_rejected", "cmd": frame.ID, "reason": "no verified active character"})
					continue
				}
				var plan []outboundPacket
				var result string
				if *townAuctionPilot {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					plan, result = worldState.townAuctionPlan(ctx, frame.ID, plaintext, frame.Raw)
					cancel()
				} else {
					pkt, fallback := auctionCommandPlan(frame.ID, plaintext)
					plan, result = []outboundPacket{pkt}, fallback
				}
				for _, pkt := range plan {
					if e := sendPayload(pkt.Kind, pkt.ID, pkt.Payload); e != nil {
						return
					}
				}
				event(map[string]any{"kind": "auction_command_reply", "cmd": frame.ID, "character_id": selectedCharacterID, "result": result})
				if *townAuctionPilot && !townAuctionMailboxCommand(frame.ID) {
					if err := worldState.pushNewMailIfAny(time.Now(), sendPayload, event); err != nil {
						event(map[string]any{"kind": "mailbox_notify_error", "character_id": selectedCharacterID, "error": err.Error()})
						return
					}
				}
				continue
			}

			if auctionUIUsage && verified && bootstrapped && characters != nil && selectedCharacterID != 0 &&
				worldState != nil && worldState.role.ID == selectedCharacterID && isAuctionWindowOpenUsage(plaintext) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				openPlan := worldState.townAuctionOpenListingPlan(ctx)
				cancel()
				for _, pkt := range openPlan {
					if e := sendPayload(pkt.Kind, pkt.ID, pkt.Payload); e != nil {
						return
					}
				}
				event(map[string]any{"kind": "auction_open_autolist", "character_id": selectedCharacterID, "packets": len(openPlan)})
			}

			if adventureCmd {
				selectScreenOK := selectedCharacterID == 0 && worldState != nil && isSelectScreenAdventureCommand(frame.ID)
				activeCharOK := selectedCharacterID != 0 && worldState != nil && worldState.role.ID == selectedCharacterID
				if !bootstrapped || !verified || characters == nil || (!selectScreenOK && !activeCharOK) {
					event(map[string]any{"kind": "adventure_command_rejected", "cmd": frame.ID, "reason": "no verified active character"})
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, meta, err := worldState.handleAdventureCommandWithRaw(ctx, frame.ID, frame.Raw, plaintext, time.Now())
				cancel()
				if err != nil {
					event(map[string]any{"kind": "adventure_command_error", "cmd": frame.ID, "character_id": selectedCharacterID, "error": err.Error()})
					continue
				}
				for _, pkt := range plan {
					if e := sendPayload(pkt.Kind, pkt.ID, pkt.Payload); e != nil {
						return
					}
				}
				ev := map[string]any{"kind": "adventure_command_handled", "cmd": frame.ID, "character_id": selectedCharacterID, "packets": len(plan)}
				for k, v := range meta {
					ev[k] = v
				}
				event(ev)
				continue
			}
			if targetPreference {
				if !bootstrapped || !verified || selectedCharacterID == 0 || characters == nil {
					event(map[string]any{"kind": "guide_target_rejected", "reason": "no verified selected character"})
					continue
				}
				v, e := updateGuideTargets(characters.Store, developmentAccount, selectedCharacterID, plaintext)
				if e != nil {
					event(map[string]any{"kind": "guide_target_rejected", "error": e.Error()})
					// Release the UI's pending-click state with the last committed list.
					v = targetList{}
					if _, e = characters.Store.Database().Get(targetEquipmentTable, characterOptionKey(developmentAccount, selectedCharacterID), &v); e != nil {
						continue
					}
				} else {
					event(map[string]any{"kind": "guide_targets_saved", "character_id": selectedCharacterID, "templates": v})
				}
				if e = sendPayload(0, 2304, v.payload()); e != nil {
					return
				}
				continue
			}
			if frame.Type == 1 && frame.ID == 198 {
				if !verified || !bootstrapped || characters == nil || selectedCharacterID == 0 {
					continue
				}
				if _, ownErr := characters.Store.LiveCharacter(developmentAccount, selectedCharacterID); ownErr != nil {
					continue
				}
				body, err := saveBasicKeys(characters.Store, developmentAccount, plaintext)
				if err != nil {
					event(map[string]any{"kind": "basic_keys_refused", "error": err.Error()})
					continue
				}
				if body != nil {
					if err = sendPayload(0, 440, body); err != nil {
						return
					}
					event(map[string]any{"kind": "basic_keys_applied", "character_id": selectedCharacterID, "bytes": len(body) - 5})
				}
				continue
			}
			if generalPreference {
				if !bootstrapped || !verified || selectedCharacterID == 0 || characters == nil {
					event(map[string]any{"kind": "general_options_rejected", "reason": "no verified selected session"})
				} else if e := saveGeneralOptions(characters.Store, developmentAccount, plaintext); e != nil {
					event(map[string]any{"kind": "general_options_rejected", "error": e.Error()})
				} else {
					skipMode := binary.LittleEndian.Uint16(plaintext[4+2*cinematicSkipOptionIndex:])
					event(map[string]any{"kind": "general_options_saved", "ui_size": binary.LittleEndian.Uint16(plaintext[4+2*uiSizeIndex:]), "cinematic_skip_mode": skipMode})
					if seenBody, se := seenCinematicsOnEntry(characters.Store, developmentAccount); se == nil && len(seenBody) > 0 {
						if err = sendPayload(0, protocol.NotiSeenCinematics, seenBody); err != nil {
							return
						}
						event(map[string]any{"kind": "seen_cinematics_synced", "cinematic_skip_mode": skipMode})
					}
					if worldState != nil && worldState.role.ID != 0 {
						charLvl := characterLevelFromState(worldState.role.State)
						if digestBody, de := storyDigestLevelOnEntry(characters.Store, developmentAccount, worldState.role.ID, charLvl); de == nil && len(digestBody) > 0 {
							if err = sendPayload(0, protocol.NotiStoryDigestLevel, digestBody); err != nil {
								return
							}
							event(map[string]any{"kind": "story_digest_level_synced", "character_id": worldState.role.ID, "level": binary.LittleEndian.Uint32(digestBody)})
						}
					}
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdRecordSeenCinematic {
				if !bootstrapped || !verified || selectedCharacterID == 0 || characters == nil {
					continue
				}
				if cid, decErr := protocol.DecodeRecordSeenCinematic(plaintext); decErr == nil {
					if recErr := recordSeenCinematic(characters.Store, developmentAccount, cid); recErr == nil {
						event(map[string]any{"kind": "seen_cinematic_recorded", "cinematic_id": cid})
					}
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdStoryDigestUpdate {
				if !bootstrapped || !verified || selectedCharacterID == 0 || characters == nil {
					continue
				}
				var lvl uint32
				if worldState != nil {
					if cl := characterLevelFromState(worldState.role.State); cl > 0 {
						lvl = uint32(cl)
					}
				}
				if lvl == 0 {
					if role, loadErr := characters.Store.LiveCharacter(developmentAccount, selectedCharacterID); loadErr == nil {
						if cl := characterLevelFromState(role.State); cl > 0 {
							lvl = uint32(cl)
						}
					}
				}
				if lvl > 0 {
					if recErr := recordStoryDigestLevel(characters.Store, selectedCharacterID, lvl); recErr == nil {
						event(map[string]any{"kind": "story_digest_level_recorded", "character_id": selectedCharacterID, "level": lvl})
					}
				}
				continue
			}
			if frame.Type == 1 && frame.ID == protocol.CmdGuideFlagUpdate {
				if !bootstrapped || !verified || selectedCharacterID == 0 || characters == nil {
					event(map[string]any{"kind": "guide_flag_rejected", "reason": "invalid checksum or no selected character"})
					continue
				}
				upd, decErr := protocol.DecodeGuideFlagUpdate(plaintext)
				if decErr != nil {
					event(map[string]any{"kind": "guide_flag_rejected", "reason": decErr.Error()})
					continue
				}
				if recErr := recordGuideFlag(characters.Store, selectedCharacterID, upd); recErr != nil {
					event(map[string]any{"kind": "guide_flag_save_error", "character_id": selectedCharacterID, "error": recErr.Error()})
					continue
				}
				if e = sendPayload(1, protocol.CmdGuideFlagUpdate, protocol.GuideFlagUpdateAck()); e != nil {
					return
				}
				event(map[string]any{"kind": "guide_flag_saved", "character_id": selectedCharacterID, "flag_kind": upd.Kind, "index": upd.Index})
				continue
			}
			if characterPreference {
				if !bootstrapped || !verified || selectedCharacterID == 0 || characters == nil {
					event(map[string]any{"kind": "character_options_rejected", "reason": "not verified and selected"})
				} else if e := saveCharacterOptions(characters.Store, developmentAccount, selectedCharacterID, plaintext); e != nil {
					event(map[string]any{"kind": "character_options_rejected", "error": e.Error()})
				} else {
					event(map[string]any{"kind": "character_options_saved", "character_id": selectedCharacterID})
				}
				continue
			}
			if bootstrapped && (frame.ID == 3 || frame.ID == 7 || frame.ID == 1301) {
				if !verified {
					event(map[string]any{"kind": "menu_rejected", "id": frame.ID, "reason": "checksum failed"})
					continue
				}
				option, e := protocol.DecodeMenuRequest(frame.ID, plaintext)
				if e != nil {
					event(map[string]any{"kind": "menu_rejected", "id": frame.ID, "reason": e.Error()})
					continue
				}
				payload := protocol.MenuLeaveSuccess()
				if frame.ID == 1301 {
					payload, e = worldState.returnDestination()
					if e != nil {
						event(map[string]any{"kind": "village_return_refused", "reason": e.Error()})
						// Native refusal clears the manager wait at143ca6b3f.
						payload = protocol.Refusal(4)
					}
				}
				if e = sendPayload(1, frame.ID, payload); e != nil {
					return
				}
				event(map[string]any{"kind": "menu_response", "id": frame.ID, "character_id": selectedCharacterID, "option": option, "plain_hex": hex.EncodeToString(payload)})
				if frame.ID == 3 || frame.ID == 7 {
					if notice != nil {
						gm.bind(notice, 0, 0)
					}
					releasePilotRole()
					selectedCharacterID = 0
					selectedBasic, selectedAddition = nil, nil
					clearSelectedWorld(worldState)
					if frame.ID == 3 {
						bootstrapped = false
					}
				}
				continue
			}
			if characters != nil && bootstrapped && frame.Type == 1 && (frame.ID == 28 || frame.ID == 29 || frame.ID == 331 || frame.ID == protocol.CmdSkillTreeSwitch || frame.ID == protocol.CmdSkillInit || frame.ID == protocol.CmdDarkKnightComboSave || frame.ID == protocol.CmdDarkKnightComboClear || frame.ID == protocol.CmdUseRightChangeGrowType || frame.ID == protocol.CmdReGrowupChange || frame.ID == protocol.CmdChangeGrowType) {
				if !verified {
					continue
				}
				plan, e := skillState.handle(characters, worldState, frame.ID, plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "skill_refused", "id": frame.ID, "reason": e.Error()})
					if frame.ID == protocol.CmdDarkKnightComboSave {
						// DFO.exe has no ACK handler for CMD 500.
						continue
					}
					plan = []outboundPacket{{"skill_refused_response", 1, frame.ID, protocol.Refusal(4)}}
				} else if frame.ID == protocol.CmdDarkKnightComboSave && len(plan) == 0 {
					event(map[string]any{"kind": "dark_knight_combo_saved", "id": frame.ID, "character_id": selectedCharacterID})
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "id": packet.ID, "character_id": selectedCharacterID, "plain_hex": hex.EncodeToString(packet.Payload)})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == 44 && lootService != nil {
				if !verified {
					event(map[string]any{"kind": "item_use_rejected", "reason": "checksum failed"})
					continue
				}
				plan, e := worldState.useStackable(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "item_use_refused", "character_id": worldState.role.ID, "reason": e.Error()})
					if r, decodeErr := protocol.DecodeUseStackable(plaintext); decodeErr == nil {
						if e = sendPayload(1, 44, protocol.UseStackableRefused(r)); e != nil {
							return
						}
					}
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdDisguise {
				if !verified {
					event(map[string]any{"kind": "disguise_rejected", "reason": "checksum failed"})
					continue
				}
				plan, e := worldState.handleDisguise(plaintext)
				if e != nil {
					event(map[string]any{"kind": "disguise_refused", "character_id": worldState.role.ID, "reason": e.Error()})
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{
						"kind":           packet.Name,
						"character_id":   worldState.role.ID,
						"id":             packet.ID,
						"disguise_type":  worldState.disguiseType,
						"disguise_index": worldState.disguiseIndex,
						"item_template":  worldState.disguiseItem,
					})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdDisguiseEnd {
				if !verified {
					event(map[string]any{"kind": "disguise_end_rejected", "reason": "checksum failed"})
					continue
				}
				plan, e := worldState.handleDisguiseEnd()
				if e != nil {
					event(map[string]any{"kind": "disguise_end_refused", "character_id": worldState.role.ID, "reason": e.Error()})
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdAddAvatarSocket {
				if !verified {
					event(map[string]any{"kind": "add_avatar_socket_rejected", "reason": "checksum failed"})
					continue
				}
				plan, errCode, e := worldState.handleAddAvatarSocket(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "add_avatar_socket_refused", "character_id": worldState.role.ID, "code": errCode, "reason": e.Error()})
					if e = sendPayload(1, protocol.CmdAddAvatarSocket, protocol.AddAvatarSocketRefused(errCode)); e != nil {
						return
					}
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdUseEmblem {
				if !verified {
					event(map[string]any{"kind": "use_emblem_rejected", "reason": "checksum failed"})
					continue
				}
				plan, errCode, e := worldState.handleUseEmblem(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "use_emblem_refused", "character_id": worldState.role.ID, "code": errCode, "reason": e.Error()})
					if e = sendPayload(1, protocol.CmdUseEmblem, protocol.UseEmblemRefused(errCode)); e != nil {
						return
					}
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdDisjointAvatar {
				if !verified {
					event(map[string]any{"kind": "disjoint_avatar_rejected", "reason": "checksum failed"})
					continue
				}
				plan, errCode, e := worldState.handleDisjointAvatar(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "disjoint_avatar_refused", "character_id": worldState.role.ID, "code": errCode, "reason": e.Error()})
					if e = sendPayload(1, protocol.CmdDisjointAvatar, protocol.DisjointAvatarRefused(errCode)); e != nil {
						return
					}
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdCompoundEmblem {
				if !verified {
					event(map[string]any{"kind": "compound_emblem_rejected", "reason": "checksum failed"})
					continue
				}
				plan, errCode, e := worldState.handleCompoundEmblem(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "compound_emblem_refused", "character_id": worldState.role.ID, "code": errCode, "reason": e.Error()})
					if e = sendPayload(1, protocol.CmdCompoundEmblem, protocol.CompoundEmblemRefused(errCode)); e != nil {
						return
					}
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdUseEnchantBead {
				if !verified {
					event(map[string]any{"kind": "use_enchant_bead_rejected", "reason": "checksum failed"})
					continue
				}
				plan, errCode, e := worldState.handleUseEnchantBead(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "use_enchant_bead_refused", "character_id": worldState.role.ID, "code": errCode, "reason": e.Error()})
					if e = sendPayload(1, protocol.CmdUseEnchantBead, protocol.UseEnchantBeadRefused(errCode)); e != nil {
						return
					}
					continue
				}
				plan = append(plan, worldState.onInteractiveEventEquipUpgrade(time.Now())...)
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && (frame.ID == protocol.CmdUpgradeCard || frame.ID == protocol.CmdMonsterCardBind || frame.ID == protocol.CmdUsePortableEnchant) {
				if !verified {
					event(map[string]any{"kind": "monstercard_cmd_rejected", "id": frame.ID, "reason": "checksum failed"})
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				var plan []outboundPacket
				var errCode uint16
				var e error
				var refusePayload []byte
				switch frame.ID {
				case protocol.CmdUpgradeCard:
					plan, errCode, e = worldState.handleUpgradeCard(ctx, plaintext, frame.Raw)
					if e != nil {
						refusePayload = protocol.UpgradeCardRefused(errCode)
					}
				case protocol.CmdMonsterCardBind:
					plan, errCode, e = worldState.handleMonsterCardBind(ctx, plaintext, frame.Raw)
					if e != nil {
						refusePayload = protocol.MonsterCardBindRefused(errCode)
					}
				case protocol.CmdUsePortableEnchant:
					plan, errCode, e = worldState.handleUsePortableEnchant(ctx, plaintext, frame.Raw)
					if e != nil {
						refusePayload = protocol.UsePortableEnchantRefused(errCode)
					}
				}
				cancel()
				if e != nil {
					event(map[string]any{"kind": "monstercard_cmd_refused", "character_id": worldState.role.ID, "id": frame.ID, "code": errCode, "reason": e.Error()})
					if e = sendPayload(1, frame.ID, refusePayload); e != nil {
						return
					}
					continue
				}
				if frame.ID == protocol.CmdUsePortableEnchant {
					plan = append(plan, worldState.onInteractiveEventEquipUpgrade(time.Now())...)
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdUseLimitCube {
				if !verified {
					event(map[string]any{"kind": "use_limit_cube_rejected", "reason": "checksum failed"})
					continue
				}
				plan, errCode, e := worldState.handleUseLimitCube(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "use_limit_cube_refused", "character_id": worldState.role.ID, "code": errCode, "reason": e.Error()})
					if e = sendPayload(1, protocol.CmdUseLimitCube, protocol.UseLimitCubeRefused(errCode)); e != nil {
						return
					}
					continue
				}
				plan = append(plan, worldState.onInteractiveEventEquipUpgrade(time.Now())...)
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdTransformationItem {
				if !verified {
					event(map[string]any{"kind": "transform_item_rejected", "reason": "checksum failed"})
					continue
				}
				plan, errCode, e := worldState.handleTransformationItem(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "transform_item_refused", "character_id": worldState.role.ID, "code": errCode, "reason": e.Error()})
					if e = sendPayload(1, protocol.CmdTransformationItem, protocol.TransformationItemRefused(errCode)); e != nil {
						return
					}
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdCargoTransportItem {
				if !verified {
					event(map[string]any{"kind": "cargo_transport_rejected", "reason": "checksum failed"})
					continue
				}
				plan, errCode, e := worldState.handleCargoTransportItemWithEvent(plaintext, frame.Raw, event)
				if e != nil {
					event(map[string]any{"kind": "cargo_transport_refused", "character_id": worldState.role.ID, "code": errCode, "reason": e.Error()})
					if e = sendPayload(1, protocol.CmdCargoTransportItem, protocol.CargoTransportItemRefused(errCode)); e != nil {
						return
					}
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdResetItemAttr {
				if !verified {
					event(map[string]any{"kind": "reset_item_attr_rejected", "reason": "checksum failed"})
					continue
				}
				plan, errCode, e := worldState.handleResetItemAttr(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "reset_item_attr_refused", "character_id": worldState.role.ID, "code": errCode, "reason": e.Error()})
					if e = sendPayload(1, protocol.CmdResetItemAttr, protocol.ResetItemAttrRefused(errCode)); e != nil {
						return
					}
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdMountFlagGem {
				if !verified {
					event(map[string]any{"kind": "mount_flag_gem_rejected", "reason": "checksum failed"})
					continue
				}
				plan, errCode, e := worldState.handleMountFlagGem(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "mount_flag_gem_refused", "character_id": worldState.role.ID, "code": errCode, "reason": e.Error()})
					if e = sendPayload(1, protocol.CmdMountFlagGem, protocol.MountFlagGemRefused(errCode)); e != nil {
						return
					}
					continue
				}
				plan = append(plan, worldState.onInteractiveEventEquipUpgrade(time.Now())...)
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdUseStackableAction && lootService != nil {
				if !verified {
					event(map[string]any{"kind": "item_action_rejected", "reason": "checksum failed"})
					continue
				}
				plan, e := worldState.useStackableAction(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "item_action_refused", "character_id": worldState.role.ID, "reason": e.Error()})
					if e = sendPayload(1, protocol.CmdUseStackableAction, protocol.UseStackableActionRefused(4)); e != nil {
						return
					}
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdCreatureEggHatch {
				if !verified {
					event(map[string]any{"kind": "creature_egg_hatch_rejected", "reason": "checksum failed"})
					continue
				}
				plan, e := worldState.handleCreatureEggHatch(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "creature_egg_hatch_error", "character_id": worldState.role.ID, "reason": e.Error()})
					continue
				}
				plan = append(plan, worldState.checkTitleBookServerConditions(context.Background())...)
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdInstantEmoticon {
				if !verified {
					event(map[string]any{"kind": "instant_emoticon_rejected", "reason": "checksum failed"})
					continue
				}
				plan, e := worldState.handleInstantEmoticon(plaintext)
				if e != nil {
					event(map[string]any{"kind": "instant_emoticon_error", "character_id": worldState.role.ID, "reason": e.Error()})
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdWeaponSkinMold {
				if !verified {
					event(map[string]any{"kind": "weapon_skin_mold_rejected", "reason": "checksum failed"})
					continue
				}
				plan, e := worldState.handleWeaponSkinMold(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "weapon_skin_mold_error", "character_id": worldState.role.ID, "reason": e.Error()})
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdSkinStorageEquip {
				if !verified {
					event(map[string]any{"kind": "skin_storage_equip_rejected", "reason": "checksum failed"})
					continue
				}
				plan, e := worldState.handleSkinStorageEquip(plaintext)
				if e != nil {
					event(map[string]any{"kind": "skin_storage_equip_error", "character_id": worldState.role.ID, "reason": e.Error()})
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdEpicWishSave {
				if !verified {
					event(map[string]any{"kind": "epic_wish_save_rejected", "reason": "checksum failed"})
					continue
				}
				plan, e := worldState.handleEpicWishSave(plaintext, frame.Raw)
				if e != nil {
					event(map[string]any{"kind": "epic_wish_save_error", "character_id": worldState.role.ID, "reason": e.Error()})
				}
				for _, packet := range plan {
					if se := sendPayload(packet.Kind, packet.ID, packet.Payload); se != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdEmoticonKeywordSave {
				if !verified {
					event(map[string]any{"kind": "emoticon_keyword_save_rejected", "reason": "checksum failed"})
					continue
				}
				plan, e := worldState.handleEmoticonKeywordSave(plaintext)
				if e != nil {
					event(map[string]any{"kind": "emoticon_keyword_save_error", "character_id": worldState.role.ID, "reason": e.Error()})
					continue
				}
				for _, packet := range plan {
					if e = sendPayload(packet.Kind, packet.ID, packet.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": packet.Name, "character_id": worldState.role.ID, "id": packet.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && verified && frame.Type == 1 && worldState.role.ID == selectedCharacterID && worldState.isDMarketSession() && (frame.ID == protocol.CmdDMarketGoodsList || frame.ID == protocol.CmdDMarketGoodsProc || frame.ID == protocol.CmdDMarketGiveLike || frame.ID == protocol.CmdDMarketCheckRegCnt || frame.ID == protocol.CmdDMarketFindData) {
				var plan []outboundPacket
				var e error
				switch frame.ID {
				case protocol.CmdDMarketGoodsList:
					plan, e = worldState.handleDMarketGoodsList(plaintext)
				case protocol.CmdDMarketGoodsProc:
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					plan, e = worldState.handleDMarketGoodsProc(ctx, plaintext)
					cancel()
				case protocol.CmdDMarketGiveLike:
					plan, e = worldState.handleDMarketGiveLike(plaintext)
				case protocol.CmdDMarketCheckRegCnt:
					plan, e = worldState.handleDMarketCheckRegCnt(plaintext)
				case protocol.CmdDMarketFindData:
					plan, e = worldState.handleDMarketFindData(plaintext)
				}
				if e != nil {
					event(map[string]any{"kind": "dmarket_error", "character_id": worldState.role.ID, "id": frame.ID, "reason": e.Error()})
					continue
				}
				if !sendPlanLogged(plan) {
					return
				}
				if frame.ID == protocol.CmdDMarketGoodsProc && worldState.role.ID == selectedCharacterID {
					if err := worldState.pushNewMailIfAny(time.Now(), sendPayload, event); err != nil {
						event(map[string]any{"kind": "mailbox_notify_error", "character_id": selectedCharacterID, "error": err.Error()})
						return
					}
				}
				continue
			}
			if worldState != nil && bootstrapped && protocol.IsMonsterCollectionCommand(frame.ID) {
				if !verified {
					event(map[string]any{"kind": "monster_collection_rejected", "id": frame.ID, "reason": "checksum failed"})
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, e := worldState.handleMonsterCollectionCommand(ctx, frame.ID, plaintext)
				cancel()
				if e != nil {
					event(map[string]any{"kind": "monster_collection_error", "character_id": worldState.role.ID, "id": frame.ID, "reason": e.Error()})
					failBody := protocol.MonsterCollectionSimpleAck(false)
					if frame.ID == protocol.CmdMonsterCollectionConversion {
						failBody = protocol.MonsterCollectionConversionAck(false, 0)
					}
					if prepared, pe := preparePackets(keys, []outboundPacket{{"mc_fail_ack", 1, frame.ID, failBody}}); pe == nil {
						_ = writeBatchLocked(prepared, func(p preparedPacket) {
							event(map[string]any{"kind": p.Name, "character_id": worldState.role.ID, "id": p.ID})
						})
					}
					continue
				}
				prepared, e := preparePackets(keys, plan)
				if e != nil {
					event(map[string]any{"kind": "monster_collection_encode_error", "id": frame.ID, "error": e.Error()})
					return
				}
				if e = writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "character_id": worldState.role.ID, "id": p.ID})
				}); e != nil {
					event(map[string]any{"kind": "monster_collection_write_error", "id": frame.ID, "error": e.Error()})
					return
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == protocol.CmdEpicDictionaryCraft {
				if !verified {
					event(map[string]any{"kind": "epic_dict_craft_rejected", "id": frame.ID, "reason": "checksum failed"})
					if prepared, pe := preparePackets(keys, []outboundPacket{{"epic_dict_craft_fail", 1, protocol.CmdEpicDictionaryCraft, protocol.EpicDictionaryCraftAck(false)}}); pe == nil {
						_ = writeBatchLocked(prepared, nil)
					}
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, e := worldState.handleEpicDictionaryCraft(ctx, plaintext, frame.Raw)
				cancel()
				if e != nil {
					event(map[string]any{"kind": "epic_dict_craft_error", "character_id": worldState.role.ID, "id": frame.ID, "reason": e.Error()})
					if prepared, pe := preparePackets(keys, []outboundPacket{{"epic_dict_craft_fail", 1, protocol.CmdEpicDictionaryCraft, protocol.EpicDictionaryCraftAck(false)}}); pe == nil {
						_ = writeBatchLocked(prepared, func(p preparedPacket) {
							event(map[string]any{"kind": p.Name, "character_id": worldState.role.ID, "id": p.ID})
						})
					}
					continue
				}
				prepared, e := preparePackets(keys, plan)
				if e != nil {
					event(map[string]any{"kind": "epic_dict_craft_encode_error", "id": frame.ID, "error": e.Error()})
					return
				}
				if e = writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "character_id": worldState.role.ID, "id": p.ID})
				}); e != nil {
					event(map[string]any{"kind": "epic_dict_craft_write_error", "id": frame.ID, "error": e.Error()})
					return
				}
				continue
			}
			if worldState != nil && bootstrapped && (frame.ID == protocol.CmdTitleBookInsert || frame.ID == protocol.CmdTitleBookTake || frame.ID == protocol.CmdTitleBookQuestProgress || frame.ID == protocol.CmdTitleBookSkin) {
				if !verified {
					event(map[string]any{"kind": "titlebook_rejected", "id": frame.ID, "reason": "checksum failed"})
					continue
				}
				var plan []outboundPacket
				var e error
				switch frame.ID {
				case protocol.CmdTitleBookInsert:
					plan, e = worldState.handleTitleBookInsert(plaintext, frame.Raw)
				case protocol.CmdTitleBookTake:
					plan, e = worldState.handleTitleBookTake(plaintext, frame.Raw)
				case protocol.CmdTitleBookQuestProgress:
					plan, e = worldState.handleTitleBookQuestProgress(plaintext)
				case protocol.CmdTitleBookSkin:
					plan, e = worldState.handleTitleBookSkin(plaintext)
				}
				if e != nil {
					event(map[string]any{"kind": "titlebook_error", "character_id": worldState.role.ID, "id": frame.ID, "reason": e.Error()})
					continue
				}
				prepared, e := preparePackets(keys, plan)
				if e != nil {
					event(map[string]any{"kind": "titlebook_encode_error", "id": frame.ID, "error": e.Error()})
					return
				}
				if e = writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "character_id": worldState.role.ID, "id": p.ID})
				}); e != nil {
					event(map[string]any{"kind": "titlebook_write_error", "id": frame.ID, "error": e.Error()})
					return
				}
				continue
			}
			if worldState != nil && bootstrapped && (frame.ID == protocol.CmdNPCFavorAction || frame.ID == protocol.CmdNPCFavorBookmark) {
				if !verified {
					event(map[string]any{"kind": "npc_favor_rejected", "id": frame.ID, "reason": "checksum failed"})
					continue
				}
				var plan []outboundPacket
				var e error
				switch frame.ID {
				case protocol.CmdNPCFavorAction:
					plan, e = worldState.handleNPCFavorAction(plaintext, frame.Raw)
				case protocol.CmdNPCFavorBookmark:
					plan, e = worldState.handleNPCFavorBookmark(plaintext)
				}
				if e != nil {
					event(map[string]any{"kind": "npc_favor_error", "character_id": worldState.role.ID, "id": frame.ID, "reason": e.Error()})
					continue
				}
				prepared, e := preparePackets(keys, plan)
				if e != nil {
					event(map[string]any{"kind": "npc_favor_encode_error", "id": frame.ID, "error": e.Error()})
					return
				}
				if e = writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "character_id": worldState.role.ID, "id": p.ID})
				}); e != nil {
					event(map[string]any{"kind": "npc_favor_write_error", "id": frame.ID, "error": e.Error()})
					return
				}
				continue
			}
			if characters != nil && bootstrapped && frame.ID == 143 {
				if !verified || selectedCharacterID == 0 {
					event(map[string]any{"kind": "tutorial_rejected", "reason": "invalid checksum or no selected character"})
					continue
				}
				r, e := protocol.DecodeTutorialChange(plaintext)
				if e != nil {
					event(map[string]any{"kind": "tutorial_rejected", "reason": e.Error()})
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				e = characters.Store.SaveTutorialFlag(ctx, developmentAccount, selectedCharacterID, r.Index, r.Completed)
				cancel()
				if e != nil {
					event(map[string]any{"kind": "tutorial_save_error", "error": e.Error()})
					continue
				}
				if e = sendPayload(1, 143, protocol.TutorialChangeSaved()); e != nil {
					return
				}
				event(map[string]any{"kind": "tutorial_flag_saved", "character_id": selectedCharacterID, "index": r.Index, "completed": r.Completed, "rewards_granted": false})
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == 15 {
				if !verified {
					event(map[string]any{"kind": "dungeon_gate_rejected", "reason": "checksum failed"})
					continue
				}
				plan, e := worldState.dungeonGate(plaintext)
				if e != nil {
					event(map[string]any{"kind": "dungeon_gate_rejected", "reason": e.Error()})
					if e = sendPayload(1, 15, protocol.Refusal(4)); e != nil {
						return
					}
					continue
				}
				prepared, e := preparePackets(keys, plan)
				if e != nil {
					event(map[string]any{"kind": "dungeon_encode_error", "error": e.Error()})
					continue
				}
				if e = writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "id": p.ID, "character_id": selectedCharacterID, "plain_hex": hex.EncodeToString(p.Payload)})
				}); e != nil {
					event(map[string]any{"kind": "dungeon_write_error", "error": e.Error()})
					return
				}
				worldState.selectingDungeon = true
				worldState.stopPixelNativeSelfTap()
				worldState.pixelWorldFight, worldState.pixelOpenedDay = nil, ""
				worldState.closeOwnPersonalShopIfAny()
				globalWorldHub().BroadcastAreaLeave(worldState, worldState.role.WireID, worldState.channelCtx, worldState.state.Position.Town, worldState.state.Position.Area)
				worldState.partyEnterDungeonSelect(plaintext, plan)
				continue
			}
			if bootstrapped && selectedCharacterID == 0 && selectAck[frame.ID] > 0 {
				// Keep explicitly configured character-selection responses scoped
				// to the roster, before the selected character's command handlers.
				size := selectAck[frame.ID]
				if size < 1 {
					size = 1
				}
				payload := append([]byte{1}, make([]byte, size-1)...)
				if e := sendPayload(1, frame.ID, payload); e != nil {
					return
				}
				event(map[string]any{"kind": "select_ack_sent", "id": frame.ID, "bytes": size, "verified": verified})
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == 217 {
				// v2.24 CMD217 is OVERFLOW_INFO. It can follow an unreadable
				// server packet while the client is still on the selection screen.
				event(map[string]any{"kind": "client_overflow_info", "id": frame.ID, "verified": verified, "character_id": worldState.role.ID, "plain_hex": hex.EncodeToString(plaintext)})
				continue
			}
			if worldState != nil && bootstrapped && (frame.ID == 16 || frame.ID == 37 || frame.ID == 39 || frame.ID == 42 || frame.ID == 43 || frame.ID == 45 || frame.ID == 46 || frame.ID == 69 || frame.ID == 70 || frame.ID == 71 || frame.ID == 72 || frame.ID == 117 || frame.ID == 132 || frame.ID == 475 || frame.ID == protocol.CmdTournamentRewardSelectState || frame.ID == protocol.CmdTournamentRewardSelect) {
				if !verified {
					event(map[string]any{"kind": "dungeon_request_rejected", "id": frame.ID, "reason": "checksum failed"})
					continue
				}
				var plan []outboundPacket
				var pending *dungeon.Session
				var e error
				switch frame.ID {
				case 16:
					pending, plan, e = worldState.selectDungeon(plaintext)
				case 37:
					plan, e = worldState.finishDungeonLoading(plaintext)
				case 39:
					plan, e = worldState.monsterDeath(plaintext)
				case 43:
					plan, e = worldState.pickup(plaintext)
				case 117:
					plan, e = worldState.bossCheck(plaintext)
				case 475:
					plan, e = worldState.lorienFinale(plaintext)
				case 45:
					pending, plan, e = worldState.moveDungeonRoom(plaintext)
				case 46:
					plan, e = worldState.dungeonResult(plaintext)
				case 69, 70:
					plan, e = worldState.cardStage(frame.ID, plaintext)
				case 71:
					plan, e = worldState.cardPick(plaintext)
				case 72:
					pending, plan, e = worldState.settlementExit(plaintext)
				case 132:
					plan, e = worldState.returnFromDungeonSelection(plaintext)
				case protocol.CmdTournamentRewardSelectState:
					plan, e = worldState.tournamentRewardSelectState(plaintext)
				case protocol.CmdTournamentRewardSelect:
					plan, e = worldState.tournamentRewardSelect(plaintext)
				case 42:
					if len(plaintext) != 0 {
						e = fmt.Errorf("unexpected give-up body")
					} else {
						var cardPlan []outboundPacket
						if worldState.cardsReady() == nil && worldState.cardReceipt == nil {
							cardPlan, e = worldState.grantFreeCard(0)
						}
						if e == nil {
							var leavePlan []outboundPacket
							leavePlan, e = worldState.leaveDungeon()
							if e == nil {
								plan = append(cardPlan, leavePlan...)
							}
						}
					}
				}
				if *legacyBatchNativeTrace && frame.Type == wire.PacketKindCmd && selectedCharacterID == worldState.role.ID &&
					worldState.role.AccountID == developmentAccount {
					worldState.emitLegacyNativeTrace(event, frame.ID, plaintext, plan, e)
				}
				if e != nil {
					info := map[string]any{"kind": "dungeon_request_refused", "id": frame.ID, "reason": e.Error()}
					if frame.ID == 16 {
						if r, err := protocol.DecodeDungeonSelection(plaintext); err == nil {
							info["dungeon_id"] = r.ID
							info["difficulty"] = r.Difficulty
							info["worldmap"] = worldState.gateWorldmap()
							info["level"] = worldState.level
						}
					}
					event(info)
					if frame.ID == 69 || frame.ID == 70 {
						continue
					}
					if frame.ID == 71 {
						if sendPayload(1, 71, worldState.cardSnapshot()) != nil {
							return
						}
						continue
					}
					if frame.ID == 16 {
						if r, err := protocol.DecodeDungeonSelection(plaintext); err == nil && isSpacetimeRoute(r.ID) {
							worldState.selectingDungeon = false
							worldState.spacetimePermit = spacetimeGatePermit{}
						} else if worldState.spacetimePermit.id != 0 {
							worldState.selectingDungeon = false
							worldState.spacetimePermit = spacetimeGatePermit{}
						}
						for _, pkt := range worldState.dungeonSelectRefusalPlan(e) {
							if sendPayload(pkt.Kind, pkt.ID, pkt.Payload) != nil {
								return
							}
						}
						continue
					}
					if frame.ID == 72 {
						if request, err := protocol.DecodeSettlementExit(plaintext); err == nil {
							if sendPayload(1, 72, protocol.SettlementExitRefused(request.Option)) != nil {
								return
							}
							if errors.Is(e, storage.ErrFatigueExhausted) || errors.Is(e, ErrHellTicketInsufficient) {
								if sendPayload(1, 16, protocol.DungeonSelectRefused(dungeonSelectRefusalCode(e), 0)) != nil {
									return
								}
							}
						}
						continue
					}
					if frame.ID == 43 {
						if request, decodeErr := protocol.DecodePickup(plaintext); decodeErr == nil {
							body, encodeErr := protocol.PickupRefused(request.Object)
							if encodeErr != nil || sendPayload(1, 43, body) != nil {
								return
							}
						}
						continue
					}
					// CMD39 failure reads a monster u16; NOTI132 has no generic
					// command refusal. Never send the generic error shape there.
					if frame.ID == 39 || frame.ID == 46 || frame.ID == 117 || frame.ID == 132 || frame.ID == 475 || frame.ID == protocol.CmdTournamentRewardSelectState {
						continue
					}
					if frame.ID == protocol.CmdTournamentRewardSelect {
						if sendPayload(1, protocol.CmdTournamentRewardSelect, []byte{0}) != nil {
							return
						}
						continue
					}
					if e = sendPayload(1, frame.ID, protocol.Refusal(4)); e != nil {
						return
					}
					continue
				}
				prepared, e := preparePackets(keys, plan)
				if e != nil {
					event(map[string]any{"kind": "dungeon_encode_error", "error": e.Error()})
					// Domain state may already be committed. Close this failed
					// transport and restore from storage on reconnect.
					return
				}
				if e = writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "id": p.ID, "character_id": selectedCharacterID, "plain_hex": hex.EncodeToString(p.Payload)})
				}); e != nil {
					return
				}
				if pending != nil {
					if frame.ID == 16 || frame.ID == 72 {
						worldState.deathSent = map[uint16]bool{}
						worldState.drops = nil
						worldState.tournamentReward = nil
						worldState.resetCards()
					}
					worldState.activeDungeon = pending
					worldState.wornScenePending = true // next accepted town position, after leaving this dungeon
					worldState.completionSent = false
					worldState.resultSent = false
					worldState.selectingDungeon = false
					event(map[string]any{"kind": "dungeon_session_started", "dungeon": pending.Definition.ID, "maze": pending.Maze.Index, "map": pending.Room.Map, "monsters": len(pending.Monsters), "quests_changed": false})
					if frame.ID == 16 {
						worldState.partyStartDungeonRun(pending, plan)
					} else if frame.ID == 45 {
						worldState.partyRoomMoved(pending, plan)
					}
				}
				if frame.ID == 37 {
					worldState.activeDungeon.Loaded = true
				}
				if readWisdomNativePeer != nil && worldState.activeDungeon != nil && worldState.activeDungeon.Loaded &&
					worldState.activeDungeon.Room.Map == catalog.WisdomDungeonBoss {
					sendWisdomFrames := func(frames []outboundPacket) error {
						for _, pkt := range frames {
							if err := sendPayload(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
								return err
							}
							event(map[string]any{"kind": pkt.Name, "id": pkt.ID, "character_id": selectedCharacterID, "plain_hex": hex.EncodeToString(pkt.Payload)})
						}
						return nil
					}
					if worldState.nativeWisdomEntryRun() {
						worldState.startWisdomNativeArcadeTap(readWisdomNativePeer, sendWisdomFrames, event)
					} else if worldState.activeDungeon.Definition.IsGuidanceOfWisdom() {
						worldState.startWisdomLiveClearTap(readWisdomNativePeer, sendWisdomFrames, event)
					}
				}
				for _, p := range plan {
					if p.Name == "solo_party_initialized" {
						worldState.soloPartyReady = true
					}
					if p.Name == "card_scroll_ack" {
						worldState.cardScrolled = true
					}
					if p.Name == "card_layout_ack" {
						worldState.cardLayoutSent = true
					}
					if p.Name == "settlement_exit_ack" && pending == nil {
						worldState.stopWisdomNativeArcadeTap()
						worldState.activeDungeon = nil
						worldState.activeDungeonCatalog = nil
						worldState.drops = nil
						worldState.deathSent = nil
						worldState.completionSent = false
						worldState.resultSent = false
						worldState.tournamentReward = nil
						worldState.resetCards()
						worldState.selectingDungeon = p.Payload[2] == 1
					}
					if p.Name == "monster_death_confirmed" {
						if worldState.deathSent == nil {
							worldState.deathSent = map[uint16]bool{}
						}
						entity := uint16(p.Payload[0]) | uint16(p.Payload[1])<<8
						worldState.deathSent[entity] = true
						if worldState.drops != nil && len(worldState.drops.Skipped[entity]) > 0 {
							event(map[string]any{"kind": "drop_rules_pending", "entity": entity, "rules": worldState.drops.Skipped[entity]})
						}
					}
					if p.Name == "dungeon_clear_enabled" || p.Name == "tournament_clear_reward" {
						worldState.completionSent = true
						worldState.partyBroadcastBossComplete()
					}
					if p.Name == "dungeon_clear_reward" {
						worldState.resultSent = true
					}
				}
				if frame.ID == 42 {
					worldState.partyClearDungeonRunIfEmpty()
					worldState.stopWisdomNativeArcadeTap()
					worldState.activeDungeon = nil
					worldState.activeDungeonCatalog = nil
					worldState.drops = nil
					worldState.deathSent = nil
					worldState.completionSent = false
					worldState.resultSent = false
					worldState.tournamentReward = nil
					worldState.resetCards()
				}
				if frame.ID == 72 {
					if exitReq, decErr := protocol.DecodeSettlementExit(plaintext); decErr == nil {
						worldState.partySettlementExitSync(exitReq, pending, plan)
					}
				}
				if frame.ID == 42 || frame.ID == 132 {
					worldState.selectingDungeon = false
				}
				if pending == nil && worldState.activeDungeon == nil && !worldState.selectingDungeon && (frame.ID == 42 || frame.ID == 132 || frame.ID == 72) {
					pos := worldState.state.Position
					worldState.delayTownAIArrival(4 * time.Second)
					worldState.setTownAIView(true, pos.Town, pos.Area)
					globalWorldHub().BroadcastAreaEnter(worldState)
					if shopPkt := worldState.townPersonalShopListPacket(); shopPkt != nil {
						globalWorldHub().pushPackets(worldState, []outboundPacket{*shopPkt})
					}
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.ID == 191 && verified {
				r, e := protocol.DecodeStoryPause(plaintext)
				if e != nil || worldState.activeDungeon == nil || worldState.role.ID == 0 {
					event(map[string]any{"kind": "story_pause_refused", "reason": "invalid state or absent owned dungeon"})
					continue
				}
				p, e := protocol.StoryPauseNotice(worldState.role.WireID, r)
				if e != nil {
					continue
				}
				if e = sendPayload(0, 170, p); e != nil {
					return
				}
				if snap, ok := worldState.partySnapshot(); ok {
					selfPkt := []outboundPacket{{Name: "story_pause_peer_sync", Kind: 0, ID: 170, Payload: p}}
					for _, m := range snap.realSessions() {
						if m == worldState {
							continue
						}
						worldState.worldHub().pushPackets(m, selfPkt)
					}
					if r.State == 0 {
						for _, aiActor := range snap.aiIDs() {
							aiNoti, err := protocol.StoryPauseNotice(aiActor, r)
							if err != nil {
								continue
							}
							if e = sendPayload(0, 170, aiNoti); e != nil {
								return
							}
							aiPkt := []outboundPacket{{Name: "story_pause_ai_resume", Kind: 0, ID: 170, Payload: aiNoti}}
							for _, m := range snap.realSessions() {
								if m == worldState {
									continue
								}
								worldState.worldHub().pushPackets(m, aiPkt)
							}
						}
					}
				}
				event(map[string]any{"kind": "story_pause_restored", "character_id": worldState.role.ID, "state": r.State, "story_kind": r.Kind})
				continue
			}
			if worldState != nil && bootstrapped && frame.Type == 1 && frame.ID == protocol.CmdSeriaReturnTown {
				if worldState.activeDungeon != nil {
					event(map[string]any{"kind": "dungeon_world_request_pending", "id": frame.ID, "origin_preserved": true})
					continue
				}
				if !verified {
					event(map[string]any{"kind": "world_rejected", "id": frame.ID, "error": "checksum rejected"})
					continue
				}
				if e := worldState.handleSeriaReturnTown(sendPayload, event); e != nil {
					event(map[string]any{"kind": "world_error", "id": frame.ID, "error": e.Error()})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.Type == 1 && (frame.ID == 10 || frame.ID == 11 || frame.ID == 12 || frame.ID == 13 || frame.ID == 14 || frame.ID == 121 || frame.ID == 166) {
				if worldState.role.ID == 0 {
					continue
				}
				if !verified {
					event(map[string]any{"kind": "party_request_rejected", "id": frame.ID, "reason": "checksum failed"})
					continue
				}
				globalPartyP2P().SetSessionEventSink(worldState, event)
				var out []outboundPacket
				var err error
				switch frame.ID {
				case 10:
					out, err = worldState.handlePeerRequest(plaintext)
				case 11:
					out, err = worldState.handlePeerResponse(plaintext)
				case 12:
					out, err = worldState.handlePartyCreate(plaintext)
				case 13:
					out, err = worldState.handlePartyLeaveOrKick(plaintext)
				case 14:
					out, err = worldState.handlePartyKick(plaintext)
				case 121:
					out, err = worldState.handlePartyPromoteLeader(plaintext)
				case 166:
					out, err = worldState.handlePartyP2PRefresh(plaintext)
				}
				if err != nil {
					event(map[string]any{"kind": "party_request_error", "id": frame.ID, "error": err.Error()})
					continue
				}
				for _, pkt := range out {
					if sendErr := sendPayload(pkt.Kind, pkt.ID, pkt.Payload); sendErr != nil {
						event(map[string]any{"kind": "party_response_error", "id": frame.ID, "error": sendErr.Error()})
						break
					}
					event(map[string]any{"kind": pkt.Name, "character_id": worldState.role.ID, "id": pkt.ID, "bytes": len(pkt.Payload)})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.Type == 1 && isGuildCommand(frame.ID) {
				if worldState.role.ID == 0 {
					continue
				}
				if !verified {
					event(map[string]any{"kind": "guild_request_rejected", "id": frame.ID, "reason": "checksum failed"})
					continue
				}
				out, err := worldState.handleGuildCommand(frame.ID, plaintext)
				if err != nil {
					event(map[string]any{"kind": "guild_request_error", "id": frame.ID, "error": err.Error()})
					continue
				}
				for _, pkt := range out {
					if sendErr := sendPayload(pkt.Kind, pkt.ID, pkt.Payload); sendErr != nil {
						event(map[string]any{"kind": "guild_response_error", "id": frame.ID, "error": sendErr.Error()})
						break
					}
					event(map[string]any{"kind": pkt.Name, "character_id": worldState.role.ID, "id": pkt.ID, "bytes": len(pkt.Payload)})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.Type == 1 && (frame.ID == protocol.CmdChat || frame.ID == protocol.CmdSocialOp || frame.ID == protocol.CmdBlacklistAdd || frame.ID == protocol.CmdBlacklistRemove || frame.ID == protocol.CmdBlacklistList || frame.ID == protocol.CmdMailSend || frame.ID == protocol.CmdFriendAdd || frame.ID == protocol.CmdFriendRemove || (frame.ID == protocol.CmdExplorerClubInfo && (!worldState.isArenaSession() || (len(plaintext) >= 3 && plaintext[2] == 3))) || frame.ID == protocol.CmdClubFriendAdd ||
				frame.ID == protocol.CmdClubFriendRequest || frame.ID == protocol.CmdClubFriendAccept || frame.ID == protocol.CmdClubFriendDelete || frame.ID == protocol.CmdClubFriendRequestRespond || frame.ID == protocol.CmdClubFriendUpdate || frame.ID == protocol.CmdClubFriendAction || frame.ID == protocol.CmdClubFriendWhisper || frame.ID == protocol.CmdClubFriendGroupSave || frame.ID == protocol.CmdClubFriendGroupSync) {
				if worldState.role.ID == 0 {
					continue
				}
				if !verified {
					event(map[string]any{"kind": "social_request_rejected", "id": frame.ID, "reason": "checksum failed"})
					continue
				}
				var out []outboundPacket
				var err error
				switch frame.ID {
				case protocol.CmdChat:
					out, err = worldState.handleChat(plaintext)
				case protocol.CmdSocialOp:
					out, err = worldState.handleSocialOp(plaintext)
				case protocol.CmdBlacklistAdd:
					out, err = worldState.handleBlacklistAdd(plaintext)
				case protocol.CmdBlacklistRemove:
					out, err = worldState.handleBlacklistRemove(plaintext)
				case protocol.CmdBlacklistList:
					out, err = worldState.handleBlacklistList(plaintext)
				case protocol.CmdMailSend:
					out, err = worldState.handleMailSend(plaintext)
				case protocol.CmdFriendAdd:
					out, err = worldState.handleFriendAdd(plaintext)
				case protocol.CmdFriendRemove:
					out, err = worldState.handleFriendRemove(plaintext)
				case protocol.CmdExplorerClubInfo:
					out, err = worldState.handleExplorerClubInfo(plaintext)
				case protocol.CmdClubFriendAdd:
					out, err = worldState.handleClubFriendAdd(plaintext)
				case protocol.CmdClubFriendRequest:
					out, err = worldState.handleClubFriendRequest(plaintext)
				case protocol.CmdClubFriendAccept:
					out, err = worldState.handleClubFriendAccept(plaintext)
				case protocol.CmdClubFriendDelete:
					out, err = worldState.handleClubFriendDelete(plaintext)
				case protocol.CmdClubFriendRequestRespond:
					out, err = worldState.handleClubFriendRequestRespond(plaintext)
				case protocol.CmdClubFriendUpdate:
					out, err = worldState.handleClubFriendUpdate(plaintext)
				case protocol.CmdClubFriendAction:
					out, err = worldState.handleClubFriendAction(plaintext)
				case protocol.CmdClubFriendWhisper:
					out, err = worldState.handleClubFriendWhisper(plaintext)
				case protocol.CmdClubFriendGroupSave:
					out, err = worldState.handleClubFriendGroupSave(plaintext)
				case protocol.CmdClubFriendGroupSync:
					out, err = worldState.handleClubFriendGroupSync(plaintext)
				}
				if err != nil {
					event(map[string]any{"kind": "social_request_error", "id": frame.ID, "error": err.Error()})
					continue
				}
				for _, pkt := range out {
					if sendErr := sendPayload(pkt.Kind, pkt.ID, pkt.Payload); sendErr != nil {
						event(map[string]any{"kind": "social_response_error", "id": frame.ID, "error": sendErr.Error()})
						break
					}
				}
				continue
			}
			if worldState != nil && bootstrapped && (frame.ID == 35 || frame.ID == 36) {
				if worldState.activeDungeon != nil {
					event(map[string]any{"kind": "dungeon_world_request_pending", "id": frame.ID, "origin_preserved": true})
					continue
				}
				if !verified {
					event(map[string]any{"kind": "world_rejected", "id": frame.ID, "error": "checksum rejected"})
					continue
				}
				if e := worldState.handle(frame.ID, plaintext, sendPayload, event); e != nil {
					event(map[string]any{"kind": "world_error", "id": frame.ID, "error": e.Error()})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.Type == 1 && frame.ID == protocol.CmdAuraTeleport {
				if !verified {
					event(map[string]any{"kind": "world_rejected", "id": frame.ID, "error": "checksum rejected"})
					continue
				}
				if worldState.activeDungeon != nil {
					_ = sendPayload(1, protocol.CmdAuraTeleport, protocol.AuraTeleportFailure(4, 0))
					event(map[string]any{"kind": "aura_teleport_refused", "id": frame.ID, "reason": "in dungeon"})
					continue
				}
				if e := worldState.handleAuraTeleport(plaintext, sendPayload, event); e != nil {
					event(map[string]any{"kind": "aura_teleport_error", "id": frame.ID, "error": e.Error()})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.Type == 1 && worldState.role.ID != 0 {
				var arenaFn func() ([]outboundPacket, error)
				switch frame.ID {
				case protocol.CmdMakePvPRoom:
					arenaFn = func() ([]outboundPacket, error) { return worldState.handleMakePvPRoom(plaintext) }
				case protocol.CmdAPCPvPStart:
					arenaFn = func() ([]outboundPacket, error) { return worldState.handleAPCPvPStart(plaintext) }
				case protocol.CmdAPCPvPDie, protocol.CmdAPCPvPTimeOut:
					id := frame.ID
					arenaFn = func() ([]outboundPacket, error) { return worldState.handleAPCPvPEndWithFrame(id, frame.Raw, plaintext) }
				case protocol.CmdArcadeModePvPRoundInfo:
					arenaFn = func() ([]outboundPacket, error) {
						return worldState.handleArcadeRoundInfoWithFrame(frame.Raw, plaintext)
					}
				case protocol.CmdRequestIntegratedMatching:
					arenaFn = func() ([]outboundPacket, error) { return worldState.handleRequestIntegratedMatching(plaintext) }
				case protocol.CmdCancelIntegratedMatching:
					arenaFn = func() ([]outboundPacket, error) { return worldState.handleCancelIntegratedMatching(plaintext) }
				case protocol.CmdPvPChannelInfo:
					arenaFn = func() ([]outboundPacket, error) { return worldState.handlePvPChannelInfo(plaintext) }
				case protocol.CmdIntegrateMatchingUserCnt:
					arenaFn = func() ([]outboundPacket, error) { return worldState.handleIntegrateMatchingUserCount(plaintext) }
				case protocol.CmdIntegrateMatchPvPScore:
					arenaFn = func() ([]outboundPacket, error) { return worldState.handleIntegrateMatchPvPScore(plaintext) }
				case protocol.CmdEnterPvPRoom,
					protocol.CmdSetPvPSeatState,
					protocol.CmdSetPvPReadyState,
					protocol.CmdSetPvPTeamMode,
					protocol.CmdDiePvPCharacter,
					protocol.CmdPvPTimeOut,
					protocol.CmdEndPvPResult,
					protocol.CmdResPvPRank,
					protocol.CmdSetPvPMapIndex,
					protocol.CmdPvPHeartBeat,
					protocol.CmdPvPRequestFight,
					protocol.CmdRequestMatch,
					protocol.CmdCompleteLoadPvP,
					protocol.CmdConnectP2PPvP,
					protocol.CmdFairPvPScore,
					protocol.CmdExpandEquipSlotFlagUpdate,
					protocol.CmdMatchingDungeonExit,
					protocol.CmdColosseumPurchaseTicket,
					protocol.CmdColosseumUpdateReward,
					protocol.CmdIntegrateMatchingDirectComplete,
					protocol.CmdIntegrateMatchingModeChange,
					protocol.CmdPvPDailyWinCount,
					protocol.CmdPvPRoomForSimulation,
					protocol.CmdPvPSeasonReward,
					protocol.CmdCheckPvPPrivateChar,
					protocol.CmdPvPMissionArcadeMode,
					protocol.CmdPvPMissionUserData,
					protocol.CmdSetPvPUserState,
					protocol.CmdArcadePvPDataCopy,
					protocol.CmdPvPSkillTutorialComplete,
					protocol.CmdUsagePvPFatigue,
					protocol.CmdPvPFatigueReward,
					protocol.CmdChangePvPPrivateToNormal:
					id := frame.ID
					arenaFn = func() ([]outboundPacket, error) {
						return worldState.handlePvPSimpleAckWithFrame(id, frame.Raw, plaintext)
					}
				}
				if arenaFn != nil {
					if !verified {
						event(map[string]any{"kind": "arena_rejected", "id": frame.ID, "error": "checksum rejected"})
						continue
					}
					arenaOut, arenaErr := arenaFn()
					if arenaErr != nil {
						event(map[string]any{"kind": "arena_request_error", "id": frame.ID, "error": arenaErr.Error()})
						continue
					}
					for _, pkt := range arenaOut {
						if sendErr := sendPayload(pkt.Kind, pkt.ID, pkt.Payload); sendErr != nil {
							event(map[string]any{"kind": "arena_response_error", "id": frame.ID, "error": sendErr.Error()})
							break
						}
					}
					continue
				}
				if isRaidLobbyCommand(frame.ID) {
					if !verified {
						event(map[string]any{"kind": "raid_rejected", "id": frame.ID, "error": "checksum rejected"})
						continue
					}
					raidOut, raidErr := worldState.handleRaidLobbyCommand(frame.ID, plaintext)
					if raidErr != nil {
						event(map[string]any{"kind": "raid_request_error", "id": frame.ID, "error": raidErr.Error()})
						continue
					}
					for _, pkt := range raidOut {
						if sendErr := sendPayload(pkt.Kind, pkt.ID, pkt.Payload); sendErr != nil {
							event(map[string]any{"kind": "raid_response_error", "id": frame.ID, "error": sendErr.Error()})
							break
						}
					}
					continue
				}
			}
			if questService != nil && bootstrapped && frame.ID == 33 && worldState != nil && verified {
				plan, e := worldState.questInteraction(plaintext)
				if e != nil {
					var qid uint16
					if len(plaintext) >= 4 {
						qid = binary.LittleEndian.Uint16(plaintext[2:4])
					}
					key := questRefusalKey{
						Quest:  qid,
						Town:   worldState.state.Position.Town,
						Area:   worldState.state.Position.Area,
						Reason: e.Error(),
					}
					if total, emit := recordQuestInteractionRefusal(questRefusals, key); emit {
						event(map[string]any{"kind": "quest_interaction_refused", "quest": qid, "town": key.Town, "area": key.Area, "total": total, "reason": key.Reason})
					}
					continue
				}
				for _, p := range plan {
					if e = sendPayload(p.Kind, p.ID, p.Payload); e != nil {
						return
					}
					event(map[string]any{"kind": p.Name, "character_id": worldState.role.ID})
				}
				continue
			}
			if worldState != nil && bootstrapped && frame.Type == 1 && frame.ID == protocol.CmdVideoCommunicator {
				if !verified || worldState.role.ID == 0 {
					event(map[string]any{"kind": "video_communicator_refused", "error": "invalid checksum or no character"})
					if sendPayload(1, protocol.CmdVideoCommunicator, protocol.VideoCommunicatorRefused(4)) != nil {
						return
					}
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				plan, refuseCode, err := worldState.handleVideoCommunicator(ctx, frame.Raw, plaintext, time.Now())
				cancel()
				if err != nil {
					if refuseCode == 0 {
						refuseCode = 4
					}
					event(map[string]any{"kind": "video_communicator_refused", "character_id": worldState.role.ID, "code": refuseCode, "error": err.Error()})
					if sendPayload(1, protocol.CmdVideoCommunicator, protocol.VideoCommunicatorRefused(refuseCode)) != nil {
						return
					}
					continue
				}
				prepared, pe := preparePackets(keys, plan)
				if pe != nil {
					event(map[string]any{"kind": "video_communicator_encode_error", "error": pe.Error()})
					return
				}
				if we := writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "character_id": worldState.role.ID})
				}); we != nil {
					event(map[string]any{"kind": "video_communicator_write_error", "error": we.Error()})
					return
				}
				continue
			}
			if questService != nil && bootstrapped && frame.Type == 1 && (frame.ID == protocol.CmdQuestClearCheck || frame.ID == protocol.CmdQuestClearCheckAlt) {
				if !verified || worldState == nil || worldState.role.ID == 0 {
					event(map[string]any{"kind": "quest_clear_check_refused", "id": frame.ID, "error": "invalid checksum or no character"})
					continue
				}
				if frame.ID == protocol.CmdQuestClearCheckAlt {
					if _, e := protocol.DecodeQuestClearCheckBatch(plaintext); e != nil {
						event(map[string]any{"kind": "quest_clear_check_refused", "id": frame.ID, "error": e.Error()})
						continue
					}
				} else if _, e := protocol.DecodeQuestClearCheck(plaintext); e != nil {
					event(map[string]any{"kind": "quest_clear_check_refused", "id": frame.ID, "error": e.Error()})
					continue
				}
				if e := sendPayload(1, frame.ID, protocol.QuestClearCheckAck(true)); e != nil {
					return
				}
				event(map[string]any{"kind": "quest_clear_check_ack", "id": frame.ID, "character_id": worldState.role.ID})
				continue
			}
			if questService != nil && bootstrapped && frame.Type == 1 && (frame.ID == protocol.CmdQuestClearByButton || frame.ID == protocol.CmdQuestQuickClear || frame.ID == protocol.CmdQuestSkipByButton || frame.ID == protocol.CmdEpisodeQuestClearButton) {
				if !verified || worldState == nil || worldState.role.ID == 0 {
					event(map[string]any{"kind": "quest_clear_button_refused", "id": frame.ID, "error": "invalid checksum or no character"})
					continue
				}
				var targetID uint16
				var includeEpisode bool
				var decErr error
				switch frame.ID {
				case protocol.CmdQuestClearByButton:
					// Full lower-level epic clear (targetID 0).
				case protocol.CmdQuestQuickClear:
					var qid uint32
					qid, decErr = protocol.DecodeQuestQuickClear(plaintext)
					if decErr == nil {
						if qid == 0 || qid > 0xffff {
							decErr = fmt.Errorf("quick clear quest id %d out of range", qid)
						} else {
							targetID = uint16(qid)
						}
					}
					includeEpisode = true
				case protocol.CmdQuestSkipByButton:
					var req protocol.QuestSkipByButtonRequest
					req, decErr = protocol.DecodeQuestSkipByButton(plaintext)
					if decErr == nil {
						if req.QuestID == 0 || req.QuestID > 0xffff {
							decErr = fmt.Errorf("skip quest id %d out of range", req.QuestID)
						} else {
							targetID = uint16(req.QuestID)
						}
					}
					includeEpisode = true
				case protocol.CmdEpisodeQuestClearButton:
					var req protocol.EpisodeQuestClearRequest
					req, decErr = protocol.DecodeEpisodeQuestClearButton(plaintext)
					if decErr == nil {
						if req.QuestID == 0 || req.QuestID > 0xffff {
							decErr = fmt.Errorf("episode clear quest id %d out of range", req.QuestID)
						} else {
							targetID = uint16(req.QuestID)
						}
					}
					includeEpisode = true
				}
				if decErr != nil {
					event(map[string]any{"kind": "quest_clear_button_refused", "id": frame.ID, "character_id": worldState.role.ID, "error": decErr.Error()})
					if frame.ID == protocol.CmdEpisodeQuestClearButton {
						if e := sendPayload(1, frame.ID, protocol.EpisodeQuestClearAck()); e != nil {
							return
						}
					}
					continue
				}
				cleared, plan, e := worldState.clearQuestsByButton(frame.ID, targetID, includeEpisode)
				if e != nil {
					event(map[string]any{"kind": "quest_clear_button_refused", "id": frame.ID, "character_id": worldState.role.ID, "target": targetID, "error": e.Error()})
					if frame.ID == protocol.CmdEpisodeQuestClearButton {
						if e2 := sendPayload(1, frame.ID, protocol.EpisodeQuestClearAck()); e2 != nil {
							return
						}
					}
					continue
				}
				prepared, e := preparePackets(keys, plan)
				if e != nil {
					event(map[string]any{"kind": "quest_clear_button_encode_error", "id": frame.ID, "error": e.Error()})
					return
				}
				if e = writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "character_id": worldState.role.ID, "trigger_cmd": frame.ID, "cleared_count": len(cleared)})
				}); e != nil {
					event(map[string]any{"kind": "quest_clear_button_write_error", "id": frame.ID, "error": e.Error()})
					return
				}
				for _, qid := range cleared {
					delete(acceptedReplies, qid)
				}
				event(map[string]any{"kind": "quest_clear_button_done", "id": frame.ID, "character_id": worldState.role.ID, "target": targetID, "cleared": cleared})
				continue
			}
			if questService != nil && bootstrapped && frame.ID == 34 {
				if !verified || worldState.role.ID == 0 {
					event(map[string]any{"kind": "quest_rejected", "error": "invalid checksum or no character"})
					continue
				}
				r, e := protocol.DecodeQuestSubmit(plaintext)
				if e != nil {
					event(map[string]any{"kind": "quest_rejected", "error": e.Error()})
					continue
				}
				plan, e := worldState.finishQuest(r)
				if e != nil {
					event(map[string]any{"kind": "quest_submit_refused", "character_id": worldState.role.ID, "quest": r.ID, "reason": e.Error()})
					if e = sendPayload(1, 34, protocol.QuestSubmitRefused()); e != nil {
						return
					}
					continue
				}
				prepared, e := preparePackets(keys, plan)
				if e != nil {
					event(map[string]any{"kind": "quest_submit_encode_error", "error": e.Error()})
					return
				}
				if e = writeBatchLocked(prepared, func(p preparedPacket) {
					event(map[string]any{"kind": p.Name, "character_id": worldState.role.ID, "quest": r.ID})
				}); e != nil {
					event(map[string]any{"kind": "quest_submit_write_error", "quest": r.ID, "error": e.Error()})
					return
				}
				if worldState.answeredQuests == nil {
					worldState.answeredQuests = map[uint16]bool{}
				}
				if en := questService.Index().Entries[uint32(r.ID)]; en != nil && en.Repeatable != "" {
					delete(acceptedReplies, r.ID)
					delete(worldState.answeredQuests, r.ID)
				} else {
					worldState.answeredQuests[r.ID] = true
				}
				continue
			}
			if questService != nil && bootstrapped && (frame.ID == 31 || frame.ID == 32) {
				if !verified || worldState.role.ID == 0 {
					event(map[string]any{"kind": "quest_rejected", "error": "invalid checksum or no selected character"})
					continue
				}
				qid, e := protocol.DecodeQuestRequest(frame.ID, plaintext)
				if e != nil {
					event(map[string]any{"kind": "quest_rejected", "error": e.Error()})
					continue
				}
				if isSpacetimeQuest(qid) {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					op := storage.SpacetimeQuestAccept
					if frame.ID == 32 {
						op = storage.SpacetimeQuestAbandon
					}
					plan, err := worldState.handleSpacetimeQuest(ctx, qid, op, time.Now())
					cancel()
					if err != nil {
						event(map[string]any{"kind": "spacetime_quest_refused", "quest": qid, "error": err.Error()})
						continue
					}
					for _, p := range plan {
						if sendPayload(p.Kind, p.ID, p.Payload) != nil {
							return
						}
					}
					continue
				}
				// Re-ACKing an accepted child on a reliable connection repeatedly reopens its tracker.
				if frame.ID == 31 && acceptedReplies[qid] {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				var response []byte
				if frame.ID == 31 {
					var state storage.QuestState
					state, e = questService.Accept(ctx, worldState.role, qid)
					response = protocol.QuestAccepted(qid, state.Progress)
				} else {
					e = characters.Store.AbandonQuest(ctx, developmentAccount, worldState.role.ID, qid)
					response = protocol.QuestAbandoned(qid)
				}
				cancel()
				if e != nil {
					event(map[string]any{"kind": "quest_rejected", "quest": qid, "error": e.Error()})
					if sendPayload(1, frame.ID, protocol.QuestRequestRefused()) != nil {
						return
					}
					continue
				}
				if e = sendPayload(1, frame.ID, response); e != nil {
					return
				}
				if frame.ID == 31 {
					acceptedReplies[qid] = true
				} else {
					delete(acceptedReplies, qid)
					delete(worldState.answeredQuests, qid)
				}
				event(map[string]any{"kind": "quest_saved_and_sent", "character_id": worldState.role.ID, "quest": qid, "operation": frame.ID, "plain_hex": hex.EncodeToString(response), "client_acceptance": "pending"})
				if frame.ID == 31 {
					// A quest is normally accepted while standing at the
					// very NPC it names, so its objective can already be
					// satisfied the moment it is accepted.
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					e = worldState.settleProximityObjectives(ctx, sendPayload, event)
					cancel()
					if e != nil {
						return
					}
				}
				ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
				list, le := worldState.availableQuestPayload(ctx2)
				cancel2()
				if le != nil {
					event(map[string]any{"kind": "available_quests_refresh_error", "error": le.Error()})
				} else if le = sendPayload(0, 21, list); le != nil {
					return
				}
				// Publish the authoritative parent + child after updating the
				// offered list. Reopening the quest book must not be required.
				if qid == 3157 {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					plan, te := worldState.activeTracker(ctx, "mirkwood_tracker_refresh")
					cancel()
					if te != nil {
						event(map[string]any{"kind": "mirkwood_tracker_error", "error": te.Error()})
						continue
					}
					for _, p := range plan {
						if sendPayload(p.Kind, p.ID, p.Payload) != nil {
							return
						}
						event(map[string]any{"kind": p.Name, "character_id": selectedCharacterID, "quest": qid, "plain_hex": hex.EncodeToString(p.Payload)})
					}
				}

				continue
			}
			if characters != nil && bootstrapped && frame.ID == 4 && selectProbe != nil {
				if !verified {
					event(map[string]any{"kind": "select_rejected", "error": "checksum or cipher rejected"})
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				beforeSelect := gm.beforeSelect()
				role, e := characters.Select(ctx, developmentAccount, plaintext)
				cancel()
				if e != nil {
					event(map[string]any{"kind": "select_rejected", "error": e.Error()})
					continue
				}
				if *townAuctionPilot && pilotRole != role.ID {
					if selectedCharacterID != 0 {
						event(map[string]any{"kind": "select_rejected", "error": "leave the current role before selecting another"})
						return
					}
					if _, busy := townAuctionRoleWriters.LoadOrStore(role.ID, struct{}{}); busy {
						event(map[string]any{"kind": "select_rejected", "error": "pilot role already selected on another connection"})
						return
					}
					releasePilotRole()
					pilotRole = role.ID
				}
				clear(acceptedReplies)
				profile := *selectProbe
				ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
				profile.TutorialCompleted, e = characters.Store.TutorialFlags(ctx, developmentAccount, role.ID)
				cancel()
				if e != nil {
					event(map[string]any{"kind": "tutorial_restore_error", "error": e.Error()})
					continue
				}
				event(map[string]any{"kind": "tutorial_flags_restored", "character_id": role.ID, "completed": profile.TutorialCompleted})
				profile.CreatedTime = uint32(role.CreatedAt.Unix())
				// Cera is an account balance the client reads from this
				// response. Without this it stayed at the configured zero,
				// so an operator top-up could never be seen in game.
				ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
				cera, entryMileage, ce := characters.Store.AccountBalances(ctx, developmentAccount)
				cancel()
				if ce != nil {
					event(map[string]any{"kind": "cera_restore_error", "error": ce.Error()})
					continue
				}
				if cera > 0xffffffff {
					cera = 0xffffffff
				}
				profile.Cash = uint32(cera)
				premiums, pe := characters.Store.NeoPremiumSeconds(developmentAccount)
				if pe != nil {
					event(map[string]any{"kind": "premium_restore_error", "reason": pe.Error()})
					continue
				}
				profile.Premium = nil
				for _, v := range premiums {
					profile.Premium = append(profile.Premium, protocol.US224Premium{Kind: v.Kind, Seconds: v.Seconds})
				}

				event(map[string]any{"kind": "cera_restored", "account": developmentAccount, "cera": profile.Cash})
				// This loopback probe has one development account. A shared
				// multiplayer world will allocate its own unique actor IDs.
				profile.ActorServerID = role.WireID
				var fatiguePayload []byte
				var fatigueExpressPayload []byte
				if fatigueService != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					fp, err := fatigueService.State(ctx, developmentAccount, role.ID, time.Now())
					cancel()
					if err != nil {
						event(map[string]any{"kind": "fatigue_restore_error", "error": err.Error()})
						continue
					}
					profile.Fatigue = [3]uint16{fp.Used, fp.Limit, fp.UsedMax}
					fatiguePayload, err = protocol.Fatigue(fp.Used, fp.Limit, fp.UsedMax)
					if err != nil {
						event(map[string]any{"kind": "fatigue_restore_error", "error": err.Error()})
						continue
					}
					fatigueExpressPayload = protocol.FatigueExpressStatus(fp.Express, 100)
					event(map[string]any{"kind": "fatigue_restored", "character_id": role.ID, "state": fp})
				}
				if questService != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					if role.ConfigVersion == questService.Catalog.Source.Checksum {
						if _, refreshErr := questService.RefreshLedger(ctx, role); refreshErr != nil {
							event(map[string]any{"kind": "quest_restore_ledger_error", "error": refreshErr.Error(), "character_id": role.ID})
						}
					}
					profile.ActiveQuests, e = questService.Active(ctx, role)
					if e == nil && worldState != nil && worldState.spacetime != nil {
						if q, _, err := worldState.readSpacetimeQuestParts(ctx, role, time.Now()); err == nil {
							profile.ActiveQuests = appendSpacetimeActive(profile.ActiveQuests, q)
						}
					}
					cancel()
					if e != nil {
						// A character saved against an older archive must not be
						// shown under the new source's quests, and a restore gap
						// must not block town entry. Record the gap and enter with
						// an empty active list; no legacy state is rewritten.
						event(map[string]any{"kind": "quest_restore_rejected", "error": e.Error(), "character_id": role.ID})
						profile.ActiveQuests = nil
						e = nil
					}
				}
				var basic []byte
				var addition []byte
				var statProbe []byte
				var statResend []byte
				var vaultPayload []byte
				var vault2Payload []byte
				var accountVaultPayload []byte
				if vaultService != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					vaultPayload, vault2Payload, accountVaultPayload, e = vaultService.BootstrapAll(ctx, role)
					cancel()
					if e != nil {
						event(map[string]any{"kind": "vault_entry_rejected", "error": e.Error()})
						continue
					}
				}
				var areaPayload []byte
				if *townProbeFile != "" {
					var state character.State
					if e = json.Unmarshal(role.State, &state); e != nil || !townCatalog.Allows(state.Level, townPolicy.X, townPolicy.Y) {
						event(map[string]any{"kind": "town_entry_rejected", "error": "character level or spawn policy incompatible with source area"})
						continue
					}
					areaPayload, e = protocol.AreaUsers(townCatalog.TownID, townCatalog.AreaID, []protocol.AreaUser{{ActorServerID: role.WireID, X: townPolicy.X, Y: townPolicy.Y, Flags: townPolicy.Flags}})
					if e != nil {
						event(map[string]any{"kind": "town_entry_error", "error": e.Error()})
						continue
					}
				}
				if worldState != nil {
					worldState.role.ID = role.ID
					worldState.role.WireID = role.WireID
					role.WireID = globalWorldHub().Register(worldState)
				}
				if *entryBasicProbe {
					if unlockedRole, slot, remaining, unlocked, uerr := characters.ApplySkillStyleLicense(context.Background(), role); uerr != nil {
						event(map[string]any{"kind": "skill_style_license_error", "character_id": role.ID, "reason": uerr.Error()})
					} else if unlocked {
						unlockedRole.WireID = role.WireID
						role = unlockedRole
						event(map[string]any{"kind": "skill_style_unlocked", "character_id": role.ID, "slot": slot, "remaining": remaining})
					}
					if questService != nil {
						if reconciled, changed, rerr := questService.ReconcileCompletedRewards(context.Background(), role); rerr != nil {
							event(map[string]any{"kind": "quest_awakening_reconcile_error", "character_id": role.ID, "reason": rerr.Error()})
						} else if changed {
							reconciled.WireID = role.WireID
							role = reconciled
							event(map[string]any{"kind": "quest_awakening_reconciled", "character_id": role.ID})
						}
					}
					basic, e = characters.EntryBasicProbe(role, channelCtx)
					if e != nil {
						event(map[string]any{"kind": "entry_basic_error", "error": e.Error()})
						continue
					}
				}
				if *entryAdditionProbe && *entryAdditionMarker {
					// Semantic recovery: the US100 build reads a different
					// mode-1 entry than the 2.38 layout; markers plus a
					// frida read trace map the fields.
					addition, e = protocol.UserInfoAdditionMarkerUS100(role.WireID, 0x1122334455667788)
					if e != nil {
						event(map[string]any{"kind": "entry_addition_error", "error": e.Error()})
						continue
					}
				} else if *entryNoneLong > 0 {
					addition, e = protocol.UserInfoAdditionNoneLongUS100(role.WireID, *entryNoneLong)
					if e != nil {
						event(map[string]any{"kind": "entry_addition_error", "error": e.Error()})
						addition = nil
					}
				} else if *entryNone {
					addition = protocol.UserInfoAdditionNoneAppearanceUS100(role.WireID)
				} else if *entryLong > 0 {
					addition, e = protocol.UserInfoAdditionLongUS100(role.WireID, *entryLong)
					if e != nil {
						event(map[string]any{"kind": "entry_addition_error", "error": e.Error()})
						addition = nil
					}
				} else if *entryRamp {
					// Entry-phase probe: the block's semantics cannot be
					// tested mid-session because the client settles stats
					// only while it creates the actor.
					addition = protocol.UserInfoAdditionRampUS100(role.WireID)
				} else if *entryStub {
					// Legacy comparison mode omits local character attributes.
					addition = protocol.UserInfoAdditionStubUS100()
				} else if *entryAdditionProbe {
					// A probe payload must never block town entry: report the
					// error and continue with the rest of the sequence, the
					// same policy the quest/inventory gaps already use.
					switch {
					case *entryAppearanceProbe:
						// Historical flag: the appearance-filled block is
						// now the default, so this sends the zero variant.
						addition, e = characters.EntryAdditionZeroBlockUS100(role)
					case *entryAdditionHP:
						if *entryAdditionFlag13 {
							addition, e = characters.EntryAdditionHPFlag13US100(role)
						} else {
							addition, e = characters.EntryAdditionHPMaxUS100(role)
						}
					case *entryAdditionStats:
						addition, e = characters.EntryAdditionStatsUS100(role)
					default:
						addition, e = characters.EntryAdditionUS100(role)
					}
					if e != nil {
						event(map[string]any{"kind": "entry_addition_error", "error": e.Error()})
						addition = protocol.UserInfoAdditionStubUS100()
					}
				}
				// The stat probe and the mode report sit AFTER the addition
				// chain, not inside it: the chain picks the first matching
				// branch (the marker payload wins over the plain probe), so
				// anything nested in a later branch never runs. That is how
				// the mode-6 packet stopped being sent on marker runs.
				if *entryStatProbe {
					statProbe, e = characters.EntryStatProbeUS100(role)
					if e != nil {
						event(map[string]any{"kind": "entry_stat_error", "error": e.Error()})
						statProbe = nil
					}
				}
				if *entryStatMarker {
					// Distinctive values in the four u32 slots the mode-6 pair
					// consumer reads, so a probe can tell whether the client
					// consumed OUR structure or its own. Small and clean on
					// purpose: the HUD is the readout, and 777/888 cannot be
					// confused with the mode-1 block's hp_max×10 values
					// (1800/1400 by default), so one run names the channel.
					statProbe, e = protocol.UserInfoStatProbeUS100(role.WireID, statMarkerHP, statMarkerMP)
					if e != nil {
						event(map[string]any{"kind": "entry_stat_error", "error": e.Error()})
						statProbe = nil
					}
					// The end-of-sequence resend carries marker+1 so the pair
					// setters see changed values and run the consumption
					// chain again — the re-settle that the entry ordering
					// (settle fires inside mode-0, before any mode-1 apply)
					// can never provide on its own.
					statResend, e = protocol.UserInfoStatProbeUS100(role.WireID, statMarkerHP+1, statMarkerMP+1)
					if e != nil {
						event(map[string]any{"kind": "entry_stat_error", "error": e.Error()})
						statResend = nil
					}
				}
				addition = protocol.WithUserInfoContext(addition, channelCtx)
				statProbe = protocol.WithUserInfoContext(statProbe, channelCtx)
				statResend = protocol.WithUserInfoContext(statResend, channelCtx)
				// Which entry payloads were actually resolved. The flags overlap
				// (stub wins over probe, probe is required for marker), so
				// without this line a run can look like a marker run while
				// sending the stub.
				event(map[string]any{"kind": "entry_addition_mode",
					"probe": *entryAdditionProbe, "marker": *entryAdditionMarker,
					"stub": *entryStub, "ramp": *entryRamp, "long": *entryLong,
					"none": *entryNone, "none_long": *entryNoneLong,
					"stat_probe": *entryStatProbe, "stat_marker": *entryStatMarker,
					"stat_hp": statMarkerHP, "stat_mp": statMarkerMP,
					"addition_hp":    *entryAdditionHP,
					"addition_stats": *entryAdditionStats,
					"addition_bytes": len(addition), "stat_bytes": len(statProbe)})
				if worldState != nil {
					e = worldState.enter(role, storage.WorldPosition{Town: townCatalog.TownID, Area: townCatalog.AreaID, X: townPolicy.X, Y: townPolicy.Y})
					if e != nil {
						globalWorldHub().Unregister(worldState)
						event(map[string]any{"kind": "world_entry_error", "error": e.Error()})
						continue
					}
					areaPayload, e = worldState.areaPayload()
					if e != nil {
						event(map[string]any{"kind": "world_entry_error", "error": e.Error()})
						continue
					}
				}
				payload, e := protocol.SelectProbeSuccess(profile)
				if e != nil {
					event(map[string]any{"kind": "entry_prepare_error", "error": e.Error()})
					continue
				}
				var userArea []byte
				if worldState != nil && len(areaPayload) > 0 {
					userArea, e = worldState.userAreaPayload()
					if e != nil {
						event(map[string]any{"kind": "entry_prepare_error", "error": e.Error()})
						continue
					}
				}
				plan := entryPayloads{Select: payload, Basic: basic, Addition: addition, Stat: statProbe, StatResend: statResend, Vault: vaultPayload, Vault2: vault2Payload, AccountVault: accountVaultPayload, UserArea: userArea, Area: areaPayload, Fatigue: fatiguePayload, FatigueExpress: fatigueExpressPayload, AccountOptions: accountOptionsPayload}
				var entryAccountMats map[uint32]uint32
				if characters != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					migratedRole, accountMats, matErr := inventory.MigrateBagCubes(ctx, characters.Store, role)
					cancel()
					if matErr != nil {
						event(map[string]any{"kind": "entry_account_materials_error", "error": matErr.Error(), "character_id": role.ID})
					} else {
						role = migratedRole
						if worldState != nil {
							worldState.role = role
						}
						entryAccountMats = accountMats
						// Always send NOTI 1140 reset (mode=0) on character entry, even
						// when empty, so client EpicPieceManager clears stale counts across
						// character or account switches.
						epicPieces := filterEpicPieceMaterials(accountMats)
						if matPayload, encErr := protocol.US224AccountMaterialsFromMap(true, epicPieces); encErr != nil {
							event(map[string]any{"kind": "entry_account_materials_error", "error": encErr.Error(), "character_id": role.ID})
						} else {
							plan.AccountMaterials = matPayload
						}
					}
				}
				if wearService != nil {
					plan.Worn, e = inventory.WornPayload(role.State)
					if e == nil {
						plan.WornUpdate, e = inventory.WornSpaceUpdate(role.State)
					}
					if e == nil {
						plan.Avatars, e = inventory.AvatarPayload(role.State)
					}
					if e == nil {
						plan.CreatureInfo, e = inventory.CreatureInfoPayload(role.State)
					}
					if e == nil {
						plan.Creatures, e = inventory.CreaturePayload(role.State)
					}
					if e == nil {
						plan.Insignias, e = inventory.InsigniaPayload(role.State)
					}
					if e == nil {
						plan.Talismans, e = inventory.TalismanPayload(role.State)
					}
					if e != nil {
						event(map[string]any{"kind": "entry_worn_error", "error": e.Error()})
						continue
					}
				}
				var entryRedeemedCharSlots bool
				var entryCharSlotTotal int
				if lootService != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					role = lootService.ConsolidateMaterialStacksOnEntry(ctx, role)
					if characters != nil {
						if rSaved, newTotal, redeemed, rErr := redeemStuckCharacterSlotKits(ctx, characters, developmentAccount, role); rErr != nil {
							event(map[string]any{"kind": "entry_charslot_redeem_error", "error": rErr.Error(), "character_id": role.ID})
						} else if redeemed {
							role = rSaved
							entryRedeemedCharSlots = true
							entryCharSlotTotal = newTotal
							event(map[string]any{"kind": "entry_charslot_redeemed", "character_id": role.ID, "total_slots": newTotal})
						}
						if uSaved, uCount, uErr := unwrapStuckCeraBoostersOnEntry(ctx, characters, lootService.Boosters, developmentAccount, role); uErr != nil {
							event(map[string]any{"kind": "entry_cerabooster_unwrap_error", "error": uErr.Error(), "character_id": role.ID})
						} else if uCount > 0 {
							role = uSaved
							event(map[string]any{"kind": "entry_ceraboosters_unwrapped", "character_id": role.ID, "count": uCount})
						}
					}
					cancel()
					if worldState != nil {
						worldState.role = role
					}
					plan.Inventory, e = lootService.BootstrapWithAccountMaterials(role, entryAccountMats)
					if e != nil {
						// Same policy as quest/world migration gaps: a bag saved
						// under an older archive is not reinterpreted, the
						// character enters with the restore omitted, and the
						// gap is recorded.
						event(map[string]any{"kind": "entry_inventory_error", "error": e.Error(), "character_id": role.ID})
						plan.Inventory = nil
						e = nil
					}
				}
				var entryCompletedQuests []uint32
				if progressionService != nil {
					plan.Experience, e = character.ExperiencePayload(role)
					if e != nil {
						event(map[string]any{"kind": "entry_experience_error", "error": e.Error()})
						continue
					}
					if questService != nil {
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						ids, qe := questService.Completed(ctx, role)
						baseCompletedCount := len(ids)
						var spacetimeOffer []uint32
						if qe == nil && worldState != nil && worldState.spacetime != nil {
							if q, offer, err := worldState.readSpacetimeQuestParts(ctx, role, time.Now()); err == nil {
								ids, spacetimeOffer = appendSpacetimeDone(ids, q), offer
							}
						}
						if qe == nil && worldState != nil {
							ids = worldState.appendPixelIntroQuestDone(ids, time.Now())
						}
						if qe == nil {
							ids = appendVirtualCompletedQuestIDs(role, ids)
							entryCompletedQuests = append([]uint32(nil), ids...)
							plan.CompletedQuests, qe = protocol.CompletedQuests(ids)
							if worldState != nil {
								worldState.lastSyncedCompletedQuests = baseCompletedCount
								worldState.lastSyncedCompletedInit = true
							}
						}
						if qe == nil {
							available, ae := questService.Available(ctx, role)
							if ae != nil {
								qe = ae
							} else {
								plan.AvailableQuests, qe = protocol.AvailableQuests(plan.Experience[0], append(available, spacetimeOffer...))
							}
						}
						cancel()
						if qe != nil {
							// Same policy as the active-quest restore above: an
							// older archive's quest history stays out of this
							// entry instead of blocking it. The completed and
							// available lists both go empty.
							event(map[string]any{"kind": "entry_completed_quests_error", "error": qe.Error(), "character_id": role.ID})
							plan.CompletedQuests, plan.AvailableQuests = nil, nil
							entryCompletedQuests = nil
						}
					}
				}
				var entryTitleBookSkin []byte
				if titleBookCatalog != nil {
					tbSpaces, tbQuests, tbSkin, tbErr := prepareTitleBookEntry(characters.Store, titleBookCatalog, characters.Equipment, developmentAccount, role, entryCompletedQuests, entryAccountMats)
					if tbErr != nil {
						event(map[string]any{"kind": "entry_titlebook_error", "error": tbErr.Error(), "character_id": role.ID})
					} else {
						plan.TitleBookSpaces = tbSpaces
						plan.TitleBookQuests = tbQuests
						entryTitleBookSkin = tbSkin
					}
				}
				if expertJobCatalog != nil {
					plan.ExpertJobInfo = prepareExpertJobEntry(expertJobCatalog, characters, developmentAccount, role)
				}
				if monsterCollectionCatalog != nil {
					mcInfo, mcRewards, mcErr := prepareMonsterCollectionEntry(characters.Store, monsterCollectionCatalog, developmentAccount)
					if mcErr != nil {
						event(map[string]any{"kind": "entry_monster_collection_error", "error": mcErr.Error(), "character_id": role.ID})
					} else {
						plan.MonsterCollectionInfo = mcInfo
						plan.MonsterCollectionGroupRewards = mcRewards
					}
				}
				if len(addition) > 0 {
					plan.Skills, e = characters.EntrySkills(role)
					if e != nil {
						// Skill state saved under an older archive is not
						// reinterpreted; entry proceeds without the restore and
						// the gap is recorded.
						event(map[string]any{"kind": "entry_skills_error", "error": e.Error(), "character_id": role.ID})
						plan.Skills = nil
						e = nil
					} else if len(plan.Skills) > 0 && role.Profession == character.DarkKnightProfession {
						if combos, cerr := characters.EntryDarkKnightCombos(role, true); cerr != nil {
							event(map[string]any{"kind": "entry_dark_knight_combos_error", "error": cerr.Error(), "character_id": role.ID})
						} else {
							plan.DarkKnightCombos = combos
						}
					}
				}
				if len(areaPayload) > 0 {
					plan.AuctionState = protocol.AuctionHallState(protocol.AuctionHallOpenSilent)
				}
				if len(addition) > 0 && len(areaPayload) > 0 {
					plan.Complete = protocol.EnterGameworldComplete()
				}
				if options, readErr := generalOptionsOnEntry(characters.Store, developmentAccount); readErr != nil {
					event(map[string]any{"kind": "general_options_read_error", "error": readErr.Error()})
				} else {
					plan.GeneralOptions = options
				}
				if charOpts, readErr := loadCharacterOptions(characters.Store, developmentAccount, role.ID); readErr != nil {
					event(map[string]any{"kind": "character_options_read_error", "character_id": role.ID, "error": readErr.Error()})
				} else {
					plan.CharacterOptions = charOpts
				}
				if seenBody, seenErr := seenCinematicsOnEntry(characters.Store, developmentAccount); seenErr != nil {
					event(map[string]any{"kind": "seen_cinematics_read_error", "error": seenErr.Error()})
				} else {
					plan.SeenCinematics = seenBody
				}
				if digestBody, digestErr := storyDigestLevelOnEntry(characters.Store, developmentAccount, role.ID, characterLevelFromState(role.State)); digestErr != nil {
					event(map[string]any{"kind": "story_digest_level_read_error", "error": digestErr.Error()})
				} else {
					plan.StoryDigestLevel = digestBody
				}
				if guideBody, guideErr := guideFlagsOnEntry(characters.Store, role.ID); guideErr != nil {
					event(map[string]any{"kind": "guide_flags_read_error", "character_id": role.ID, "error": guideErr.Error()})
				} else {
					plan.GuideFlags = guideBody
				}
				nowEntry := time.Now()
				plan.TimeSync = protocol.UserInfoTimeSyncUS100(uint32(nowEntry.Unix()))
				var entryEvents events.Policy
				if worldState != nil {
					entryEvents = worldState.eventPolicy()
				} else {
					entryEvents = events.LoadBestEffort(eventsPath)
				}
				if eventsBody, evErr := buildActiveEventsPayload(entryEvents, nowEntry, worldState.halloweenCalendarActive(entryEvents, nowEntry), worldState.spacetimeAdvertised(entryEvents, nowEntry), worldState.wisdomAdvertised(nowEntry), worldState.pixelTrialAdvertised(nowEntry), worldState.lotusPreviewAdvertised(entryEvents, nowEntry)); evErr != nil {
					event(map[string]any{"kind": "active_events_encode_error", "error": evErr.Error()})
				} else {
					plan.Events = eventsBody
					if worldState != nil {
						worldState.lastSyncedEvents = string(eventsBody)
					}
				}
				if danjiBody, djErr := danjiStatusOnEntry(characters.Store, developmentAccount); djErr != nil {
					event(map[string]any{"kind": "danji_status_read_error", "error": djErr.Error()})
				} else {
					plan.DanjiStatus = danjiBody
				}
				if characters != nil && characters.Store != nil {
					if migrated, _, merr := characters.Store.MigrateCharacterSpace2A(context.Background(), developmentAccount, role.ID, extractLegacySpace2A); merr == nil && migrated.ID != 0 {
						migrated.WireID = role.WireID
						role = migrated
					}
				}
				var acctSpace2A map[uint32]uint32
				if characters != nil && characters.Store != nil {
					acctSpace2A, _ = characters.Store.AccountSpace2A(developmentAccount)
				}
				if djInv, djErr := danjiSpaceRestorePayloadWithAccount(role.State, acctSpace2A); djErr != nil {
					event(map[string]any{"kind": "danji_inventory_read_error", "error": djErr.Error()})
				} else {
					plan.DanjiInventory = djInv
				}
				if locksBody, lockErr := itemLocksOnEntryWithVaults(context.Background(), role, vaultService); lockErr != nil {
					event(map[string]any{"kind": "item_locks_read_error", "error": lockErr.Error()})
				} else {
					plan.ItemLocks = locksBody
				}
				role, plan.BuffEnhancement = buffEnhancementRestoreOnEntry(context.Background(), characters.Store, vaultService, role)
				packets := plan.packets()
				if worldState != nil {
					var peerInfos []outboundPacket
					peerInfos = append(peerInfos, worldState.realPeerUserInfoPackets()...)
					if aiInfos, aiErr := worldState.townAIUserInfoPackets(); aiErr == nil && len(aiInfos) > 0 {
						peerInfos = append(peerInfos, aiInfos...)
					}
					if len(peerInfos) > 0 {
						spliced := make([]outboundPacket, 0, len(packets)+len(peerInfos))
						inserted := false
						for _, pkt := range packets {
							if !inserted && pkt.Kind == 0 && pkt.ID == 24 {
								spliced = append(spliced, peerInfos...)
								inserted = true
							}
							spliced = append(spliced, pkt)
						}
						if !inserted {
							spliced = append(spliced, peerInfos...)
						}
						packets = spliced
					}
				}
				if entryBag, berr := inventory.ReadBag(role.State); berr == nil && entryBag.ExpandedAvatarSlots > 0 {
					packets = append(packets, outboundPacket{"avatar_inventory_expanded_restored", 0, 66, protocol.AvatarInventoryExpandNoti(entryBag.AvatarNotiExpandedSlots())})
				}
				if characters != nil {
					if expandedSlots, expErr := characters.Store.AccountExpandedCharacterSlots(developmentAccount); expErr == nil && (expandedSlots > 0 || entryRedeemedCharSlots) {
						totalSlots := entryCharSlotTotal
						if totalSlots == 0 {
							totalSlots, _ = characters.AccountMaxCharacters(developmentAccount)
						}
						if totalSlots > 0 {
							packets = append(packets, outboundPacket{"character_slots_expanded_restored", 0, 66, protocol.CharacterSlotExpandNoti(byte(totalSlots))})
						}
					}
				}
				var entryBoosters *catalog.BoosterCatalog
				if lootService != nil {
					entryBoosters = lootService.Boosters
				}
				packets = append(packets, skinStoragePacketsOnEntry(characters.Store, entryBoosters, developmentAccount, role.ID)...)
				if pkt, err := epicWishListPacket("epic_wish_list_restored", role.State); err == nil {
					packets = append(packets, pkt)
				}
				if len(entryTitleBookSkin) > 0 {
					packets = append(packets, outboundPacket{"titlebook_skin_restored", 1, protocol.CmdTitleBookSkin, entryTitleBookSkin})
				}
				packets = append(packets, adventurePacketsOnEntryWithContext(characters.Store, developmentAccount, role.WireID, byte(serverID), characters.Equipment, time.Now())...)
				// Re-apply character status after NOTI 1331 so Explorer Club level stat bonuses take effect on town entry.
				packets = append(packets, statusRecalcPacket("adventure_entry_status_recalculated"))
				if worldState != nil {
					packets = append(packets, worldState.guildEntryPackets()...)
					packets = append(packets, worldState.socialEntryPackets(context.Background())...)
				}
				if characters != nil && characters.Store != nil {
					packets = append(packets, npcFavorPacketsOnEntry(characters.Store, developmentAccount, role.ID, time.Now())...)
				}
				if worldState != nil && worldState.isDMarketSession() {
					packets = append(packets, worldState.dmarketEntryPackets()...)
				}
				if worldState != nil && worldState.isArenaSession() {
					packets = append(packets, worldState.arenaEntryPackets()...)
				} else if worldState != nil {
					packets = append(packets, worldState.townPvPRecordPacket())
				}
				if body, ke := basicKeysOnEntry(characters.Store, developmentAccount); ke != nil {
					event(map[string]any{"kind": "basic_keys_read_error", "error": ke.Error()})
				} else if body != nil {
					packets = append(packets, outboundPacket{"basic_keys_restored", 0, 440, body})
				}

				if len(profile.ActiveQuests) > 0 {
					if body, err := protocol.QuestTriggers(profile.ActiveQuests); err == nil {
						packets = append(packets, outboundPacket{"active_quest_objectives_restored", 0, 291, body})
					}
					if questService != nil && questService.HasReadyNonFinalSequentialSubQuest(profile.ActiveQuests) {
						if body561, err := protocol.QuestTriggerUpdate(profile.ActiveQuests); err == nil {
							packets = append(packets, outboundPacket{"active_quest_subquest_auto_submit", 0, protocol.NotiQuestTriggerUpdate, body561})
						}
					}
				}
				var goals targetList
				if ok, err := characters.Store.Database().Get(targetEquipmentTable, characterOptionKey(developmentAccount, role.ID), &goals); err != nil {
					event(map[string]any{"kind": "guide_target_read_error", "character_id": role.ID, "error": err.Error()})
				} else if ok {
					packets = append(packets, outboundPacket{"guide_targets_restored", 0, 2304, goals.payload()})
				}
				var entryDailyMileage uint32
				if worldState != nil {
					worldState.lastSyncedCera = cera
					worldState.lastSyncedMileage = entryMileage
					worldState.lastSyncedPremium = make(map[byte]uint64, len(premiums))
					for _, v := range premiums {
						worldState.lastSyncedPremium[v.Kind] = v.Seconds
					}
					worldState.lastSyncedPremiumInit = true
					ctxDM, cancelDM := context.WithTimeout(context.Background(), 5*time.Second)
					entryDailyMileage = worldState.dailyMileage(ctxDM, time.Now())
					cancelDM()
				}
				packets = append(packets, outboundPacket{
					"account_mileage_restored",
					0,
					protocol.NotiMileageRestore,
					protocol.MileageRestore(clampU32(entryMileage), entryDailyMileage),
				})
				if worldState != nil && (eventsPath != "" || wisdom != nil) {
					nowEv := time.Now()
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					autoPkts := worldState.onActivityLogin(ctx)
					cancel()
					if len(autoPkts) > 0 {
						packets = append(packets, autoPkts...)
					}
					if evInit := worldState.interactiveEventInitPackets(events.LoadBestEffort(eventsPath), nowEv); len(evInit) > 0 {
						packets = append(packets, evInit...)
					}
				}
				if worldState != nil && !worldState.isArenaSession() && !worldState.isDMarketSession() {
					if dnlInit := worldState.dnlInitPackets(); len(dnlInit) > 0 {
						packets = append(packets, dnlInit...)
					}
				}
				if savedStamina, hasStamina := readCharacterStamina(role.State); hasStamina {
					packets = append(packets, outboundPacket{
						"stamina_restored",
						0,
						protocol.NotiStaminaSync,
						protocol.StaminaSync(savedStamina),
					})
				}
				if worldState != nil {
					ctxMail, cancelMail := context.WithTimeout(context.Background(), 3*time.Second)
					if mailPkts := worldState.mailEntryNotifyPackets(ctxMail, nowEntry); len(mailPkts) > 0 {
						packets = append(packets, mailPkts...)
					}
					cancelMail()
				}
				prepared, e := preparePackets(keys, packets)
				if e != nil {
					event(map[string]any{"kind": "entry_encode_error", "character_id": role.ID, "error": e.Error(), "frames_sent": 0})
					continue
				}
				event(map[string]any{"kind": "entry_preflight_passed", "character_id": role.ID, "frame_count": len(prepared)})
				e = writeBatchLocked(prepared, func(p preparedPacket) {
					entry := map[string]any{"kind": p.Name, "character_id": role.ID, "actor_server_id": role.WireID, "type": p.Kind, "id": p.ID, "plain_bytes": len(p.Payload), "client_acceptance": "pending"}
					// Layout recovery replays these payloads through
					// -inject-watch, which needs the exact bytes.
					if p.ID == 2 || p.ID == 4 || p.ID == 19 || p.ID == 23 || p.ID == 24 || p.ID == 36 {
						entry["plain_hex"] = hex.EncodeToString(p.Payload)
					}
					if p.ID == 4 {
						entry["name"] = role.Name
					}
					if p.ID == 23 || p.ID == 24 {
						if worldState != nil {
							entry["position"] = worldState.state.Position
						} else {
							entry["town_id"], entry["area_id"] = townCatalog.TownID, townCatalog.AreaID
						}
					}
					if p.ID == 13 || p.ID == 36 {
						entry["plain_hex"] = hex.EncodeToString(p.Payload)
					}
					event(entry)
				})
				if e != nil {
					event(map[string]any{"kind": "entry_write_error", "character_id": role.ID, "error": e.Error()})
					return
				}
				selectedCharacterID = role.ID
				if notice != nil {
					gm.bind(notice, role.ID, beforeSelect)
				}
				selectedBasic, selectedAddition = basic, addition
				if worldState != nil {
					worldState.cachedBasic = basic
					worldState.cachedAddition = addition
					globalWorldHub().BroadcastAreaEnter(worldState)
					if shopPkt := worldState.townPersonalShopListPacket(); shopPkt != nil {
						globalWorldHub().pushPackets(worldState, []outboundPacket{*shopPkt})
					}
				}
				if pluginHost != nil {
					pluginHost.OnCharacterEnter(publishSnap())
				}
				continue
			}
			if characters != nil && bootstrapped && selectedCharacterID == 0 && selectAck[frame.ID] > 0 {
				// Commands the client sends while it is still on the character
				// select screen and this server never answered. The reference
				// session answers every command it receives there (SEASON /
				// MERCENARY / HIDDEN all return "Result : Ok"), so an unanswered
				// command is a candidate for a stalled select screen.
				size := selectAck[frame.ID]
				if size < 1 {
					size = 1
				}
				payload := append([]byte{1}, make([]byte, size-1)...)
				if e := sendPayload(1, frame.ID, payload); e != nil {
					return
				}
				event(map[string]any{"kind": "select_ack_sent", "id": frame.ID, "bytes": size, "verified": verified})
				continue
			}
			if characters != nil && bootstrapped && frame.ID == 637 {
				if verified && len(plaintext) == 0 && selectedCharacterID == 0 {
					// 145250040 reads the count of pending delayed deletions.
					// Local archival is immediate, so no pending timer rows.
					// The reference build received eight bytes for
					// CHARAC_VIEW_HIDDEN_CHARAC_INFO ("(Size : 8) Result : Ok").
					if e := sendPayload(1, 637, append([]byte{1}, make([]byte, 7)...)); e != nil {
						return
					}
					if worldState != nil {
						for _, pkt := range worldState.characterSelectAdventurePackets(time.Now()) {
							if e := sendPayload(pkt.Kind, pkt.ID, pkt.Payload); e != nil {
								return
							}
							event(map[string]any{
								"kind":         pkt.Name,
								"id":           pkt.ID,
								"character_id": selectedCharacterID,
								"plain_bytes":  len(pkt.Payload),
							})
						}
					}
				}
				continue
			}
			if characters != nil && bootstrapped && (frame.ID == 433 || frame.ID == 848) {
				if !verified {
					event(map[string]any{"kind": "roster_followup_rejected", "id": frame.ID, "error": "checksum or cipher rejected"})
					continue
				}
				var payload []byte
				var e error
				if frame.ID == 433 {
					payload, e = protocol.EmptyMercenaryInfo(plaintext)
				} else {
					payload, e = protocol.ProbeRosterCounters(plaintext)
				}
				if e != nil {
					event(map[string]any{"kind": "roster_followup_rejected", "id": frame.ID, "error": e.Error()})
					continue
				}
				encrypted, e := wire.EncryptPayload(keys, frame.ID, payload)
				if e != nil {
					event(map[string]any{"kind": "roster_followup_error", "error": e.Error()})
					return
				}
				response, e := wire.ServerFrame(1, frame.ID, encrypted)
				if e != nil {
					return
				}
				if e = writeRawLocked(response); e != nil {
					return
				}
				// Log every reply shape: the KR client's request ids differ from the
				// US reference, so "wrong reply size" is a prime suspect for the
				// disabled select screen.
				event(map[string]any{"kind": "roster_followup_response", "id": frame.ID,
					"bytes": len(response), "payload": len(payload), "hex": hex.EncodeToString(payload)})
				continue
			}
			if characters != nil && bootstrapped && (frame.ID == 5 || frame.ID == 6 || frame.ID == 684 || frame.ID == 8) {
				if !verified {
					event(map[string]any{"kind": "character_rejected", "id": frame.ID, "error": "request checksum or cipher unsupported"})
					return
				}
				var userInfoMode byte
				var userInfoUID uint16
				if frame.ID == 8 {
					uid, mode, e := protocol.DecodeUserInfoRequest(plaintext)
					if e != nil {
						event(map[string]any{"kind": "userinfo_rejected", "error": e.Error()})
						continue
					}
					userInfoMode = mode
					userInfoUID = uid
					nameHistoryOK := mode == 5 && worldState != nil && worldState.role.ID == selectedCharacterID && selectedCharacterID != 0 && (uid == worldState.role.WireID || uid == 0xffff)
					extraInspectOK := mode == 3 && worldState != nil && worldState.role.ID == selectedCharacterID && selectedCharacterID != 0
					var aiInspectTarget *townAIPlayer
					var realInspectTarget *worldSession
					if worldState != nil && worldState.role.ID == selectedCharacterID && selectedCharacterID != 0 && (mode == 0 || mode == 1 || mode == 3) {
						if ai, ok := worldState.lookupTownAI(uid); ok && ai != nil {
							aiInspectTarget = ai
						} else if peerSess := globalWorldHub().LookupByActor(uid); peerSess != nil && peerSess != worldState {
							realInspectTarget = peerSess
						}
					}
					aiInspectOK := aiInspectTarget != nil || realInspectTarget != nil
					if !((mode == 2 && uid == 0xffff) || (mode == 0 && uid == 0xffff && len(selectedBasic) > 0) || (mode == 1 && uid == 0xffff && len(selectedAddition) > 0) || nameHistoryOK || extraInspectOK || aiInspectOK) {
						event(map[string]any{"kind": "userinfo_mode_pending", "mode": mode, "uid": uid, "selected_character_id": selectedCharacterID})
						continue
					}
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				var payload []byte
				var preUserInfoPackets []outboundPacket
				created := false
				var err error
				kind, id := byte(1), frame.ID
				switch frame.ID {
				case 6:
					var req protocol.DeleteCharacterRequest
					var deletedID int64
					req, err = protocol.DecodeDeleteCharacter(plaintext)
					if err == nil && selectedCharacterID != 0 {
						err = fmt.Errorf("delete requires character selection screen")
					}
					if err == nil {
						deletedID, err = characters.Store.DeleteCharacter(ctx, developmentAccount, req.Slot, req.Name)
					}
					if err == nil {
						cleanupAdventureOnCharacterDelete(ctx, characters.Store, developmentAccount, deletedID, req.Name, time.Now())
						created = true // refresh complete roster after the native removal callback
						payload = protocol.DeleteCharacterSuccess(req.Slot)
						event(map[string]any{"kind": "character_archived", "character_id": deletedID, "slot": req.Slot, "name": req.Name})
						if worldState != nil {
							for _, pkt := range worldState.characterSelectAdventurePackets(time.Now()) {
								_ = sendPayload(pkt.Kind, pkt.ID, pkt.Payload)
							}
						}
					}
				case 684:
					payload, err = characters.CheckName(ctx, plaintext)
				case 5:
					var role storage.Character
					role, err = characters.Create(ctx, developmentAccount, plaintext)
					if err == nil {
						var slot uint16
						slot, err = characters.RosterSlot(ctx, developmentAccount, role.ID)
						if err == nil {
							created = true
							payload = protocol.CreateSuccess(slot, role.Name)
							// Only a character created from here on owes a
							// starting route; every earlier character was
							// backfilled as already finished.
							owed := "not tracked"
							if tutorialRoutes != nil {
								if e := characters.Store.StartBirth(ctx, developmentAccount, role.ID); e != nil {
									owed = "record failed: " + e.Error()
								} else {
									owed = "pending"
								}
							}
							event(map[string]any{"kind": "character_committed", "id": role.WireID, "slot": slot, "name": role.Name, "profession": role.Profession, "config_version": role.ConfigVersion, "starting_route": owed})
							if worldState != nil {
								for _, pkt := range worldState.characterSelectAdventurePackets(time.Now()) {
									_ = sendPayload(pkt.Kind, pkt.ID, pkt.Payload)
								}
							}
						}
					}
				case 8:
					kind, id = 0, 2
					// The reply shape is a development knob: the US reference
					// answers NOTI 0/ID2 (its "entry character packet"), but the
					// KR build may expect the character list under another
					// kind/id, including as the command's own response.
					if *userInfoReply != "" {
						var rk, rid int
						if _, serr := fmt.Sscanf(*userInfoReply, "%d:%d", &rk, &rid); serr == nil {
							kind, id = uint8(rk), uint16(rid)
						}
					}
					if *rosterDelay > 0 {
						// The roster normally arrives about three seconds after
						// connecting, while the select screen only appears much
						// later; delaying the reply tests whether the UI builds
						// its list only from a roster it is already waiting for.
						time.Sleep(time.Duration(*rosterDelay) * time.Second)
					}
					if *noRoster {
						// Development knob: leave the GET_USERINFO reply out so a
						// roster injected under another id can be examined alone.
						cancel()
						event(map[string]any{"kind": "roster_suppressed", "id": frame.ID})
						continue
					}
					if userInfoMode == 0 {
						payload = selectedBasic
						if worldState != nil && worldState.role.ID == selectedCharacterID {
							if peerSess := globalWorldHub().LookupByActor(userInfoUID); peerSess != nil && peerSess != worldState {
								if bp, ok := peerSess.realUserBasicPacket(); ok {
									payload = bp.Payload
								}
							} else if ai, ok := worldState.lookupTownAI(userInfoUID); ok && ai != nil {
								payload, err = worldState.aiState().townAI.BasicPacket(ai, channelCtx)
							} else {
								payload, err = characters.EntryBasicProbeWithDisguise(worldState.role, channelCtx, worldState.disguiseType, worldState.disguiseIndex)
							}
						}
					} else if userInfoMode == 1 {
						payload = selectedAddition
						if worldState != nil && worldState.role.ID == selectedCharacterID {
							if peerSess := globalWorldHub().LookupByActor(userInfoUID); peerSess != nil && peerSess != worldState {
								if ap, ok := peerSess.realUserAdditionPacket(); ok {
									payload = ap.Payload
								}
							} else if ai, ok := worldState.lookupTownAI(userInfoUID); ok && ai != nil {
								var pkt outboundPacket
								pkt, err = worldState.aiState().townAI.AdditionPacket(ai, channelCtx)
								if err == nil {
									payload = pkt.Payload
								}
							} else if *rosterV224 && *entryAdditionProbe && *entryAdditionStats {
								payload, err = characters.EntryAdditionStatsUS100(worldState.role)
							} else {
								payload, err = characters.EntryAddition(worldState.role)
							}
						}
					} else if userInfoMode == 3 {
						// NOTI 2 mode 3 (0x14380a470) is the only handler that populates both channelID (+0x38)
						// and serverID (+0x39) in 0x143803050 and opens Character Info window 0x164.
						// For Town AI, send Mode 0 (BasicPacket) first so CUser always exists in 0x149788d80
						// with a valid job (0..15) before 0x143801350 / 0x14380a723 runs; for unknown UIDs,
						// reply with an empty mode-3 list (count 0).
						payload = []byte{3, 0, 0}
						if worldState != nil && worldState.role.ID == selectedCharacterID {
							preUserInfoPackets, payload, err = worldState.inspectMode3Packets(userInfoUID, channelCtx)
						}
					} else if userInfoMode == 5 && worldState != nil && worldState.role.ID == selectedCharacterID {
						roleForHistory := worldState.role
						if userInfoUID != 0 && userInfoUID != 0xffff {
							roleForHistory.WireID = userInfoUID
						}
						payload, err = nameHistoryPayload(roleForHistory, channelCtx[0], time.Now())
					} else {
						payload, err = characters.ListWithFatigue(ctx, developmentAccount, fatigueService, time.Now())
					}
					if err == nil {
						payload = protocol.WithUserInfoContext(payload, channelCtx)
					}
				}
				cancel()
				if err != nil {
					event(map[string]any{"kind": "character_rejected", "id": frame.ID, "error": err.Error()})
					// Both native creation/name handlers explicitly handle code 2
					// and restore input state. Never drop a valid connection for
					// a business refusal; other code meanings remain unverified.
					kind, id = 1, frame.ID
					payload = protocol.Refusal(2)
				}
				if err == nil && len(preUserInfoPackets) > 0 {
					netPlan := make([]network.OutboundPacket, len(preUserInfoPackets))
					for i, p := range preUserInfoPackets {
						netPlan[i] = network.OutboundPacket{
							Name:    p.Name,
							Kind:    p.Kind,
							ID:      p.ID,
							Payload: p.Payload,
						}
					}
					if e := netSess.SendBatch(netPlan, func(p network.PreparedPacket) {
						event(map[string]any{"kind": p.Name, "id": p.ID, "character_id": selectedCharacterID})
					}); e != nil {
						event(map[string]any{"kind": "userinfo_pre_sync_failed", "error": e.Error()})
						return
					}
				}
				ciphertext, err := wire.EncryptPayload(keys, id, payload)
				if err != nil {
					event(map[string]any{"kind": "character_error", "error": err.Error()})
					return
				}
				response, err := wire.ServerFrame(kind, id, ciphertext)
				if err != nil {
					return
				}
				if err = writeRawLocked(response); err != nil {
					return
				}
				event(map[string]any{"kind": "character_response", "id": id, "bytes": len(response), "payload": len(payload), "roster_pad": protocol.RosterRowPad, "hex": hex.EncodeToString(response)})
				if frame.ID == 8 && userInfoMode == 2 && kind == 0 && worldState != nil {
					if passPkts := worldState.characterSelectPassPackets(time.Now()); len(passPkts) > 0 {
						netPlan := make([]network.OutboundPacket, len(passPkts))
						for i, p := range passPkts {
							netPlan[i] = network.OutboundPacket{
								Name:    p.Name,
								Kind:    p.Kind,
								ID:      p.ID,
								Payload: p.Payload,
							}
						}
						if e := netSess.SendBatch(netPlan, func(p network.PreparedPacket) {
							event(map[string]any{"kind": p.Name, "id": p.ID, "character_id": selectedCharacterID})
						}); e != nil {
							event(map[string]any{"kind": "character_select_pass_sync_failed", "error": e.Error()})
							return
						}
					}
				}
				// Development knob: re-send the same reply inside the SAME
				// connection. The client parses a repeated roster into the
				// buffers it already holds (the parse allocates nothing), which
				// is what makes its writer catchable with a page watch.
				if *rosterRepeat > 0 {
					go func(resp []byte, rid uint16) {
						for i := 0; i < *rosterRepeat; i++ {
							time.Sleep(time.Duration(*rosterRepeatDelayMS) * time.Millisecond)
							if werr := writeRawLocked(resp); werr != nil {
								return
							}
							event(map[string]any{"kind": "roster_repeat", "n": i + 1, "id": rid, "bytes": len(resp)})
						}
					}(response, id)
				}
				if created {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					list, e := characters.ListWithFatigue(ctx, developmentAccount, fatigueService, time.Now())
					cancel()
					if e != nil {
						event(map[string]any{"kind": "character_list_error", "error": e.Error()})
						continue
					}
					list = protocol.WithUserInfoContext(list, channelCtx)
					encrypted, e := wire.EncryptPayload(keys, 2, list)
					if e != nil {
						return
					}
					notification, e := wire.ServerFrame(0, 2, encrypted)
					if e != nil {
						return
					}
					if e = writeRawLocked(notification); e != nil {
						return
					}
					event(map[string]any{"kind": "character_list_after_mutation", "request": frame.ID, "id": 2, "bytes": len(notification)})
				}
				continue
			}
			if response, ok := responses[frame.ID]; ok && !usingDynamicKeys {
				if err := writeRawLocked(response); err != nil {
					event(map[string]any{"kind": "write_error", "error": err.Error()})
					return
				}
				event(map[string]any{"kind": "server_response", "peer": peer, "id": frame.ID, "hex": hex.EncodeToString(response)})
				if frame.ID == dnfpb.CmdLogin {
					bootstrapped = true
					bootstrappedAtomic.Store(true)
					if worldState != nil && len(response) >= wire.ServerHeaderSize+8 {
						if ckeys, cerr := wire.CipherKeys(keys); cerr == nil {
							if plain, derr := wire.DecryptPayload(ckeys, dnfpb.CmdLogin, response[wire.ServerHeaderSize:]); derr == nil && len(plain) >= 8 {
								worldState.setLoginCipherKey(binary.LittleEndian.Uint32(plain[4:8]))
							}
						}
					}
				}
			} else if frame.Type == wire.PacketKindCmd && handshakeRouter.HasRoute(wire.PacketKindCmd, frame.ID) {
				pkt := network.Packet{
					Kind:      frame.Type,
					ID:        frame.ID,
					Raw:       frame.Raw,
					Payload:   plaintext,
					Decrypted: len(plaintext) > 0 || verified,
					Verified:  verified,
				}
				if _, err := handshakeRouter.Dispatch(netSess, pkt); err != nil {
					netMetrics.DispatchErrors.Add(1)
					event(map[string]any{"kind": "write_error", "error": err.Error()})
					return
				}
				event(map[string]any{"kind": "server_response", "peer": peer, "id": frame.ID, "dynamic": true})
				if frame.ID == dnfpb.CmdLogin {
					bootstrapped = true
					bootstrappedAtomic.Store(true)
					if worldState != nil {
						if k, ok := netSess.LoginCipherKey(); ok {
							worldState.setLoginCipherKey(k)
						}
					}
				}
			}
		}
	}
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	var shuttingDown atomic.Bool
	go func() {
		<-sigCh
		shuttingDown.Store(true)
		cancelSub()
		for _, cl := range listeners {
			if cl.listener != nil {
				_ = cl.listener.Close()
			}
		}
	}()

	var wg sync.WaitGroup
	for _, cl := range listeners {
		cl := cl
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				c, err := cl.listener.Accept()
				if err != nil {
					if !shuttingDown.Load() {
						log.Print("accept error on channel ", cl.id, ": ", err)
					}
					return
				}
				go serveConn(c, cl.serverID, cl.id, cl.chType, cl.name, cl.banner)
			}
		}()
	}
	wg.Wait()
}
