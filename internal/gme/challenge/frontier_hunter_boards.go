package challenge

// Port of gme/common/FrontierHunterBoards.cpp: the Frontier Hunter ranking boards
// (ChallengeRanking).

import (
	"context"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/gme"
)

// boardExpression is detail::boardExpression(rankType, missionId), the ranked value and the
// instant it was reached; empty for a board nothing counts (207 "helped").
func boardExpression(rankType int32, missionID string) boardSQL {
	if rankType == kRankTotal {
		return boardSQL{"SUM(service)", "MAX(service_at)"}
	}
	if rankType >= kRankQuestFirst && rankType <= kRankQuestLast {
		mission := itoa(parseInt(missionID, 0))
		return boardSQL{"MAX(CASE WHEN mission_id = " + mission + " THEN best_score ELSE 0 END)",
			"MAX(CASE WHEN mission_id = " + mission + " THEN best_at ELSE 0 END)"}
	}
	switch rankType {
	case 201:
		return boardSQL{"SUM(sparks)", "MAX(sparks_at)"}
	case 202:
		return boardSQL{"SUM(overkills)", "MAX(overkills_at)"}
	case 203:
		return boardSQL{"SUM(multikills)", "MAX(multikills_at)"}
	case 204:
		return boardSQL{"SUM(bbkills)", "MAX(bbkills_at)"}
	case 205:
		return boardSQL{"SUM(oneturns)", "MAX(oneturns_at)"}
	case 206:
		return boardSQL{"SUM(runs)", "MAX(runs_at)"}
	}
	return boardSQL{} // 207 "helped": nothing counts it
}

// boardTable returns a week's board as a CTE. Only players with Frontier Service that week are
// placed in it (those who can claim it), and from a single pool (Sandbox): pools and prizes
// never mix.
func boardTable(board boardSQL, sandbox bool) string {
	return "WITH t AS (SELECT user_id, " + board.value + " AS v, " + board.reached + " AS ts" +
		" FROM user_frohun_scores WHERE cycle = $1" + gme.Sandbox.PoolSQL("user_id", sandbox) +
		" GROUP BY user_id HAVING SUM(service) > 0) "
}

// placing is detail::placing(database, userId, cycle, expression), a player's value and
// position on a week's board. A tie goes to the first to arrive, then to the player id:
// positions are unique.
func placing(ctx context.Context, database db.Database, userID string, cycle int64, expression boardSQL) (placingResult, error) {
	var result placingResult
	if expression.empty() {
		return result, nil
	}
	sandboxed, err := gme.Sandbox.IsOn(ctx, database, userID)
	if err != nil {
		return result, err
	}
	rows, err := database.Exec(ctx,
		boardTable(expression, sandboxed)+
			"SELECT me.v AS v, (SELECT COUNT(*) FROM t o WHERE o.v > 0 AND (o.v > me.v"+
			" OR (o.v = me.v AND (o.ts < me.ts OR (o.ts = me.ts AND o.user_id < me.user_id))))) + 1 AS r"+
			" FROM t me WHERE me.user_id = $2;",
		cycle, userID)
	if err != nil {
		return result, err
	}
	if rows.Empty() || rows.At(0).IsNull("v") {
		return result, nil
	}
	result.value = rows.At(0).Int64("v")
	if result.value > 0 {
		result.rank = rows.At(0).Int32("r")
	}
	return result, nil
}

// topOfBoard is detail::topOfBoard(database, cycle, expression, limit, sandbox), the top of a
// week's board, best first, within a pool.
func topOfBoard(ctx context.Context, database db.Database, cycle int64, expression boardSQL, limit int32, sandbox bool) ([]boardEntry, error) {
	var out []boardEntry
	if expression.empty() {
		return out, nil
	}
	rows, err := database.Exec(ctx,
		boardTable(expression, sandbox)+
			"SELECT t.user_id AS user_id, t.v AS v,"+
			" (SELECT SUM(runs) FROM user_frohun_scores s WHERE s.cycle = $1 AND s.user_id = t.user_id) AS runs"+
			" FROM t WHERE t.v > 0 ORDER BY t.v DESC, t.ts ASC, t.user_id ASC LIMIT $2;",
		cycle, int64(limit))
	if err != nil {
		return nil, err
	}
	var order int32
	for _, row := range rows.Rows() {
		var runs int64
		if !row.IsNull("runs") {
			runs = row.Int64("runs")
		}
		order++
		out = append(out, boardEntry{userID: row.String("user_id"), value: row.Int64("v"), runs: runs, order: order})
	}
	return out, nil
}

