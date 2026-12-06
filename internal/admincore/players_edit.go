package admincore

// Writes on a player's sheet (batch W4): counters (honor, tickets, slots), level and
// EXP, energy, name, end of session. Each write follows the currencies model: short
// transaction, the game's write lock, audit in the transaction; a rejection (bound,
// unknown player) writes nothing and is logged (refused).

import (
	"context"
	"math"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/playeraccount"
)

// Counters lists the editable user_info counters, in order (allowlist).
var Counters = []struct {
	Name  string // user_info column
	Label i18n.Msg
}{
	{"friend_points", tr.N("honor")},
	{"summon_tickets", tr.N("summon tickets")},
	{"colosseum_tickets", tr.N("Colosseum tickets")},
	{"max_unit_count", tr.N("bought unit slots")},
	{"max_warehouse_count", tr.N("item storage slots")},
}

// CounterChange holds the counters to change (nil: unchanged) and the reason.
type CounterChange struct {
	Honor            *Change
	SummonTickets    *Change
	ColosseumTickets *Change
	UnitSlots        *Change // bought slots, without the base 400
	WarehouseSlots   *Change
	Reason           string
}

func (l Limits) counterMax() []int64 {
	return []int64{l.Honor, l.SummonTickets, l.ColosseumTickets, l.UnitSlots, l.WarehouseSlots}
}

// ChangeCounters changes a player's counters (players.counters.update). The slots do not go
// below what the player already occupies (owned units, item storage stacks).
func (s *Service) ChangeCounters(ctx context.Context, actor Actor, id string, req CounterChange) (before, after Balances, err error) {
	reason := truncate(req.Reason, 200)
	changes := []*Change{req.Honor, req.SummonTickets, req.ColosseumTickets, req.UnitSlots, req.WarehouseSlots}
	before, after = Balances{}, Balances{}
	asked := map[string]any{}
	for i, col := range Counters {
		if c := changes[i]; c != nil {
			asked[col.Name] = changeJSON(c)
		}
	}
	if reason != "" {
		asked["reason"] = reason
	}
	c := &change{actor: actor, action: "players.counters.update", kind: "player", target: id, summary: tr.N("counters requested"), after: asked}
	if len(asked) == 0 || (len(asked) == 1 && reason != "") {
		err = invalid("empty", tr.N("nothing to change"))
		s.refused(ctx, c, err)
		return before, after, err
	}
	lim := s.Limits()
	maxes := lim.counterMax()
	err = s.write(ctx, c, func(tx *db.Tx) error {
		rows, err := tx.Exec(ctx,
			"SELECT friend_points, summon_tickets, colosseum_tickets, max_unit_count, max_warehouse_count,"+
				" (SELECT COUNT(*) FROM user_units WHERE user_id = $1) AS units,"+
				" (SELECT COUNT(*) FROM user_warehouse_rows WHERE user_id = $1 AND equip_unit_id = 0 AND item_num > 0) AS stacks"+
				" FROM user_info WHERE id = $1;", id)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return ErrNoPlayer
		}
		row := rows.At(0)
		for i, col := range Counters {
			old := row.Int64(col.Name)
			before[col.Name], after[col.Name] = old, old
			if changes[i] == nil {
				continue
			}
			v, err := ApplyChange(col.Label, old, maxes[i], changes[i])
			if err != nil {
				return err
			}
			after[col.Name] = v
		}
		units, stacks := row.Int64("units"), row.Int64("stacks")
		if after["max_unit_count"] != before["max_unit_count"] && int64(gme.KBaseUnitBoxSlots)+after["max_unit_count"] < units {
			return invalid("out_of_bounds", tr.M("unit slots: the player owns %d units, they need at least %d bought slots",
				units, max(units-int64(gme.KBaseUnitBoxSlots), 0)))
		}
		if after["max_warehouse_count"] != before["max_warehouse_count"] && after["max_warehouse_count"] < stacks {
			return invalid("out_of_bounds", tr.M("item storage slots: %d stacks used, at least as many slots", stacks))
		}
		c.before, c.after = auditBalances(before, reason), auditBalances(after, reason)
		c.summary = balanceSummary(before, after, counterLabels())
		if !balancesDiffer(before, after) {
			return nil
		}
		_, err = tx.Exec(ctx,
			"UPDATE user_info SET friend_points = $1, summon_tickets = $2, colosseum_tickets = $3, max_unit_count = $4,"+
				" max_warehouse_count = $5 WHERE id = $6;",
			after["friend_points"], after["summon_tickets"], after["colosseum_tickets"], after["max_unit_count"],
			after["max_warehouse_count"], id)
		return err
	})
	return before, after, err
}

