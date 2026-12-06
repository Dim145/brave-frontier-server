package guildraid

import (
	"encoding/json"
	"strconv"
)

// Client phases (GuildRaidRoundInfo::setCurrentPhase(char const*), 0x1ca3bc8): the field
// djaB081u is a STRING compared to these names; any other value leaves the phase at 0.
const (
	PhasePrep          = "PREP"          // 1
	PhasePrepClosed    = "PREP_CLOSED"   // 2
	PhaseBattle        = "BATTLE"        // 3
	PhaseBattleEnd     = "BATTLE_END"    // 4
	PhaseConsolidation = "CONSOLIDATION" // 5
	PhaseSeasonResult  = "SEASON_RESULT" // 6
	PhaseSeasonEnd     = "SEASON_END"    // 7
)

// Response block keys (GameResponseParser::getResponseObject, 0x1392568).
const (
	GroupRoundInfo  = "Nebq4d8x" // GuildRaidRoundInfoResponse
	GroupSeasonData = "mK6fd7L7" // GuildRaidSeasonDataResponse
	GroupUserInfo   = "IG8atK9y" // GuildRaidUserInfoResponse
)

// Round is the clock of a round (GuildRaidRoundInfoResponse::readParam, 0x1c61e24). Times
// are in Unix seconds, EXCEPT PhaseRemaining and OutpostRelocateRemain: remaining DURATIONS,
// which the client counts from reception (setCurrentPhaseEndTime, 0x1ca3b68, and
// setOutpostRelocateRemainTime keep the phone's time alongside; getPhaseRemainingTime =
// duration + received − now). Seen on the emulator: a Unix time there shows "498736:15:05".
type Round struct {
	SeasonID, RoundID                    int32
	MatchID                              int32 // s385qzx9: the match of the round ("Round No. 1-2")
	TeamScore, RivalScore                int64 // gE2NN2xi, qXCIfZIk: BCP of the room and of the rival (map header)
	ServerTime                           int64
	PreparationEnd, BattlePreparationEnd int64
	BattleEnd, ConsolidationEnd          int64
	Phase                                string
	PhaseRemaining                       int64
	OutpostRelocateRemain                int64
}

func itoa64(v int64) string { return strconv.FormatInt(v, 10) }

func (r Round) row() map[string]string {
	return map[string]string{
		"dk39bDa1": strconv.Itoa(int(r.SeasonID)),
		"81tacsfJ": strconv.Itoa(int(r.RoundID)),
		"s385qzx9": strconv.Itoa(int(r.MatchID)),
		"gE2NN2xi": itoa64(r.TeamScore),
		"qXCIfZIk": itoa64(r.RivalScore),
		"z1I0P1Qk": itoa64(r.ServerTime),
		"qS4wLauD": itoa64(r.PreparationEnd),
		"l4txLZJ1": itoa64(r.BattlePreparationEnd),
		"WhVJkLa1": itoa64(r.BattleEnd),
		"6lldENEG": itoa64(r.ConsolidationEnd),
		"djaB081u": r.Phase,
		"ka8D1i0b": itoa64(r.PhaseRemaining),
		"d3B6aKl3": itoa64(r.OutpostRelocateRemain),
	}
}

// UserInfo is GuildRaidUserInfoResponse::readParam (0x1c634e8): the player's room (0:
// none), the Pusher channel and event.
type UserInfo struct {
	RoomID  int32
	Channel string
	Event   string
	Reward  bool // an end-of-round reward delivered this season (3Bzw3aeq: "!" badge)
}

func (u UserInfo) row() map[string]string {
	return map[string]string{
		"8VYd6xSX": strconv.Itoa(int(u.RoomID)),
		"kjP2h9a7": u.Channel,
		"Oapo42iv": u.Event,
		"3Bzw3aeq": b01(u.Reward),
	}
}

// InfoResponse returns the response to GuildRaidInfo: the clock, the list of seasons (most
// recent first) and the player's state.
func InfoResponse(r Round, seasons []int32, u UserInfo) string {
	b, _ := json.Marshal(InfoGroups(r, seasons, u))
	return string(b)
}

// InfoGroups returns the blocks of InfoResponse.
func InfoGroups(r Round, seasons []int32, u UserInfo) map[string]any {
	out := map[string]any{
		GroupRoundInfo: []map[string]string{r.row()},
		GroupUserInfo:  []map[string]string{u.row()},
	}
	var s []map[string]string
	for _, id := range seasons {
		s = append(s, map[string]string{"dk39bDa1": strconv.Itoa(int(id))})
	}
	if len(s) > 0 {
		out[GroupSeasonData] = s
	}
	return out
}

// Season table keys.
const (
	GroupSeasonMst     = "D30b6d82" // GuildRaidSeasonMstResponse
	GroupDifficultyMst = "o3BeU91Y" // GuildRaidDifficultyMstResponse
	GroupActionMst     = "J3k3Diq0" // GuildRaidActionMstResponse
)

// SeasonGroups returns the season table (GuildRaidSeasonMstResponse::readParam, 0x1c62a58:
// 81tacsfJ gives both the number of rounds and the chest group) and the difficulties of
// the data, with the AP cost of the actions.
func SeasonGroups(c *Content, seasons []Season) map[string]any {
	out := map[string]any{}
	var sm []map[string]string
	for _, s := range seasons {
		rounds := 0
		if n := len(s.Rounds); n > 0 {
			rounds = int(s.Rounds[n-1].Round)
		}
		sm = append(sm, map[string]string{"dk39bDa1": strconv.Itoa(int(s.ID)), "qA7M9EjP": itoa64(s.Start()),
			"81tacsfJ": strconv.Itoa(rounds), "H9sx5D08": strconv.Itoa(int(s.MapID))})
	}
	if len(sm) > 0 {
		out[GroupSeasonMst] = sm
	}
	if c != nil && len(c.Raid.Difficulties) > 0 {
		var dm []map[string]string
		for _, d := range c.Raid.Difficulties {
			dm = append(dm, map[string]string{"978aBi2C": strconv.Itoa(int(d.ID)), "M3q9XdiL": strconv.Itoa(int(d.SquadCost)),
				"3s2WIvPN": d.OutpostHP, "8p4IcdGE": d.OutpostAtk, "YCc6vBA3": d.OutpostDef, "O5hppsm5": d.OutpostRec,
				"S2u9Wj0A": d.BossHP, "ZuLTUtt7": d.BossAtk, "bA5uoea1": d.BossDef, "tRygllEy": d.BossRec})
		}
		out[GroupDifficultyMst] = dm
	}
	if c != nil && len(c.Raid.Actions) > 0 {
		var am []map[string]string
		for _, a := range c.Raid.Actions {
			am = append(am, map[string]string{"gHe39ba2": strconv.Itoa(int(a.ID)), "978aBi2C": strconv.Itoa(int(a.Difficulty)),
				"s35idar9": a.Name, "gvT2ds0Q": strconv.Itoa(int(a.Cost))})
		}
		out[GroupActionMst] = am
	}
	return out
}
