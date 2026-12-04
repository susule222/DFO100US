package catalog

import "fmt"

const (
	WelcomeMiningMailTitle = "event_512_mail_title"
	WelcomeMiningMailBody  = "event_512_mail_msg"
)

// WelcomeMiningMailItems contains the exact ordinary STKs from the paired
// disposable client; never infer the bag category from the item number.
type WelcomeMiningMailItems struct {
	items map[uint32]LootItem
}

func (m WelcomeMiningMailItems) Item(id uint32) (LootItem, bool) {
	v, ok := m.items[id]
	return v, ok
}

func ParseWelcomeMiningMailItems(entries map[uint32]ScriptRecord) (WelcomeMiningMailItems, error) {
	var none WelcomeMiningMailItems
	pinned := map[uint32]string{
		50007754:               "00cda798aea110df84743550eea82c3a2a3d7d1f38570ec57f9e871924501c34",
		50007755:               "571f5bc5d500023952b732a98006a5f4fb600a2a6f19007e97d3fa915ac23825",
		50007756:               "7f84df80f69b4d0f681170e9b24d6e04a7df1dec98c3db105f8ed8636efb33c9",
		50007757:               "7f1b17ff057e170c46366dac96b69edc618a85d1fd8734d05502443a1ca0e884",
		50007758:               "7186326182e076afdddaafa373dde70bd3701f785476ccf07e0e7ae3c4a38271",
		50007759:               "1e6b376f342287cec83495511b64fda0770c0689e1e5226328021313963f677c",
		50007760:               "0c3092525d3742ba345c3108f9c8c55dd44dae458f6f504e69179fec1f60c9f1",
		50007761:               "5cbdc78159be5db49f69602a0ac7b69448c1de999858e5af882391c257154860",
		50007770:               "0af730451af20fe2e6ceed231fdf3415e28b2ccea7995ff5d437b2912e103b25",
		SpacetimeTicketAccount: "08d3b074775074b282ad2a66ac8ccac1eac9cf67944711a011066b36749df9de",
	}
	if len(entries) != len(pinned) {
		return none, fmt.Errorf("512 mail attachment manifest is incomplete")
	}
	out := WelcomeMiningMailItems{items: make(map[uint32]LootItem, len(pinned))}
	for id, hash := range pinned {
		s := entries[id]
		dir, kind := 50007001, "[booster]"
		if id == SpacetimeTicketAccount {
			dir, kind = 50081001, "[material]"
		}
		if s.Path != fmt.Sprintf("stackable/%d/%d.stk", dir, id) || s.SHA256 != hash {
			return none, fmt.Errorf("512 mail attachment %d differs from the paired PVF", id)
		}
		attach, a := miniGameText(s.Cells, "attach type")
		t, b := miniGameCells(s.Cells, "stackable type", 2)
		if a != nil || b != nil || attach != "[account]" || legacyText(t[0]) != kind || t[1].Type != 0 || t[1].Value != 0 {
			return none, fmt.Errorf("invalid 512 attachment binding or bag category for %d", id)
		}
		for _, c := range s.Cells {
			if c.Type == 3 && (c.Text == "[expiration date]" || c.Text == "[stack in account inventory]") {
				return none, fmt.Errorf("unsupported 512 attachment expiration or bag space for %d", id)
			}
		}
		out.items[id] = LootItem{ID: id, Kind: "stackable", StackableType: kind, RewardOnly: true, Script: s}
	}
	return out, nil
}