func counterLabels() []balanceLabel {
	out := make([]balanceLabel, 0, len(Counters))
	for _, c := range Counters {
		out = append(out, balanceLabel{c.Name, c.Label})
	}
	return out
}

// balanceLabel is a balance's key and its label.
type balanceLabel struct {
	Key   string
	Label i18n.Msg
}

func changeJSON(c *Change) map[string]any {
	m := map[string]any{}
	if c.Delta != nil {
		m["delta"] = *c.Delta
	}
	if c.Set != nil {
		m["set"] = *c.Set
	}
	return m
}

func balancesDiffer(a, b Balances) bool {
	for k, v := range a {
		if b[k] != v {
			return true
		}
	}
	return false
}

// balanceSummary returns "honor 10 → 20, …" in the order of the labels; "unchanged".
func balanceSummary(before, after Balances, labels []balanceLabel) i18n.Msg {
	var parts []i18n.Msg
	for _, l := range labels {
		if before[l.Key] != after[l.Key] {
			parts = append(parts, tr.M("%s %d → %d", l.Label, before[l.Key], after[l.Key]))
		}
	}
	if len(parts) == 0 {
		return tr.N("unchanged")
	}
	return joinList(parts)
}

// ---- Level and EXP ---------------------------------------------------------------------

// LevelResult holds the level and EXP before and after.
type LevelResult struct {
	BeforeLevel, BeforeExp int64
	AfterLevel, AfterExp   int64
	Leveled                bool // EXP added: at least one level gained (energy and orbs refilled)
}

func (r LevelResult) audit(reason string, added int64) (before, after map[string]any) {
	before = map[string]any{"level": r.BeforeLevel, "exp": r.BeforeExp}
	after = map[string]any{"level": r.AfterLevel, "exp": r.AfterExp}
	if added > 0 {
		after["exp_added"] = added
	}
	if reason != "" {
		after["reason"] = reason
	}
	return before, after
}

func (r LevelResult) summary() i18n.Msg {
	if r.BeforeLevel == r.AfterLevel && r.BeforeExp == r.AfterExp {
		return tr.N("level and EXP unchanged")
	}
	return tr.M("level %d (EXP %d) → %d (EXP %d)", r.BeforeLevel, r.BeforeExp, r.AfterLevel, r.AfterExp)
}

// identityOf returns a player's game identity (gumi_user_id), in the transaction.
func identityOf(ctx context.Context, tx *db.Tx, id string) (gme.UserIdentity, db.Row, error) {
	rows, err := tx.Exec(ctx, "SELECT gumi_user_id, level, exp FROM user_info WHERE id = $1;", id)
	if err != nil {
		return gme.UserIdentity{}, db.Row{}, err
	}
	if rows.Empty() {
		return gme.UserIdentity{}, db.Row{}, ErrNoPlayer
	}
	return gme.UserIdentity{GumiUserID: rows.At(0).String("gumi_user_id"), UserID: id}, rows.At(0), nil
}

// errNoLevelTable rejects a change of the level or the EXP without the level table.
var errNoLevelTable = tr.N("level table missing: level and EXP cannot be changed")

