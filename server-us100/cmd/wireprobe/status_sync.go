package main

import "dfolan/internal/game/protocol"

func statusRecalcPacket(name string) outboundPacket {
	return outboundPacket{name, 0, protocol.NotiBasePercentStatusRefresh, protocol.BasePercentStatusRefresh()}
}

func (w *worldSession) levelUpStatusPackets() []outboundPacket {
	if w == nil || w.role.ID == 0 || w.role.WireID == 0 || w.role.WireID == 0xffff {
		return nil
	}
	var plan []outboundPacket
	if w.characters != nil {
		if body, err := w.characters.EntryAdditionStatsUS100(w.role); err == nil {
			plan = append(plan, outboundPacket{
				"levelup_addition_status_synced",
				0,
				2,
				protocol.WithUserInfoContext(body, w.channelCtx),
			})
		}
	}
	return append(plan, statusRecalcPacket("levelup_status_recalculated"))
}
