package inventory

// Port of gme/common/FeSkills.hpp: a unit's acquired SP enhancements, as
// UserUnitInfo.fe_skill_info (Fnxab5CN) carries them. The format is that of the client's
// reader (UserUnitInfoBase::setFeSkillInfo):
//
//	""  or "0"                       none
//	"<cat>@<skill>:<skill>/<cat>@<skill>"
//
// The C++ static methods (FeSkillSet::split, parse, id) become FeSkillSetSplit,
// FeSkillSetParse and FeSkillSetID.

import (
	"math"
	"slices"
	"strings"

	"bfserver/internal/util"
)

// FeSkillGroup is a group of FeSkillSet::groups (std::pair category, skills).
type FeSkillGroup struct {
	Category string
	Skills   []string
}

// FeSkillSet is gme::FeSkillSet. Str writes groups by ascending category and each group's
// skills in their acquisition order.
type FeSkillSet struct {
	Groups []FeSkillGroup
}

// FeSkillSetSplit is FeSkillSet::split(text, sep), keeping empty pieces.
func FeSkillSetSplit(text string, sep byte) []string {
	var out []string
	start := 0
	for {
		at := findFrom(text, sep, start)
		if at < 0 {
			return append(out, text[start:])
		}
		out = append(out, text[start:at])
		start = at + 1
	}
}

// FeSkillSetParse is FeSkillSet::parse(text), what the client would keep: a group of fewer
// than two fields is skipped, as are the skills "" and "0".
func FeSkillSetParse(text string) FeSkillSet {
	var set FeSkillSet
	if text == "" || text == "0" {
		return set
	}
	for _, group := range FeSkillSetSplit(text, '/') {
		fields := FeSkillSetSplit(group, '@')
		if len(fields) < 2 {
			continue
		}
		skills := []string{}
		for _, skill := range FeSkillSetSplit(fields[1], ':') {
			if skill != "" && skill != "0" {
				skills = append(skills, skill)
			}
		}
		set.Groups = append(set.Groups, FeSkillGroup{Category: fields[0], Skills: skills})
	}
	return set
}

// Has is has(skill).
func (s *FeSkillSet) Has(skill string) bool {
	for _, g := range s.Groups {
		if slices.Contains(g.Skills, skill) {
			return true
		}
	}
	return false
}

// Size is size(), the number of acquired skills.
func (s *FeSkillSet) Size() int {
	n := 0
	for _, g := range s.Groups {
		n += len(g.Skills)
	}
	return n
}

// Add, add(category, skill), adds the skill to its group, or creates the group at its place
// in category order (an unreadable id counts as INT64_MAX).
func (s *FeSkillSet) Add(category, skill string) {
	for i := range s.Groups {
		if s.Groups[i].Category == category {
			s.Groups[i].Skills = append(s.Groups[i].Skills, skill)
			return
		}
	}
	key := feSkillNumber(category)
	at := slices.IndexFunc(s.Groups, func(g FeSkillGroup) bool { return feSkillNumber(g.Category) > key })
	if at < 0 {
		at = len(s.Groups)
	}
	s.Groups = slices.Insert(s.Groups, at, FeSkillGroup{Category: category, Skills: []string{skill}})
}

// Str is str(), the wire form; empty groups are skipped.
func (s *FeSkillSet) Str() string {
	var out strings.Builder
	for _, g := range s.Groups {
		if len(g.Skills) == 0 {
			continue
		}
		if out.Len() > 0 {
			out.WriteByte('/')
		}
		out.WriteString(g.Category)
		out.WriteByte('@')
		for i, skill := range g.Skills {
			if i > 0 {
				out.WriteByte(':')
			}
			out.WriteString(skill)
		}
	}
	return out.String()
}

// FeSkillSetID is FeSkillSet::id(text), a decimal id (std::from_chars over the whole text);
// false for anything else (the client's StrToInt would read 0).
func FeSkillSetID(text string) (int64, bool) {
	v, n, ec := fromCharsInt64(text)
	if ec != util.FromCharsOK || n != len(text) {
		return 0, false
	}
	return v, true
}

// feSkillNumber is number(text), the id or INT64_MAX.
func feSkillNumber(text string) int64 {
	if v, ok := FeSkillSetID(text); ok {
		return v
	}
	return math.MaxInt64
}
