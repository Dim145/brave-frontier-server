package admincore

// Players: list, sheet and search (by id, name, Friend ID, username and gumi id).
// Read-only: no "read that writes" of the game is called here.

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
)

// PlayerSummary is a player in a list.
type PlayerSummary struct {
	ID       string
	Username string
	Level    int64
}

// ListPlayers returns the players whose name or id contains q (case-insensitive), by id;
// total counts all those that match. The filter is done in Go: a private server has a few
// hundred accounts, and it avoids any LIKE to translate.
func (s *Service) ListPlayers(ctx context.Context, q string, limit, offset int) (total int, out []PlayerSummary, err error) {
	defer db.Recover(&err)
	q = strings.ToLower(strings.TrimSpace(q))
	rows, err := s.db.Exec(ctx, "SELECT id, username, level FROM user_info ORDER BY id;")
	if err != nil {
		return 0, nil, err
	}
	out = []PlayerSummary{}
	for _, row := range rows.Rows() {
		p := PlayerSummary{ID: row.String("id"), Username: row.String("username"), Level: row.Int64("level")}
		if q != "" && !strings.Contains(strings.ToLower(p.Username), q) && !strings.Contains(strings.ToLower(p.ID), q) {
			continue
		}
		if total >= offset && len(out) < limit {
			out = append(out, p)
		}
		total++
	}
	return total, out, nil
}

// PlayerDetail is a player's sheet (user_info and counters).
type PlayerDetail struct {
	ID                string
	GumiUserID        string
	Username          string
	Level             int64
	Exp               int64
	Gems              int64
	Zel               int64
	Karma             int64
	EnergyStored      int64
	EnergyFullTs      int64
	BraveCoin         int64
	FriendPoints      int64
	SummonTickets     int64
	RainbowCoins      int64
	ColosseumTickets  int64
	GuildTokens       int64
	TutorialStatus    int64
	MaxUnitCount      int64
	MaxWarehouseCount int64
	MaxFriendCount    int64
	ActiveDeck        int64
	// EnergyKnown: the level table is loaded, Energy and EnergySecondsUntilFull are
	// derived like the game (recharge since energy_full_ts).
	EnergyKnown            bool
	Energy                 uint32
	EnergySecondsUntilFull int64
	UnitsOwned             int64
	GiftsUnclaimed         int64
}

// GetPlayer returns a player's sheet; ErrNoPlayer if the player does not exist.
func (s *Service) GetPlayer(ctx context.Context, id string) (p *PlayerDetail, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx,
		"SELECT id, gumi_user_id, username, level, exp, gems, zel, karma, energy, energy_full_ts,"+
			" brave_coin, friend_points, summon_tickets, rainbow_coins, colosseum_tickets, guild_tokens,"+
			" tutorial_status, max_unit_count, max_warehouse_count, max_friend_count, active_deck"+
			" FROM user_info WHERE id = $1;", id)
	if err != nil {
		return nil, err
	}
	if rows.Empty() {
		return nil, ErrNoPlayer
	}
	row := rows.At(0)
	p = &PlayerDetail{
		ID: row.String("id"), GumiUserID: row.String("gumi_user_id"), Username: row.String("username"),
		Level: row.Int64("level"), Exp: row.Int64("exp"), Gems: row.Int64("gems"), Zel: row.Int64("zel"),
		Karma: row.Int64("karma"), EnergyStored: row.Int64("energy"), EnergyFullTs: row.Int64("energy_full_ts"),
		BraveCoin: row.Int64("brave_coin"), FriendPoints: row.Int64("friend_points"),
		SummonTickets: row.Int64("summon_tickets"), RainbowCoins: row.Int64("rainbow_coins"),
		ColosseumTickets: row.Int64("colosseum_tickets"), GuildTokens: row.Int64("guild_tokens"),
		TutorialStatus: row.Int64("tutorial_status"), MaxUnitCount: row.Int64("max_unit_count"),
		MaxWarehouseCount: row.Int64("max_warehouse_count"), MaxFriendCount: row.Int64("max_friend_count"),
		ActiveDeck: row.Int64("active_deck"),
	}
	// The current energy, derived like the game (recharge since energy_full_ts). Without a
	// loaded level table (empty cache), only the stored value is known.
	if c := cache.Instance(); c != nil && len(c.InitializeResp().Progression) > 0 {
		energy := uint32(p.EnergyStored)
		p.EnergySecondsUntilFull = int64(gme.UserEnergy.Derive(uint32(p.Level), uint64(p.EnergyFullTs), &energy))
		p.Energy, p.EnergyKnown = energy, true
	}
	units, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM user_units WHERE user_id = $1;", id)
	if err != nil {
		return nil, err
	}
	p.UnitsOwned = units.At(0).Int64("n")
	gifts, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = $1 AND is_receipt = 0;", id)
	if err != nil {
		return nil, err
	}
	p.GiftsUnclaimed = gifts.At(0).Int64("n")
	return p, nil
}

// PlayerName returns a player's name; ErrNoPlayer if the player does not exist.
func (s *Service) PlayerName(ctx context.Context, id string) (name string, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT username FROM user_info WHERE id = $1;", id)
	if err != nil {
		return "", err
	}
	if rows.Empty() {
		return "", ErrNoPlayer
	}
	return rows.At(0).String("username"), nil
}

