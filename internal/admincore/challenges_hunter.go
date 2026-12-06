package admincore

// Frontier Hunter as seen by the admin (batch W13, docs/web/challenges.md): the current event
// (the last row of challenge_mst, kept open by the server), its quests and its boards,
// the survey week (Monday 00:00 UTC to the following Monday) and its rankings, the
// end-of-week claims, and a player's state: Hunter Rank, service and place for the week,
// rankings as they see them, claims.
//
// Everything is read-only. A week's rankings are computed here as the game computes them
// (boardTable, topOfBoard: only players with Frontier Service, by Sandbox pool, ties to
// the first to arrive then to the id); a player's come from the game itself
// (Frohun.RankingJSON). A test compares the two.

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/i18n"
)

// HunterBoardRows is the number of rows of a board (the client draws 30).
const HunterBoardRows = 30

// Board types (challenge_mvp_mst.rank_type, challenge_rank_reward_mst.rank_type).
const (
	HunterRankTotal      = 1   // the week's Frontier Service
	HunterRankQuestFirst = 101 // 101 to 199: the best score on a quest
	HunterRankQuestLast  = 199
)

// HunterRewardRank is the "Hunter Rank +N" reward type, never a gift.
const HunterRewardRank = 10

// HunterQuest is a quest of the current event.
type HunterQuest struct {
	MissionID      int64
	ServicePercent float64 // the share of the score that becomes Frontier Service
	ScoreCap       int64   // the highest score accepted
}

// HunterBoardDef is an MVP board of the event (challenge_mvp_mst).
type HunterBoardDef struct {
	RankType  int64
	MissionID string   // "0" outside quest boards
	Title     i18n.Msg // the table's title (a plain text), or a title made by the server
	// Counted: the server counts this board (207 "helped" has no counter).
	Counted bool
}

// HunterEvent is the current Frontier Hunter event.
type HunterEvent struct {
	ID          int64 // 0: challenge_mst is empty
	Description string
	DungeonID   int64
	Events      int // rows of challenge_mst
	Quests      []HunterQuest
	Boards      []HunterBoardDef
	MaxRank     int64 // the highest Hunter Rank (challenge_hr_mst)
}

func hunterCounted(rankType int64) bool {
	return rankType == HunterRankTotal || (rankType >= HunterRankQuestFirst && rankType <= HunterRankQuestLast) ||
		(rankType >= 201 && rankType <= 206)
}

// HunterEventNow returns the current event, its quests and its boards.
func HunterEventNow() HunterEvent {
	c := cache.Instance()
	if c == nil {
		return HunterEvent{}
	}
	init := c.InitializeResp()
	ev := HunterEvent{ID: int64(challenge.Frohun.ActiveEventID()), Events: len(init.Challenge), MaxRank: int64(challenge.Frohun.MaxHunterRank())}
	for _, row := range init.Challenge {
		if int64(row.ID) == ev.ID {
			ev.Description, ev.DungeonID = row.Description, int64(row.DungeonID)
		}
	}
	for _, id := range challenge.Frohun.ActiveQuests() {
		if rules := challenge.Frohun.QuestRules(id); rules != nil {
			ev.Quests = append(ev.Quests, HunterQuest{MissionID: int64(id), ServicePercent: rules.ServicePercent, ScoreCap: rules.ScoreCap})
		}
	}
	for _, mvp := range init.ChallengeMvp {
		if int64(mvp.ID) != ev.ID {
			continue
		}
		mission := strconv.Itoa(int(mvp.MissionID))
		ev.Boards = append(ev.Boards, HunterBoardDef{RankType: int64(mvp.RankType), MissionID: mission,
			Title: hunterBoardTitle(mvp.Title, int64(mvp.RankType), mission), Counted: hunterCounted(int64(mvp.RankType))})
	}
	return ev
}

// HunterQuestBoardTitle returns the title given to a quest's MVP board when the table has
// none (a caller that knows the mission name can complete it).
func HunterQuestBoardTitle(mission string) i18n.Msg { return tr.M("MVP of quest %s", mission) }

