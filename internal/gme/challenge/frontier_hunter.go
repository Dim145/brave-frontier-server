package challenge

// Port of gme/common/FrontierHunter.hpp and FrontierHunter.cpp (namespace gme::frohun): score
// and rewards of Frontier Hunter (ticket #8), "Challenge" for the client.
//
//   - A run is an ordinary MissionStart / MissionEnd on a quest of the dungeon of the current
//     event. MissionEnd carries the score computed by the client (group ZYSWU9V1, TPR79fyI)
//     and a counters note (7cev0fzQ). The score becomes FRONTIER SERVICE at the quest's rate
//     (field 17 of score_rate); the event ranking is the total service, and the quest's point
//     rewards are paid once per investigation when its BEST score reaches them.
//   - ONE INVESTIGATION PER WEEK: Monday 00:00 UTC to the next Monday. The ranking of a
//     finished week is final; its rank rewards can be claimed from the following week on.
//   - The HUNTER RANK only goes up through reward type 10 ("HR +N").
//   - THE CLAIM is the blue Reward button of the lobby (frohun_stat 3), which sends
//     ChallengeRankReward: everything is paid into the Presents box, in the same
//     transaction.

import (
	"context"
	"math"

	"bfserver/internal/db"
	"bfserver/internal/gme"
)

// The investigation weeks are the game weeks (gme.GameWeekAt): they start on Monday at midnight
// in the server's time zone; week 0 starts on Monday 1970-01-05.
//
// Intended deviation E44 (server time): the C++ server counts them from Monday 1970-01-05
// 00:00 UTC (kCycleEpoch), in steps of seven days (kCycleSeconds); the same with TZ=UTC.

// FrohunStatRunning, FrohunStatRewards: ChallengeInfo::frohun_stat (s7A3bGLe j0Uszek2), the
// lobby phase: 1 the event is running (red Entry button), 3 the rewards are waiting (blue
// Reward button).
const (
	FrohunStatRunning int32 = 1
	FrohunStatRewards int32 = 3
)

// FrohunBaseHunterRank is kBaseHunterRank: every account starts at HR 1.
const FrohunBaseHunterRank int32 = 1

// FrohunQuestRules is frohun::QuestRules, a quest of the current event (its
// chlng_mission_mst row).
type FrohunQuestRules struct {
	EventID   int32
	MissionID int32
	// ServicePercent is the percentage of the score that becomes Frontier Service
	// (score_rate [17]).
	ServicePercent float64
	// ScoreCap is the highest accepted score (the score is the client's count).
	ScoreCap int64
}

// FrohunLobbyState is frohun::LobbyState, what the exploration office shows.
type FrohunLobbyState struct {
	Stat int32
	// Cycle is the week the lobby talks about: the current one, or the finished week
	// whose rewards are waiting.
	Cycle   int64
	Term    string // s2gM3deu, after "Event Period" / "Ranking Result"
	Comment string // WDUyI85C, the navigator's line
	Search  int64  // TPR79fyI, the week's Frontier Service
	Order   int32  // vV4P53m7, the week's position (0 = not ranked)
}

// Frohun holds the functions of the namespace gme::frohun.
var Frohun frohunNS

type frohunNS struct{}

// weekTerm returns "Nov 02 - Nov 08 (CET)" (strftime %b %d of the "C" locale), in the server's
// time zone, followed by its abbreviation at the start of the week.
//
// Intended deviation E44: the C++ server writes the dates in UTC and "(UTC)".
func weekTerm(cycle int64) string {
	format := func(when int64) string { return gme.GameTime(when).Format("Jan 02") }
	start := Frohun.CycleStartsAt(cycle)
	abbr, _ := gme.ZoneAbbrev(start)
	return format(start) + " - " + format(Frohun.CycleStartsAt(cycle+1)-1) + " (" + abbr + ")"
}