// SetLevel sets the level (1 to Limits.MaxLevel) and the EXP within the tier ([0, EXP of
// the next tier[, 0 at the cap); players.level.update. Since the level is never recomputed on
// read, the EXP must stay within the tier. Energy is not touched.
func (s *Service) SetLevel(ctx context.Context, actor Actor, id string, level, exp int64, reason string) (res LevelResult, err error) {
	reason = truncate(reason, 200)
	c := &change{actor: actor, action: "players.level.update", kind: "player", target: id, summary: tr.N("level requested"),
		after: map[string]any{"level": level, "exp": exp, "reason": reason}}
	lim := s.Limits()
	if !lim.LevelTable {
		err = &Error{StatusUnavailable, "no_level_table", errNoLevelTable}
	} else if level < 1 || level > int64(lim.MaxLevel) {
		err = invalid("out_of_bounds", tr.M("level between 1 and %d expected, %d received", int64(lim.MaxLevel), level))
	} else if next := NextLevelExp(level, lim.MaxLevel); exp < 0 || (next == 0 && exp != 0) || (next > 0 && exp >= next) {
		if next == 0 {
			err = invalid("out_of_bounds", tr.M("at level %d (the cap), the EXP is 0", level))
		} else {
			err = invalid("out_of_bounds", tr.M("EXP of level %d between 0 and %d expected, %d received", level, next-1, exp))
		}
	}
	if err != nil {
		s.refused(ctx, c, err)
		return res, err
	}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		_, row, err := identityOf(ctx, tx, id)
		if err != nil {
			return err
		}
		res = LevelResult{BeforeLevel: row.Int64("level"), BeforeExp: row.Int64("exp"), AfterLevel: level, AfterExp: exp}
		c.before, c.after = res.audit(reason, 0)
		c.summary = res.summary()
		if res.BeforeLevel == level && res.BeforeExp == exp {
			return nil
		}
		_, err = tx.Exec(ctx, "UPDATE user_info SET level = $1, exp = $2 WHERE id = $3;", level, exp, id)
		return err
	})
	return res, err
}

// AddExp adds EXP through the game's loop (gme.LevelUp, the one of MissionEnd);
// players.level.update. As after a battle, a level-up refills energy (beyond the allowed
// maximum) and the arena orbs. The level 999 race does not count a level-up made by
// the admin.
func (s *Service) AddExp(ctx context.Context, actor Actor, id string, exp int64, reason string) (res LevelResult, err error) {
	reason = truncate(reason, 200)
	c := &change{actor: actor, action: "players.level.update", kind: "player", target: id, summary: tr.N("EXP requested"),
		after: map[string]any{"exp_added": exp, "reason": reason}}
	lim := s.Limits()
	if !lim.LevelTable {
		err = &Error{StatusUnavailable, "no_level_table", errNoLevelTable}
	} else if exp < 1 || exp > lim.AddExp {
		err = invalid("out_of_bounds", tr.M("EXP to add between 1 and %d expected, %d received", lim.AddExp, exp))
	}
	if err != nil {
		s.refused(ctx, c, err)
		return res, err
	}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		identity, row, err := identityOf(ctx, tx, id)
		if err != nil {
			return err
		}
		res = LevelResult{BeforeLevel: row.Int64("level"), BeforeExp: row.Int64("exp")}
		level := uint32(min(max(res.BeforeLevel, 1), int64(math.MaxUint32)))
		total := uint32(min(uint64(max(res.BeforeExp, 0))+uint64(exp), uint64(math.MaxUint32)))
		res.Leveled = gme.LevelUp(&level, &total, lim.MaxLevel)
		res.AfterLevel, res.AfterExp = int64(level), int64(total)
		c.before, c.after = res.audit(reason, exp)
		c.summary = res.summary()
		if res.Leveled {
			c.summary = tr.M("%s; energy and orbs refilled", res.summary())
		}
		if _, err := tx.Exec(ctx, "UPDATE user_info SET level = $1, exp = $2 WHERE id = $3;", res.AfterLevel, res.AfterExp, id); err != nil {
			return err
		}
		if !res.Leveled {
			return nil
		}
		// Like MissionEnd after a level-up.
		if _, err := gme.UserEnergy.Refresh(ctx, tx, identity, level, true); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE user_info SET fight_point = max_fight_point WHERE id = $1;", id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE user_arena SET orb_ts = 0 WHERE user_id = $1;", id)
		return err
	})
	return res, err
}

