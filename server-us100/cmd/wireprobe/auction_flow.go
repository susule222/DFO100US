package main

import (
	"encoding/binary"

	"dfolan/internal/game/protocol"
)

// auctionCommandPlan is used outside the opt-in fixed-price market. Empty
// reads must not imply that mutations can succeed. The pilot also reuses
// this for unimplemented price history, bidding and raid settlement.
func auctionCommandPlan(id uint16, body []byte) (outboundPacket, string) {
	ackID := id
	if id == protocol.CmdAuctionCategoryBrowse {
		ackID = protocol.CmdAuctionSearch
	}
	packet := outboundPacket{Name: "auction_ack", Kind: 1, ID: ackID}
	if id == protocol.CmdAuctionListItem {
		packet.Payload = protocol.AuctionFailure(protocol.AuctionClosed)
		return packet, "market_settlement_unavailable"
	}
	if err := protocol.ValidateAuctionRequest(id, body); err != nil {
		packet.Payload = protocol.AuctionFailure(protocol.AuctionBadRequest)
		return packet, "invalid_body"
	}
	switch id {
	case protocol.CmdAuctionPriceInfo:
		packet.Payload = protocol.AuctionPriceInfoWithoutHistory(binary.LittleEndian.Uint32(body))
		return packet, "no_price_history"
	case protocol.CmdAuctionSearch, protocol.CmdAuctionCategoryBrowse, protocol.CmdAuctionSellerList, protocol.CmdAuctionBidList, protocol.CmdAuctionHistoryList:
		packet.Payload = protocol.AuctionEmptyList(id)
		return packet, "empty_local_market"
	case protocol.CmdAuctionBookmarkAdd, protocol.CmdAuctionBookmarkDel:
		packet.Payload = []byte{1}
		return packet, "auction_bookmark"
	case protocol.CmdRaidAuctionBid:
		packet.Payload = protocol.AuctionFailure(protocol.RaidAuctionNotRunning)
		return packet, "no_active_raid_auction"
	default:
		packet.Payload = protocol.AuctionFailure(protocol.AuctionClosed)
		return packet, "market_settlement_unavailable"
	}
}
