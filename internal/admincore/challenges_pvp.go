package admincore

// Colosseum and Arena as seen by the admin (batch W13, docs/web/challenges.md), read-only: the
// Colosseum season (the calendar month of the game clock, switching on the 1st at midnight, server
// time zone), its rankings per class, the Arena and its ranking, and a player's state.
//
// The positions are the game's: 1 + the number of players who have strictly more
// points, in the same pool (Sandbox or normal). Nothing is written: Colosseum.Sync
// (the day's tickets, closing of a finished season, season gift) and Arena.SyncOrbs are
// never used for a display; a class left on a finished season is shown
// as it is in the database, with its season.

import (
	"context"
	"sort"
	"strconv"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/i18n"
)

// PvpBoardRows is the number of rows of a Colosseum or Arena ranking.
const PvpBoardRows = 30

// ColosseumClassInfo is a Colosseum class (colosseum_class_mst).
type ColosseumClassInfo struct {
	ID      int64
	Name    i18n.Msg // the table's name (a plain text), or one made by the server
	MaxCost int64    // allowed squad cost
}

// ColosseumClasses returns the Colosseum classes, from 1 to challenge.ColosseumClassCount.
func ColosseumClasses() []ColosseumClassInfo {
	var out []ColosseumClassInfo
	for id := int32(1); id <= challenge.ColosseumClassCount; id++ {
		out = append(out, ColosseumClassInfo{ID: int64(id), Name: Plain(challenge.Colosseum.ClassName(id)),
			MaxCost: int64(challenge.Colosseum.MaxUnitCost(id))})
	}
	return out
}

// PvpEntry is a row of a ranking.
type PvpEntry struct {
	UserID  string
	Name    string
	Level   int64
	Points  int64
	Battles int64
	Wins    int64
	Rank    int64 // arena rank (arena_rank_mst)
	Order   int64 // position: 1 + those who have more points
	// Closed: an archived season position (the player has come back since the season ended).
	Closed bool
}

// ColosseumBoard is the ranking of a class for a season.
type ColosseumBoard struct {
	Class   ColosseumClassInfo
	Entries []PvpEntry
	Ranked  int
}

// ColosseumSeason is a Colosseum season in a pool.
type ColosseumSeason struct {
	ID      string // "YYYYMM"
	Title   string
	Starts  int64
	Ends    int64
	Current bool
	Sandbox bool
	Boards  []ColosseumBoard
	Players int // ranked players, all classes combined
	// Past: the past seasons with archived positions, most recent first.
	Past []string
}

// ColosseumSeasonNow returns the current season ("YYYYMM", game clock).
func ColosseumSeasonNow() string { return challenge.Colosseum.CurrentSeason() }

// ColosseumTitle returns the title of a season ("December 2026"), as the game writes it.
func ColosseumTitle(id string) string { return challenge.Colosseum.SeasonTitle(id) }

// colosseumBounds returns the start and end of a "YYYYMM" season: the 1st of the month at midnight
// (server time zone) to the 1st of the next month; false for any other text.
func colosseumBounds(id string) (starts, ends int64, ok bool) {
	if len(id) != 6 {
		return 0, 0, false
	}
	year, err1 := strconv.Atoi(id[:4])
	month, err2 := strconv.Atoi(id[4:])
	if err1 != nil || err2 != nil || year < 2000 || year > 9999 || month < 1 || month > 12 {
		return 0, 0, false
	}
	return gme.GameDayStart(gme.GameDayDate(year, time.Month(month), 1)),
		gme.GameDayStart(gme.GameDayDate(year, time.Month(month)+1, 1)), true
}

// ValidColosseumSeason reports whether id is a "YYYYMM" season.
func ValidColosseumSeason(id string) bool {
	_, _, ok := colosseumBounds(id)
	return ok
}

// rankByPoints returns the rows by descending points, each one's position the game's way
// (1 + those who have strictly more points), keeping the first limit ones.
func rankByPoints(entries []PvpEntry, limit int) ([]PvpEntry, int) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Points != entries[j].Points {
			return entries[i].Points > entries[j].Points
		}
		return entries[i].UserID < entries[j].UserID
	})
	for i := range entries {
		entries[i].Order = int64(i + 1)
		if i > 0 && entries[i].Points == entries[i-1].Points {
			entries[i].Order = entries[i-1].Order
		}
	}
	ranked := len(entries)
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries, ranked
}