// profile is detail::Profile, the name, level and leader of a player on the boards.
type profile struct {
	name   string
	level  int32
	unitID string
	unitLv int32
}

func newProfile() profile { return profile{name: "Summoner", level: 1, unitID: "10017", unitLv: 1} }

// loadProfiles is detail::loadProfiles(database, userIds), the names, levels and leaders of the
// players on the boards, in one query (unsafe ids dropped).
func loadProfiles(ctx context.Context, database db.Database, userIDs []string) (map[string]profile, error) {
	out := map[string]profile{}
	ids := append([]string(nil), userIDs...)
	sort.Strings(ids) // std::set: byte order
	list := ""
	for i, id := range ids {
		if i > 0 && ids[i-1] == id || !safeID(id) {
			continue
		}
		if list == "" {
			list += "'"
		} else {
			list += ",'"
		}
		list += id + "'"
	}
	if list == "" {
		return out, nil
	}
	// The leader of the active quest squad, as loadPlayerCard picks it.
	rows, err := database.Exec(ctx,
		"SELECT i.id AS id, i.username AS name, i.level AS level,"+
			" (SELECT CAST(u.unit_id AS TEXT) || ':' || u.unit_lvl FROM user_units u"+
			"  LEFT JOIN user_decks d ON d.user_id = i.id AND d.user_unit_id = u.user_unit_id"+
			"   AND d.deck_type = 1 AND d.deck_num = i.active_deck AND d.member_type = 0"+
			"  WHERE u.user_id = i.id ORDER BY (d.user_unit_id IS NOT NULL) DESC, u.unit_lvl DESC LIMIT 1) AS leader"+
			" FROM user_info i WHERE i.id IN ("+list+");")
	if err != nil {
		return nil, err
	}
	for _, row := range rows.Rows() {
		p := newProfile()
		if !row.IsNull("name") {
			p.name = row.String("name")
		}
		if !row.IsNull("level") {
			p.level = row.Int32("level")
		}
		if !row.IsNull("leader") {
			parts := split(row.String("leader"), ':')
			if len(parts) == 2 && parseInt(parts[0], 0) > 0 {
				p.unitID = parts[0]
				p.unitLv = int32(max(parseInt(parts[1], 1), 1))
			}
		}
		out[row.String("id")] = p
	}
	return out, nil
}

// boardRow is detail::boardRow, a Hmiwj75u row (ChallengeRankingResponse::readParam).
func boardRow(entry boardEntry, p profile, infoType, rankType int32, missionID string) string {
	row := "{"
	row += `"h7eY3sAK":` + jsonText(entry.userID)
	row += `,"B5JQyV8j":` + jsonText(p.name)
	row += `,"2Fh3J7ng":` + str(int64(p.level))
	row += `,"pn16CNah":` + jsonText(p.unitID)
	row += `,"4A6LzBxr":` + str(int64(p.unitLv))
	row += `,"U4pMNjy0":` + str(entry.value) // the sort key and the PT column
	row += `,"pG2n1A28":` + str(0)           // formatted, never drawn
	row += `,"2Cn0bWt9":` + str(entry.runs)  // the participation column
	row += `,"vV4P53m7":` + str(int64(entry.order))
	row += `,"NH65Wj0f":` + str(int64(infoType)) // 0 friends, 1 total, 2 MVP
	row += `,"9w5e3ZJB":` + str(int64(rankType))
	row += `,"j28VNcUW":` + jsonText(missionID)
	row += `,"2pAyFjmZ":` + str(1)
	row += `,"jkldTrhL":` + str(0)
	row += `,"9i2xhMaJ":` + str(1)
	row += `,"iNy0ZU5M":` + str(1)
	row += `,"btZizNep":"1","RVVgyuor":"1"}`
	return row
}

// Intended deviation (review 127, 4-03): ChallengeRanking recomputed on every request the top
// of every board of the week (the total, and one per challenge_mvp_mst row), and the player's
// position on each MVP board: about twenty aggregates of user_frohun_scores over the whole
// week, on the single connection, which a modified client could resend in a loop (C++:
// ChallengeRanking.cpp, same aggregates). For this handler (KeptRankingJSON), these results,
// taken from the same queries, are kept per database, and served as long as no run has been
// settled since (SettleRun calls BoardsChanged), for kBoardsTTL at most. A write by another
// path (admin, deletion of a player, switch to Sandbox) therefore shows up at the latest
// kBoardsTTL later. The admin (RankingJSON) always recomputes everything.
const kBoardsTTL = 30 * time.Second

