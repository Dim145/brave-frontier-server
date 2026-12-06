package challenge

// Port of gme/common/FrontierHunterDetail.hpp (namespace gme::frohun::detail): what the
// Frontier Hunter files (frontier_hunter*.go) share. The public API is in frontier_hunter.go.

import (
	"strings"

	"bfserver/internal/util"
)

// MVP boards (challenge_mvp_mst rank_type): 101-104 the best battle on a quest; 201-206 the
// week's totals of the note's counters (7cev0fzQ). 207 "helped" has no counter: this board
// stays empty.
const (
	kRankTotal      int32 = 1
	kRankQuestFirst int32 = 101
	kRankQuestLast  int32 = 199
)

// The kinds of receipt cards (ChallengeReceiptScene): 1 shows a Hunter Rank step when HRID > 1
// and a plain reward card when HRID is 1; 2 is an MVP card.
const (
	kCardRank int32 = 1
	kCardMvp  int32 = 2
)

// kRewardHunterRank: reward type 10 is "Hunter Rank +target_cnt", never a gift: it applies to
// the stored rank.
const kRewardHunterRank int32 = 10

// Sizes of the boards the client draws: RankOrder <= 30 on the total and the MVPs, <= 1000 on
// the friends.
const (
	kBoardRows  int32 = 30
	kFriendRows int32 = 100
)

// kUnplacedOrder is the RankOrder of the row of a player without a position (beyond 30).
const kUnplacedOrder int32 = 9999

// kNoRewardRow is a ZSC3t4Fv row of a kind the client drops (only 1 and 2 stay): sent as row 0,
// it empties the reward lists of the result screen without adding anything.
const kNoRewardRow = `{"IkmC8gG2":"0","empaR60j":"0","30Kw4WBa":"0","TdDHf59J":"0","wJsB35iH":"0","37moriMq":""}`

// kMaxWeeksPerClaim is the maximum number of unpaid weeks one claim settles.
const kMaxWeeksPerClaim = 8

// parseInt is detail::parseInt(text, fallback = 0), std::strtoll in base 10; fallback for an
// empty text or one without digits.
func parseInt(text string, fallback int64) int64 {
	if text == "" {
		return fallback
	}
	v, ok := strtoll(text)
	if !ok {
		return fallback
	}
	return v
}

// split is detail::split(text, sep), the pieces of std::getline: a trailing separator does not
// give an empty piece; an empty text gives none.
func split(text string, sep byte) []string {
	parts := strings.Split(text, string(sep))
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// jsonText is detail::jsonText(text), the string written by glz::write_json.
func jsonText(text string) string { return glazeString(text) }

// safeID is detail::safeId(id): 1 to 32 alphanumeric characters (isalnum of the "C" locale).
func safeID(id string) bool {
	if id == "" || len(id) > 32 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(util.IsDigit(c) || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// The data of the current event, indexed once.

type pointReward struct {
	rewardID   int32
	pointStart int64
	typ        int32
	targetID   int32
	count      int32
	param      string
}

type ladderRow struct {
	typ      int32
	targetID int32
	count    int32
}

type rankRow struct {
	rankType int32
	rankMin  int32
	rankMax  int32
	typ      int32
	targetID int32
	count    int32
	comment  string
}

type mvpBoard struct {
	rankType  int32
	missionID string // as challenge_mvp_mst has it: "0" for the 2xx
}

// gradeStep is a (score, grade) pair of grades.
type gradeStep struct {
	score int64
	grade int32
}

// frohunEventData is detail::EventData. The std::map become util.SortedMap (iteration in key
// order).
type frohunEventData struct {
	eventID      int32
	endComment   string
	quests       util.SortedMap[int32, FrohunQuestRules]
	grades       util.SortedMap[int32, []gradeStep]   // mission -> (score, grade)
	pointRewards util.SortedMap[int32, []pointReward] // mission -> rows
	rankRows     []rankRow
	mvpBoards    []mvpBoard
	ladder       util.SortedMap[int32, ladderRow] // HR level -> reward
	maxHr        int32
}

// ---------------------------------------------------------------------------
// Boards (frontier_hunter_boards.go).

// boardSQL is detail::BoardSql, a board in SQL over a player's rows for a week: the value it
// ranks and the instant it last grew (tie-break: the first to arrive).
type boardSQL struct {
	value   string
	reached string
}

func (b boardSQL) empty() bool { return b.value == "" }

// placing is detail::Placing, a player's value and position on a board (rank 0: no position).
type placingResult struct {
	value int64
	rank  int32
}

// boardEntry is detail::BoardEntry.
type boardEntry struct {
	userID string
	value  int64
	runs   int64
	order  int32
}

// ---------------------------------------------------------------------------
// Hunter Rank and receipt cards (frontier_hunter_claim.go).

// card is detail::Card, a receipt card (ChallengeRankRewardResponse, p73SJiWv).
type card struct {
	infoType  int32
	rankType  int32
	missionID string
	hrID      int32
	typ       int32
	targetID  int32
	count     int32
}

// newCard is Card{} (kind 1, mission "0", HR 1).
func newCard() card { return card{infoType: kCardRank, missionID: "0", hrID: FrohunBaseHunterRank} }
