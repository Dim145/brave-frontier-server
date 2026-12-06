package events

// Port of gme/common/DailyChallenges.hpp and DailyChallenges.cpp: THE DAILY CHALLENGES, the
// Challenges tab of the Randall Merit hall, achievement category 2 (ticket #18).
//
// Every week the server replays an original week (89008881..89008915): the ids are the
// client's, which draws only the ids of its own F_ACHIEVEMENT_SUBJECT_MST. The day is the
// game day: midnight in the server's time zone (08:00 UTC in the C++, intended deviation
// E44). A challenge must be STARTED to count (at most 5 at a time). Progress comes from
// battles: MissionEnd, ArenaBattleEnd and a won raid call AdvanceDailyChallenges with what
// they saw.

import (
	"context"
	"math"
	"slices"
	"strconv"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// ChallengeCategory is challenge::kCategory: the category the tab requests (mode 1,
// category 2).
const ChallengeCategory int32 = 2

// ChallengeCondType is challenge::kCondType: every category 2 row has cond_type 0, the
// client's bucket key.
const ChallengeCondType int32 = 0

// ChallengeIDRun is challenge::IdRun: a run of consecutive original ids.
type ChallengeIDRun struct {
	First int32
	Count int32
}

// ChallengeWeek is challenge::kWeek: the canonical week per challenge day (0 = Monday).
// Saturday and Sunday share a 48-hour window.
var ChallengeWeek = [7]ChallengeIDRun{
	{89008881, 5},  // Monday
	{89008886, 5},  // Tuesday
	{89008891, 5},  // Wednesday
	{89008896, 5},  // Thursday
	{89008901, 5},  // Friday
	{89008906, 10}, // Saturday + Sunday: the ten challenges (Event)
	{89008906, 10},
}

// ChallengeWindow is challenge::Window: a challenge window.
type ChallengeWindow struct {
	StartDay   int64 // challenge day (since the epoch, at UTC-8) on which it opened
	EndsAt     int64 // UTC seconds of its closing
	SubjectIDs []int32
}

// ChallengeKind is challenge::Kind: what a challenge counts (read from disp_order).
type ChallengeKind int

const (
	ChallengeUnknown            ChallengeKind = iota
	ChallengeQuestClears                      // 8500 "Clear N Quests."
	ChallengeRaidClears                       // 9900 "Clear N Raid Quests."
	ChallengeArenaBattles                     // 7600 "Battle N times in the Arena."
	ChallengeArenaWins                        // 7700 "Win N times in the Arena."
	ChallengeArenaFlawless                    // 8100 Arena without a loss
	ChallengeArenaBbKills                     // 8200 enemies killed by BB in the Arena
	ChallengeArenaOverkills                   // 8300 Overkills in the Arena
	ChallengeArenaElementKills                // 8000 "<element>,<N>"
	ChallengeQuestElementKills                // 6606 "<element>:<N>"
	ChallengeQuestEnemies                     // 6500 enemies defeated in quests
	ChallengeOverkills                        // 5701
	ChallengeMultiKills                       // 7201
	ChallengeAilments                         // 7301
	ChallengeCriticals                        // 7401
	ChallengeStrongerElemDamage               // 7001
	ChallengeBestSparks                       // 6201 record over a single quest
	ChallengeBestBattleCrystals               // 6301 same
)

// ChallengeCondition is challenge::Condition.
type ChallengeCondition struct {
	Kind      ChallengeKind
	Element   int32 // 1 Fire, 2 Water, 3 Earth, 4 Thunder, 5 Light, 6 Dark
	Target    int64
	HighWater bool // best quest, not a running total
}

// ChallengeProgress is challenge::Progress: what a battle or a run did, in the units the
// conditions count. A handler fills in what it observed.
type ChallengeProgress struct {
	QuestClears        int64
	RaidClears         int64
	ArenaBattles       int64
	ArenaWins          int64
	ArenaFlawless      int64
	ArenaBbKills       int64
	ArenaOverkills     int64
	QuestEnemies       int64
	Overkills          int64
	MultiKills         int64
	Ailments           int64
	Criticals          int64
	StrongerElemDamage int64
	BestSparks         int64
	BestBattleCrystals int64
	QuestElementKills  [7]int64 // per element code 1..6
	ArenaElementKills  [7]int64
}

// Empty is Progress::empty().
func (p *ChallengeProgress) Empty() bool {
	none := func(a [7]int64) bool {
		for _, v := range a {
			if v != 0 {
				return false
			}
		}
		return true
	}
	return p.QuestClears == 0 && p.RaidClears == 0 && p.ArenaBattles == 0 && p.ArenaWins == 0 &&
		p.ArenaFlawless == 0 && p.ArenaBbKills == 0 && p.ArenaOverkills == 0 && p.QuestEnemies == 0 &&
		p.Overkills == 0 && p.MultiKills == 0 && p.Ailments == 0 && p.Criticals == 0 &&
		p.StrongerElemDamage == 0 && p.BestSparks == 0 && p.BestBattleCrystals == 0 &&
		none(p.QuestElementKills) && none(p.ArenaElementKills)
}

// Challenge holds the functions of the gme::challenge namespace.
var Challenge challengeNS

type challengeNS struct{}

// DayAt is challenge::dayAt(unixSeconds): the challenge day of an instant: the game day
// (midnight in the server's time zone).
//
// Intended deviation E44: the C++ starts the challenge day 8 h after midnight UTC
// (kDayOffsetSeconds), the same day with TZ=Etc/GMT+8.
func (challengeNS) DayAt(unixSeconds int64) int64 { return gme.GameDayAt(unixSeconds) }

// WeekdayOf is challenge::weekdayOf(day): 0 = Monday .. 6 = Sunday (day 0 was a
// Thursday).
func (challengeNS) WeekdayOf(day int64) int32 {
	return int32(((day+3)%7 + 7) % 7)
}

// WindowAt is challenge::windowAt(unixSeconds): the window open at a UTC instant.
func (challengeNS) WindowAt(unixSeconds int64) ChallengeWindow {
	day := Challenge.DayAt(unixSeconds)
	weekday := Challenge.WeekdayOf(day)
	var window ChallengeWindow
	// The weekend window opens on Saturday and lasts two days.
	window.StartDay = day
	if weekday == 6 {
		window.StartDay = day - 1
	}
	length := int64(1)
	if weekday >= 5 {
		length = 2
	}
	window.EndsAt = gme.GameDayStart(window.StartDay + length)
	run := ChallengeWeek[weekday]
	for i := int32(0); i < run.Count; i++ {
		window.SubjectIDs = append(window.SubjectIDs, run.First+i)
	}
	return window
}

// IsChallengeID is challenge::isChallengeId(subjectId): an id of the canonical week.
func (challengeNS) IsChallengeID(subjectID int64) bool {
	return subjectID >= int64(ChallengeWeek[0].First) &&
		subjectID < int64(ChallengeWeek[5].First)+int64(ChallengeWeek[5].Count)
}

// kCountCap is the most that any battle reports of anything.
const kCountCap int64 = 1_000_000_000

func clampCount(value int64) int64 { return min(max(value, 0), kCountCap) }

// paramNumbers returns the numbers of a cond_param ("N", "0,N", "<elem>,N", "<elem>:N").
func paramNumbers(packed string) []int64 {
	var out []int64
	var value int64
	inNumber := false
	for i := 0; i < len(packed); i++ {
		c := packed[i]
		if c >= '0' && c <= '9' {
			value = min(value*10+int64(c-'0'), kCountCap)
			inNumber = true
		} else if inNumber {
			out = append(out, value)
			value = 0
			inNumber = false
		}
	}
	if inNumber {
		out = append(out, value)
	}
	return out
}

// pairCounts sums "<a>:<n>,<b>:<m>,…" per key (std::map: key order).
func pairCounts(csv string) ([]int64, map[int64]int64) {
	out := map[int64]int64{}
	var keys []int64
	for _, entry := range SplitCsv(csv, ',') {
		colon := -1
		for i := 0; i < len(entry); i++ {
			if entry[i] == ':' {
				colon = i
				break
			}
		}
		if colon < 0 {
			continue
		}
		key := paramNumbers(entry[:colon])
		count := paramNumbers(entry[colon+1:])
		if len(key) == 1 && len(count) == 1 {
			if _, ok := out[key[0]]; !ok {
				keys = append(keys, key[0])
			}
			out[key[0]] = clampCount(out[key[0]] + count[0])
		}
	}
	slices.Sort(keys)
	return keys, out
}

func unitElement(unitID int64) int32 {
	for _, u := range theCache().UnitMst() {
		if int64(u.ID) == unitID {
			return int32(u.Element)
		}
	}
	return 0
}

func validElement(element int64) bool { return element >= 1 && element <= 6 }

// ConditionOf is challenge::conditionOf(subject): the condition of a category 2 row. THE
// CONDITION IS disp_order, NOT the id or cond_type.
func (challengeNS) ConditionOf(subject *packets.AchievementSubjectMst) ChallengeCondition {
	var condition ChallengeCondition
	numbers := paramNumbers(subject.CondParam)
	if len(numbers) == 0 {
		return condition
	}
	condition.Target = numbers[len(numbers)-1]

	switch int32(subject.DispOrder) {
	case 8500:
		condition.Kind = ChallengeQuestClears
	case 9900:
		condition.Kind = ChallengeRaidClears
	case 7600:
		condition.Kind = ChallengeArenaBattles
	case 7700:
		condition.Kind = ChallengeArenaWins
	case 8100:
		condition.Kind = ChallengeArenaFlawless
	case 8200:
		condition.Kind = ChallengeArenaBbKills
	case 8300:
		condition.Kind = ChallengeArenaOverkills
	case 6500:
		condition.Kind = ChallengeQuestEnemies
	case 5701:
		condition.Kind = ChallengeOverkills
	case 7201:
		condition.Kind = ChallengeMultiKills
	case 7301:
		condition.Kind = ChallengeAilments
	case 7401:
		condition.Kind = ChallengeCriticals
	case 7001:
		condition.Kind = ChallengeStrongerElemDamage
	case 6201:
		condition.Kind, condition.HighWater = ChallengeBestSparks, true
	case 6301:
		condition.Kind, condition.HighWater = ChallengeBestBattleCrystals, true
	// The element is the FIRST number: "3,5" five Earth units in the Arena, "3:30" thirty
	// Earth enemies in quests.
	case 8000, 6606:
		if len(numbers) != 2 || !validElement(numbers[0]) {
			return ChallengeCondition{}
		}
		if subject.DispOrder == 8000 {
			condition.Kind = ChallengeArenaElementKills
		} else {
			condition.Kind = ChallengeQuestElementKills
		}
		condition.Element = int32(numbers[0])
	default:
		return ChallengeCondition{}
	}
	if condition.Target <= 0 {
		return ChallengeCondition{}
	}
	return condition
}

// AmountFor is challenge::amountFor(condition, progress): how much of a condition a
// Progress satisfies.
func (challengeNS) AmountFor(condition ChallengeCondition, progress *ChallengeProgress) int64 {
	element := 0
	if validElement(int64(condition.Element)) {
		element = int(condition.Element)
	}
	switch condition.Kind {
	case ChallengeQuestClears:
		return progress.QuestClears
	case ChallengeRaidClears:
		return progress.RaidClears
	case ChallengeArenaBattles:
		return progress.ArenaBattles
	case ChallengeArenaWins:
		return progress.ArenaWins
	case ChallengeArenaFlawless:
		return progress.ArenaFlawless
	case ChallengeArenaBbKills:
		return progress.ArenaBbKills
	case ChallengeArenaOverkills:
		return progress.ArenaOverkills
	case ChallengeArenaElementKills:
		if element != 0 {
			return progress.ArenaElementKills[element]
		}
		return 0
	case ChallengeQuestElementKills:
		if element != 0 {
			return progress.QuestElementKills[element]
		}
		return 0
	case ChallengeQuestEnemies:
		return progress.QuestEnemies
	case ChallengeOverkills:
		return progress.Overkills
	case ChallengeMultiKills:
		return progress.MultiKills
	case ChallengeAilments:
		return progress.Ailments
	case ChallengeCriticals:
		return progress.Criticals
	case ChallengeStrongerElemDamage:
		return progress.StrongerElemDamage
	case ChallengeBestSparks:
		return progress.BestSparks
	case ChallengeBestBattleCrystals:
		return progress.BestBattleCrystals
	}
	return 0
}

// ProgressFromMissionEnd is challenge::progressFromMissionEnd(json, won): the counts of the
// battle log (rXvA1E5y) of a MissionEnd body. Only a won run is a "cleared quest".
func (challengeNS) ProgressFromMissionEnd(json string, won bool) ChallengeProgress {
	req := gme.NewRaidRequest(json)
	log := req.Node("rXvA1E5y")
	count := func(key string) int64 { return clampCount(gme.RaidRequestNumberOf(log, key, 0)) }

	var progress ChallengeProgress
	if won {
		progress.QuestClears = 1
	}
	progress.Overkills = count("EcDR3f6M")          // getOverKillAttackCnt
	progress.MultiKills = count("xFH5i4o8")         // getMultiKillCnt
	progress.Ailments = count("J3EBd90b")           // getBadStateCnt
	progress.Criticals = count("2z8kTtBy")          // getCriticalCnt
	progress.StrongerElemDamage = count("32edsbP0") // getWeakElemDamage (the DISADVANTAGED hit)
	progress.BestSparks = count("U8uZLA34")         // getSparkCnt
	progress.BestBattleCrystals = count("hoG2ieT5") // getBattleCrystalNum

	// getKoElemMonsterCsv: "<element>:<count>" per enemy killed.
	keys, kills := pairCounts(gme.RaidRequestTextOf(log, "Fw2dr06x"))
	for _, element := range keys {
		n := kills[element]
		progress.QuestEnemies = clampCount(progress.QuestEnemies + n)
		if validElement(element) {
			progress.QuestElementKills[element] = n
		}
	}
	return progress
}

// ProgressFromArenaEnd is challenge::progressFromArenaEnd(json, won): the counts of the
// result (yTEvm85f) of an ArenaBattleEnd body.
func (challengeNS) ProgressFromArenaEnd(json string, won bool) ChallengeProgress {
	req := gme.NewRaidRequest(json)
	result := req.Node("yTEvm85f")
	count := func(key string) int64 { return clampCount(gme.RaidRequestNumberOf(result, key, 0)) }

	var progress ChallengeProgress
	progress.ArenaBattles = 1
	if won {
		progress.ArenaWins = 1
	}
	// getPerfect: 1 only on a win with none of the player's units down.
	if won && count("s92RgSwp") == 1 {
		progress.ArenaFlawless = 1
	}
	progress.ArenaOverkills = count("Wnc6A31E")
	// getBbKnockDownCnt, or the sum of the three separate counters when it is missing.
	progress.ArenaBbKills = count("XRoD9Hg7")
	if progress.ArenaBbKills == 0 {
		progress.ArenaBbKills = clampCount(count("GRCVD1i8") + count("Uy15wSJd") + count("EfwspXXo"))
	}

	// getDefeatUnitsInfo: the id of each enemy unit killed, a "," list.
	for _, id := range SplitCsv(gme.RaidRequestTextOf(result, "sQ2aMk8B"), ',') {
		numbers := paramNumbers(id)
		if len(numbers) != 1 {
			continue
		}
		element := unitElement(numbers[0])
		if validElement(int64(element)) {
			progress.ArenaElementKills[element] = clampCount(progress.ArenaElementKills[element] + 1)
		}
	}
	return progress
}

// challengeRow returns the MST row of a challenge id, nil when this data lacks it.
func challengeRow(subjectID int64) *packets.AchievementSubjectMst {
	if !Challenge.IsChallengeID(subjectID) {
		return nil
	}
	table := theCache().AchievementSubjectMst()
	for i := range table {
		if int64(table[i].ID) == subjectID && int32(table[i].Category) == ChallengeCategory {
			return &table[i]
		}
	}
	return nil
}

func challengeNow() int64 { return int64(gme.GameClock.NowSeconds()) }

func toInt32(value int64) int32 {
	return int32(min(max(value, math.MinInt32), math.MaxInt32))
}

// acceptCap returns how many challenges can be held at once (DefineMst p3pXbuHA); 0 or
// less: no limit.
func acceptCap() int32 {
	return int32(theCache().InitializeResp().Defines.MaxAchievementChallengeAcceptCount)
}

// challengeAttempt is struct Attempt: a recorded attempt.
type challengeAttempt struct {
	windowDay    int64
	subjectID    int32
	state        int32
	progress     int64
	rewarded     bool
	failNotified bool
}

func loadAttempts(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]challengeAttempt, error) {
	rows, err := database.Exec(ctx,
		"SELECT window_day, subject_id, state, progress, reward_received, fail_notified"+
			" FROM user_daily_challenges WHERE user_id = $1 ORDER BY window_day, subject_id;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	attempts := make([]challengeAttempt, 0, rows.Len())
	for _, row := range rows.Rows() {
		attempts = append(attempts, challengeAttempt{
			windowDay:    row.Int64("window_day"),
			subjectID:    row.Int32("subject_id"),
			state:        row.Int32("state"),
			progress:     row.Int64("progress"),
			rewarded:     row.Int32("reward_received") != 0,
			failNotified: row.Int32("fail_notified") != 0,
		})
	}
	return attempts, nil
}

// challengeBoard is struct Board: what the challenge bucket holds, shared by the list, the
// acceptance limit and the badge so that they agree.
type challengeBoard struct {
	window    ChallengeWindow
	leftovers []challengeAttempt         // finished in an earlier window, unclaimed
	open      map[int32]challengeAttempt // attempts of the open window, by id
	expired   []challengeAttempt         // started before, expired, not yet reported
}

func boardOf(attempts []challengeAttempt, now int64) challengeBoard {
	board := challengeBoard{window: Challenge.WindowAt(now), open: map[int32]challengeAttempt{}}
	leftoverIDs := map[int32]bool{}
	for _, attempt := range attempts {
		if attempt.windowDay == board.window.StartDay {
			board.open[attempt.subjectID] = attempt
			continue
		}
		if attempt.windowDay > board.window.StartDay {
			continue // written under a clock that has since gone back
		}
		if attempt.state == 2 && !attempt.rewarded {
			// The OLDEST unclaimed one per id is the one a claim pays.
			if !leftoverIDs[attempt.subjectID] {
				leftoverIDs[attempt.subjectID] = true
				board.leftovers = append(board.leftovers, attempt)
			}
		} else if attempt.state == 1 && !attempt.failNotified {
			board.expired = append(board.expired, attempt)
		}
	}
	return board
}

func (b *challengeBoard) shadowed(id int32) bool {
	return slices.ContainsFunc(b.leftovers, func(a challengeAttempt) bool { return a.subjectID == id })
}

// heldCount is what the client counts against the limit (getAcceptCount): state 1, and
// state 2 whose reward is still to be claimed.
func heldCount(board *challengeBoard) int32 {
	held := int32(len(board.leftovers))
	for id, attempt := range board.open {
		if !board.shadowed(id) && (attempt.state == 1 || (attempt.state == 2 && !attempt.rewarded)) {
			held++
		}
	}
	return held
}

func challengeRowFor(subjectID int32, target, progress int64, state, rewardReceived int32, secondsLeft int64) packets.UserAchievementSubjectInfo {
	var row packets.UserAchievementSubjectInfo
	row.SubjectID = itoa(subjectID)
	row.Progress = packets.I64Str(min(max(progress, 0), target))
	row.NeedCount = packets.I32Str(toInt32(target))
	row.State = packets.I32Str(state)
	row.RewardReceived = packets.I32Str(rewardReceived)
	// >= 1 shows the countdown, 0 "Time Expired", < 0 nothing.
	row.TimeLeft = packets.I32Str(toInt32(secondsLeft))
	row.NewFlag = 0
	return row
}

// AdvanceDailyChallenges is advanceDailyChallenges(database, identity, progress): adds
// what a battle did to each STARTED challenge of the open window. Nothing for a challenge
// not started, nothing at all when progress is empty (can be called unconditionally).
// database: the transaction of the handler that saw the event.
func AdvanceDailyChallenges(ctx context.Context, database db.Database, identity gme.UserIdentity, progress *ChallengeProgress) error {
	if progress.Empty() {
		return nil
	}

	window := Challenge.WindowAt(challengeNow())
	running, err := database.Exec(ctx,
		"SELECT subject_id, progress FROM user_daily_challenges"+
			" WHERE user_id = $1 AND window_day = $2 AND state = 1;",
		identity.UserID, window.StartDay)
	if err != nil {
		return err
	}
	for _, row := range running.Rows() {
		subjectID := row.Int32("subject_id")
		subject := challengeRow(int64(subjectID))
		if subject == nil {
			continue
		}
		condition := Challenge.ConditionOf(subject)
		amount := Challenge.AmountFor(condition, progress)
		if amount <= 0 {
			continue
		}

		before := row.Int64("progress")
		after := before + amount
		if condition.HighWater {
			after = max(before, amount)
		}
		after = min(condition.Target, after)
		if after == before {
			continue
		}
		state := int32(1)
		if after >= condition.Target {
			state = 2
		}
		if _, err := database.Exec(ctx,
			"UPDATE user_daily_challenges SET progress = $1, state = $2"+
				" WHERE user_id = $3 AND window_day = $4 AND subject_id = $5 AND state = 1;",
			after, state, identity.UserID, window.StartDay, subjectID); err != nil {
			return err
		}
		logInfo("DailyChallenges: " + identity.UserID + " " + itoa(subjectID) + " " +
			strconv.FormatInt(before, 10) + " -> " + strconv.FormatInt(after, 10) + "/" +
			strconv.FormatInt(condition.Target, 10))
	}
	return nil
}

// LoadDailyChallengeRows is loadDailyChallengeRows(database, identity): the rows of the
// Challenges tab (bucket (2, 0)): challenges finished in an earlier window and unclaimed,
// then the open window (0 Start, 1 in progress, 2 finished) with its remaining seconds, and
// once each a state 3 for a started challenge that expired ("expired" notice, recorded here
// so that it is not repeated).
func LoadDailyChallengeRows(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.UserAchievementSubjectInfo, error) {
	now := challengeNow()
	attempts, err := loadAttempts(ctx, database, identity)
	if err != nil {
		return nil, err
	}
	board := boardOf(attempts, now)
	secondsLeft := max(board.window.EndsAt-now, 1)

	rows := []packets.UserAchievementSubjectInfo{}
	sent := map[int32]bool{}
	for _, attempt := range board.leftovers {
		subject := challengeRow(int64(attempt.subjectID))
		if subject == nil {
			continue
		}
		rows = append(rows, challengeRowFor(attempt.subjectID, Challenge.ConditionOf(subject).Target,
			attempt.progress, 2, 1, -1))
		sent[attempt.subjectID] = true
	}

	for _, subjectID := range board.window.SubjectIDs {
		subject := challengeRow(int64(subjectID))
		if subject == nil || sent[subjectID] {
			continue
		}
		target := Challenge.ConditionOf(subject).Target
		if target <= 0 {
			continue // a condition this server cannot count is not offered
		}
		it, ok := board.open[subjectID]
		switch {
		case !ok:
			rows = append(rows, challengeRowFor(subjectID, target, 0, 0, 0, secondsLeft))
		case it.state == 2:
			received := int32(1)
			if it.rewarded {
				received = 2
			}
			rows = append(rows, challengeRowFor(subjectID, target, it.progress, 2, received, -1))
		default:
			rows = append(rows, challengeRowFor(subjectID, target, it.progress, 1, 0, secondsLeft))
		}
		sent[subjectID] = true
	}

	// THE EXPIRY NOTICE, ONCE.
	expired := map[int32]bool{}
	for _, attempt := range board.expired {
		subject := challengeRow(int64(attempt.subjectID))
		if subject != nil && !expired[attempt.subjectID] {
			expired[attempt.subjectID] = true
			rows = append(rows, challengeRowFor(attempt.subjectID, Challenge.ConditionOf(subject).Target,
				attempt.progress, 3, 0, 0))
		}
		if _, err := database.Exec(ctx,
			"UPDATE user_daily_challenges SET fail_notified = 1"+
				" WHERE user_id = $1 AND window_day = $2 AND subject_id = $3;",
			identity.UserID, attempt.windowDay, attempt.subjectID); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// ChallengeAcceptResult is enum class ChallengeAcceptResult: why Start / Give Up changed
// something or not.
type ChallengeAcceptResult int

const (
	ChallengeStarted     ChallengeAcceptResult = iota
	ChallengeGaveUp                            // given up
	ChallengeNotOffered                        // not in the open window
	ChallengeAlreadyHeld                       // already held
	ChallengeCapReached                        // limit reached
	ChallengeNotGivenUp                        // not in progress, nothing to give up
)

// AcceptDailyChallenge is acceptDailyChallenge(database, identity, subjectId,
// acceptFlag): AchievementAccept for a category 2 row: 1 starts, 2 gives up (the attempt
// and its progress disappear).
func AcceptDailyChallenge(ctx context.Context, database db.Database, identity gme.UserIdentity, subjectID, acceptFlag int32) (ChallengeAcceptResult, error) {
	now := challengeNow()
	window := Challenge.WindowAt(now)
	if !slices.Contains(window.SubjectIDs, subjectID) || challengeRow(int64(subjectID)) == nil {
		return ChallengeNotOffered, nil
	}
	attempts, err := loadAttempts(ctx, database, identity)
	if err != nil {
		return 0, err
	}
	board := boardOf(attempts, now)
	held, isHeld := board.open[subjectID]

	if acceptFlag == 2 {
		if !isHeld || held.state != 1 {
			return ChallengeNotGivenUp, nil
		}
		if _, err := database.Exec(ctx,
			"DELETE FROM user_daily_challenges"+
				" WHERE user_id = $1 AND window_day = $2 AND subject_id = $3 AND state = 1;",
			identity.UserID, board.window.StartDay, subjectID); err != nil {
			return 0, err
		}
		return ChallengeGaveUp, nil
	}

	// A finished attempt of an earlier window with the same id is shown in its place: there
	// is no Start on screen.
	if isHeld || board.shadowed(subjectID) {
		return ChallengeAlreadyHeld, nil
	}
	if limit := acceptCap(); limit > 0 && heldCount(&board) >= limit {
		return ChallengeCapReached, nil
	}

	// The settled attempts of earlier windows are history that nobody reads: removed here,
	// where the table grows.
	if _, err := database.Exec(ctx,
		"DELETE FROM user_daily_challenges WHERE user_id = $1 AND window_day < $2"+
			" AND (reward_received = 1 OR (state = 1 AND fail_notified = 1));",
		identity.UserID, board.window.StartDay); err != nil {
		return 0, err
	}
	if _, err := database.Exec(ctx,
		"INSERT INTO user_daily_challenges"+
			" (user_id, window_day, subject_id, state, progress, reward_received, fail_notified, accepted_at)"+
			" VALUES ($1, $2, $3, 1, 0, 0, 0, $4)"+
			" ON CONFLICT(user_id, window_day, subject_id) DO NOTHING;",
		identity.UserID, board.window.StartDay, subjectID, now); err != nil {
		return 0, err
	}
	return ChallengeStarted, nil
}

// ClaimDailyChallenge is claimDailyChallenge(database, identity, subjectId): locks the
// reward of the oldest finished and unclaimed challenge with this id; the caller pays the
// points of the MST row. False: not finished, or already paid.
func ClaimDailyChallenge(ctx context.Context, database db.Database, identity gme.UserIdentity, subjectID int32) (bool, error) {
	window := Challenge.WindowAt(challengeNow())
	latched, err := database.Exec(ctx,
		"UPDATE user_daily_challenges SET reward_received = 1"+
			" WHERE user_id = $1 AND subject_id = $2 AND window_day = ("+
			"   SELECT MIN(window_day) FROM user_daily_challenges"+
			"   WHERE user_id = $1 AND subject_id = $2 AND window_day <= $3"+
			"     AND state = 2 AND reward_received = 0)"+
			" AND state = 2 AND reward_received = 0"+
			" RETURNING window_day;",
		identity.UserID, subjectID, window.StartDay)
	if err != nil {
		return false, err
	}
	return !latched.Empty(), nil
}

// DailyChallengesClaimable is dailyChallengesClaimable(database, identity): how many
// challenges are finished and unclaimed (the tab's badge).
func DailyChallengesClaimable(ctx context.Context, database db.Database, identity gme.UserIdentity) (int32, error) {
	attempts, err := loadAttempts(ctx, database, identity)
	if err != nil {
		return 0, err
	}
	board := boardOf(attempts, challengeNow())
	claimable := int32(len(board.leftovers))
	for id, attempt := range board.open {
		if !board.shadowed(id) && attempt.state == 2 && !attempt.rewarded {
			claimable++
		}
	}
	return claimable, nil
}
