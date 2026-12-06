package admincore

// A player's items and secondary inventories, changed directly (batch W4, Q11: the
// Presents box stays the default, on the interface side). Items: user_items then
// gme.SyncWarehouse in the same transaction (the presentation in stacks follows). Keys,
// medals, tokens, V2 tickets, selectors: the row is set to the wanted value, never
// deleted (a V2 ticket at 0 keeps its row: the client replaces its list only if it has
// one). The battle bars, the Grand Quest and the raid are never touched.

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	gevents "bfserver/internal/gme/events"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

// ItemExists reports whether the item is in item_mst (true when the table is not loaded).
func ItemExists(id int64) bool {
	c := cache.Instance()
	if c == nil || len(c.ItemMst()) == 0 {
		return true
	}
	return slices.ContainsFunc(c.ItemMst(), func(it packets.ItemMst) bool { return int64(int32(it.ID)) == id })
}

// ChangeItem changes the quantity of an item (user_items, equipped spheres excluded);
// players.items.update. An addition goes through gme.AddUserItem; a removal sets the quantity, or
// removes the stack at 0; then gme.SyncWarehouse, in the same transaction.
func (s *Service) ChangeItem(ctx context.Context, actor Actor, id string, itemID int64, ch Change, reason string) (before, after int64, err error) {
	reason = truncate(reason, 200)
	target := strconv.FormatInt(itemID, 10)
	c := &change{actor: actor, action: "players.items.update", kind: "player", target: id, summary: tr.M("item %s", target),
		after: map[string]any{"item": itemID, "request": changeJSON(&ch), "reason": reason}}
	lim := s.Limits()
	switch {
	case itemID <= 0 || itemID > 2147483647:
		err = invalid("bad_id", tr.N("invalid item id"))
	case !ItemExists(itemID):
		err = invalid("unknown_item", tr.M("item %s missing from ItemMst", target))
	case (ch.Delta != nil && *ch.Delta > 0) || (ch.Set != nil && *ch.Set > 0):
		// Fix E41: an item the client does not know does not enter an inventory
		// (removing one stays allowed).
		err = CheckItemKnownToClient(itemID)
	}
	if err != nil {
		s.refused(ctx, c, err)
		return 0, 0, err
	}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		identity, _, err := identityOf(ctx, tx, id)
		if err != nil {
			return err
		}
		rows, err := tx.Exec(ctx, "SELECT item_num FROM user_items WHERE user_id = $1 AND item_id = $2;", id, itemID)
		if err != nil {
			return err
		}
		if !rows.Empty() {
			before = rows.At(0).Int64("item_num")
		}
		if after, err = ApplyChange(tr.M("item %s", target), before, lim.Items, &ch); err != nil {
			return err
		}
		c.before = map[string]any{"item": itemID, "quantity": before}
		c.after = map[string]any{"item": itemID, "quantity": after, "reason": reason}
		c.summary = tr.M("item %s: %d → %d", target, before, after)
		switch {
		case after == before:
			c.summary = tr.M("item %s unchanged (%d)", target, before)
			return nil
		case after > before:
			res, err := gme.AddUserItem(ctx, tx, identity, uint32(itemID), uint32(after-before))
			if err != nil {
				return err
			}
			if _, err := res.NonEmpty(); err != nil {
				return err
			}
		case after == 0:
			if _, err := tx.Exec(ctx, "DELETE FROM user_items WHERE user_id = $1 AND item_id = $2;", id, itemID); err != nil {
				return err
			}
		default:
			if _, err := tx.Exec(ctx, "UPDATE user_items SET item_num = $1 WHERE user_id = $2 AND item_id = $3;",
				after, id, itemID); err != nil {
				return err
			}
		}
		return gme.SyncWarehouse(ctx, tx, identity)
	})
	return before, after, err
}

// Holding is an editable secondary inventory.
type Holding struct {
	Name    string // stable name (forms, log)
	Label   i18n.Msg
	NeedsID bool
}

// Holdings lists the secondary inventories, in order.
var Holdings = []Holding{
	{"key", tr.N("dungeon key"), true},
	{"medal", tr.N("medal"), true},
	{"token", tr.N("event token"), true},
	{"ticket_v2", tr.N("summon ticket V2"), true},
	{"selector", tr.N("selector ticket"), true},
	{"sp", tr.N("Summoner SP"), false},
}

// FindHolding returns an inventory by its name (a former French name too, for one release:
// legacyHoldings).
func FindHolding(name string) (Holding, bool) {
	if n, ok := legacyHoldings[name]; ok {
		name = n
	}
	i := slices.IndexFunc(Holdings, func(h Holding) bool { return h.Name == name })
	if i < 0 {
		return Holding{}, false
	}
	return Holdings[i], true
}

// holdingCheck returns the validated target and its cap; a target unknown to the loaded
// tables is rejected (the client would show an empty cell).
func (s *Service) holdingCheck(h Holding, target string) (int64, error) {
	lim := s.Limits()
	kind := GiftKind{} // numeric id, or simple word for a medal
	if h.Name == "medal" {
		kind.Code = 12
	}
	if h.NeedsID && !ValidGiftID(kind, target) {
		return 0, invalid("bad_id", tr.M("%s: invalid id", h.Label))
	}
	c := cache.Instance()
	switch h.Name {
	case "key":
		k, ok := DungeonKey(target)
		if !ok {
			return 0, invalid("unknown_key", tr.M("key %s missing from DungeonKeyMst", target))
		}
		return max(int64(int32(k.PossessionLimit)), 0), nil
	case "medal":
		return lim.Medals, nil
	case "token":
		if c != nil && len(c.EventTokenMst()) > 0 && !gevents.IsKnownEventToken(target) {
			return 0, invalid("unknown_token", tr.M("token %s missing from event_token_mst", target))
		}
		return lim.EventTokens, nil
	case "ticket_v2":
		if c != nil && !slices.ContainsFunc(c.UserInfoResp().SummonTicketV2, func(t packets.SummonTicketV2Mst) bool {
			return t.ID != nil && strconv.Itoa(int(int32(*t.ID))) == target
		}) {
			return 0, invalid("unknown_ticket", tr.M("ticket %s missing from SummonTicketV2Mst", target))
		}
		return lim.TicketsV2, nil
	case "selector":
		if c != nil && !slices.ContainsFunc(c.UnitSelectorGacha(), func(sel packets.UnitSelectorGachaMst) bool {
			return strconv.Itoa(int(int32(sel.SelectorID))) == target
		}) {
			return 0, invalid("unknown_selector", tr.M("selector %s missing from UnitSelectorGachaMst", target))
		}
		return lim.Selectors, nil
	}
	return lim.SummonerSP, nil
}