// hunterBoardTitle returns the title of an MVP board. In the image, the challenge_mvp_mst
// title is an image name ("challeng_rank_spark_mvp.png") and its name is in Japanese:
// the board is then named after what it ranks.
func hunterBoardTitle(title string, rankType int64, mission string) i18n.Msg {
	title = strings.TrimSpace(title)
	lower := strings.ToLower(title)
	if title != "" && !strings.HasSuffix(lower, ".png") && !strings.HasSuffix(lower, ".jpg") {
		return Plain(title)
	}
	if rankType >= HunterRankQuestFirst && rankType <= HunterRankQuestLast {
		return HunterQuestBoardTitle(mission)
	}
	switch rankType {
	case 201:
		return tr.N("Sparks MVP")
	case 202:
		return tr.N("Overkills MVP")
	case 203:
		return tr.N("Multi-kills MVP")
	case 204:
		return tr.N("BB finishers MVP")
	case 205:
		return tr.N("One-turn wins MVP")
	case 206:
		return tr.N("Participations MVP")
	case 207:
		return tr.N("Helps MVP")
	}
	return tr.M("Board %d", rankType)
}

// HunterRankReward is a challenge_rank_reward_mst row as the game serves it.
type HunterRankReward struct {
	ID       int64
	RankType int64
	Min, Max int64 // places; 0 and 0: the fallback for an unranked player
	Type     int64 // HunterRewardRank, or a gift type
	TargetID int64
	Count    int64
	Param    string
	Comment  string
}

// HunterRankRewards returns the rank rewards of the current event, as the game loaded
// them at startup.
func HunterRankRewards() []HunterRankReward {
	c := cache.Instance()
	if c == nil {
		return nil
	}
	event := int64(challenge.Frohun.ActiveEventID())
	var out []HunterRankReward
	for _, row := range c.InitializeResp().ChallengeRankReward {
		if int64(row.FronhunID) != event {
			continue
		}
		out = append(out, HunterRankReward{ID: int64(row.RewardID), RankType: int64(row.RankType), Min: int64(row.RankMin),
			Max: int64(row.RankMax), Type: int64(row.RewardType), TargetID: int64(row.TargetID), Count: int64(row.TargetCnt),
			Param: row.RewardParam, Comment: row.Commentm})
	}
	return out
}

// HunterEntry is a row of a board.
type HunterEntry struct {
	UserID string
	Name   string
	Level  int64
	Value  int64
	Runs   int64 // participations in the week
	Order  int64 // place, 0: unranked
}

// HunterBoard is a board for a week.
type HunterBoard struct {
	RankType  int64
	MissionID string
	Title     i18n.Msg
	Entries   []HunterEntry // the first HunterBoardRows
	Ranked    int           // players ranked on this board
}

// HunterWeek is a survey week and its rankings, in one pool.
type HunterWeek struct {
	Cycle   int64
	Starts  int64 // Monday 00:00 UTC
	Ends    int64
	Current bool
	Sandbox bool // the Sandbox pool (the two pools never mix)
	Players int  // players with Frontier Service in this pool
	Service int64
	Runs    int64
	Total   HunterBoard
	MVP     []HunterBoard
}

// hunterRow is a player's totals over a week.
type hunterRow struct {
	user              string
	service, serviceT int64
	runs, runsT       int64
	counters          [5]int64 // sparks, overkills, multikills, bbkills, oneturns
	countersT         [5]int64
	best, bestT       map[string]int64 // per mission
}

// boardOf returns the board of players ranked by value (strictly positive), best first;
// ties go to the first to arrive (reached), then to the player id.
func hunterBoardOf(rows []*hunterRow, profiles map[string]HunterEntry, value, reached func(*hunterRow) int64) (entries []HunterEntry, ranked int) {
	type placed struct {
		row   *hunterRow
		v, ts int64
	}
	var list []placed
	for _, r := range rows {
		if v := value(r); v > 0 {
			list = append(list, placed{r, v, reached(r)})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.v != b.v {
			return a.v > b.v
		}
		if a.ts != b.ts {
			return a.ts < b.ts
		}
		return a.row.user < b.row.user
	})
	for i, p := range list {
		if i >= HunterBoardRows {
			break
		}
		e := profiles[p.row.user]
		e.UserID, e.Value, e.Runs, e.Order = p.row.user, p.v, p.row.runs, int64(i+1)
		entries = append(entries, e)
	}
	return entries, len(list)
}

// HunterCycleNow returns the current survey week.
func HunterCycleNow() int64 { return challenge.Frohun.CycleNow() }

// HunterCycleStart returns the Monday 00:00 UTC on which week cycle starts.
func HunterCycleStart(cycle int64) int64 { return challenge.Frohun.CycleStartsAt(cycle) }

