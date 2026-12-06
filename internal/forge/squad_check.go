package forge

// Port of forge/SquadCheck.hpp and SquadCheck.cpp: the squad rules of rules.json
// against the squad a MissionStart fights with.
//
// A normal quest reads user_decks, squad deckNum (Z0Y4RoD7). A trial reads
// user_trial_decks according to its dungeon type (TrialDeckRange): the client names its
// normal squad even for a trial, so each non-empty trial squad must follow each rule.
// The Strategy Zone reserves (member_type 2) count for the elements, the single
// element, the banned and required units, not for the number of units nor the cost. The
// helper is helperID (h7eY3sAK): none, one of the player's units (MYUNIT), or the card
// of a friend or a stranger as the selector showed it.

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/util"
)

type squadMember struct {
	unitID  int32
	reserve bool // Strategy Zone reserve (member_type 2)
}

type squad []squadMember

// squadHelper is what the checks know about the helper; the unit and the friendship are
// read only if a rule asks for it.
type squadHelper struct {
	used   bool
	own    bool
	unitID int32
}

func unitName(unitID int32) string {
	if facts, ok := GetUnitFacts(unitID); ok && facts.Name != "" {
		return facts.Name
	}
	return "Unit " + strconv.Itoa(int(unitID))
}

func elementOf(unitID int32) int32 {
	if facts, ok := GetUnitFacts(unitID); ok {
		return facts.Element
	}
	return 0
}

// elementList: "Fire", "Fire and Water", "Fire, Water and Earth".
func elementList(elements []int32, joiner string) string {
	var b strings.Builder
	for i, e := range elements {
		if i > 0 {
			if i+1 == len(elements) {
				b.WriteString(" " + joiner + " ")
			} else {
				b.WriteString(", ")
			}
		}
		b.WriteString(ElementName(e))
	}
	return b.String()
}

// squadProblem checks a squad against the checks of a rule (banned to required).
func squadProblem(rule *SquadRule, sq squad) (string, bool) {
	for _, m := range sq {
		if rule.Banned.Contains(m.unitID) {
			return unitName(m.unitID) + " can't be used in this quest. Change your squad.", true
		}
	}
	var units, cost int32
	for _, m := range sq {
		if m.reserve {
			continue
		}
		units++
		if facts, ok := GetUnitFacts(m.unitID); ok {
			cost += facts.Cost
		}
	}
	if rule.MaxUnits > 0 && units > rule.MaxUnits {
		noun := " units"
		if rule.MaxUnits == 1 {
			noun = " unit"
		}
		return "This quest allows at most " + strconv.Itoa(int(rule.MaxUnits)) + noun +
			" in your squad, not counting the helper.", true
	}
	if rule.MaxCost > 0 && cost > rule.MaxCost {
		return "Your squad costs " + strconv.Itoa(int(cost)) + "; this quest allows at most " +
			strconv.Itoa(int(rule.MaxCost)) + ". Change your squad.", true
	}
	if len(rule.Elements) > 0 {
		for _, m := range sq {
			if !slices.Contains(rule.Elements, elementOf(m.unitID)) {
				return "Only " + elementList(rule.Elements, "and") + " units can fight in this quest. Change your squad.", true
			}
		}
	}
	if rule.OneElement && len(sq) > 0 {
		first := elementOf(sq[0].unitID)
		for _, m := range sq {
			if elementOf(m.unitID) != first {
				return "All units in your squad must share one element in this quest.", true
			}
		}
	}
	for i := range rule.RequiredLines {
		line := &rule.RequiredLines[i]
		found := false
		for _, m := range sq {
			if line.Contains(m.unitID) {
				found = true
				break
			}
		}
		if !found {
			return "This quest needs " + unitName(rule.Required[i]) + " (any form) in your squad.", true
		}
	}
	return "", false
}