// ChangeHolding changes a secondary inventory (key, medal, token, V2 ticket, selector,
// Summoner SP); players.inventory.update. The row is created if needed and set to the wanted
// value, never deleted.
func (s *Service) ChangeHolding(ctx context.Context, actor Actor, id, name, target string, ch Change, reason string) (before, after int64, err error) {
	reason = truncate(reason, 200)
	target = strings.TrimSpace(target)
	h, ok := FindHolding(name)
	c := &change{actor: actor, action: "players.inventory.update", kind: "player", target: id, summary: Plain(name + " " + target),
		after: map[string]any{"inventory": name, "target": truncate(target, 32), "request": changeJSON(&ch), "reason": reason}}
	var limit int64
	if !ok {
		err = invalid("bad_kind", tr.M("unknown inventory: %s", truncate(name, 32)))
	} else {
		limit, err = s.holdingCheck(h, target)
	}
	if err != nil {
		s.refused(ctx, c, err)
		return 0, 0, err
	}
	// Integer columns (keys, V2 tickets): the id becomes a number.
	num, _ := strconv.ParseInt(target, 10, 64)
	err = s.write(ctx, c, func(tx *db.Tx) error {
		if _, _, err := identityOf(ctx, tx, id); err != nil {
			return err
		}
		var rows db.Result
		var err error
		switch h.Name {
		case "key":
			rows, err = tx.Exec(ctx, "SELECT possession AS n FROM user_dungeon_keys WHERE user_id = $1 AND dungeon_key_id = $2;", id, num)
		case "medal":
			rows, err = tx.Exec(ctx, "SELECT possession AS n FROM user_brave_medals WHERE user_id = $1 AND medal_id = $2;", id, target)
		case "token":
			rows, err = tx.Exec(ctx, "SELECT count AS n FROM user_event_tokens WHERE user_id = $1 AND token_id = $2;", id, target)
		case "ticket_v2":
			rows, err = tx.Exec(ctx, "SELECT count AS n FROM user_summon_tickets_v2 WHERE user_id = $1 AND ticket_id = $2;", id, num)
		case "selector":
			rows, err = tx.Exec(ctx, "SELECT count AS n FROM user_selector_tickets WHERE user_id = $1 AND ticket_id = $2;", id, target)
		default:
			rows, err = tx.Exec(ctx, "SELECT sp AS n FROM user_summoner WHERE user_id = $1;", id)
		}
		if err != nil {
			return err
		}
		if !rows.Empty() {
			before = rows.At(0).Int64("n")
		}
		if after, err = ApplyChange(h.Label, before, limit, &ch); err != nil {
			return err
		}
		c.before = map[string]any{"inventory": name, "target": target, "value": before}
		c.after = map[string]any{"inventory": name, "target": target, "value": after, "reason": reason}
		c.summary = tr.M("%s %s: %d → %d", h.Label, target, before, after)
		if h.Name == "sp" {
			c.summary = tr.M("%s: %d → %d", h.Label, before, after)
		}
		if after == before && !rows.Empty() {
			return nil
		}
		switch h.Name {
		case "key":
			_, err = tx.Exec(ctx, "INSERT INTO user_dungeon_keys (user_id, dungeon_key_id, possession, last_receipt_day, active_type)"+
				" VALUES ($1, $2, $3, 0, 0) ON CONFLICT(user_id, dungeon_key_id) DO UPDATE SET possession = $3;", id, num, after)
		case "medal":
			_, err = tx.Exec(ctx, "INSERT INTO user_brave_medals (user_id, medal_id, possession) VALUES ($1, $2, $3)"+
				" ON CONFLICT(user_id, medal_id) DO UPDATE SET possession = $3;", id, target, after)
		case "token":
			_, err = tx.Exec(ctx, "INSERT INTO user_event_tokens (user_id, token_id, count) VALUES ($1, $2, $3)"+
				" ON CONFLICT(user_id, token_id) DO UPDATE SET count = $3;", id, target, after)
		case "ticket_v2":
			_, err = tx.Exec(ctx, "INSERT INTO user_summon_tickets_v2 (user_id, ticket_id, count) VALUES ($1, $2, $3)"+
				" ON CONFLICT(user_id, ticket_id) DO UPDATE SET count = $3;", id, num, after)
		case "selector":
			_, err = tx.Exec(ctx, "INSERT INTO user_selector_tickets (user_id, ticket_id, count) VALUES ($1, $2, $3)"+
				" ON CONFLICT(user_id, ticket_id) DO UPDATE SET count = $3;", id, target, after)
		default:
			_, err = tx.Exec(ctx, "INSERT INTO user_summoner (user_id, sp) VALUES ($1, $2)"+
				" ON CONFLICT(user_id) DO UPDATE SET sp = $2;", id, after)
		}
		return err
	})
	return before, after, err
}
