package forge

// Port of forge/MstChecks.hpp and MstChecks.cpp: the per-table checks that an
// MST override goes through on top of the column checks, what the game code
// assumes about these tables.

import (
	"math"
	"strconv"
	"strings"
)

// payableRewardTypes: the reward types that the Presents box can pay out.
var payableRewardTypes = map[int64]bool{3: true, 4: true, 5: true, 6: true, 7: true, 8: true, 9: true, 11: true,
	12: true, 17: true, 18: true, 8000: true, 8001: true, 8002: true, 8004: true, 8005: true}

// RewardListError is forge::rewardListError: a mission reward list
// (mission_mst SiYs27Cj, and S2ChOKo6 with an optional leading daily:N),
// type:id:amount:0:0[:Elgif skill] separated by commas. Why it cannot be read,
// or false.
func RewardListError(text string, allowDaily bool) (string, bool) {
	entries := strings.Split(text, ",")
	rewards := 0
	for i, entry := range entries {
		if entry == "" {
			return "has an empty entry (two commas in a row, or a comma at an end)", true
		}
		if strings.HasPrefix(entry, "daily:") {
			if !allowDaily || i != 0 {
				return "\"" + entry + "\": daily:N may only open the repeat-clear list", true
			}
			n, ok := fromCharsInt64Whole(entry[6:])
			if !ok || n < 1 || n > 100 {
				return "\"" + entry + "\": the daily cap must be a whole number from 1 to 100", true
			}
			continue
		}
		var fields []int64
		for _, part := range strings.Split(entry, ":") {
			n, ok := fromCharsInt64Whole(part)
			if !ok || n < 0 {
				return "\"" + entry + "\" is not type:id:amount:0:0 with whole numbers", true
			}
			fields = append(fields, n)
		}
		if len(fields) != 5 && len(fields) != 6 {
			return "\"" + entry + "\" is not type:id:amount:0:0", true
		}
		if !payableRewardTypes[fields[0]] {
			return "\"" + entry + "\": the present box cannot pay reward type " + strconv.FormatInt(fields[0], 10), true
		}
		if fields[2] <= 0 {
			return "\"" + entry + "\": the amount must be at least 1", true
		}
		if len(fields) == 6 && fields[0] != 6 {
			return "\"" + entry + "\": only a unit (type 6) carries a sixth field, its Elgif skill", true
		}
		rewards++
	}
	if rewards == 0 {
		return "names no reward", true
	}
	return "", false
}

// tableProblem is forge::tableProblem: why the merged table breaks an
// assumption of the game, or false. overlayRows: the rows the file wrote;
// addedIDs: the keys it added; merged: the whole table.
func tableProblem(table string, overlayRows []*jsonValue, addedIDs map[string]bool, merged *jsonValue) (string, bool) {
	switch table {
	case "gacha_category_mst.json":
		for _, row := range overlayRows {
			id, ok := wholeNumber(row.get("vx9uyQVQ"))
			if !ok {
				id = -1
			}
			if (id >= 21 && id <= 23) || (id >= 101 && id <= 199) || (id >= 9101 && id <= 9104) || (id >= 9111 && id <= 9112) {
				return "Rail tile " + strconv.FormatInt(id, 10) + " is a tile id the server fills itself " +
					"(21-23 featured, 101-199 selectors, 9101-9104 Unit Pick, 9111-9112 Race Pick); pick another id.", true
			}
		}
	case "gacha_mst.json":
		// std::set<std::string>: iteration in string order.
		for _, id := range sortedKeys(addedIDs) {
			n, ok := wholeNumber(jsonStr(id))
			if !ok {
				n = 0
			}
			if n >= 20161 && n <= 20213 {
				return "Banner " + id + " is in 20161-20213, the ids Race Pick and Unit Pick use; pick another id.", true
			}
		}
	case "gacha_effect_mst.json":
		last := int64(math.MinInt64)
		for _, row := range merged.elems() {
			rarity, ok := wholeNumber(row.get("7ofj5xa1"))
			if !ok {
				rarity = 0
			}
			if rarity < last {
				return "Summon effects must stay sorted by rarity (7ofj5xa1): a pull stops at the first higher rarity.", true
			}
			last = rarity
		}
	case "area_mst.json":
		areas := map[string]bool{}
		for _, row := range merged.elems() {
			areas[valueText(row.get("VjCY7rX4"))] = true
		}
		for _, row := range overlayRows {
			parent := row.get("sHMai2ZG")
			if parent.isNull() || valueText(parent) == "0" {
				continue
			}
			if !areas[valueText(parent)] {
				return "Area " + valueText(row.get("VjCY7rX4")) + " names parent area " + valueText(parent) +
					", which is not in the area table.", true
			}
		}
	case "mission_mst.json":
		for _, row := range overlayRows {
			id := valueText(row.get("j28VNcUW"))
			for _, c := range []struct {
				column, what string
				daily        bool
			}{{"SiYs27Cj", "first-clear rewards", false}, {"S2ChOKo6", "repeat-clear rewards", true}} {
				v := row.get(c.column)
				if !v.isString() || v.s == "" {
					continue
				}
				if why, bad := RewardListError(v.s, c.daily); bad {
					return "Mission " + id + "'s " + c.what + " (" + c.column + ") " + why + ".", true
				}
			}
		}
	}
	return "", false
}