// pvpProfiles returns name, level and pool of the players of a query (id, username, level,
// sandbox_at).
func pvpProfiles(rows db.Result) (map[string]PvpEntry, map[string]bool) {
	profiles, sandboxed := map[string]PvpEntry{}, map[string]bool{}
	for _, p := range rows.Rows() {
		profiles[p.String("id")] = PvpEntry{Name: p.String("username"), Level: p.Int64("level")}
		sandboxed[p.String("id")] = p.Int64("sandbox_at") > 0
	}
	return profiles, sandboxed
}

// ColosseumSeason returns season id in a pool: one ranking per class. For the current
// season, the players who fought in it; for a finished season, the archived positions
// and the players who have not come back since (like finalPosition).
func (s *Service) ColosseumSeason(ctx context.Context, id string, sandbox bool) (season ColosseumSeason, err error) {
	defer db.Recover(&err)
	starts, ends, ok := colosseumBounds(id)
	if !ok {
		return season, invalid("bad_season", tr.N("season expected: YYYYMM"))
	}
	season = ColosseumSeason{ID: id, Title: challenge.Colosseum.SeasonTitle(id), Starts: starts, Ends: ends,
		Current: id == challenge.Colosseum.CurrentSeason(), Sandbox: sandbox}
	live, err := s.db.Exec(ctx,
		"SELECT user_id, class_id, points, season_battle_cnt, win_cnt FROM user_colosseum_class"+
			" WHERE season_id = $1 AND season_battle_cnt > 0;", id)
	if err != nil {
		return season, err
	}
	archived, err := s.db.Exec(ctx, "SELECT user_id, class_id, points, battle_cnt FROM user_colosseum_season WHERE season_id = $1;", id)
	if err != nil {
		return season, err
	}
	people, err := s.db.Exec(ctx,
		"SELECT id, username, level, sandbox_at FROM user_info WHERE id IN (SELECT user_id FROM user_colosseum_class WHERE season_id = $1)"+
			" OR id IN (SELECT user_id FROM user_colosseum_season WHERE season_id = $1);", id)
	if err != nil {
		return season, err
	}
	profiles, sandboxed := pvpProfiles(people)
	byClass := map[int64][]PvpEntry{}
	seen := map[string]bool{}
	add := func(r db.Row, battles string, closed bool) {
		user := r.String("user_id")
		if sandboxed[user] != sandbox {
			return
		}
		e := profiles[user]
		e.UserID, e.Points, e.Battles, e.Closed = user, r.Int64("points"), r.Int64(battles), closed
		byClass[r.Int64("class_id")] = append(byClass[r.Int64("class_id")], e)
		seen[user] = true
	}
	for _, r := range archived.Rows() {
		add(r, "battle_cnt", true)
	}
	for _, r := range live.Rows() {
		add(r, "season_battle_cnt", false)
	}
	season.Players = len(seen)
	for _, class := range ColosseumClasses() {
		board := ColosseumBoard{Class: class}
		board.Entries, board.Ranked = rankByPoints(byClass[class.ID], PvpBoardRows)
		season.Boards = append(season.Boards, board)
	}
	past, err := s.db.Exec(ctx, "SELECT DISTINCT season_id FROM user_colosseum_season ORDER BY season_id DESC LIMIT 24;")
	if err != nil {
		return season, err
	}
	for _, r := range past.Rows() {
		season.Past = append(season.Past, r.String("season_id"))
	}
	return season, nil
}

// ColosseumStats is the Colosseum in figures.
type ColosseumStats struct {
	Players     int64 // players who entered the Colosseum
	OpenBattles int64
}

// ColosseumStats returns the players who entered the Colosseum and the open battles.
func (s *Service) ColosseumStats(ctx context.Context) (st ColosseumStats, err error) {
	defer db.Recover(&err)
	players, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM user_colosseum;")
	if err != nil {
		return st, err
	}
	battles, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM colosseum_battle WHERE status = 0;")
	if err != nil {
		return st, err
	}
	st.Players, st.OpenBattles = players.At(0).Int64("n"), battles.At(0).Int64("n")
	return st, nil
}

// PlayerColosseumClass is a Colosseum class for a player.
type PlayerColosseumClass struct {
	Class         ColosseumClassInfo
	SeasonID      string // the row's season; a finished season: the player has not come back
	Stale         bool
	Points        int64
	SeasonBattles int64
	Battles       int64
	Wins          int64
	Position      int64 // live position in the current season, 0 without a battle
	OpenBattle    string
}

