package challenge

// Port of gme/common/FrontierHunterData.cpp: the data of the current Frontier Hunter event,
// indexed once (local static of eventData()).

import (
	"sync"

	"bfserver/internal/cache"
	"bfserver/internal/util"
)

// kScoreCounterMax: the battle score counter has seven digits.
const kScoreCounterMax int64 = 9_999_999

func buildEventData(c *cache.ServerCache, eventID int32) *frohunEventData {
	data := &frohunEventData{maxHr: FrohunBaseHunterRank}
	init := c.InitializeResp()
	data.eventID = eventID

	for _, event := range init.Challenge {
		if int32(event.ID) == data.eventID {
			data.endComment = event.Comment3
		}
	}

	for _, hr := range init.ChallengeHr {
		data.ladder.Set(int32(hr.ID), ladderRow{typ: int32(hr.PresentTyp), targetID: int32(hr.TargetID), count: int32(hr.TargetCnt)})
		data.maxHr = max(data.maxHr, int32(hr.ID))
	}

	if data.eventID == 0 {
		return data
	}

	for _, mis := range init.ChallengeMis {
		if int32(mis.ID) != data.eventID {
			continue
		}
		var rules FrohunQuestRules
		rules.EventID = data.eventID
		rules.MissionID = int32(mis.MissionID)
		rates := split(mis.ScoreRate, ',')
		// [17] is the Esteem -> Frontier Service rate; the client only reads [0..16]:
		// the conversion has always been the server's. 1 % when the row has none.
		rules.ServicePercent = 1.0
		if len(rates) > 17 {
			rules.ServicePercent = strtod(rates[17])
		}
		if !(rules.ServicePercent > 0.0) {
			rules.ServicePercent = 1.0
		}
		data.quests.Set(int32(mis.MissionID), rules)
	}

	for _, grade := range init.ChallengeGrade {
		mission := int32(grade.MissionID)
		if data.quests.Contains(mission) {
			list, _ := data.grades.Get(mission)
			data.grades.Set(mission, append(list, gradeStep{score: int64(int32(grade.Scope)), grade: int32(grade.GradeID)}))
		}
	}
	for _, mission := range data.grades.Keys() {
		list := data.grades.At(mission)
		util.Sort(list, func(a, b gradeStep) bool {
			return a.score < b.score || a.score == b.score && a.grade < b.grade
		})
	}

	for _, reward := range init.ChallengeReward {
		mission := int32(reward.MissionID)
		if !data.quests.Contains(mission) {
			continue
		}
		list, _ := data.pointRewards.Get(mission)
		data.pointRewards.Set(mission, append(list, pointReward{
			rewardID: int32(reward.RewardID), pointStart: int64(int32(reward.PointStart)), typ: int32(reward.RewardType),
			targetID: int32(reward.TargetID), count: int32(reward.TargetCnt), param: reward.RewardParam,
		}))
	}

	// The score the client announces is its own count: bounded, but generously
	// (7 digits, or three times the quest's highest reward or highest grade when that
	// is more).
	for _, mission := range data.quests.Keys() {
		rules := data.quests.At(mission)
		var top int64
		// ISO C++: data.pointRewards[mission] and data.grades[mission] (operator[])
		// create an empty list for the quest that has none; no visible effect.
		rewards, _ := data.pointRewards.Get(mission)
		for _, row := range rewards {
			top = max(top, row.pointStart)
		}
		grades, _ := data.grades.Get(mission)
		for _, g := range grades {
			top = max(top, g.score)
		}
		rules.ScoreCap = max(top*3, kScoreCounterMax)
		data.quests.Set(mission, rules)
	}

	// Some events carry each rank reward row twice (48, 83, 91): a set keeps one of
	// each, so as to pay nothing twice.
	type rankKey struct{ rankType, rankMin, rankMax, rewardType, targetID, targetCnt int32 }
	seen := map[rankKey]bool{}
	for _, row := range init.ChallengeRankReward {
		if int32(row.FronhunID) != data.eventID {
			continue
		}
		key := rankKey{int32(row.RankType), int32(row.RankMin), int32(row.RankMax), int32(row.RewardType),
			int32(row.TargetID), int32(row.TargetCnt)}
		if seen[key] {
			continue
		}
		seen[key] = true
		data.rankRows = append(data.rankRows, rankRow{
			rankType: int32(row.RankType), rankMin: int32(row.RankMin), rankMax: int32(row.RankMax),
			typ: int32(row.RewardType), targetID: int32(row.TargetID), count: int32(row.TargetCnt), comment: row.Commentm,
		})
	}

	for _, mvp := range init.ChallengeMvp {
		if int32(mvp.ID) == data.eventID {
			data.mvpBoards = append(data.mvpBoards, mvpBoard{rankType: int32(mvp.RankType), missionID: itoa(int32(mvp.MissionID))})
		}
	}
	return data
}

// eventDataSet holds the data of each event built so far: one, or each event of a rotation
// (extension X30).
type eventDataSet struct {
	mu   sync.Mutex
	byID map[int32]*frohunEventData
}

var eventDataMemo cacheMemo[*eventDataSet]

// eventDataOf returns the data of an event, built on its first call.
func eventDataOf(eventID int32) *frohunEventData {
	c := theCache()
	set := eventDataMemo.get(func(*cache.ServerCache) *eventDataSet {
		return &eventDataSet{byID: map[int32]*frohunEventData{}}
	})
	set.mu.Lock()
	defer set.mu.Unlock()
	if d, ok := set.byID[eventID]; ok {
		return d
	}
	d := buildEventData(c, eventID)
	set.byID[eventID] = d
	return d
}

// eventData is detail::eventData(), the data of the current event: the one in service, or the
// one the rotation runs this week (extension X30).
func eventData() *frohunEventData { return eventDataOf(Frohun.EventAt(Frohun.CycleNow())) }
