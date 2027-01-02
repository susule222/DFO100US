package main

import (
	"bytes"
	"dfolan/internal/game/protocol"
	"dfolan/internal/game/wire"
	"fmt"
	"io"
	"time"
)

type outboundPacket struct {
	Name    string
	Kind    byte
	ID      uint16
	Payload []byte
}
type preparedPacket struct {
	outboundPacket
	Raw []byte
}
type entryPayloads struct {
	Select, Basic, Addition, Skills, DarkKnightCombos, Vault, Vault2, AccountVault, UserArea, Area, Fatigue, FatigueExpress, Complete []byte
	Experience, CompletedQuests, Inventory                                                                                            []byte
	DanjiInventory                                                                                                                    []byte
	Avatars                                                                                                                           []byte
	CreatureInfo                                                                                                                      []byte
	Creatures                                                                                                                         []byte
	Insignias                                                                                                                         []byte
	Talismans                                                                                                                         []byte
	AvailableQuests                                                                                                                   []byte
	Worn                                                                                                                              []byte
	BuffEnhancement                                                                                                                   []byte
	TitleBookSpaces                                                                                                                   [protocol.TitleBookTabCount][]byte
	TitleBookQuests                                                                                                                   []byte
	ExpertJobInfo                                                                                                                     []byte
	MonsterCollectionInfo                                                                                                             []byte
	MonsterCollectionGroupRewards                                                                                                     []byte
	ItemLocks                                                                                                                         []byte
	AccountMaterials                                                                                                                  []byte
	GeneralOptions                                                                                                                    []byte
	CharacterOptions                                                                                                                  []byte
	SeenCinematics                                                                                                                    []byte
	StoryDigestLevel                                                                                                                  []byte
	GuideFlags                                                                                                                        []byte
	AccountOptions                                                                                                                    []byte
	TimeSync                                                                                                                          []byte
	Events                                                                                                                            []byte
	DanjiStatus                                                                                                                       []byte
	AuctionState                                                                                                                      []byte
	WornUpdate                                                                                                                        []byte
	Stat                                                                                                                              []byte
	// StatResend is the end-of-sequence mode-6 copy. It must carry DIFFERENT
	// marker values than Stat: the pair setters skip unchanged values, so an
	// identical resend never runs the consumption chain — and that chain is the
	// only known re-settle trigger after the mode-1 flag bits were applied
	// (the entry settlement itself fires during mode-0 processing, before any
	// mode-1 row can be applied). Empty falls back to Stat.
	StatResend []byte
}