// tierComment returns Randall's line for a position in the week's ranking.
func tierComment(rank int32) string {
	for _, row := range eventData().rankRows {
		if row.rankType != kRankTotal || row.typ != kRewardHunterRank {
			continue
		}
		var match bool
		if rank == 0 {
			match = row.rankMin == 0 && row.rankMax == 0
		} else {
			match = row.rankMin > 0 && rank >= row.rankMin && (row.rankMax == 0 || rank <= row.rankMax)
		}
		if match {
			return row.comment
		}
	}
	return ""
}

// CycleAt is cycleAt(unixSeconds), the investigation week of an instant (floor division).
func (frohunNS) CycleAt(unixSeconds int64) int64 { return gme.GameWeekAt(unixSeconds) }

// CycleNow is cycleNow(), the current week (GameClock, which the console can freeze).
func (frohunNS) CycleNow() int64 { return Frohun.CycleAt(int64(gme.GameClock.NowSeconds())) }

// CycleStartsAt is cycleStartsAt(cycle), the Unix instant at which the week starts.
func (frohunNS) CycleStartsAt(cycle int64) int64 { return gme.GameWeekStart(cycle) }

// EventAt is the event in service in a week: the one startup put in service, or the one the
// rotation runs that week (extension X30).
func (frohunNS) EventAt(cycle int64) int32 { return theCache().ChallengeForWeek(cycle) }

// MaxHunterRank is maxHunterRank(), the highest HR of challenge_hr_mst (240).
func (frohunNS) MaxHunterRank() int32 { return eventData().maxHr }

// ActiveEventID is activeEventId(), the current event (the most recent row of challenge_mst), 0
// if none.
func (frohunNS) ActiveEventID() int32 { return eventData().eventID }

// QuestRules is questRules(missionId), the rules of a quest of the CURRENT event; nil for any
// other.
func (frohunNS) QuestRules(missionID int32) *FrohunQuestRules {
	rules, ok := eventData().quests.Get(missionID)
	if !ok {
		return nil
	}
	return &rules
}

// ActiveQuests is activeQuests(), the quests of the current event, by mission id.
func (frohunNS) ActiveQuests() []int32 {
	return append([]int32(nil), eventData().quests.Keys()...)
}

// LoadHunterRank is loadHunterRank(database, userId), the stored Hunter Rank
// (user_info.hunter_rank), bounded to the scale.
func (frohunNS) LoadHunterRank(ctx context.Context, database db.Database, userID string) (int32, error) {
	rows, err := database.Exec(ctx, "SELECT hunter_rank FROM user_info WHERE id = $1;", userID)
	if err != nil {
		return 0, err
	}
	if rows.Empty() || rows.At(0).IsNull("hunter_rank") {
		return FrohunBaseHunterRank, nil
	}
	return min(max(rows.At(0).Int32("hunter_rank"), FrohunBaseHunterRank), Frohun.MaxHunterRank()), nil
}

// LoadLobbyState is loadLobbyState(database, userId), the lobby phase: a finished week with
// service and no claim puts the lobby on the rewards.
func (frohunNS) LoadLobbyState(ctx context.Context, database db.Database, userID string) (FrohunLobbyState, error) {
	var state FrohunLobbyState
	now := Frohun.CycleNow()

	pending, err := database.Exec(ctx,
		"SELECT cycle FROM user_frohun_scores s WHERE s.user_id = $1 AND s.cycle < $2"+
			" AND NOT EXISTS (SELECT 1 FROM user_frohun_claims c WHERE c.user_id = s.user_id AND c.cycle = s.cycle)"+
			" GROUP BY cycle HAVING SUM(service) > 0 ORDER BY cycle LIMIT 1;",
		userID, now)
	if err != nil {
		return state, err
	}
	if !pending.Empty() {
		state.Stat = FrohunStatRewards
		state.Cycle = pending.At(0).Int64("cycle")
		state.Comment = eventData().endComment
	} else {
		state.Stat = FrohunStatRunning
		state.Cycle = now
	}
	state.Term = weekTerm(state.Cycle)

	total, err := placing(ctx, database, userID, state.Cycle, boardExpression(kRankTotal, "0"))
	if err != nil {
		return state, err
	}
	state.Search = total.value
	state.Order = total.rank
	if state.Stat == FrohunStatRunning {
		state.Comment = tierComment(total.rank)
	}
	return state, nil
}

