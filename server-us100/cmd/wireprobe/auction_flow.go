package main

import (
	"encoding/binary"

	"dfolan/internal/game/protocol"
)

// auctionCommandPlan is the read-side compatibility layer. This gateway has
// no auction book, settlement mailbox or raid auction coordinator. Empty
// catalog reads are accurate; mutation requests must never report success.
func auctionCommandPlan(id uint16, body []byte) (outboundPacket, string) {
	packet := outboundPacket{Name: "auction_ack", Kind: 1, ID: id}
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
	case protocol.CmdAuctionSearch, protocol.CmdAuctionSellerList, protocol.CmdAuctionBidList:
		packet.Payload = protocol.AuctionEmptyList(id)
		return packet, "empty_local_market"
	case protocol.CmdRaidAuctionBid:
		packet.Payload = protocol.AuctionFailure(protocol.RaidAuctionNotRunning)
		return packet, "no_active_raid_auction"
	default:
		packet.Payload = protocol.AuctionFailure(protocol.AuctionClosed)
		return packet, "market_settlement_unavailable"
	}
}