// HunterWeek returns week cycle in one pool: figures, total ranking and MVP boards of the
// current event.
func (s *Service) HunterWeek(ctx context.Context, cycle int64, sandbox bool) (w HunterWeek, err error) {
	defer db.Recover(&err)
	w = HunterWeek{Cycle: cycle, Starts: challenge.Frohun.CycleStartsAt(cycle), Ends: challenge.Frohun.CycleStartsAt(cycle + 1),
		Current: cycle == challenge.Frohun.CycleNow(), Sandbox: sandbox,
		Total: HunterBoard{RankType: HunterRankTotal, MissionID: "0", Title: tr.N("Ranking of the week")}}
	// Like boardTable: only players with Frontier Service that week.
	totals, err := s.db.Exec(ctx,
		"SELECT user_id, SUM(service) AS service, MAX(service_at) AS service_at, SUM(runs) AS runs, MAX(runs_at) AS runs_at,"+
			" SUM(sparks) AS sparks, MAX(sparks_at) AS sparks_at, SUM(overkills) AS overkills, MAX(overkills_at) AS overkills_at,"+
			" SUM(multikills) AS multikills, MAX(multikills_at) AS multikills_at, SUM(bbkills) AS bbkills, MAX(bbkills_at) AS bbkills_at,"+
			" SUM(oneturns) AS oneturns, MAX(oneturns_at) AS oneturns_at"+
			" FROM user_frohun_scores WHERE cycle = $1 GROUP BY user_id HAVING SUM(service) > 0;", cycle)
	if err != nil {
		return w, err
	}
	people, err := s.db.Exec(ctx,
		"SELECT id, username, level, sandbox_at FROM user_info WHERE id IN (SELECT user_id FROM user_frohun_scores WHERE cycle = $1);", cycle)
	if err != nil {
		return w, err
	}
	profiles := map[string]HunterEntry{}
	sandboxed := map[string]bool{}
	for _, p := range people.Rows() {
		profiles[p.String("id")] = HunterEntry{Name: p.String("username"), Level: p.Int64("level")}
		sandboxed[p.String("id")] = p.Int64("sandbox_at") > 0
	}
	byUser := map[string]*hunterRow{}
	var rows []*hunterRow
	for _, t := range totals.Rows() {
		user := t.String("user_id")
		// An id without user_info stays with the normal players (Sandbox.PoolSQL).
		if sandboxed[user] != sandbox {
			continue
		}
		r := &hunterRow{user: user, service: t.Int64("service"), serviceT: t.Int64("service_at"), runs: t.Int64("runs"),
			runsT: t.Int64("runs_at"), best: map[string]int64{}, bestT: map[string]int64{}}
		for i, col := range []string{"sparks", "overkills", "multikills", "bbkills", "oneturns"} {
			r.counters[i], r.countersT[i] = t.Int64(col), t.Int64(col+"_at")
		}
		byUser[user] = r
		rows = append(rows, r)
		w.Players++
		w.Service += r.service
		w.Runs += r.runs
	}
	bests, err := s.db.Exec(ctx, "SELECT user_id, mission_id, best_score, best_at FROM user_frohun_scores WHERE cycle = $1 AND best_score > 0;", cycle)
	if err != nil {
		return w, err
	}
	for _, b := range bests.Rows() {
		if r := byUser[b.String("user_id")]; r != nil {
			r.best[b.String("mission_id")], r.bestT[b.String("mission_id")] = b.Int64("best_score"), b.Int64("best_at")
		}
	}
	w.Total.Entries, w.Total.Ranked = hunterBoardOf(rows, profiles,
		func(r *hunterRow) int64 { return r.service }, func(r *hunterRow) int64 { return r.serviceT })
	for _, def := range HunterEventNow().Boards {
		board := HunterBoard{RankType: def.RankType, MissionID: def.MissionID, Title: def.Title}
		var value, reached func(*hunterRow) int64
		switch t := def.RankType; {
		case t >= HunterRankQuestFirst && t <= HunterRankQuestLast:
			mission := def.MissionID
			value, reached = func(r *hunterRow) int64 { return r.best[mission] }, func(r *hunterRow) int64 { return r.bestT[mission] }
		case t >= 201 && t <= 205:
			i := int(t - 201)
			value, reached = func(r *hunterRow) int64 { return r.counters[i] }, func(r *hunterRow) int64 { return r.countersT[i] }
		case t == 206:
			value, reached = func(r *hunterRow) int64 { return r.runs }, func(r *hunterRow) int64 { return r.runsT }
		}
		if value != nil {
			board.Entries, board.Ranked = hunterBoardOf(rows, profiles, value, reached)
		}
		w.MVP = append(w.MVP, board)
	}
	return w, nil
}

// HunterClaim is an end-of-week claim (user_frohun_claims).
type HunterClaim struct {
	UserID    string
	Name      string
	Cycle     int64
	EventID   int64
	FinalRank int64 // final place, 0: unranked
	Service   int64
	HRBefore  int64
	HRAfter   int64
	ClaimedAt int64
}