// kMaxKeptPlaces is the number of kept positions (one per player and per MVP board); beyond it,
// the cache starts over from zero.
const kMaxKeptPlaces = 50_000

// boardsKey is a board top (empty userID) or a player's position.
type boardsKey struct {
	cycle   int64
	sandbox bool
	board   boardSQL
	limit   int32
	userID  string
}

// boardsMemo holds the results kept for a database, at one generation.
type boardsMemo struct {
	owner  db.Database
	gen    uint64
	since  time.Time
	tops   map[boardsKey][]boardEntry
	places map[boardsKey]placingResult
}

var (
	boardsGen  atomic.Uint64 // advanced by each settled run (BoardsChanged)
	boardsMu   sync.Mutex    // guards boardsKept and its tables
	boardsKept *boardsMemo
)

// BoardsChanged reports that user_frohun_scores has just changed (SettleRun); the next rankings
// are recomputed.
func (frohunNS) BoardsChanged() { boardsGen.Add(1) }

// keptBoards returns the valid cache for database, nil outside a database (a transaction sees
// its own writes, which are not kept). The generation is read here: a settled run advances it
// before its commit, which precedes any request for this ranking.
func keptBoards(database db.Database) *boardsMemo {
	if _, ok := database.(*db.DB); !ok {
		return nil
	}
	gen, now := boardsGen.Load(), gme.SystemClock()
	boardsMu.Lock()
	defer boardsMu.Unlock()
	m := boardsKept
	stale := m == nil || m.owner != database || m.gen != gen || len(m.places) >= kMaxKeptPlaces
	if !stale {
		age := now.Sub(m.since) // gme's clock can go backwards (tests)
		stale = age < 0 || age >= kBoardsTTL
	}
	if stale {
		m = &boardsMemo{owner: database, gen: gen, since: now,
			tops: map[boardsKey][]boardEntry{}, places: map[boardsKey]placingResult{}}
		boardsKept = m
	}
	return m
}

// keptTopOfBoard is topOfBoard, kept in memo (if it is not nil). The returned list is shared:
// its capacity is its length, an append copies it.
func keptTopOfBoard(ctx context.Context, database db.Database, memo *boardsMemo, cycle int64, expression boardSQL,
	limit int32, sandbox bool) ([]boardEntry, error) {
	if memo == nil {
		return topOfBoard(ctx, database, cycle, expression, limit, sandbox)
	}
	key := boardsKey{cycle: cycle, sandbox: sandbox, board: expression, limit: limit}
	boardsMu.Lock()
	entries, ok := memo.tops[key]
	boardsMu.Unlock()
	if ok {
		return entries, nil
	}
	entries, err := topOfBoard(ctx, database, cycle, expression, limit, sandbox)
	if err != nil {
		return nil, err
	}
	entries = slices.Clip(entries)
	boardsMu.Lock()
	memo.tops[key] = entries
	boardsMu.Unlock()
	return entries, nil
}

// keptPlacing is placing, kept in memo (if it is not nil); sandbox is the player's pool, which
// placing rereads.
func keptPlacing(ctx context.Context, database db.Database, memo *boardsMemo, userID string, cycle int64,
	expression boardSQL, sandbox bool) (placingResult, error) {
	if memo == nil {
		return placing(ctx, database, userID, cycle, expression)
	}
	key := boardsKey{cycle: cycle, sandbox: sandbox, board: expression, userID: userID}
	boardsMu.Lock()
	result, ok := memo.places[key]
	boardsMu.Unlock()
	if ok {
		return result, nil
	}
	result, err := placing(ctx, database, userID, cycle, expression)
	if err != nil {
		return result, err
	}
	boardsMu.Lock()
	memo.places[key] = result
	boardsMu.Unlock()
	return result, nil
}

// RankingJSON is rankingJson(database, userId), the Hmiwj75u board: friends, total and MVP of
// the lobby's week, all recomputed (admin, tests).
func (frohunNS) RankingJSON(ctx context.Context, database db.Database, userID string) (string, error) {
	return rankingJSON(ctx, database, userID, false)
}

// KeptRankingJSON is RankingJSON for ChallengeRanking, which the client can resend in a loop:
// board tops and positions kept (keptBoards).
func (frohunNS) KeptRankingJSON(ctx context.Context, database db.Database, userID string) (string, error) {
	return rankingJSON(ctx, database, userID, true)
}

