package admin

import (
	"net/http"
	"strconv"

	"bfserver/internal/admincore"
)

type playerSummary struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Level    int64  `json:"level"`
}

func intParam(r *http.Request, name string, def, lo, hi int) (int, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, badRequest("bad_parameter", "%s: integer between %d and %d expected", name, lo, hi)
	}
	return n, nil
}

// listPlayers handles GET /admin/players?q=texte&limit=50&offset=0. q searches the name and
// the id (case-insensitive), admincore.ListPlayers.
func (a *api) listPlayers(w http.ResponseWriter, r *http.Request) {
	limit, err := intParam(r, "limit", 50, 1, 500)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	offset, err := intParam(r, "offset", 0, 0, 1<<30)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	total, list, err := a.core.ListPlayers(r.Context(), r.URL.Query().Get("q"), limit, offset)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	players := make([]playerSummary, 0, len(list))
	for _, p := range list {
		players = append(players, playerSummary{ID: p.ID, Username: p.Username, Level: p.Level})
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "limit": limit, "offset": offset, "players": players})
}

// playerJSON is a player's record as the API returns it.
func playerJSON(p *admincore.PlayerDetail) map[string]any {
	out := map[string]any{
		"id":                  p.ID,
		"gumi_user_id":        p.GumiUserID,
		"username":            p.Username,
		"level":               p.Level,
		"exp":                 p.Exp,
		"gems":                p.Gems,
		"zel":                 p.Zel,
		"karma":               p.Karma,
		"energy_stored":       p.EnergyStored,
		"energy_full_ts":      p.EnergyFullTs,
		"brave_coin":          p.BraveCoin,
		"friend_points":       p.FriendPoints,
		"summon_tickets":      p.SummonTickets,
		"rainbow_coins":       p.RainbowCoins,
		"colosseum_tickets":   p.ColosseumTickets,
		"guild_tokens":        p.GuildTokens,
		"tutorial_status":     p.TutorialStatus,
		"max_unit_count":      p.MaxUnitCount,
		"max_warehouse_count": p.MaxWarehouseCount,
		"max_friend_count":    p.MaxFriendCount,
		"active_deck":         p.ActiveDeck,
		"units_owned":         p.UnitsOwned,
		"gifts_unclaimed":     p.GiftsUnclaimed,
	}
	// The current energy, derived like the game does, when the level table is loaded.
	if p.EnergyKnown {
		out["energy"] = p.Energy
		out["energy_seconds_until_full"] = uint64(p.EnergySecondsUntilFull)
	}
	return out
}

// getPlayer handles GET /admin/players/{id}.
func (a *api) getPlayer(w http.ResponseWriter, r *http.Request) {
	id, err := playerID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	p, err := a.core.GetPlayer(r.Context(), id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, playerJSON(p))
}

// change is a currency change. Exactly one of delta or set.
type change struct {
	Delta *int64 `json:"delta"`
	Set   *int64 `json:"set"`
}

func (c *change) core() *admincore.Change {
	if c == nil {
		return nil
	}
	return &admincore.Change{Delta: c.Delta, Set: c.Set}
}

type currencyRequest struct {
	Gems   *change `json:"gems"`
	Zel    *change `json:"zel"`
	Karma  *change `json:"karma"`
	Reason string  `json:"reason"`
}

// postCurrency handles POST /admin/players/{id}/currency
//
//	{"gems":{"delta":100},"zel":{"set":50000},"karma":{"delta":-5},"reason":"compensation"}
//
// admincore.ChangeCurrency: bounds of PresentReceipt, transaction, audit in the database.
func (a *api) postCurrency(w http.ResponseWriter, r *http.Request) {
	id, err := playerID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	var req currencyRequest
	if err := decode(w, r, &req); err != nil {
		a.fail(w, r, err)
		return
	}
	reason := truncate(req.Reason, 200)
	before, after, err := a.core.ChangeCurrency(r.Context(), a.coreActor(r), id, admincore.CurrencyChange{
		Gems: req.Gems.core(), Zel: req.Zel.core(), Karma: req.Karma.core(), Reason: req.Reason})
	if ce := admincore.AsError(err); ce != nil && ce.Code == "empty" {
		a.fail(w, r, err) // nothing requested: no "admin: write" line (as before)
		return
	}
	vals := map[string]any{"before": map[string]int64(before), "after": map[string]int64(after), "reason": reason}
	a.audit(r, "players.currencies.update", id, vals, err)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"player": id, "before": map[string]int64(before), "after": map[string]int64(after)})
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