func hunterClaims(rows db.Result) []HunterClaim {
	var out []HunterClaim
	for _, r := range rows.Rows() {
		out = append(out, HunterClaim{UserID: r.String("user_id"), Name: r.String("name"), Cycle: r.Int64("cycle"),
			EventID: r.Int64("event_id"), FinalRank: r.Int64("final_rank"), Service: r.Int64("service"),
			HRBefore: r.Int64("hr_before"), HRAfter: r.Int64("hr_after"), ClaimedAt: r.Int64("claimed_at")})
	}
	return out
}

const hunterClaimColumns = "c.user_id, c.cycle, c.event_id, c.final_rank, c.service, c.hr_before, c.hr_after, c.claimed_at," +
	" COALESCE(u.username, '') AS name FROM user_frohun_claims c LEFT JOIN user_info u ON u.id = c.user_id"

// HunterPending is a finished week with Frontier Service, not yet claimed.
type HunterPending struct {
	UserID string
	Cycle  int64
}

// HunterClaims returns the latest claims (at most limit) and the finished weeks still
// waiting for theirs.
func (s *Service) HunterClaims(ctx context.Context, limit int) (claims []HunterClaim, pending []HunterPending, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT "+hunterClaimColumns+" ORDER BY c.claimed_at DESC, c.cycle DESC, c.user_id LIMIT $1;", int64(limit))
	if err != nil {
		return nil, nil, err
	}
	// The LoadLobbyState query, for all players.
	waiting, err := s.db.Exec(ctx,
		"SELECT s.user_id, s.cycle FROM user_frohun_scores s WHERE s.cycle < $1"+
			" AND NOT EXISTS (SELECT 1 FROM user_frohun_claims c WHERE c.user_id = s.user_id AND c.cycle = s.cycle)"+
			" GROUP BY s.user_id, s.cycle HAVING SUM(s.service) > 0 ORDER BY s.cycle DESC, s.user_id;", challenge.Frohun.CycleNow())
	if err != nil {
		return nil, nil, err
	}
	for _, r := range waiting.Rows() {
		pending = append(pending, HunterPending{UserID: r.String("user_id"), Cycle: r.Int64("cycle")})
	}
	return hunterClaims(rows), pending, nil
}

// PlayerHunterQuest is a quest of the week for a player (user_frohun_scores).
type PlayerHunterQuest struct {
	MissionID int64
	EventID   int64
	Best      int64
	Service   int64
	Runs      int64
	Clears    int64
	Active    bool // a quest of the current event
}

// PlayerHunterBoard is a board as the player sees it (ChallengeRanking).
type PlayerHunterBoard struct {
	Kind      int64 // 0 friends, 1 total, 2 MVP
	RankType  int64
	MissionID string
	Entries   []HunterEntry
}

// PlayerHunter is a player's Frontier Hunter.
type PlayerHunter struct {
	Rank    int64 // Hunter Rank
	MaxRank int64
	Orbs    int64
	OrbMax  int64
	OrbRest int64
	Sandbox bool
	// Lobby is the lobby as the game shows it to them: the current survey, or the finished
	// week whose rewards are waiting (Stat 3).
	Lobby   challenge.FrohunLobbyState
	Cycle   int64 // the current week
	Week    []PlayerHunterQuest
	Boards  []PlayerHunterBoard
	Claims  []HunterClaim
	Pending []int64 // finished weeks with service, not yet claimed
	Paid    []int64 // point rewards paid this week (chlng_mission_reward_mst)
}

// RewardsWaiting reports whether rank rewards are waiting for the player in the lobby.
func (p PlayerHunter) RewardsWaiting() bool { return p.Lobby.Stat == challenge.FrohunStatRewards }

// OrbRestText returns the time before the next hunter orb, readable.
func (p PlayerHunter) OrbRestText() string { return minutes(p.OrbRest) }