// UserInfoJSON is userInfoJson(state, eventId), the s7A3bGLe object
// (ChallengeUserInfoResponse) of a lobby phase.
func (frohunNS) UserInfoJSON(state FrohunLobbyState, eventID int32) string {
	out := "{"
	out += `"TPR79fyI":` + str(state.Search)
	out += `,"QG5kcBz6":"0"`
	out += `,"c5yZnpB4":` + str(int64(eventID))
	out += `,"j0Uszek2":` + str(int64(state.Stat))
	out += `,"s2gM3deu":` + jsonText(state.Term)
	out += `,"2Cn0bWt9":"0"`
	out += `,"vV4P53m7":` + str(int64(state.Order))
	out += `,"WDUyI85C":` + jsonText(state.Comment)
	out += "}"
	return out
}

// MissionBestJSON is missionBestJson(database, userId, cycle), the cv9rC2KN rows
// (ChallengeMisUserInfoResponse): the week's best per quest.
func (frohunNS) MissionBestJSON(ctx context.Context, database db.Database, userID string, cycle int64) (string, error) {
	var best = map[int32]int64{}
	quests := Frohun.ActiveQuests()
	for _, mission := range quests {
		best[mission] = 0
	}
	rows, err := database.Exec(ctx,
		"SELECT mission_id, best_score FROM user_frohun_scores WHERE user_id = $1 AND cycle = $2;",
		userID, cycle)
	if err != nil {
		return "", err
	}
	for _, row := range rows.Rows() {
		mission := row.Int32("mission_id")
		if _, ok := best[mission]; ok {
			best[mission] = row.Int64("best_score")
		}
	}
	out := "["
	for _, mission := range quests { // std::map: id order
		if len(out) > 1 {
			out += ","
		}
		out += `{"j28VNcUW":` + str(int64(mission)) + `,"TPR79fyI":` + str(best[mission]) + `,"QG5kcBz6":"1"}`
	}
	out += "]"
	return out, nil
}

// AppendMembers is appendMembers(body, members); it adds `"key":value` members to an already
// written JSON object.
func (frohunNS) AppendMembers(body *string, members string) {
	b := *body
	if members == "" || len(b) < 2 || b[0] != '{' || b[len(b)-1] != '}' {
		return
	}
	b = b[:len(b)-1]
	if len(b) > 1 {
		b += ","
	}
	*body = b + members + "}"
}

// AppendMissionStart is appendMissionStart(database, userId, missionId, buffer), the additions
// to MissionStart for a Frontier Hunter quest: the quest's best before the run (7B5Ue9kH, the
// NEW RECORD test) and the bests per quest. Never throws.
func (frohunNS) AppendMissionStart(ctx context.Context, database db.Database, userID string, missionID int32, buffer *string) {
	if Frohun.QuestRules(missionID) == nil {
		return
	}
	err := catchStd(func() error {
		cycle := Frohun.CycleNow()
		rows, err := database.Exec(ctx,
			"SELECT best_score FROM user_frohun_scores WHERE user_id = $1 AND cycle = $2 AND mission_id = $3;",
			userID, cycle, int64(missionID))
		if err != nil {
			return err
		}
		var best int64
		if !rows.Empty() {
			best = rows.At(0).Int64("best_score")
		}
		bests, err := Frohun.MissionBestJSON(ctx, database, userID, cycle)
		if err != nil {
			return err
		}
		// ChallengeStartResponse: the best before this run; the result screen plays
		// NEW RECORD when the run beats it.
		Frohun.AppendMembers(buffer, `"7B5Ue9kH":{"TPR79fyI":`+str(min(best, math.MaxInt32))+"}"+
			`,"cv9rC2KN":`+bests)
		return nil
	})
	if err != nil {
		logWarn("FrontierHunter: MissionStart extras for " + userID + ": " + err.Error())
	}
}

