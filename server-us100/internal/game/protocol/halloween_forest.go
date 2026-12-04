package protocol

import "encoding/binary"

const (
	HalloweenForestEventID   uint16 = 651
	HalloweenTicketTemplate  uint32 = 10338108
	HalloweenTicketSpaceSlot uint16 = 8
	HalloweenCoinTemplate    uint32 = 10337987
	HalloweenCoinSpaceSlot   uint16 = 9
	NotiNPCReturnItemStatus  uint16 = 1334
	EventNPCReturnItem       uint32 = 157
)

// NPCReturnItemStatus encodes the shared EventManager 157 status read by
// 0x141C02990. The native Halloween window uses collected for its gauge and
// completed for the claim indicator. Primary/secondary are deliberately not
// assigned different season/character scope until the source rule is known.
// This codec does not register or advertise the shared event.
func NPCReturnItemStatus(primary, secondary byte, collected uint32, completed bool) []byte {
	p := make([]byte, 7)
	p[0], p[1] = primary, secondary
	binary.LittleEndian.PutUint32(p[2:6], collected)
	if completed {
		p[6] = 1
	}
	return p
}

// HalloweenTicketUpdate is a Space 0x2a NOTI 14 row. The native entry window
// checks that space for its materialIndex before the ordinary bag fallback.
func HalloweenTicketUpdate(count uint32) ([]byte, error) {
	return US224DanjiInventory([][CurrentItemRecordSize]byte{
		halloweenInventoryRow(HalloweenTicketSpaceSlot, HalloweenTicketTemplate, count),
	})
}

func HalloweenCoinUpdate(count uint32) ([]byte, error) {
	return US224DanjiInventory([][CurrentItemRecordSize]byte{
		halloweenInventoryRow(HalloweenCoinSpaceSlot, HalloweenCoinTemplate, count),
	})
}

func HalloweenAccountInventory(tickets, coins uint32) ([]byte, error) {
	return US224DanjiInventory([][CurrentItemRecordSize]byte{
		halloweenInventoryRow(HalloweenTicketSpaceSlot, HalloweenTicketTemplate, tickets),
		halloweenInventoryRow(HalloweenCoinSpaceSlot, HalloweenCoinTemplate, coins),
	})
}

func halloweenInventoryRow(slot uint16, template, count uint32) [CurrentItemRecordSize]byte {
	if count > 0 {
		return OrdinaryItem(slot, template, count)
	}
	return EmptySlotItem(slot)
}
