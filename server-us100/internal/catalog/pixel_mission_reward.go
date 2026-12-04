package catalog

import (
	"fmt"
	"slices"
)

const (
	PixelKillMissionRewardItem uint32 = 50081934
	pixelKillRewardPath               = "stackable/50081001/50081934.stk"
	pixelKillRewardSHA                = "ee37d9330e844a2d0eb64f6557eacfedb53db41bd3e8259fe89e634084ef524c"
)

// This describes the server-authored objective and attachment. It is not
// evidence of the separate numeric ID needed to route a native CMD680.
type PixelKillMissionReward struct {
	mission PixelKillMission
	item    LootItem
	title   string
	body    string
}

func (s PixelKillMissionReward) Attachment() (item LootItem, goal uint16, title, body string, valid bool) {
	_, goal, ok := s.mission.Objective()
	item = s.item
	item.Script.Cells = slices.Clone(item.Script.Cells)
	return item, goal, s.title, s.body, ok && item.ID == PixelKillMissionRewardItem
}

func ParsePixelKillMissionReward(event, stk ScriptRecord) (PixelKillMissionReward, error) {
	m, err := ParsePixelKillMission(event)
	if err != nil || stk.Path != pixelKillRewardPath || stk.SHA256 != pixelKillRewardSHA {
		return PixelKillMissionReward{}, fmt.Errorf("unverified Pixel kill mission or reward source")
	}
	idx, _, _ := m.Objective()
	rows, err := legacyRows(event.Cells, "limited mission", 11)
	if err != nil {
		return PixelKillMissionReward{}, err
	}
	row := rows[idx]
	const title, body = "event_617_mail_title_02", "event_617_mail_msg_02"
	if row[7].Type != 0 || row[7].Value != int32(PixelKillMissionRewardItem) || row[8].Type != 0 || row[8].Value != 1 ||
		legacyText(row[9]) != title || legacyText(row[10]) != body {
		return PixelKillMissionReward{}, fmt.Errorf("unexpected Pixel kill mission attachment or text keys")
	}
	kind, e1 := miniGameCells(stk.Cells, "stackable type", 2)
	attach, e2 := miniGameCells(stk.Cells, "attach type", 1)
	act, e3 := miniGameCells(stk.Cells, "action type", 2)
	limit, present := lootInt(stk.Cells, "[stack limit]")
	if e1 != nil || e2 != nil || e3 != nil || legacyText(kind[0]) != "[waste]" || kind[1].Type != 0 || kind[1].Value != 0 ||
		legacyText(attach[0]) != "[account]" || legacyText(act[0]) != "[add skin storage]" ||
		act[1].Type != 0 || act[1].Value != 500010085 || !present || limit != 1 {
		return PixelKillMissionReward{}, fmt.Errorf("invalid source Pixel emoticon token")
	}
	stk.Cells = slices.Clone(stk.Cells)
	return PixelKillMissionReward{m, LootItem{
		ID: PixelKillMissionRewardItem, Kind: "stackable", RewardOnly: true, StackableType: "[waste]", StackLimit: 1, Script: stk,
	}, title, body}, nil
}