// PlayerHit is a player found by SearchPlayers.
type PlayerHit struct {
	ID          string
	Username    string
	Level       int64
	FriendID    string // public 9-digit Friend ID ("" before the first login)
	GumiUserID  string
	AccountName string // username account (player_accounts), "" without an account
	Match       string // what matched: id, friend_id, username, gumi, name
	Exact       bool   // the query is exactly this field
}

// MatchLabel returns what matched.
func (h PlayerHit) MatchLabel() i18n.Msg {
	switch h.Match {
	case "id":
		return tr.N("id")
	case "friend_id":
		return tr.N("Friend ID")
	case "username":
		return tr.N("username")
	case "gumi":
		return tr.N("gumi id")
	}
	return tr.N("name")
}

// digitsOnly returns the digits of s, if it has only digits and separators (spaces,
// dots, dashes); "" otherwise.
func digitsOnly(s string) string {
	var b strings.Builder
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			b.WriteRune(c)
		case c == ' ' || c == '.' || c == '-' || c == ' ' || c == ' ':
		default:
			return ""
		}
	}
	return b.String()
}

// SearchPlayers returns the players matching q, best first: exact id, Friend ID,
// username or gumi id; then the exact name; then a prefix of the id, name or
// username; then the name or username containing q. Case-insensitive; a Friend ID
// can be written with spaces.
func (s *Service) SearchPlayers(ctx context.Context, q string, limit int) (out []PlayerHit, err error) {
	defer db.Recover(&err)
	q = strings.TrimSpace(q)
	if len(q) > 64 {
		q = q[:64]
	}
	q = strings.ToValidUTF8(q, "") // a character cut in two, or bytes that are no text: PostgreSQL refuses them
	lq := strings.ToLower(q)
	digits := digitsOnly(q)
	if lq == "" {
		return []PlayerHit{}, nil
	}
	rows, err := s.db.Exec(ctx,
		"SELECT u.id AS id, u.username AS username, u.level AS level, COALESCE(u.friend_id, '') AS friend_id,"+
			" u.gumi_user_id AS gumi_user_id, COALESCE(a.username, '') AS account_name"+
			" FROM user_info u LEFT JOIN player_accounts a ON a.user_id = u.id ORDER BY u.id;")
	if err != nil {
		return nil, err
	}
	type scored struct {
		hit   PlayerHit
		score int
	}
	var hits []scored
	for _, row := range rows.Rows() {
		h := PlayerHit{ID: row.String("id"), Username: row.String("username"), Level: row.Int64("level"),
			FriendID: row.String("friend_id"), GumiUserID: row.String("gumi_user_id"), AccountName: row.String("account_name")}
		lid, lname, laccount, lgumi := strings.ToLower(h.ID), strings.ToLower(h.Username), strings.ToLower(h.AccountName), strings.ToLower(h.GumiUserID)
		score := -1
		switch {
		case lid == lq:
			score, h.Match = 0, "id"
		case digits != "" && h.FriendID != "" && h.FriendID == digits:
			score, h.Match = 0, "friend_id"
		case laccount != "" && laccount == lq:
			score, h.Match = 1, "username"
		case lgumi != "" && lgumi == lq:
			score, h.Match = 1, "gumi"
		case lname == lq:
			score, h.Match = 2, "name"
		case strings.HasPrefix(lid, lq):
			score, h.Match = 3, "id"
		case strings.HasPrefix(lname, lq):
			score, h.Match = 3, "name"
		case laccount != "" && strings.HasPrefix(laccount, lq):
			score, h.Match = 3, "username"
		case digits != "" && len(digits) >= 3 && strings.HasPrefix(h.FriendID, digits):
			score, h.Match = 4, "friend_id"
		case strings.Contains(lname, lq):
			score, h.Match = 5, "name"
		case laccount != "" && strings.Contains(laccount, lq):
			score, h.Match = 5, "username"
		}
		if score >= 0 {
			h.Exact = score <= 2
			hits = append(hits, scored{h, score})
		}
	}
	// Stable sort by rank: at equal rank, the order of the ids (that of the query).
	slices.SortStableFunc(hits, func(a, b scored) int { return cmp.Compare(a.score, b.score) })
	out = []PlayerHit{}
	for _, h := range hits {
		if limit > 0 && len(out) >= limit {
			break
		}
		out = append(out, h.hit)
	}
	return out, nil
}

// FindPlayer returns the player that ref exactly designates (id, Friend ID, username or
// gumi id; not the name, which is not unique); ErrNoPlayer otherwise, also when ref
// designates two players at the same rank (one's username is another's gumi id).
func (s *Service) FindPlayer(ctx context.Context, ref string) (PlayerHit, error) {
	hits, err := s.SearchPlayers(ctx, ref, 2)
	if err != nil {
		return PlayerHit{}, err
	}
	if len(hits) == 0 || !hits[0].Exact || hits[0].Match == "name" {
		return PlayerHit{}, ErrNoPlayer
	}
	if len(hits) == 2 && hits[1].Exact && hits[1].Match != "name" && matchRank(hits[1].Match) == matchRank(hits[0].Match) {
		return PlayerHit{}, ErrNoPlayer
	}
	return hits[0], nil
}

// matchRank is the rank SearchPlayers gives an exact match of this kind.
func matchRank(match string) int {
	switch match {
	case "id", "friend_id":
		return 0
	case "username", "gumi":
		return 1
	}
	return 2
}
