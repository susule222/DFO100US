package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

type wisdomPreviewProfile struct {
	Kind                string                        `json:"kind"`
	ClientReceipt       string                        `json:"client_receipt"`
	SourceBundle        string                        `json:"source_bundle"`
	ExchangeEvidence    string                        `json:"exchange_evidence"`
	TicketEvidence      string                        `json:"ticket_evidence"`
	EntryEvidence       string                        `json:"historical_entry_evidence,omitempty"`
	ArcadeProof         string                        `json:"wisdom_terminal_arcade_proof,omitempty"`
	QuestMailProof      string                        `json:"wisdom_quest_mail_proof,omitempty"`
	Window              events.SummerAttendancePolicy `json:"window"`
	SliversPerBreak     uint32                        `json:"slivers_per_break"`
	ClientFiles         map[string]string             `json:"combined_client_files,omitempty"`
	PixelOpenProof      string                        `json:"pixel_open_proof,omitempty"`
	PixelEncounterProof string                        `json:"pixel_encounter_proof,omitempty"`
	PixelMaterialProof  string                        `json:"pixel_material_proof,omitempty"`
	PixelFatiguePotion  string                        `json:"pixel_fatigue_potion_proof,omitempty"`
	PixelMissionMail    string                        `json:"pixel_mission_mail_proof,omitempty"`
	WelcomeMiningProof  string                        `json:"welcome_mining_proof,omitempty"`
	WelcomeMiningMail   string                        `json:"welcome_mining_mail_proof,omitempty"`
}

var legacyClientDirOverride string
var legacyLiveModeOverride bool

func openLegacyClientAsset(receiptPath, rel string) (*os.File, error) {
	primary := filepath.Join(filepath.Dir(receiptPath), filepath.FromSlash(rel))
	f, err := os.Open(primary)
	if err == nil || legacyClientDirOverride == "" {
		return f, err
	}
	return os.Open(filepath.Join(legacyClientDirOverride, filepath.FromSlash(rel)))
}

func wisdomPreviewFingerprint(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("not a Wisdom preview regular artifact")
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func verifyNeopleNPKChecksum(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var hdr [20]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return err
	}
	if !bytes.Equal(hdr[:16], []byte("NeoplePack_Bill\x00")) {
		return fmt.Errorf("invalid NPK magic: %s", path)
	}
	cnt := binary.LittleEndian.Uint32(hdr[16:20])
	if cnt == 0 || cnt > 100000 {
		return fmt.Errorf("invalid NPK entry count %d: %s", cnt, path)
	}
	idxEnd := 20 + int(cnt)*264
	buf := make([]byte, idxEnd+32)
	copy(buf[:20], hdr[:])
	if _, err := io.ReadFull(f, buf[20:]); err != nil {
		return err
	}
	firstOff := binary.LittleEndian.Uint32(buf[20:24])
	if int(firstOff)-idxEnd != 32 {
		return fmt.Errorf("NPK missing 32-byte checksum block (gap=%d): %s", int(firstOff)-idxEnd, path)
	}
	sum := sha256.Sum256(buf[:(idxEnd/17)*17])
	if !bytes.Equal(buf[idxEnd:idxEnd+32], sum[:]) {
		return fmt.Errorf("NPK checksum mismatch: %s", path)
	}
	return nil
}

func verifyLiveScriptPVF(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() < 10*1024*1024 {
		return fmt.Errorf("invalid live Script.pvf size %d: %s", info.Size(), path)
	}
	return nil
}

func verifyLiveDstrDat(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() < 64*1024 || info.Size() > 64*1024*1024 {
		return fmt.Errorf("invalid live dstr.dat size %d: %s", info.Size(), path)
	}
	return nil
}

func verifyLegacyReceiptScriptPVF(receiptPath, wantSHA string, liveMode bool) error {
	f, err := openLegacyClientAsset(receiptPath, "Script.pvf")
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 2<<30 {
		return fmt.Errorf("invalid candidate Script.pvf size")
	}
	if liveMode && info.Size() >= 10*1024*1024 {
		return nil
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, info.Size()+1))
	if err != nil || n != info.Size() || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), wantSHA) {
		return fmt.Errorf("candidate Script.pvf hash mismatch")
	}
	return nil
}

func loadWisdomPreview(profile string) (*wisdomRuntime, error) {
	return loadWisdomPreviewWithOptions(profile, "", false)
}