// PlayerPastSeason is an archived season position.
type PlayerPastSeason struct {
	SeasonID string
	Title    string
	Class    string
	Position int64
	Points   int64
}

// PlayerColosseum is a player's Colosseum.
type PlayerColosseum struct {
	Known    bool // they entered the Colosseum (user_colosseum row)
	CBP      int64
	TotalCBP int64
	Tickets  int64
	Stage    int64 // the chest of the CBP exchange they are at
	Season   string
	Classes  []PlayerColosseumClass
	Past     []PlayerPastSeason
}

// PlayerArena is a player's Arena.
type PlayerArena struct {
	Known       bool // they fought in the Arena (user_arena row)
	Standing    challenge.ArenaStanding
	RankName    string
	Position    int64 // position in their pool
	Orbs        int64
	OrbMax      int64
	OrbRest     int64 // seconds before the next orb
	OpenBattles int64
	Sandbox     bool
}

// OrbRestText returns the time before the next arena orb, human-readable.
func (p PlayerArena) OrbRestText() string { return minutes(p.OrbRest) }

// WinRate returns the share of battles won, in percent (0 without a battle).
func (p PlayerArena) WinRate() i18n.Msg {
	if p.Standing.BattleCnt <= 0 {
		return Plain("—")
	}
	return tr.M("%d%%", int64(p.Standing.WinCnt)*100/int64(p.Standing.BattleCnt))
}

func arenaRankName(id int64) string {
	if c := cache.Instance(); c != nil {
		for _, r := range c.InitializeResp().ArenaRanks {
			if int64(r.ID) == id {
				return r.Name
			}
		}
	}
	return ""
}

// PlayerPvp returns a player's Colosseum and Arena; ErrNoPlayer if the player does not exist.
func (s *Service) PlayerPvp(ctx context.Context, id string) (colo PlayerColosseum, arena PlayerArena, err error) {
	defer db.Recover(&err)
	info, err := s.db.Exec(ctx, "SELECT colosseum_tickets, fight_point, max_fight_point, sandbox_at FROM user_info WHERE id = $1;", id)
	if err != nil {
		return colo, arena, err
	}
	if info.Empty() {
		return colo, arena, ErrNoPlayer
	}
	row := info.At(0)
	identity := gme.UserIdentity{UserID: id}
	colo.Tickets, colo.Season = row.Int64("colosseum_tickets"), challenge.Colosseum.CurrentSeason()
	arena.Orbs, arena.OrbMax, arena.Sandbox = row.Int64("fight_point"), row.Int64("max_fight_point"), row.Int64("sandbox_at") > 0

	// Colosseum.
	me, err := s.db.Exec(ctx, "SELECT cbp, total_cbp FROM user_colosseum WHERE user_id = $1;", id)
	if err != nil {
		return colo, arena, err
	}
	if !me.Empty() {
		colo.Known, colo.CBP, colo.TotalCBP = true, me.At(0).Int64("cbp"), me.At(0).Int64("total_cbp")
	}
	stage, err := challenge.Colosseum.CurrentStage(ctx, s.db, id)
	if err != nil {
		return colo, arena, err
	}
	colo.Stage = int64(stage)
	classes, err := s.db.Exec(ctx,
		"SELECT class_id, season_id, points, season_battle_cnt, battle_cnt, win_cnt FROM user_colosseum_class WHERE user_id = $1"+
			" ORDER BY class_id;", id)
	if err != nil {
		return colo, arena, err
	}
	open, err := s.db.Exec(ctx, "SELECT class_id, battle_id FROM colosseum_battle WHERE attacker_id = $1 AND status = 0;", id)
	if err != nil {
		return colo, arena, err
	}
	byID := map[int64]ColosseumClassInfo{}
	for _, c := range ColosseumClasses() {
		byID[c.ID] = c
	}
	for _, r := range classes.Rows() {
		pc := PlayerColosseumClass{Class: byID[r.Int64("class_id")], SeasonID: r.String("season_id"), Points: r.Int64("points"),
			SeasonBattles: r.Int64("season_battle_cnt"), Battles: r.Int64("battle_cnt"), Wins: r.Int64("win_cnt")}
		if pc.Class.ID == 0 {
			pc.Class = ColosseumClassInfo{ID: r.Int64("class_id"), Name: tr.M("Class %s", r.String("class_id"))}
		}
		pc.Stale = pc.SeasonID != colo.Season
		if !pc.Stale {
			pos, err := challenge.Colosseum.LivePosition(ctx, s.db, id, int32(pc.Class.ID), int32(pc.Points), int32(pc.SeasonBattles))
			if err != nil {
				return colo, arena, err
			}
			pc.Position = int64(pos)
		}
		for _, b := range open.Rows() {
			if b.Int64("class_id") == pc.Class.ID {
				pc.OpenBattle = b.String("battle_id")
			}
		}
		colo.Classes = append(colo.Classes, pc)
	}
	past, err := challenge.Colosseum.LoadPastRankings(ctx, s.db, id)
	if err != nil {
		return colo, arena, err
	}
	for _, p := range past {
		colo.Past = append(colo.Past, PlayerPastSeason{SeasonID: p.DurationID, Title: challenge.Colosseum.SeasonTitle(p.DurationID),
			Class: challenge.Colosseum.ClassName(int32(p.ClassID)), Position: int64(p.Position), Points: int64(p.Cbp)})
	}

	// Arena.
	has, err := s.db.Exec(ctx, "SELECT 1 AS n FROM user_arena WHERE user_id = $1;", id)
	if err != nil {
		return colo, arena, err
	}
	arena.Known = !has.Empty()
	if arena.Standing, err = challenge.Arena.LoadStanding(ctx, s.db, id); err != nil {
		return colo, arena, err
	}
	arena.RankName = arenaRankName(int64(arena.Standing.RankID))
	place, err := challenge.Arena.LoadArenaInfo(ctx, s.db, identity)
	if err != nil {
		return colo, arena, err
	}
	if len(place) > 0 {
		arena.Position = int64(place[0].CurrentPosition)
	}
	rest, err := challenge.Arena.OrbRestSeconds(ctx, s.db, id)
	if err != nil {
		return colo, arena, err
	}
	arena.OrbRest = int64(rest)
	battles, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM arena_battle WHERE attacker_id = $1 AND status = 0;", id)
	if err != nil {
		return colo, arena, err
	}
	arena.OpenBattles = battles.At(0).Int64("n")
	return colo, arena, nil
}

