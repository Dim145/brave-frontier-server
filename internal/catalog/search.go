package catalog

// Search in the catalog, for the entity pickers of the admin: by id (exact or start) and by
// name (each word of the query, ignoring case and accents). Best results first: exact id,
// exact name, start of name, start of a word, then the rest; on a tie, the smallest id.

import (
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// MaxQuery is the useful length of a query (in bytes); beyond it, it is truncated.
const MaxQuery = 64

// Fold returns the text folded for search (lowercase, accents removed, spaces collapsed).
func Fold(s string) string {
	var b strings.Builder
	space := false
	for _, r := range norm.NFD.String(s) {
		switch {
		case unicode.Is(unicode.Mn, r):
			continue
		case unicode.IsSpace(r) || r == '_' || r == '-':
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// Query is a parsed query.
type Query struct {
	Raw    string
	Folded string
	Words  []string
	ID     int64 // the query is a number: 0 otherwise
	IsID   bool
}

// ParseQuery returns the query, truncated to MaxQuery, folded and split into words.
func ParseQuery(q string) Query {
	q = strings.TrimSpace(q)
	if len(q) > MaxQuery {
		q = q[:MaxQuery]
		for len(q) > 0 && !utf8.ValidString(q) {
			q = q[:len(q)-1]
		}
	}
	out := Query{Raw: q, Folded: Fold(q)}
	out.Words = strings.Fields(out.Folded)
	if n, err := strconv.ParseInt(strings.TrimPrefix(q, "#"), 10, 64); err == nil && n >= 0 {
		out.ID, out.IsID = n, true
	}
	return out
}

// Empty reports whether there is nothing to search for.
func (q Query) Empty() bool { return q.Folded == "" }

// Score returns the quality of the match of an id and a name (smaller = better), or false
// if nothing matches. The ranks: 0 exact id, 1 exact name, 2 start of the name, 3 start of
// the id, 4 all words at the start of a word of the name, 5 all words in the name.
func (q Query) Score(id int64, name string) (int, bool) {
	if q.Empty() {
		return 0, false
	}
	if q.IsID && id == q.ID {
		return 0, true
	}
	folded := Fold(name)
	switch {
	case folded == q.Folded:
		return 1, true
	case strings.HasPrefix(folded, q.Folded):
		return 2, true
	case q.IsID && strings.HasPrefix(strconv.FormatInt(id, 10), strings.TrimPrefix(q.Raw, "#")):
		return 3, true
	}
	if len(q.Words) == 0 {
		return 0, false
	}
	wordStart := true
	for _, w := range q.Words {
		i := strings.Index(folded, w)
		if i < 0 {
			return 0, false
		}
		if !atWordStart(folded, w) {
			wordStart = false
		}
	}
	if wordStart {
		return 4, true
	}
	return 5, true
}

// atWordStart reports whether w starts a word of s.
func atWordStart(s, w string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], w)
		if j < 0 {
			return false
		}
		at := i + j
		if at == 0 || !isWordRune(rune(s[at-1])) {
			return true
		}
		i = at + 1
		if i >= len(s) {
			return false
		}
	}
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// ranked is a result and its rank.
type ranked struct {
	score int
	id    int64
	index int
}

func rank(hits []ranked, limit int) []ranked {
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score < hits[j].score
		}
		return hits[i].id < hits[j].id
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

// SearchUnits returns the units that match q, best first.
func (s *Snapshot) SearchUnits(q Query, limit int) []Unit {
	var hits []ranked
	for i, u := range s.units {
		if sc, ok := q.Score(int64(u.ID), u.Name); ok {
			hits = append(hits, ranked{sc, int64(u.ID), i})
		}
	}
	out := []Unit{}
	for _, h := range rank(hits, limit) {
		out = append(out, s.units[h.index])
	}
	return out
}

// SearchItems returns the items that match q.
func (s *Snapshot) SearchItems(q Query, limit int) []Item {
	var hits []ranked
	for i, it := range s.items {
		if sc, ok := q.Score(int64(it.ID), it.Name); ok {
			hits = append(hits, ranked{sc, int64(it.ID), i})
		}
	}
	out := []Item{}
	for _, h := range rank(hits, limit) {
		out = append(out, s.items[h.index])
	}
	return out
}

// SearchMissions returns the missions that match q (name of the mission, or of its dungeon).
func (s *Snapshot) SearchMissions(q Query, limit int) []Mission {
	var hits []ranked
	for i, m := range s.missions {
		sc, ok := q.Score(int64(m.ID), m.Name)
		if !ok {
			// The name of the dungeon or area, one notch lower.
			if sc, ok = q.Score(-1, m.DungeonName+" "+m.AreaName); ok {
				sc += 2
			}
		}
		if ok {
			hits = append(hits, ranked{sc, int64(m.ID), i})
		}
	}
	out := []Mission{}
	for _, h := range rank(hits, limit) {
		out = append(out, s.missions[h.index])
	}
	return out
}

// SearchGates returns the gates that match q (title or name).
func (s *Snapshot) SearchGates(q Query, limit int) []Gate {
	var hits []ranked
	for i, g := range s.gates {
		sc, ok := q.Score(int64(g.ID), g.Title)
		if !ok && g.Name != g.Title {
			sc, ok = q.Score(int64(g.ID), g.Name)
		}
		if ok {
			hits = append(hits, ranked{sc, int64(g.ID), i})
		}
	}
	out := []Gate{}
	for _, h := range rank(hits, limit) {
		out = append(out, s.gates[h.index])
	}
	return out
}