func readSquads(ctx context.Context, database db.Database, identity Identity, missionID, deckNum int32) (out []squad, err error) {
	defer db.Recover(&err)
	if first, last, trial := TrialDeckRange(missionID); trial {
		rows, err := database.Exec(ctx,
			"SELECT t.deck_num, t.member_type, u.unit_id FROM user_trial_decks t"+
				" JOIN user_units u ON u.user_id = t.user_id AND u.user_unit_id = t.user_unit_id"+
				" WHERE t.user_id = $1 AND t.deck_num BETWEEN $2 AND $3 AND t.user_unit_id > 0"+
				" ORDER BY t.deck_num, t.disp_order;",
			identity.UserID, first, last)
		if err != nil {
			return nil, err
		}
		byDeck := util.SortedMap[int32, squad]{}
		for _, row := range rows.Rows() {
			deck := row.Int32("deck_num")
			sq, _ := byDeck.Get(deck)
			byDeck.Set(deck, append(sq, squadMember{row.Int32("unit_id"), row.Int32("member_type") == 2}))
		}
		for _, sq := range byDeck.All() {
			out = append(out, sq)
		}
		return out, nil
	}
	rows, err := database.Exec(ctx,
		"SELECT d.member_type, u.unit_id FROM user_decks d"+
			" JOIN user_units u ON u.user_id = d.user_id AND u.user_unit_id = d.user_unit_id"+
			" WHERE d.user_id = $1 AND d.deck_type = 1 AND d.deck_num = $2 AND d.user_unit_id > 0"+
			" ORDER BY d.disp_order;",
		identity.UserID, deckNum)
	if err != nil {
		return nil, err
	}
	var sq squad
	for _, row := range rows.Rows() {
		sq = append(sq, squadMember{row.Int32("unit_id"), false})
	}
	return append(out, sq), nil
}

// CheckSquad is forge::checkSquad: the first rule broken (file order, checks in design
// order), or nil. A database error is passed up like the C++ exception.
func CheckSquad(ctx context.Context, database db.Database, snapshot *RulesSnapshot, identity Identity,
	missionID, deckNum int32, helperID string) (refusal *Refusal, err error) {
	defer db.Recover(&err)
	rules := snapshot.SquadRulesFor(missionID)
	if len(rules) == 0 {
		return nil, nil
	}
	_, _, trial := TrialDeckRange(missionID)
	squads, err := readSquads(ctx, database, identity, missionID, deckNum)
	if err != nil {
		return nil, err
	}

	var helper squadHelper
	helper.used = borrowedHelper(helperID)
	helper.own = helper.used && isOwnHelperID(helperID)
	unitRead := false
	var isFriend *bool

	for _, rule := range rules {
		refuse := func(message string) *Refusal {
			if rule.Message != "" {
				message = rule.Message
			}
			return &Refusal{Rule: rule.ID, Message: message}
		}
		if helper.used {
			if rule.Helper == HelperNone {
				return refuse("This quest must be done without a helper. Start it without one."), nil
			}
			if rule.Helper == HelperOwnUnits && !helper.own {
				return refuse("In this quest the helper must be one of your own units."), nil
			}
			if rule.Helper == HelperFriendsOnly {
				if !helper.own && isFriend == nil {
					friend := false
					if f := gmeFns().IsFriend; f != nil {
						if friend, err = f(ctx, database, identity, helperID); err != nil {
							return nil, err
						}
					}
					isFriend = &friend
				}
				if helper.own || !*isFriend {
					return refuse("In this quest the helper must be one of your friends."), nil
				}
			}
			if (len(rule.HelperElements) > 0 || !rule.Banned.Empty()) && !unitRead {
				unitRead = true
				if own, ok := ownHelperUnitID(helperID); ok {
					rows, err := database.Exec(ctx,
						"SELECT unit_id FROM user_units WHERE user_id = $1 AND user_unit_id = $2;",
						identity.UserID, own)
					if err != nil {
						return nil, err
					}
					helper.unitID = 0
					if !rows.Empty() {
						helper.unitID = rows.At(0).Int32("unit_id")
					}
				} else if !helper.own {
					if f := gmeFns().HelperLeader; f != nil {
						if helper.unitID, err = f(ctx, database, identity, helperID); err != nil {
							return nil, err
						}
					}
				}
			}
			if len(rule.HelperElements) > 0 && !slices.Contains(rule.HelperElements, elementOf(helper.unitID)) {
				article := "a " // "an Earth unit"
				if rule.HelperElements[0] == 3 {
					article = "an "
				}
				return refuse("In this quest the helper must be " + article +
					elementList(rule.HelperElements, "or") + " unit."), nil
			}
			if rule.Banned.Contains(helper.unitID) {
				return refuse(unitName(helper.unitID) + " can't be used in this quest. Change your squad."), nil
			}
		}
		for _, sq := range squads {
			if trial && len(sq) == 0 {
				continue
			}
			if why, bad := squadProblem(rule, sq); bad {
				if trial {
					why += " Every trial squad must follow this."
				}
				return refuse(why), nil
			}
		}
	}
	return nil, nil
}
