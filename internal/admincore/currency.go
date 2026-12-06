package admincore

// A player's currencies: gems, zel, karma (bounds of PresentReceipt), as the JSON API
// changed them before batch W2.

import (
	"context"
	"strconv"

	"bfserver/internal/db"
	"bfserver/internal/i18n"
)

// Currency bounds: those of PresentReceipt (gems 9,999, zel and karma 99,999,999).
const (
	MaxGems  int64 = 9999
	MaxZel   int64 = 99999999
	MaxKarma int64 = 99999999
)

// Currencies lists the editable currencies, in order (allowlist: these names go into
// the SQL, never a value from the request).
var Currencies = []struct {
	Name  string
	Label i18n.Msg
	Max   int64
}{
	{"gems", tr.N("gems"), MaxGems},
	{"zel", tr.N("zel"), MaxZel},
	{"karma", tr.N("karma"), MaxKarma},
}

// Change is a currency change. Exactly one of Delta or Set.
type Change struct {
	Delta *int64
	Set   *int64
}

// CurrencyChange holds the requested changes (nil: unchanged) and their reason.
type CurrencyChange struct {
	Gems   *Change
	Zel    *Change
	Karma  *Change
	Reason string // logged, 200 characters at most
}

// Balances holds the balances, by currency name.
type Balances map[string]int64

// ApplyChange returns the new balance. By value: within [0, max], otherwise rejection. By
// delta: an addition is capped at max without ever LOWERING a balance already above it
// (like gifts), a subtraction stops at 0. name names the balance in a rejection: a column
// name (string) or a label (i18n.Msg).
func ApplyChange(name any, old, max int64, c *Change) (int64, error) {
	if (c.Delta == nil) == (c.Set == nil) {
		return 0, invalid("bad_change", tr.M("%s: exactly one of \"delta\" or \"set\"", name))
	}
	if c.Set != nil {
		if *c.Set < 0 || *c.Set > max {
			return 0, invalid("out_of_bounds", tr.M("%s: value between 0 and %d expected, %d received", name, max, *c.Set))
		}
		return *c.Set, nil
	}
	d := *c.Delta
	if d < -max || d > max {
		return 0, invalid("out_of_bounds", tr.M("%s: delta between -%d and %d expected, %d received", name, max, max, d))
	}
	if d >= 0 {
		return max64(old, min64(old+d, max)), nil
	}
	return max64(0, old+d), nil
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// ChangeCurrency changes a player's currencies, in a transaction, audited
// (action players.currencies.update). Returns the balances before and after; nothing is written if
// nothing changes, or at the first rejection.
func (s *Service) ChangeCurrency(ctx context.Context, actor Actor, id string, req CurrencyChange) (before, after Balances, err error) {
	reason := truncate(req.Reason, 200)
	before, after = Balances{}, Balances{}
	changes := []*Change{req.Gems, req.Zel, req.Karma}
	asked := requested(changes, reason)
	c := &change{actor: actor, action: "players.currencies.update", kind: "player", target: id,
		summary: tr.N("currencies requested"), after: asked}
	if req.Gems == nil && req.Zel == nil && req.Karma == nil {
		err = invalid("empty", tr.N("nothing to change: gems, zel or karma expected"))
		s.refused(ctx, c, err)
		return before, after, err
	}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		rows, err := tx.Exec(ctx, "SELECT gems, zel, karma FROM user_info WHERE id = $1;", id)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return ErrNoPlayer
		}
		for i, col := range Currencies {
			old := rows.At(0).Int64(col.Name)
			before[col.Name] = old
			after[col.Name] = old
			if changes[i] == nil {
				continue
			}
			v, err := ApplyChange(col.Name, old, col.Max, changes[i])
			if err != nil {
				return err
			}
			after[col.Name] = v
		}
		c.before, c.after = auditBalances(before, reason), auditBalances(after, reason)
		c.summary = currencySummary(before, after)
		changed := false
		for _, col := range Currencies {
			changed = changed || after[col.Name] != before[col.Name]
		}
		if !changed {
			return nil
		}
		// A fixed query (no built SQL): the SQL inventory checks it in PostgreSQL
		// too.
		_, err = tx.Exec(ctx, "UPDATE user_info SET gems = $1, zel = $2, karma = $3 WHERE id = $4;",
			after["gems"], after["zel"], after["karma"], id)
		return err
	})
	return before, after, err
}

// requested returns the request, for the log of a rejection ("gems": {"delta": 50}…).
func requested(changes []*Change, reason string) map[string]any {
	out := map[string]any{}
	for i, col := range Currencies {
		if c := changes[i]; c != nil {
			m := map[string]any{}
			if c.Delta != nil {
				m["delta"] = *c.Delta
			}
			if c.Set != nil {
				m["set"] = *c.Set
			}
			out[col.Name] = m
		}
	}
	if reason != "" {
		out["reason"] = reason
	}
	return out
}

// auditBalances returns the balances for the log, reason included.
func auditBalances(b Balances, reason string) map[string]any {
	out := map[string]any{}
	for k, v := range b {
		out[k] = v
	}
	if reason != "" {
		out["reason"] = reason
	}
	return out
}

// currencySummary returns "gems 100 → 150, zel 5000 → 123456"; "currencies unchanged".
func currencySummary(before, after Balances) i18n.Msg {
	var parts []i18n.Msg
	for _, col := range Currencies {
		if before[col.Name] == after[col.Name] {
			continue
		}
		parts = append(parts, tr.M("%s %d → %d", col.Label, before[col.Name], after[col.Name]))
	}
	if len(parts) == 0 {
		return tr.N("currencies unchanged")
	}
	return joinList(parts)
}

// joinList returns the texts joined by commas: "a, b, c".
func joinList(parts []i18n.Msg) i18n.Msg {
	if len(parts) == 0 {
		return i18n.Msg{}
	}
	out := parts[0]
	for _, p := range parts[1:] {
		out = tr.M("%s, %s", out, p)
	}
	return out
}