// SettleRun is settleRun(transaction, identity, requestJson, missionId, won, zelGained,
// karmaGained); it records a settled Frontier Hunter run and returns the members to graft into
// MissionEnd ("" when the quest is not from the current event). Runs inside the MissionEnd
// transaction, after its "once per battle" guard.
//
// requestJSON is the MissionEnd body (ZYSWU9V1 is read leniently from it); won is
// mission_status 2 (a defeat counts as an entry and scores nothing); zelGained, karmaGained:
// what MissionEnd paid, for the result screen.
func (frohunNS) SettleRun(ctx context.Context, transaction db.Database, identity gme.UserIdentity,
	requestJSON string, missionID int32, won bool, zelGained, karmaGained int64) (string, error) {
	rules := Frohun.QuestRules(missionID)
	if rules == nil {
		return "", nil
	}
	data := eventData()

	// MissionEndRequest::createBody: TPR79fyI is the run's total score in decimal,
	// 7cev0fzQ the counters note, pG2n1A28 the last battle won. Read leniently: a
	// missing group scores nothing.
	request := gme.NewRaidRequest(requestJSON)
	result := request.Node("ZYSWU9V1")
	reported := gme.RaidRequestNumberOf(result, "TPR79fyI", 0)
	note := gme.RaidRequestTextOf(result, "7cev0fzQ")
	progress := max(gme.RaidRequestNumberOf(result, "pG2n1A28", 0), 0)
	score := min(max(reported, 0), rules.ScoreCap)
	if reported > rules.ScoreCap {
		logWarn("FrontierHunter: " + identity.UserID + " reported " + itoa(reported) + " on " + itoa(missionID) +
			", capped at " + itoa(rules.ScoreCap))
	}

	counters := map[string]int64{}
	for _, pair := range split(note, ',') {
		for i := 0; i < len(pair); i++ {
			if pair[i] == ':' {
				counters[pair[:i]] = min(max(parseInt(pair[i+1:], 0), 0), 100_000)
				break
			}
		}
	}
	counter := func(key string) int64 {
		if !won {
			return 0
		}
		return counters[key]
	}

	cycle := Frohun.CycleNow()
	now := int64(gme.GameClock.NowSeconds())
	var service int64
	if won {
		product := float64(float64(score) * rules.ServicePercent)
		service = int64(math.Round(product / 100.0))
	}

	totalBoard := boardExpression(kRankTotal, "0")
	before, err := placing(ctx, transaction, identity.UserID, cycle, totalBoard)
	if err != nil {
		return "", err
	}

	// Each ranked value keeps the instant it grew (*_at): a tie goes to the first to
	// arrive. In the SET of an upsert, a bare column is the previous row.
	var recorded int64
	if won {
		recorded = score
	}
	sparks, overkills, multikills := counter("spark"), counter("overkill"), counter("multikill")
	bbkills, oneturns := counter("bbkill"), counter("oneturn")
	at := func(value int64) int64 {
		if value > 0 {
			return now
		}
		return 0
	}
	var wonFlag, wonAt int64
	if won {
		wonFlag, wonAt = 1, now
	}
	if _, err := transaction.Exec(ctx,
		"INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs, clears,"+
			" sparks, overkills, multikills, bbkills, oneturns, updated_at, best_at, service_at, runs_at,"+
			" sparks_at, overkills_at, multikills_at, bbkills_at, oneturns_at)"+
			" VALUES ($1, $2, $3, $4, $5, $6, 1, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)"+
			" ON CONFLICT (user_id, cycle, mission_id) DO UPDATE SET"+
			" best_at = CASE WHEN excluded.best_score > best_score THEN excluded.best_at ELSE best_at END,"+
			" best_score = MAX(best_score, excluded.best_score),"+
			" service_at = CASE WHEN excluded.service > 0 THEN excluded.service_at ELSE service_at END,"+
			" service = service + excluded.service,"+
			" runs = runs + 1, runs_at = excluded.runs_at, clears = clears + excluded.clears,"+
			" sparks_at = CASE WHEN excluded.sparks > 0 THEN excluded.sparks_at ELSE sparks_at END,"+
			" sparks = sparks + excluded.sparks,"+
			" overkills_at = CASE WHEN excluded.overkills > 0 THEN excluded.overkills_at ELSE overkills_at END,"+
			" overkills = overkills + excluded.overkills,"+
			" multikills_at = CASE WHEN excluded.multikills > 0 THEN excluded.multikills_at ELSE multikills_at END,"+
			" multikills = multikills + excluded.multikills,"+
			" bbkills_at = CASE WHEN excluded.bbkills > 0 THEN excluded.bbkills_at ELSE bbkills_at END,"+
			" bbkills = bbkills + excluded.bbkills,"+
			" oneturns_at = CASE WHEN excluded.oneturns > 0 THEN excluded.oneturns_at ELSE oneturns_at END,"+
			" oneturns = oneturns + excluded.oneturns,"+
			" event_id = excluded.event_id,"+
			" updated_at = CASE WHEN excluded.clears > 0 THEN excluded.updated_at ELSE updated_at END;",
		identity.UserID, cycle, int64(missionID), int64(rules.EventID),
		recorded, service, wonFlag,
		sparks, overkills, multikills, bbkills, oneturns,
		wonAt, at(recorded), at(service), now,
		at(sparks), at(overkills), at(multikills), at(bbkills), at(oneturns)); err != nil {
		return "", err
	}
	Frohun.BoardsChanged() // the kept rankings (review 127, 4-03) must be recomputed

	bestRow, err := transaction.Exec(ctx,
		"SELECT best_score FROM user_frohun_scores WHERE user_id = $1 AND cycle = $2 AND mission_id = $3;",
		identity.UserID, cycle, int64(missionID))
	if err != nil {
		return "", err
	}
	var best int64
	if !bestRow.Empty() {
		best = bestRow.At(0).Int64("best_score")
	}

	// POINT REWARDS, once per week each, when the quest's best reaches them. In the
	// Presents box, and listed on the result screen (ZSC3t4Fv kind 1). HR +N rows
	// raise the rank.
	rewardRows := ""
	var hrGain int32
	if won {
		paidRows, err := transaction.Exec(ctx,
			"SELECT reward_id FROM user_frohun_rewards WHERE user_id = $1 AND cycle = $2;",
			identity.UserID, cycle)
		if err != nil {
			return "", err
		}
		paid := map[int32]bool{}
		for _, row := range paidRows.Rows() {
			paid[row.Int32("reward_id")] = true
		}

		rewards, _ := data.pointRewards.Get(missionID)
		for _, reward := range rewards {
			if reward.pointStart > best || paid[reward.rewardID] {
				continue
			}
			if _, err := transaction.Exec(ctx,
				"INSERT INTO user_frohun_rewards (user_id, cycle, reward_id, paid_at) VALUES ($1, $2, $3, $4);",
				identity.UserID, cycle, int64(reward.rewardID), now); err != nil {
				return "", err
			}
			if reward.typ == kRewardHunterRank {
				hrGain += max(reward.count, 0)
			} else if err := gme.AddUserPresent(ctx, transaction, identity, reward.typ, itoa(reward.targetID),
				max(reward.count, 1), 0, "Frontier Hunter: survey reward", 0); err != nil {
				return "", err
			}
			if rewardRows != "" {
				rewardRows += ","
			}
			rewardRows += `{"IkmC8gG2":"1","empaR60j":` + str(reward.pointStart) +
				`,"30Kw4WBa":` + str(int64(reward.typ)) + `,"TdDHf59J":` + str(int64(reward.targetID)) +
				`,"wJsB35iH":` + str(int64(reward.count)) + `,"37moriMq":` + jsonText(reward.param) + "}"
		}
	}
	if _, err := raiseHunterRank(ctx, transaction, identity, hrGain); err != nil {
		return "", err
	}
	// Row 0 of ZSC3t4Fv empties the reward lists of the result screen, and a kind other
	// than 1 or 2 is dropped: a run with nothing new still clears those of the
	// previous one.
	if rewardRows == "" {
		rewardRows = kNoRewardRow
	}

	// The grade (setRankSam: "1".. "7" = D..SSS) from chlng_mission_grade_mst.
	grade := ""
	if won {
		grades, _ := data.grades.Get(missionID)
		for _, g := range grades {
			if score >= g.score {
				grade = itoa(g.grade)
			}
		}
	}

	after, err := placing(ctx, transaction, identity.UserID, cycle, totalBoard)
	if err != nil {
		return "", err
	}
	// The result screen counts this service's header: the header must be the week the
	// run went to, even when a finished week is waiting for its claim. The phase
	// stays.
	lobby, err := Frohun.LoadLobbyState(ctx, transaction, identity.UserID)
	if err != nil {
		return "", err
	}
	lobby.Search = after.value
	lobby.Order = after.rank

	verb := " lost "
	if won {
		verb = " cleared "
	}
	logInfo("FrontierHunter: " + identity.UserID + verb + itoa(missionID) +
		" week " + itoa(cycle) + ": score " + itoa(score) + ", +" + itoa(service) + " service (total " +
		itoa(after.value) + ", rank " + itoa(before.rank) + " -> " + itoa(after.rank) + "), best " + itoa(best))

	bests, err := Frohun.MissionBestJSON(ctx, transaction, identity.UserID, cycle)
	if err != nil {
		return "", err
	}
	header, err := headerJSON(ctx, transaction, identity)
	if err != nil {
		return "", err
	}
	// The score shown is the recorded one: the client derives its cached best from it,
	// and a lost run must not send back the announced score.
	members := `"ZYSWU9V1":{"TPR79fyI":` + str(recorded) + `,"7cev0fzQ":` + jsonText(note) +
		`,"pG2n1A28":` + str(progress) + "}"
	members += `,"21BqKn8b":{"Cdv07KEU":` + jsonText(grade) +
		`,"Najhr8m6":` + str(zelGained) + `,"HTVh8a65":` + str(karmaGained) +
		`,"BSY9X6Mo":` + str(int64(before.rank)) + `,"vV4P53m7":` + str(int64(after.rank)) +
		`,"TPR79fyI":` + str(service) + `,"5Z1LNoyH":"1.0"}`
	members += `,"ZSC3t4Fv":[` + rewardRows + "]"
	members += `,"cv9rC2KN":` + bests
	members += `,"s7A3bGLe":` + Frohun.UserInfoJSON(lobby, rules.EventID)
	members += `,"kN2i7qds":` + header
	return members, nil
}

