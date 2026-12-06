package forge

// Port of forge/RepeatClear.hpp and RepeatClear.cpp: the mission reward lists, first
// clear (mission_mst SiYs27Cj) and the forge's repeated clears (S2ChOKo6), paid as
// gifts.
//
//	list   = [ "daily:" N "," ] reward { "," reward }      (daily: only for the repeated list)
//	reward = type ":" id ":" amount ":0:0" [ ":" elgifSkill ]
//
// The client's F_MISSION_MST keeps S2ChOKo6 empty: a repeated reward only comes from
// the server's copy of mission_mst, written by the mission_mst overlay, whose check
// (RewardListError) has already proven that it reads.

import (
	"strings"
	"sync"
)

// ClearReward is forge::ClearReward: ID empty for a currency; ExtraSkill is the skill
// of an Elgif unit (#38).
type ClearReward struct {
	Type       int32
	ID         string
	Amount     int32
	ExtraSkill int32
}

// RepeatRewards is forge::RepeatRewards: the rewards for the repeated clears of a
// mission.
type RepeatRewards struct {
	DailyLimit int32 // repeated clears paid per game day; 0 = all
	Rewards    []ClearReward
}

// KRepeatClearShop is kRepeatClearShop: the shop name under which the daily cap is
// counted, in user_exchange_purchases.
const KRepeatClearShop = "repeat-clear"

func rewardNumber(text string) (int32, bool) { return fromCharsInt32Whole(text) }

// ParseClearRewards is forge::parseClearRewards: a reward list; a malformed entry (or
// the daily: prefix) is skipped.
func ParseClearRewards(raw string) []ClearReward {
	return parseClearRewards(raw, extraSkillFromParam)
}

func parseClearRewards(raw string, extraSkill func(string) int32) []ClearReward {
	var out []ClearReward
	if raw == "" {
		return out
	}
	for _, entry := range strings.Split(raw, ",") {
		// type:id:amount, two fields nothing reads, and the Elgif skill.
		parts := strings.Split(entry, ":")
		if len(parts) < 3 {
			continue
		}
		typ, ok1 := rewardNumber(parts[0])
		amount, ok2 := rewardNumber(parts[2])
		if !ok1 || !ok2 || typ <= 0 || amount <= 0 {
			continue // malformed, or the daily: prefix: skipped
		}
		var skill int32
		if typ == 6 && len(parts) == 6 {
			skill = extraSkill(entry)
		}
		id := parts[1]
		if id == "0" {
			id = ""
		}
		out = append(out, ClearReward{Type: typ, ID: id, Amount: amount, ExtraSkill: skill})
	}
	return out
}

// ParseRepeatRewards is forge::parseRepeatRewards: S2ChOKo6 parsed; false if it names
// no reward.
func ParseRepeatRewards(raw string) (RepeatRewards, bool) {
	return parseRepeatRewards(raw, extraSkillFromParam)
}

func parseRepeatRewards(raw string, extraSkill func(string) int32) (RepeatRewards, bool) {
	var out RepeatRewards
	list := raw
	if strings.HasPrefix(list, "daily:") {
		comma := strings.IndexByte(list, ',')
		capText := list[6:]
		if comma >= 0 {
			capText = list[6:comma]
		}
		limit, ok := rewardNumber(capText)
		if !ok || limit < 1 {
			return RepeatRewards{}, false
		}
		out.DailyLimit = limit
		if comma < 0 {
			list = ""
		} else {
			list = list[comma+1:]
		}
	}
	out.Rewards = parseClearRewards(list, extraSkill)
	if len(out.Rewards) == 0 {
		return RepeatRewards{}, false
	}
	return out, true
}

// repeatEntry is the S2ChOKo6 of a mission, parsed on first use.
//
// Identical to the C++: the C++ server reads the list as soon as ServerCache goes over
// mission_mst, where theServer()->cache() already has its extra_passive_skills. Here the
// cache is only installed after Setup: the Elgif skill (gme::extraSkillFromParam) is
// resolved at the first GetRepeatRewards, with the same result.
type repeatEntry struct {
	raw    string
	once   sync.Once
	parsed RepeatRewards
}

var repeatRegistry = struct {
	sync.Mutex
	m map[int32]*repeatEntry
}{m: map[int32]*repeatEntry{}}

// NoteRepeatRewards is forge::noteRepeatRewards: at startup (ServerCache going over
// mission_mst), the S2ChOKo6 of a mission; empty: ignored.
func NoteRepeatRewards(missionID int32, raw string) {
	if raw == "" {
		return
	}
	if _, ok := parseRepeatRewards(raw, func(string) int32 { return 0 }); !ok {
		return
	}
	repeatRegistry.Lock()
	defer repeatRegistry.Unlock()
	repeatRegistry.m[missionID] = &repeatEntry{raw: raw}
}

// GetRepeatRewards is forge::repeatRewards(missionId): what a repeated clear of the
// mission pays, or nil. Fixed after startup.
func GetRepeatRewards(missionID int32) *RepeatRewards {
	repeatRegistry.Lock()
	e, ok := repeatRegistry.m[missionID]
	repeatRegistry.Unlock()
	if !ok {
		return nil
	}
	e.once.Do(func() { e.parsed, _ = ParseRepeatRewards(e.raw) })
	return &e.parsed
}