// RefillEnergy refills energy to the level's full and clears the timer
// (gme.UserEnergy.Refresh); players.energy.refill.
func (s *Service) RefillEnergy(ctx context.Context, actor Actor, id, reason string) error {
	reason = truncate(reason, 200)
	c := &change{actor: actor, action: "players.energy.refill", kind: "player", target: id, summary: tr.N("energy refilled"),
		after: map[string]any{"reason": reason}}
	if !s.Limits().LevelTable {
		err := &Error{StatusUnavailable, "no_level_table", tr.N("level table missing: the maximum energy is unknown")}
		s.refused(ctx, c, err)
		return err
	}
	return s.write(ctx, c, func(tx *db.Tx) error {
		rows, err := tx.Exec(ctx, "SELECT gumi_user_id, level, energy, energy_full_ts FROM user_info WHERE id = $1;", id)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return ErrNoPlayer
		}
		r := rows.At(0)
		identity := gme.UserIdentity{GumiUserID: r.String("gumi_user_id"), UserID: id}
		level := uint32(max(r.Int64("level"), 1))
		energy := uint32(max(r.Int64("energy"), 0))
		gme.UserEnergy.Derive(level, uint64(max(r.Int64("energy_full_ts"), 0)), &energy)
		full := uint32(0)
		if mst, ok := gme.GetLevelMst(level); ok {
			full = uint32(mst.Energy)
		}
		c.before = map[string]any{"energy": energy}
		c.after = map[string]any{"energy": max(energy, full), "reason": reason}
		c.summary = tr.M("energy %d → %d", int64(energy), int64(max(energy, full)))
		_, err = gme.UserEnergy.Refresh(ctx, tx, identity, level, false)
		return err
	})
}

// RenamePlayer changes the displayed name (1 to 8 visible characters, rule of
// AcceptableHandleName); players.name.update. A name that gme.SanitizeHandleName would change is
// rejected: nothing is altered silently.
func (s *Service) RenamePlayer(ctx context.Context, actor Actor, id, name, reason string) (old string, err error) {
	reason = truncate(reason, 200)
	name = strings.TrimSpace(name)
	c := &change{actor: actor, action: "players.name.update", kind: "player", target: id, summary: tr.N("name requested"),
		after: map[string]any{"name": truncate(name, 64), "reason": reason}}
	if clean := gme.SanitizeHandleName(name); name == "" || clean != name || !gme.AcceptableHandleName(name) {
		err = invalid("bad_name", tr.M("name rejected: 1 to %d visible characters, without \"<\", \">\" or control characters",
			int64(gme.KMaxHandleNameChars)))
		s.refused(ctx, c, err)
		return "", err
	}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		rows, err := tx.Exec(ctx, "SELECT username FROM user_info WHERE id = $1;", id)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return ErrNoPlayer
		}
		old = rows.At(0).String("username")
		c.before = map[string]any{"name": old}
		c.after = map[string]any{"name": name, "reason": reason}
		c.summary = tr.M("name \"%s\" → \"%s\"", old, name)
		if old == name {
			c.summary = tr.N("name unchanged")
			return nil
		}
		_, err = tx.Exec(ctx, "UPDATE user_info SET username = $1 WHERE id = $2;", name, id)
		return err
	})
	return old, err
}

// EndSession ends the player's game session (gumi_live_users.token_hash to NULL, the
// precedent of transfer.go); players.session.end. The client shows "session expired" and
// restarts; Initialize and UserInfo give everything back. A battle in progress is lost.
// The player's Account page tokens are revoked. Returns false if there was no open
// session (only the page tokens are revoked, the action is logged anyway).
func (s *Service) EndSession(ctx context.Context, actor Actor, id, reason string) (ended bool, err error) {
	reason = truncate(reason, 200)
	c := &change{actor: actor, action: "players.session.end", kind: "player", target: id, summary: tr.N("end of session"),
		after: map[string]any{"reason": reason}}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		rows, err := tx.Exec(ctx,
			"SELECT u.gumi_user_id AS gumi, CASE WHEN g.token_hash IS NULL OR g.token_hash = '' THEN 0 ELSE 1 END AS open,"+
				" COALESCE(u.open_mission_id, 0) AS mission"+
				" FROM user_info u LEFT JOIN gumi_live_users g ON g.id = u.gumi_user_id WHERE u.id = $1;", id)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return ErrNoPlayer
		}
		r := rows.At(0)
		ended = r.Int64("open") != 0
		c.before = map[string]any{"session": ended, "open_battle": r.Int64("mission")}
		c.after = map[string]any{"session": false, "reason": reason}
		// Review ACC-2: the Account page tokens of the player go with the session, open or
		// not (they stay valid 15 minutes and open the page and the shop).
		if err := playeraccount.RevokePageTokens(ctx, tx, id); err != nil {
			return err
		}
		if !ended {
			c.summary = tr.N("no open session")
			return nil
		}
		_, err = tx.Exec(ctx, "UPDATE gumi_live_users SET token_hash=NULL WHERE id=$1;", r.String("gumi"))
		return err
	})
	return ended, err
}