func (p entryPayloads) packets() []outboundPacket {
	// Packet order is client-parse order, and two timeline captures
	// (tools/probe_apply_order.py, 2026-09-22) pinned the constraints:
	//
	//   run 1 (basic, stat, addition):  SETTLE flag=0 -> PARSE mode-1 -> F13/F12
	//       consumers ran, but AFTER the only settlement; panel writers never
	//       fired. The settlement is triggered by the mode-6 stat probe's
	//       consumption chain (applier -> pair consumer -> setters -> recompute).
	//   run 2 (addition, stat, basic):  PARSE mode-1 ran first but the F13/F12
	//       consumers NEVER ran — parsed before the actor row (mode 0) the apply
	//       key lookup needs, so the row was silently dropped.
	//
	// So the only order that gets block[13] applied before the settlement is:
	// mode 0 (creates/registers the actor) -> mode 1 (applies, sets the actor's
	// flag bits; settlement takes flag=block[13]>0) -> mode 6 (fills actor+0x7f2
	// AND triggers the settlement that now sees flag=1). The mode-6 resend stays
	// at the end: a copy that arrives after the actor exists also lands its
	// values idempotently (setter skips unchanged).
	return []outboundPacket{
		{"select_parser_response", 1, 4, p.Select},
		{"account_options_restored", 0, 2826, p.AccountOptions},
		// Register CreatureInfo map (0x1497cf930) BEFORE NOTI 2 mode-1 (slot 26)
		// and Space 7/Space 3 restore so CreatureRender (0x14400b150) resolves each
		// creature's instance ID immediately when mode-1 equips slot 26.
		{"creature_info_restored", 0, protocol.NotiCreatureInfo, p.CreatureInfo},
		{"entry_basic_probe_sent", 0, 2, p.Basic},
		{"entry_addition_sent", 0, 2, p.Addition},
		{"entry_stat_probe_sent", 0, 2, p.Stat},
		{"entry_skills_sent", 0, 19, p.Skills},
		{"dark_knight_combos_restored", 0, protocol.NotiDarkKnightComboInfo, p.DarkKnightCombos},
		{"vault_initialized", 0, 13, p.Vault},
		{"vault2_initialized", 0, 13, p.Vault2},
		{"account_vault_initialized", 0, 13, p.AccountVault},
		{"inventory_restored", 0, 13, p.Inventory},
		{"danji_inventory_restored", 0, 13, p.DanjiInventory},
		{"avatar_inventory_restored", 0, 13, p.Avatars},
		{"creature_inventory_restored", 0, 13, p.Creatures},
		{"insignia_inventory_restored", 0, 13, p.Insignias},
		{"talisman_inventory_restored", 0, 13, p.Talismans},
		{"worn_equipment_restored", 0, 13, p.Worn},
		{"buff_enhancement_restored", 0, protocol.NotiBuffEnhancementRestore, p.BuffEnhancement},
		{"titlebook_tab0_restored", 0, 13, p.TitleBookSpaces[0]},
		{"titlebook_tab1_restored", 0, 13, p.TitleBookSpaces[1]},
		{"titlebook_tab2_restored", 0, 13, p.TitleBookSpaces[2]},
		{"titlebook_tab3_restored", 0, 13, p.TitleBookSpaces[3]},
		{"titlebook_tab4_restored", 0, 13, p.TitleBookSpaces[4]},
		{"item_locks_restored", 0, 251, p.ItemLocks},
		{"account_materials_restored", 0, 1140, p.AccountMaterials},
		// Restore the saved scale before the first town scene, not after world entry.
		{"general_options_initialized", 0, 173, p.GeneralOptions},
		// Restore per-character options (NOTI 376) after Basic/Skills and before first town spawn
		// so CharacterOption[98] (Show Aura Effect, 0x14378dc80/0x143783e00) is active on first render.
		{"character_options_restored", 0, 376, p.CharacterOptions},
		// Restore seen-cinematic bitmask (NOTI 1352) so Option 82 ("跳过所有过场动画") takes effect.
		{"seen_cinematics_initialized", 0, 1352, p.SeenCinematics},
		// Restore StoryDigest seen level (NOTI 1370) before NOTI 124 so StoryDigest/MoviePlayer does not replay on every client launch.
		{"story_digest_level_initialized", 0, protocol.NotiStoryDigestLevel, p.StoryDigestLevel},
		// Restore seen guide and in-dungeon skill tutorial banner bitmasks (NOTI 1362)
		// before NOTI 124 so already-viewed banners do not reappear on every dungeon entry.
		{"guide_flags_initialized", 0, protocol.NotiGuideFlags, p.GuideFlags},
		// Sync server clock (CMD 1959) before NOTI 108 so EventCalendar renders
		// today's real date and active event date ranges instead of 1970-01-01.
		// Send NOTI 108 twice on entry: DFO.exe EventListManager::BuildActiveList
		// (0x14383d230) copies eventlistwindow.evt entries in Loop 1 BEFORE Loop 2
		// (0x14383d4d3) sets ShowOnCalendar (+0xe8) = 1 on the source templates;
		// the renderer (0x1438c6f07) skips +0xe8==0 rows, so a single NOTI 108 hides
		// all 14 localized eventlistwindow.evt activities from EventCalendar.
		{"server_time_synced", 1, 1959, p.TimeSync},
		{"active_events_initialized", 0, 108, p.Events},
		{"active_events_calendar_refresh", 0, 108, p.Events},
		{"danji_status_initialized", 0, 2279, p.DanjiStatus},
		{"user_area_sent", 0, 23, p.UserArea},
		{"town_entry_probe_sent", 0, 24, p.Area},
		{"fatigue_sent", 0, 36, p.Fatigue},
		{"fatigue_express_initialized", 0, protocol.NotiFatigueExpress, p.FatigueExpress},
		{"titlebook_quests_restored", 0, protocol.NotiTitleBookQuests, p.TitleBookQuests},
		{"expert_job_info_restored", 0, protocol.NotiExpertJobInfo, p.ExpertJobInfo},
		{"monster_collection_info_restored", 0, protocol.NotiMonsterCollectionInfo, p.MonsterCollectionInfo},
		{"monster_collection_group_rewards_restored", 0, protocol.NotiMonsterCollectionGroupRewardInfo, p.MonsterCollectionGroupRewards},
		{"auction_state_initialized", 0, protocol.NotiAuctionState, p.AuctionState},
		{"completed_quests_restored", 0, 342, p.CompletedQuests},
		{"available_quests_restored", 0, 21, p.AvailableQuests},
		{"enter_gameworld_complete_sent", 0, 124, p.Complete},
		{"entry_experience_restored", 0, 37, p.Experience},
		{"entry_stat_resend_sent", 0, 2, p.statResend()},
		{"entry_status_recalculated", 0, protocol.NotiBasePercentStatusRefresh, p.statusRefresh()},
		{"worn_equipment_visuals_restored", 0, 14, p.WornUpdate},
	}
}

func (p entryPayloads) statResend() []byte {
	if len(p.StatResend) > 0 {
		return p.StatResend
	}
	return p.Stat
}

func (p entryPayloads) statusRefresh() []byte {
	if len(p.Skills) == 0 && len(p.Addition) == 0 {
		return nil
	}
	return protocol.BasePercentStatusRefresh()
}

// Prepare every frame before the first write. In particular, a missing cipher
// must not disconnect an actor after SELECT but before scene/fatigue bootstrap.
func preparePackets(keys []byte, packets []outboundPacket) ([]preparedPacket, error) {
	var prepared []preparedPacket
	for _, p := range packets {
		if len(p.Payload) == 0 {
			continue
		}
		encrypted, err := wire.EncryptPayload(keys, p.ID, p.Payload)
		if err != nil {
			return nil, fmt.Errorf("%s type=%d id=%d encode: %w", p.Name, p.Kind, p.ID, err)
		}
		raw, err := wire.ServerFrame(p.Kind, p.ID, encrypted)
		if err != nil {
			return nil, fmt.Errorf("%s type=%d id=%d frame: %w", p.Name, p.Kind, p.ID, err)
		}
		prepared = append(prepared, preparedPacket{p, raw})
	}
	return prepared, nil
}

func writePackets(w io.Writer, packets []preparedPacket, sent func(preparedPacket)) error {
	// A previous reply may have left an expired socket deadline. Refresh it
	// for every batch, including quest replies after an idle conversation.
	if conn, ok := w.(interface{ SetWriteDeadline(time.Time) error }); ok {
		if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return fmt.Errorf("packet batch deadline: %w", err)
		}
	}
	for _, p := range packets {
		if _, err := io.Copy(w, bytes.NewReader(p.Raw)); err != nil {
			return fmt.Errorf("%s type=%d id=%d write: %w", p.Name, p.Kind, p.ID, err)
		}
		if sent != nil {
			sent(p)
		}
	}
	return nil
}