// ArenaRankInfo is an arena rank (arena_rank_mst).
type ArenaRankInfo struct {
	ID     int64
	Name   string
	Starts int64 // points where the rank starts
	Ends   int64
}

// ArenaRanks returns the arena ranks, by id.
func ArenaRanks() []ArenaRankInfo {
	c := cache.Instance()
	if c == nil {
		return nil
	}
	var out []ArenaRankInfo
	for _, r := range c.InitializeResp().ArenaRanks {
		out = append(out, ArenaRankInfo{ID: int64(r.ID), Name: r.Name, Starts: int64(r.RankPointStart), Ends: int64(r.RankPointEnd)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ArenaBoard is the Arena ranking in a pool.
type ArenaBoard struct {
	Sandbox     bool
	Entries     []PvpEntry
	Ranked      int   // players of the pool who have an arena row
	OpenBattles int64 // open battles, all pools
	Battles     int64 // battles played in total
}

// ArenaBoard returns the Arena players by points, in a pool.
func (s *Service) ArenaBoard(ctx context.Context, sandbox bool) (b ArenaBoard, err error) {
	defer db.Recover(&err)
	b.Sandbox = sandbox
	rows, err := s.db.Exec(ctx, "SELECT user_id, rank_id, points, battle_cnt, win_cnt FROM user_arena;")
	if err != nil {
		return b, err
	}
	people, err := s.db.Exec(ctx, "SELECT id, username, level, sandbox_at FROM user_info WHERE id IN (SELECT user_id FROM user_arena);")
	if err != nil {
		return b, err
	}
	profiles, sandboxed := pvpProfiles(people)
	var entries []PvpEntry
	for _, r := range rows.Rows() {
		user := r.String("user_id")
		if sandboxed[user] != sandbox {
			continue
		}
		e := profiles[user]
		e.UserID, e.Points, e.Battles, e.Wins, e.Rank = user, r.Int64("points"), r.Int64("battle_cnt"), r.Int64("win_cnt"), r.Int64("rank_id")
		entries = append(entries, e)
		b.Battles += e.Battles
	}
	b.Entries, b.Ranked = rankByPoints(entries, PvpBoardRows)
	open, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM arena_battle WHERE status = 0;")
	if err != nil {
		return b, err
	}
	b.OpenBattles = open.At(0).Int64("n")
	return b, nil
}