// ReplayRun is replayRun(transaction, identity, missionId), the Frontier Hunter members of a
// MissionEnd that settled nothing (resend of an already paid result): nothing gained, and the
// reward lists of the result screen emptied. Read-only; "" when the quest is not from the
// current event.
func (frohunNS) ReplayRun(ctx context.Context, transaction db.Database, identity gme.UserIdentity, missionID int32) (string, error) {
	rules := Frohun.QuestRules(missionID)
	if rules == nil {
		return "", nil
	}
	cycle := Frohun.CycleNow()
	total, err := placing(ctx, transaction, identity.UserID, cycle, boardExpression(kRankTotal, "0"))
	if err != nil {
		return "", err
	}
	lobby, err := Frohun.LoadLobbyState(ctx, transaction, identity.UserID)
	if err != nil {
		return "", err
	}
	lobby.Search = total.value
	lobby.Order = total.rank

	bests, err := Frohun.MissionBestJSON(ctx, transaction, identity.UserID, cycle)
	if err != nil {
		return "", err
	}
	header, err := headerJSON(ctx, transaction, identity)
	if err != nil {
		return "", err
	}
	members := `"21BqKn8b":{"Cdv07KEU":"","Najhr8m6":"0","HTVh8a65":"0","BSY9X6Mo":` +
		str(int64(total.rank)) + `,"vV4P53m7":` + str(int64(total.rank)) + `,"TPR79fyI":"0","5Z1LNoyH":"1.0"}`
	members += `,"ZSC3t4Fv":[` + kNoRewardRow + "]"
	members += `,"cv9rC2KN":` + bests
	members += `,"s7A3bGLe":` + Frohun.UserInfoJSON(lobby, rules.EventID)
	members += `,"kN2i7qds":` + header
	return members, nil
}