func loadWisdomPreviewWithClientDir(profile, clientDir string) (*wisdomRuntime, error) {
	return loadWisdomPreviewWithOptions(profile, clientDir, false)
}

func loadWisdomPreviewWithOptions(profile, clientDir string, liveMode bool) (*wisdomRuntime, error) {
	read := func(path string, dest any) error {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if len(b) > 64*1024*1024 {
			return fmt.Errorf("Wisdom preview data exceeds its format limit")
		}
		return json.Unmarshal(b, dest)
	}
	var setup wisdomPreviewProfile
	if err := read(profile, &setup); err != nil {
		return nil, err
	}
	start, err := time.Parse(time.RFC3339, setup.Window.StartsAt)
	if err != nil || setup.Kind != "us100-wisdom-isolated-v1" || setup.SliversPerBreak == 0 || setup.SliversPerBreak > 100 {
		return nil, fmt.Errorf("invalid explicit Wisdom preview scope, window or payout")
	}
	from, until, active := setup.Window.ActiveWindow(start)
	if !active || until.Sub(from) > 31*24*time.Hour {
		return nil, fmt.Errorf("invalid Wisdom preview window")
	}
	resolve := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(filepath.Dir(profile), p)
	}
	var data struct {
		Source pvf.ArchiveSnapshot
		Rules  catalog.LegacyWisdomRules `json:"wisdom_simulator"`
	}
	if err = read(filepath.Join(resolve(setup.SourceBundle), "source-rules.json"), &data); err != nil {
		return nil, err
	}
	source, err := hex.DecodeString(data.Source.Checksum)
	if err != nil || len(source) != 32 || len(data.Rules.Items) != 170 || len(data.Rules.Channels) != 4 ||
		data.Rules.EnemyHP != 900 || data.Rules.MoveMS != 4000 || data.Rules.AttackMS != 1000 ||
		data.Rules.PickMS != 2000 || data.Rules.Economy.StoneTemplate != catalog.WisdomStoneTemplate {
		return nil, fmt.Errorf("invalid Wisdom simulator source or mechanics")
	}
	var receipt struct {
		Installed bool
		SHA       string                `json:"candidate_sha256"`
		Summer    *summerPreviewReceipt `json:"summer_attendance_period"`
		Pass      struct {
			Path string `json:"pack"`
			SHA  string `json:"pack_sha256"`
		} `json:"pass_mission_repairs"`
		Room struct {
			Event, NPC, Shop uint32
			Position         [2]uint16
			ChangedEntries   []string `json:"changed_entries"`
			Predecessor      string   `json:"predecessor_sha256"`
			OriginalNPC      bool     `json:"original_npc_preserved"`
		} `json:"wisdom_room"`
		HUD struct {
			Entry     string `json:"entry"`
			SHA       string `json:"sha256"`
			Button    uint16 `json:"button"`
			Event     uint16 `json:"event"`
			Popup     string `json:"popup"`
			Icons     []int  `json:"icon_frames"`
			Preserved bool   `json:"existing_hud_rows_preserved"`
			Lotus     uint16 `json:"lotus_button"`
			LotusIcon []int  `json:"lotus_icon_frames"`
		} `json:"pixel_native_hud"`
	}
	receiptPath := resolve(setup.ClientReceipt)
	if err = read(receiptPath, &receipt); err != nil {
		return nil, err
	}
	const pack = "ImagePacks2/sprite_interface2_ui_aradpass_us100_legacy516_mission_row.NPK"
	if receipt.Installed || receipt.Pass.Path != pack || !receipt.Room.OriginalNPC || receipt.Room.Event != protocol.EventIDWisdomSimulator ||
		receipt.Room.NPC != catalog.WisdomExchangeNPC || receipt.Room.Shop != catalog.WisdomExchangeShop ||
		receipt.Room.Position != [2]uint16{632, 330} || !slices.Equal(receipt.Room.ChangedEntries,
		[]string{"map/common/(r)gate_seria.map", "string/npc.uv.str", "string/stackable.uv.str"}) {
		return nil, fmt.Errorf("Wisdom preview requires the paired, uninstalled client room and 44/45 kit")
	}
	resolveClientPath := func(rel string) (string, error) {
		primary := filepath.Join(filepath.Dir(receiptPath), filepath.FromSlash(rel))
		if _, err := os.Stat(primary); err == nil {
			return primary, nil
		}
		if clientDir != "" {
			fallback := filepath.Join(clientDir, filepath.FromSlash(rel))
			if _, err := os.Stat(fallback); err == nil {
				return fallback, nil
			}
		}
		return "", fmt.Errorf("missing client asset %s", rel)
	}
	verifyClientAsset := func(rel, want string, allowValidLiveNPK bool) error {
		assetPath, err := resolveClientPath(rel)
		if err != nil {
			return err
		}
		got, err := wisdomPreviewFingerprint(assetPath)
		if err == nil && got == want {
			return nil
		}
		if liveMode && allowValidLiveNPK {
			if cerr := verifyNeopleNPKChecksum(assetPath); cerr == nil {
				return nil
			}
		}
		if liveMode && rel == "Script.pvf" {
			if cerr := verifyLiveScriptPVF(assetPath); cerr == nil {
				return nil
			}
		}
		if liveMode && rel == "dstr.dat" {
			if cerr := verifyLiveDstrDat(assetPath); cerr == nil {
				return nil
			}
		}
		return fmt.Errorf("fingerprint mismatch: %s", rel)
	}
	if err := verifyClientAsset("Script.pvf", receipt.SHA, false); err != nil {
		return nil, fmt.Errorf("Wisdom paired client %v", err)
	}
	if err := verifyClientAsset(pack, receipt.Pass.SHA, true); err != nil {
		return nil, fmt.Errorf("Wisdom paired client %v", err)
	}
	if len(setup.ClientFiles) != 0 {
		const summer = "ImagePacks2/sprite_interface2_event_210722_summer.NPK"
		if len(setup.ClientFiles) != 4 || setup.ClientFiles["Script.pvf"] != receipt.SHA || setup.ClientFiles[pack] != receipt.Pass.SHA {
			return nil, fmt.Errorf("invalid combined Wisdom client manifest")
		}
		for _, p := range []string{"dstr.dat", summer} {
			want := setup.ClientFiles[p]
			if len(want) != 64 || verifyClientAsset(p, want, p == summer) != nil {
				return nil, fmt.Errorf("combined Wisdom client fingerprint mismatch: %s", p)
			}
		}
	}
	var shop struct {
		Source string
		Client string `json:"client_sha256"`
		Shop   catalog.ScriptRecord
		Items  map[uint32]catalog.ScriptRecord
	}
	if err = read(resolve(setup.ExchangeEvidence), &shop); err != nil {
		return nil, err
	}
	if len(receipt.Room.Predecessor) != 64 || shop.Source != data.Source.Checksum || shop.Client != receipt.Room.Predecessor {
		return nil, fmt.Errorf("Wisdom source and client exchange receipt are not paired")
	}
	offers, err := catalog.ParseWisdomExchange(shop.Shop, shop.Items)
	if err != nil {
		return nil, err
	}
	var tickets struct {
		Client string `json:"client_sha256"`
		Script catalog.ScriptRecord
	}
	if err = read(resolve(setup.TicketEvidence), &tickets); err != nil || tickets.Client != receipt.SHA ||
		tickets.Script.SHA256 != "652e4935bcd8eea081bf14715cfab5a79c8792492b960deb2ea664aaeb15ec87" {
		return nil, fmt.Errorf("Wisdom ticket differs from the staged client: %v", err)
	}
	item, amount, err := catalog.ParseWisdomTickets(tickets.Script, offers)
	if err != nil {
		return nil, err
	}
	// 0x14113C3E0 initializes both unresolved ACK1/NOTI1902 counters
	// at manager +0x9C and +0xA0 together to zero. The preview keeps the
	// native fresh state for these, not a guessed resumed retail value.
	rt := &wisdomRuntime{source: data.Source.Checksum, rules: data.Rules, offers: offers, ticket: item, ticketBoxes: amount, window: setup.Window,
		payout: events.WisdomRunPolicy{SliversPerBreak: setup.SliversPerBreak}, combinedClient: len(setup.ClientFiles) == 4,
		clientReceipt: receiptPath, clientDigest: receipt.SHA}
	if rt.summerWindow, err = loadSummerPreviewWindow(filepath.Dir(receiptPath), receipt.SHA, receipt.Summer); err != nil {
		return nil, err
	}
	if setup.EntryEvidence != "" {
		rt.entry, err = loadWisdomEntryRuntime(resolve(setup.EntryEvidence), data.Source.Checksum)
		if err != nil {
			return nil, err
		}
	}
	if setup.ArcadeProof != "" {
		if !rt.combinedClient || rt.entry == nil {
			return nil, fmt.Errorf("4165 arcade proof requires the paired source entry")
		}
		rt.arcade, err = loadWisdomArcadeProof(resolve(setup.ArcadeProof), receipt.SHA, rt.entry)
		if err != nil {
			return nil, err
		}
	}
	if setup.QuestMailProof != "" {
		if !rt.combinedClient || rt.entry == nil {
			return nil, fmt.Errorf("4165 quest mail requires the isolated combined profile")
		}
		var proof struct {
			Client string               `json:"client_sha256"`
			Source string               `json:"source_sha256"`
			EVT    catalog.ScriptRecord `json:"evt"`
			Stone  catalog.ScriptRecord `json:"stone"`
		}
		if err = read(resolve(setup.QuestMailProof), &proof); err != nil || proof.Client != receipt.SHA || proof.Source != rt.source {
			return nil, fmt.Errorf("4165 quest mail does not match the paired client/source")
		}
		rules, err := catalog.PairWisdomQuestMail(rt.rules, proof.EVT, proof.Stone)
		if err != nil {
			return nil, err
		}
		rt.questMail = &rules
	}
	if setup.PixelOpenProof != "" {
		h := receipt.HUD
		if !rt.combinedClient || rt.entry == nil || h.Entry != "ui/event/informationbuttoninfo.evn" ||
			h.Button != 251 || h.Event != 617 || h.Popup != "legend of bits window" || !h.Preserved ||
			!slices.Equal(h.Icons, []int{826, 827, 828}) || h.Lotus != 253 || !slices.Equal(h.LotusIcon, []int{829, 830, 831}) {
			return nil, fmt.Errorf("617 cold trial requires the combined isolated batch and restored native HUD")
		}
		got, err := wisdomPreviewFingerprint(filepath.Join(filepath.Dir(receiptPath), "native-hud.evn"))
		if err != nil || len(h.SHA) != 64 || got != h.SHA {
			return nil, fmt.Errorf("combined client HUD readback differs")
		}
		rt.pixelOpen, err = loadPixelOpenTrial(resolve(setup.PixelOpenProof), receipt.SHA, rt.source, setup.Window)
		if err != nil {
			return nil, err
		}
	}
	if setup.PixelEncounterProof != "" {
		if !rt.combinedClient || rt.pixelOpen == nil {
			return nil, fmt.Errorf("617 encounter evidence requires the paired cold-trial profile")
		}
		rt.pixelOpen.encounters, err = loadPixelWorldEncounter(resolve(setup.PixelEncounterProof), receipt.SHA, rt.source)
		if err != nil {
			return nil, err
		}
	}
	if setup.PixelMaterialProof != "" {
		if rt.pixelOpen == nil || rt.pixelOpen.encounters == nil {
			return nil, fmt.Errorf("617 material evidence requires the verified encounter profile")
		}
		rt.pixelOpen.material, err = loadPixelWorldMaterial(resolve(setup.PixelMaterialProof), receipt.SHA, rt.source)
		if err != nil {
			return nil, err
		}
	}
	if setup.PixelFatiguePotion != "" {
		if !rt.combinedClient || rt.pixelOpen == nil || rt.pixelOpen.encounters == nil {
			return nil, fmt.Errorf("617 fatigue item proof requires the paired cold trial with encounters")
		}
		var proof struct {
			Client string               `json:"client_sha256"`
			Source string               `json:"source_sha256"`
			Action uint32               `json:"expected_wire_action"`
			Potion catalog.ScriptRecord `json:"potion"`
		}
		if err = read(resolve(setup.PixelFatiguePotion), &proof); err != nil || proof.Client != receipt.SHA || proof.Source != rt.source ||
			proof.Action != protocol.PixelFatiguePotionAction ||
			proof.Potion.SHA256 != "af021be867826902f8195414eecc602de346a1bc3452cd72b122b86a04fdbfab" {
			return nil, fmt.Errorf("617 fatigue item proof does not match the paired client/source")
		}
		if _, _, err = catalog.ParsePixelFatiguePotion(proof.Potion); err != nil {
			return nil, err
		}
		rt.pixelOpen.potion = proof.Potion
	}
	if setup.PixelMissionMail != "" {
		if !rt.combinedClient || rt.pixelOpen == nil || rt.pixelOpen.encounters == nil {
			return nil, fmt.Errorf("617 mission mail requires the paired encounter preview")
		}
		var proof struct {
			Client string                        `json:"client_sha256"`
			Source string                        `json:"source_sha256"`
			Evt    catalog.ScriptRecord          `json:"evt"`
			Reward catalog.ScriptRecord          `json:"reward"`
			Reset  int                           `json:"daily_reset_hour_utc"`
			Window events.SummerAttendancePolicy `json:"candidate_window"`
		}
		if err = read(resolve(setup.PixelMissionMail), &proof); err != nil || proof.Client != receipt.SHA || proof.Source != rt.source ||
			proof.Reset != 9 || proof.Evt.SHA256 != "7b1d3bf838270fe617791c8ba01f8b7936a4aaa631ee4a7a5cc956365326fdd6" {
			return nil, fmt.Errorf("617 mission mail does not match the paired event or reset")
		}
		a, b, active := proof.Window.ActiveWindow(start)
		if !active || !a.Equal(start) || b.Sub(a) != 42*24*time.Hour {
			return nil, fmt.Errorf("617 mission mail requires a distinct six-week candidate clock")
		}
		prize, err := catalog.ParsePixelKillMissionReward(proof.Evt, proof.Reward)
		if err != nil {
			return nil, err
		}
		rt.pixelOpen.missionMail, rt.pixelOpen.window = &prize, proof.Window
	}
	if setup.WelcomeMiningProof != "" {
		if !rt.combinedClient {
			return nil, fmt.Errorf("512 mining proof requires the paired client")
		}
		var proof struct {
			Client          string               `json:"client_sha256"`
			Source          string               `json:"source_sha256"`
			Script          catalog.ScriptRecord `json:"script"`
			SourceTicket    string               `json:"source_ticket_sha256"`
			CandidateTicket string               `json:"candidate_ticket_sha256"`
		}
		if err = read(resolve(setup.WelcomeMiningProof), &proof); err != nil || proof.Client != receipt.SHA || proof.Source != rt.source ||
			proof.SourceTicket != "232bb6211896076e75dea5aa977d5244f927dfbcfd586412336b3999e1bed228" ||
			proof.CandidateTicket != "08d3b074775074b282ad2a66ac8ccac1eac9cf67944711a011066b36749df9de" {
			return nil, fmt.Errorf("512 mining proof does not match the paired client/source")
		}
		rules, err := catalog.ParseWelcomeMiningRules(proof.Script)
		if err != nil {
			return nil, err
		}
		rt.mining = &rules
	}
	if setup.WelcomeMiningMail != "" {
		if rt.mining == nil {
			return nil, fmt.Errorf("512 mining mail requires the paired reward grid")
		}
		var proof struct {
			Client string                          `json:"client_sha256"`
			Source string                          `json:"source_sha256"`
			Title  string                          `json:"title_key"`
			Body   string                          `json:"body_key"`
			Items  map[uint32]catalog.ScriptRecord `json:"items"`
		}
		if err = read(resolve(setup.WelcomeMiningMail), &proof); err != nil || proof.Client != receipt.SHA || proof.Source != rt.source ||
			proof.Title != catalog.WelcomeMiningMailTitle || proof.Body != catalog.WelcomeMiningMailBody {
			return nil, fmt.Errorf("512 mining mail proof does not match the paired client/source")
		}
		items, err := catalog.ParseWelcomeMiningMailItems(proof.Items)
		if err != nil {
			return nil, err
		}
		rt.miningMail = &items
	}
	return rt, nil
}

func validateWisdomPreviewIsolation(listen, existingStorage string, requireAccount bool) error {
	host, rawPort, err := net.SplitHostPort(listen)
	port, conv := strconv.ParseUint(rawPort, 10, 16)
	if err != nil || conv != nil || port < 1024 || host != "127.0.0.1" || existingStorage != "" || requireAccount {
		return fmt.Errorf("Wisdom preview requires an explicit IPv4 loopback port and a new disposable store, not an existing database")
	}
	return nil
}

func wisdomPreviewOptionalLoopback(listeners ...string) bool {
	for _, addr := range listeners {
		if addr == "" {
			continue
		}
		host, port, err := net.SplitHostPort(addr)
		if _, conv := strconv.ParseUint(port, 10, 16); err != nil || conv != nil || host != "127.0.0.1" {
			return false
		}
	}
	return true
}

func newWisdomPreviewStorage() (storage.Config, error) {
	root, err := os.MkdirTemp("", "us100-wisdom-preview-")
	if err != nil {
		return storage.Config{}, err
	}
	return storage.Config{DBPath: filepath.Join(root, "preview.db"), SkipSeed: true}, nil
}