// PlayerHunter returns a player's Frontier Hunter; ErrNoPlayer if the player does not
// exist. Without the game cache (tests), the lobby and the boards stay empty.
func (s *Service) PlayerHunter(ctx context.Context, id string) (p PlayerHunter, err error) {
	defer db.Recover(&err)
	info, err := s.db.Exec(ctx, "SELECT hunter_rank, sandbox_at FROM user_info WHERE id = $1;", id)
	if err != nil {
		return p, err
	}
	if info.Empty() {
		return p, ErrNoPlayer
	}
	p.Rank, p.Sandbox, p.Cycle = max(info.At(0).Int64("hunter_rank"), 1), info.At(0).Int64("sandbox_at") > 0, challenge.Frohun.CycleNow()
	active := map[int64]bool{}
	if cache.Instance() != nil {
		identity := gme.UserIdentity{UserID: id}
		rank, err := challenge.Frohun.LoadHunterRank(ctx, s.db, id)
		if err != nil {
			return p, err
		}
		p.Rank, p.MaxRank = int64(rank), int64(challenge.Frohun.MaxHunterRank())
		orbs, err := challenge.LoadHunterOrbRefresh(ctx, s.db, identity)
		if err != nil {
			return p, err
		}
		p.Orbs, p.OrbRest, p.OrbMax = int64(orbs.Aube), int64(orbs.AubeRestTimer), int64(challenge.HunterOrbCap())
		if p.Lobby, err = challenge.Frohun.LoadLobbyState(ctx, s.db, id); err != nil {
			return p, err
		}
		text, err := challenge.Frohun.RankingJSON(ctx, s.db, id)
		if err != nil {
			return p, err
		}
		if p.Boards, err = playerHunterBoards(text); err != nil {
			return p, err
		}
		for _, q := range challenge.Frohun.ActiveQuests() {
			active[int64(q)] = true
		}
	}
	week, err := s.db.Exec(ctx,
		"SELECT mission_id, event_id, best_score, service, runs, clears FROM user_frohun_scores WHERE user_id = $1 AND cycle = $2"+
			" ORDER BY mission_id;", id, p.Cycle)
	if err != nil {
		return p, err
	}
	for _, r := range week.Rows() {
		p.Week = append(p.Week, PlayerHunterQuest{MissionID: r.Int64("mission_id"), EventID: r.Int64("event_id"), Best: r.Int64("best_score"),
			Service: r.Int64("service"), Runs: r.Int64("runs"), Clears: r.Int64("clears"), Active: active[r.Int64("mission_id")]})
	}
	claims, err := s.db.Exec(ctx, "SELECT "+hunterClaimColumns+" WHERE c.user_id = $1 ORDER BY c.cycle DESC LIMIT 52;", id)
	if err != nil {
		return p, err
	}
	p.Claims = hunterClaims(claims)
	waiting, err := s.db.Exec(ctx,
		"SELECT s.cycle FROM user_frohun_scores s WHERE s.user_id = $1 AND s.cycle < $2"+
			" AND NOT EXISTS (SELECT 1 FROM user_frohun_claims c WHERE c.user_id = s.user_id AND c.cycle = s.cycle)"+
			" GROUP BY s.cycle HAVING SUM(s.service) > 0 ORDER BY s.cycle;", id, p.Cycle)
	if err != nil {
		return p, err
	}
	for _, r := range waiting.Rows() {
		p.Pending = append(p.Pending, r.Int64("cycle"))
	}
	paid, err := s.db.Exec(ctx, "SELECT reward_id FROM user_frohun_rewards WHERE user_id = $1 AND cycle = $2 ORDER BY reward_id;", id, p.Cycle)
	if err != nil {
		return p, err
	}
	for _, r := range paid.Rows() {
		p.Paid = append(p.Paid, r.Int64("reward_id"))
	}
	return p, nil
}

// playerHunterBoards returns the boards of the ChallengeRanking response (Hmiwj75u),
// grouped in the order the game writes them: total, friends, then one board per MVP.
func playerHunterBoards(text string) ([]PlayerHunterBoard, error) {
	rows, err := challenge.ReadJSONObjects(text)
	if err != nil {
		return nil, err
	}
	number := func(s string) int64 {
		n, _ := strconv.ParseInt(s, 10, 64)
		return n
	}
	var out []PlayerHunterBoard
	for _, row := range rows {
		kind, rankType, mission := number(row["NH65Wj0f"]), number(row["9w5e3ZJB"]), row["j28VNcUW"]
		if n := len(out); n == 0 || out[n-1].Kind != kind || out[n-1].RankType != rankType || out[n-1].MissionID != mission {
			out = append(out, PlayerHunterBoard{Kind: kind, RankType: rankType, MissionID: mission})
		}
		b := &out[len(out)-1]
		b.Entries = append(b.Entries, HunterEntry{UserID: row["h7eY3sAK"], Name: row["B5JQyV8j"], Level: number(row["2Fh3J7ng"]),
			Value: number(row["U4pMNjy0"]), Runs: number(row["2Cn0bWt9"]), Order: number(row["vV4P53m7"])})
	}
	return out, nil
}
