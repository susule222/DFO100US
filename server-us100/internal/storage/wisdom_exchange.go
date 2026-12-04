package storage

import (
	"context"
	"encoding/json"
	"fmt"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

// ExchangeWisdom atomically debits the event account wallet, enforces source
// period limits and delivers the exact STK to the buying character. The
// receipt and authoritative offer must not be taken directly from CMD21.
func (s *Store) ExchangeWisdom(ctx context.Context, who WisdomOwner, period WisdomRunPeriod, offer catalog.WisdomExchangeOffer,
	qty uint32, receipt string, grant func(Character, catalog.LootItem, uint32, uint32) (json.RawMessage, error),
) (state events.WisdomState, saved Character, applied bool, err error) {
	if receipt == "" || qty == 0 || qty > 1000 || !offer.Item.RewardOnly || offer.Item.Weight != 0 || offer.Item.Kind != "stackable" ||
		offer.Item.ID == catalog.WisdomStoneTemplate || len(offer.Item.Script.SHA256) != 64 || grant == nil {
		return state, saved, false, fmt.Errorf("invalid Wisdom exchange offer or receipt")
	}
	state, applied, err = s.mutateWisdomAccount(ctx, who.Account, who.Role, who.Source, who.Season, "shop-"+receipt,
		func(tx *db100.Tx, ch characterRow, st *events.WisdomState) error {
			if e := st.MovePeriod(period.Day, period.Week); e != nil {
				return e
			}
			if e := st.SpendExchange(offer, qty); e != nil {
				return e
			}
			cur, e := ch.character()
			if e != nil {
				return e
			}
			ch.State, e = grant(cur, offer.Item, qty, st.Stones)
			if e != nil {
				return e
			}
			if !json.Valid(ch.State) {
				return fmt.Errorf("invalid Wisdom exchange character bag")
			}
			if e = tx.Put("characters", idKey(who.Role), ch); e != nil {
				return e
			}
			cur.State = ch.State
			saved = cur
			return nil
		})
	if err != nil || !applied {
		saved = Character{}
	}
	return
}
