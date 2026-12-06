package admincore

// A player's events and login (batch W8, docs/web/events.md): their cell in the
// login calendar (user_login_campaign), read and written (audited), and their event
// tokens and Bazaar purchases (user_event_tokens, user_exchange_purchases),
// read-only.

import (
	"context"
	"sort"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
)

// LoginCell is where a player stands in the login calendar.
type LoginCell struct {
	// Day: current_day, the last paid cell (0: none).
	Day int64
	// LastDay: last_day, the game day "YYYY-MM-DD" when the cell advanced ("": never).
	LastDay string
	// Today: today's game day (switches at 08:00 UTC, gme.GiftToday).
	Today string
	// Total: the days of the calendar in service.
	Total int
}

// Counted reports whether the cell already advanced today: the next reward waits for the
// next game day. Otherwise, it is paid at the player's next login.
func (c LoginCell) Counted() bool { return c.LastDay != "" && c.Today <= c.LastDay }

// Finished reports whether the calendar is over for this player (nothing more is paid).
func (c LoginCell) Finished() bool { return c.Total > 0 && c.Day >= int64(c.Total) }

func loginCell(ctx context.Context, d db.Database, id string) (LoginCell, error) {
	cell := LoginCell{Today: gme.GiftToday(), Total: len(events.LoginCampaignDays())}
	who, err := d.Exec(ctx, "SELECT 1 AS n FROM user_info WHERE id = $1;", id)
	if err != nil {
		return cell, err
	}
	if who.Empty() {
		return cell, ErrNoPlayer
	}
	rows, err := d.Exec(ctx, "SELECT current_day, last_day FROM user_login_campaign WHERE user_id = $1;", id)
	if err != nil {
		return cell, err
	}
	if !rows.Empty() {
		cell.Day, cell.LastDay = rows.At(0).Int64("current_day"), rows.At(0).String("last_day")
	}
	return cell, nil
}

// PlayerLoginCell returns the player's cell; ErrNoPlayer if the player does not exist.
func (s *Service) PlayerLoginCell(ctx context.Context, id string) (cell LoginCell, err error) {
	defer db.Recover(&err)
	return loginCell(ctx, s.db, id)
}

// LoginCellChange is the cell to give a player.
type LoginCellChange struct {
	// Day: the last paid cell, from 0 to the number of days of the calendar in service.
	Day int64
	// Counted: true, the cell counts for today (the next reward is paid on the next game
	// day); false, the next reward is paid at the player's next login.
	Counted bool
	Reason  string
}

// SetLoginCell sets a player's cell. Nothing is paid here: the game pays the next cell
// when the player logs in (AdvanceLoginCampaign). Audit: players.login_calendar.update.
func (s *Service) SetLoginCell(ctx context.Context, actor Actor, id string, ch LoginCellChange) (before, after LoginCell, err error) {
	ch.Reason = truncate(ch.Reason, 200)
	c := &change{actor: actor, action: "players.login_calendar.update", kind: "player", target: id,
		summary: tr.N("square of the login calendar"), after: map[string]any{"day": ch.Day, "reason": ch.Reason}}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		cur, err := loginCell(ctx, tx, id)
		if err != nil {
			return err
		}
		if ch.Day < 0 || ch.Day > int64(cur.Total) {
			return invalid("out_of_bounds", tr.M("the square goes from 0 to %d, the number of days of the calendar in service", cur.Total))
		}
		before, after = cur, cur
		after.Day, after.LastDay = ch.Day, ""
		if ch.Counted {
			after.LastDay = cur.Today
		}
		if _, err := tx.Exec(ctx, "INSERT INTO user_login_campaign (user_id, current_day, last_day) VALUES ($1, $2, $3)"+
			" ON CONFLICT(user_id) DO UPDATE SET current_day = excluded.current_day, last_day = excluded.last_day;",
			id, after.Day, after.LastDay); err != nil {
			return err
		}
		c.before = map[string]any{"day": before.Day, "last_day": before.LastDay}
		c.after = map[string]any{"day": after.Day, "last_day": after.LastDay, "reason": ch.Reason}
		c.summary = tr.M("square of the login calendar: %d → %d", before.Day, after.Day)
		return nil
	})
	return before, after, err
}

// TokenStock is an owned event token.
type TokenStock struct {
	Token string // token id (event_token_mst)
	Count int64
}

// ExchangePurchase is a row of the purchase register (user_exchange_purchases). Shop:
// "event" (permanent Bazaar), "event@<week>" (Bazaar of a featured event, per run),
// "event-claim" ("daily" or "run" reward already taken: <mission>@d<day> or
// @w<week>), "guild" (guild exchange).
type ExchangePurchase struct {
	Shop  string
	Offer string
	Count int64
}

// PlayerEvents holds a player's tokens and purchases.
type PlayerEvents struct {
	Tokens    []TokenStock
	Purchases []ExchangePurchase
}

// PlayerEvents returns the player's event tokens and purchase register, read-only;
// ErrNoPlayer if the player does not exist.
func (s *Service) PlayerEvents(ctx context.Context, id string) (out PlayerEvents, err error) {
	defer db.Recover(&err)
	who, err := s.db.Exec(ctx, "SELECT 1 AS n FROM user_info WHERE id = $1;", id)
	if err != nil {
		return out, err
	}
	if who.Empty() {
		return out, ErrNoPlayer
	}
	tokens, err := s.db.Exec(ctx, "SELECT token_id, count FROM user_event_tokens WHERE user_id = $1;", id)
	if err != nil {
		return out, err
	}
	for _, r := range tokens.Rows() {
		out.Tokens = append(out.Tokens, TokenStock{Token: r.String("token_id"), Count: r.Int64("count")})
	}
	sort.SliceStable(out.Tokens, func(i, j int) bool {
		a, b := out.Tokens[i].Token, out.Tokens[j].Token
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return a < b
	})
	bought, err := s.db.Exec(ctx, "SELECT shop, offer_id, count FROM user_exchange_purchases WHERE user_id = $1;", id)
	if err != nil {
		return out, err
	}
	for _, r := range bought.Rows() {
		out.Purchases = append(out.Purchases, ExchangePurchase{Shop: r.String("shop"), Offer: r.String("offer_id"), Count: r.Int64("count")})
	}
	sort.SliceStable(out.Purchases, func(i, j int) bool {
		if out.Purchases[i].Shop != out.Purchases[j].Shop {
			return out.Purchases[i].Shop < out.Purchases[j].Shop
		}
		return out.Purchases[i].Offer < out.Purchases[j].Offer
	})
	return out, nil
}