func rankingJSON(ctx context.Context, database db.Database, userID string, keep bool) (string, error) {
	lobby, err := Frohun.LoadLobbyState(ctx, database, userID)
	if err != nil {
		return "", err
	}
	cycle := lobby.Cycle
	data := eventDataOf(Frohun.EventAt(cycle)) // the week's event (rotation, extension X30)
	sandboxed, err := gme.Sandbox.IsOn(ctx, database, userID)
	if err != nil {
		return "", err
	}
	var memo *boardsMemo
	if keep {
		memo = keptBoards(database)
	}

	type board struct {
		infoType  int32
		rankType  int32
		missionID string
		entries   []boardEntry
	}
	var boards []board
	people := []string{userID}
	listed := func(entries []boardEntry) bool {
		for _, e := range entries {
			if e.userID == userID {
				return true
			}
		}
		return false
	}

	// The total board (InfoType 1), plus the player's position below the top 30. A player
	// without a position has no row: the screen copies its RankOrder into the header,
	// and without a row it keeps the 0 of s7A3bGLe, which hides the rank.
	{
		entries, err := keptTopOfBoard(ctx, database, memo, cycle, boardExpression(kRankTotal, "0"), kBoardRows, sandboxed)
		if err != nil {
			return "", err
		}
		b := board{1, 0, "0", entries}
		if !listed(b.entries) && lobby.Order > 0 {
			runs, err := database.Exec(ctx,
				"SELECT COALESCE(SUM(runs), 0) AS n FROM user_frohun_scores WHERE user_id = $1 AND cycle = $2;",
				userID, cycle)
			if err != nil {
				return "", err
			}
			b.entries = append(b.entries, boardEntry{userID, lobby.Search, runs.At(0).Int64("n"), lobby.Order})
		}
		boards = append(boards, b)
	}

	// The friends board (InfoType 0): the real friends and the player, by service.
	{
		friends := ""
		rels, err := database.Exec(ctx,
			"SELECT other_id FROM user_relations WHERE user_id = $1 AND state = 1"+
				gme.Sandbox.PoolSQL("other_id", sandboxed)+";", userID)
		if err != nil {
			return "", err
		}
		for _, row := range rels.Rows() {
			id := row.String("other_id")
			if !safeID(id) {
				continue
			}
			friends += ",'" + id + "'"
		}
		rows, err := database.Exec(ctx,
			"SELECT user_id, SUM(service) AS v, SUM(runs) AS runs FROM user_frohun_scores"+
				" WHERE cycle = $1 AND user_id IN ($2"+friends+") GROUP BY user_id"+
				" HAVING SUM(service) > 0 OR user_id = $2 ORDER BY v DESC, MAX(service_at) ASC LIMIT "+
				itoa(kFriendRows)+";",
			cycle, userID)
		if err != nil {
			return "", err
		}
		b := board{0, 0, "0", nil}
		self := false
		for _, row := range rows.Rows() {
			id := row.String("user_id")
			self = self || id == userID
			b.entries = append(b.entries, boardEntry{id, row.Int64("v"), row.Int64("runs"), int32(len(b.entries) + 1)})
		}
		if !self {
			b.entries = append(b.entries, boardEntry{userID, 0, 0, int32(len(b.entries) + 1)})
		}
		boards = append(boards, b)
	}

	// The MVP boards (InfoType 2), one per challenge_mvp_mst row of the event.
	for _, mvp := range data.mvpBoards {
		expression := boardExpression(mvp.rankType, mvp.missionID)
		if expression.empty() {
			continue
		}
		entries, err := keptTopOfBoard(ctx, database, memo, cycle, expression, kBoardRows, sandboxed)
		if err != nil {
			return "", err
		}
		b := board{2, mvp.rankType, mvp.missionID, entries}
		if len(b.entries) == 0 {
			continue
		}
		if !listed(b.entries) {
			mine, err := keptPlacing(ctx, database, memo, userID, cycle, expression, sandboxed)
			if err != nil {
				return "", err
			}
			order := kUnplacedOrder
			if mine.rank > 0 {
				order = mine.rank
			}
			b.entries = append(b.entries, boardEntry{userID, mine.value, 0, order})
		}
		boards = append(boards, b)
	}

	for _, b := range boards {
		for _, entry := range b.entries {
			people = append(people, entry.userID)
		}
	}
	profiles, err := loadProfiles(ctx, database, people)
	if err != nil {
		return "", err
	}

	out := "["
	for _, b := range boards {
		for _, entry := range b.entries {
			p, ok := profiles[entry.userID]
			if !ok {
				p = newProfile()
			}
			if len(out) > 1 {
				out += ","
			}
			out += boardRow(entry, p, b.infoType, b.rankType, b.missionID)
		}
	}
	out += "]"
	return out, nil
}
