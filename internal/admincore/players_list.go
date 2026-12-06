package admincore

// Player list of the web admin (batch W4): search (that of SearchPlayers: id, name,
// Friend ID, username, gumi id) and filters (level, active since, with username,
// Sandbox). The filter is done in Go, like ListPlayers: a private server has a few
// hundred players.

import (
	"cmp"
	"context"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
)

// PlayerFilter holds the criteria of the list.
type PlayerFilter struct {
	Query       string // search; empty: all, most recently active first
	MinLevel    int64  // 0: unbounded
	MaxLevel    int64
	ActiveSince int64  // Unix seconds; 0: unbounded (login or request seen since)
	WithAccount bool   // only the players who have a username account
	Sandbox     string // "": all; "exclude"; "only"
	Limit       int
	Offset      int
}

// PlayerRow is a player of the list.
type PlayerRow struct {
	ID          string
	Username    string
	Level       int64
	FriendID    string
	AccountName string
	GumiUserID  string
	Gems        int64
	SandboxAt   int64
	LastLogin   int64 // last recorded guest login
	LastSeen    int64 // last request seen since startup
	Online      bool
	Match       string // what matched the search ("" without a search)
}

// Last returns the most recent known activity.
func (r PlayerRow) Last() int64 { return max(r.LastLogin, r.LastSeen) }

// MatchLabel returns what matched.
func (r PlayerRow) MatchLabel() i18n.Msg { return PlayerHit{Match: r.Match}.MatchLabel() }

// FilterPlayers returns the players matching the criteria; total counts them all.
func (s *Service) FilterPlayers(ctx context.Context, f PlayerFilter) (total int, out []PlayerRow, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx,
		"SELECT u.id AS id, u.username AS username, u.level AS level, COALESCE(u.friend_id, '') AS friend_id,"+
			" u.gumi_user_id AS gumi_user_id, u.gems AS gems, u.sandbox_at AS sandbox_at,"+
			" COALESCE(a.username, '') AS account_name, COALESCE(g.last_login_at, 0) AS last_login"+
			" FROM user_info u LEFT JOIN player_accounts a ON a.user_id = u.id"+
			" LEFT JOIN gumi_live_users g ON g.id = u.gumi_user_id ORDER BY u.id;")
	if err != nil {
		return 0, nil, err
	}
	now := s.now().Unix()
	all := make([]PlayerRow, 0, rows.Len())
	byID := map[string]int{}
	for _, r := range rows.Rows() {
		p := PlayerRow{ID: r.String("id"), Username: r.String("username"), Level: r.Int64("level"),
			FriendID: r.String("friend_id"), AccountName: r.String("account_name"), GumiUserID: r.String("gumi_user_id"),
			Gems: r.Int64("gems"), SandboxAt: r.Int64("sandbox_at"), LastLogin: r.Int64("last_login")}
		if seen, ok := gme.LastActivity(p.ID); ok {
			p.LastSeen = seen.Last
			p.Online = now-seen.Last < int64(OnlineWindow.Seconds())
		}
		byID[p.ID] = len(all)
		all = append(all, p)
	}
	// The search: the order of SearchPlayers (best first); without a search, the most
	// recently active first.
	var ordered []PlayerRow
	if f.Query != "" {
		hits, err := s.SearchPlayers(ctx, f.Query, 0)
		if err != nil {
			return 0, nil, err
		}
		for _, h := range hits {
			if i, ok := byID[h.ID]; ok {
				p := all[i]
				p.Match = h.Match
				ordered = append(ordered, p)
			}
		}
	} else {
		ordered = all
		slices.SortStableFunc(ordered, func(a, b PlayerRow) int { return cmp.Compare(b.Last(), a.Last()) })
	}
	out = []PlayerRow{}
	for _, p := range ordered {
		switch {
		case f.MinLevel > 0 && p.Level < f.MinLevel,
			f.MaxLevel > 0 && p.Level > f.MaxLevel,
			f.ActiveSince > 0 && p.Last() < f.ActiveSince,
			f.WithAccount && p.AccountName == "",
			f.Sandbox == "exclude" && p.SandboxAt > 0,
			f.Sandbox == "only" && p.SandboxAt == 0:
			continue
		}
		if total >= f.Offset && (f.Limit <= 0 || len(out) < f.Limit) {
			out = append(out, p)
		}
		total++
	}
	return total, out, nil
}
