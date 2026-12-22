package webadmin

// Search by task (docs/web/help.md): the box "What do you want to do?" answers with something to
// do before it answers with a record. This file matches; journeys.go lists what can be found. The
// page /search and its palette (internal/webadmin/search) and the MCP tool admin_search read the
// same answers.

import (
	"math"
	"slices"
	"sort"
	"strings"
	"unicode"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
)

// Kinds of an answer, in the order they are shown.
const (
	FoundDo   = "do"   // a journey: something to do
	FoundPage = "page" // a page of the menu
	FoundHelp = "help" // an entry of /help, or a word of its glossary
)

// Found is an answer of the search by task.
type Found struct {
	Kind        string
	Title, Text i18n.Msg
	Icon, Art   string // Art: a file of the game, relative to content/
	Path        string // where to go in the admin, without its prefix
	Tool        string // the MCP tool that does the same; "": none
	Score       float64

	terms [][]string // folded words, by field: title, synonyms, description
	perm  adminauth.Permission
}

// fieldWeight is what a word found in the title, the synonyms or the description is worth.
var fieldWeight = [3]float64{1, 0.9, 0.35}

// stopWords carry no meaning in a request ("je veux offrir un cadeau", "how do I open a gate").
var stopWords = wordSet("a an the to do of for in on at my is are it and or i we how can want with from this that some " +
	"je tu il on nous veux voudrais peux faire comment le la les l un une des du de d a au aux en et ou est ce cette mon ma mes son sa ses pour avec sur dans qu que qui")

func wordSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(s) {
		out[w] = true
	}
	return out
}

// words returns the folded words of a text.
func words(s string) []string {
	return strings.FieldsFunc(catalog.Fold(strings.ReplaceAll(s, "œ", "oe")), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// asked returns the words of a request that carry a meaning; all of them when none does.
func asked(q string) []string {
	all := words(q)
	var out []string
	for _, w := range all {
		if !stopWords[w] && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		return all
	}
	return out
}

// inBoth returns the words of a text in the two languages of the admin: one searches in one's
// own, whatever the interface speaks.
func inBoth(m i18n.Msg) []string {
	if m.IsZero() {
		return nil
	}
	return append(words(m.In("en")), words(m.In("fr"))...)
}

func (f *Found) index(synonyms i18n.Msg) {
	f.terms = [][]string{inBoth(f.Title), inBoth(synonyms), inBoth(f.Text)}
}

// closeness says how well a word of the request matches a word of an answer: the same, its
// beginning, an ending more ("gifts" for "gift"), or 0.
func closeness(asked, word string) float64 {
	switch {
	case asked == word:
		return 1
	case len(asked) >= 2 && strings.HasPrefix(word, asked):
		return 0.8
	case len(word) >= 4 && strings.HasPrefix(asked, word) && len(asked)-len(word) <= 3:
		return 0.7
	}
	return 0
}

// typo says whether two words differ by a slip of the keyboard: one letter wrong, missing, added
// or swapped with its neighbour from five letters on, two from eight on; in four letters, two
// swapped neighbours only ("fire" is not "file"). Never a number.
func typo(asked, word string) bool {
	a, b := []rune(asked), []rune(word)
	most := 0
	switch n := min(len(a), len(b)); {
	case n >= 8:
		most = 2
	case n >= 5:
		most = 1
	case n == 4 && len(a) == len(b) && sameLetters(a, b):
		most = 1
	}
	if most == 0 || len(a)-len(b) > most || len(b)-len(a) > most || strings.ContainsFunc(asked, unicode.IsDigit) {
		return false
	}
	return editDistance(a, b) <= most
}

func sameLetters(a, b []rune) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// editDistance is the number of letters to change, add, remove or swap with their neighbour.
func editDistance(a, b []rune) int {
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}

// match scores every answer against the request, the best first, and returns the words of the
// request that belong to none (a name, perhaps: "give Alice"). An answer must hold at least half
// of the words; a slip of the keyboard is looked for only in a word that nothing holds.
func match(all []Found, q string) (out []Found, left []string) {
	req := asked(q)
	if len(req) == 0 {
		return nil, nil
	}
	scores := make([][]float64, len(all))
	for i := range all {
		scores[i] = make([]float64, len(req))
	}
	for j, w := range req {
		known := false
		score := func(fields int, how func(word string) float64) {
			for i, f := range all {
				for field, ws := range f.terms[:fields] {
					for _, word := range ws {
						near := how(word)
						if s := near * fieldWeight[field]; s > 0 {
							// A word that only begins like a known one may still be a name.
							known = known || (field < 2 && near > 0.7)
							scores[i][j] = max(scores[i][j], s)
						}
					}
				}
			}
		}
		score(3, func(word string) float64 { return closeness(w, word) })
		if known {
			continue
		}
		left = append(left, w)
		score(2, func(word string) float64 {
			if typo(w, word) {
				return 0.5
			}
			return 0
		})
	}
	for i, f := range all {
		sum, hit := 0.0, 0
		for _, s := range scores[i] {
			sum += s
			if s > 0 {
				hit++
			}
		}
		if hit == 0 || hit*2 < len(req) {
			continue
		}
		// The words of the title that the request does not say count a little against it.
		f.Score = math.Round((sum/float64(len(req))-0.002*float64(len(f.terms[0])))*1000) / 1000
		if f.Score < 0.25 {
			continue
		}
		out = append(out, f)
	}
	// What one does comes before where it is, and before what explains it.
	rank := map[string]int{FoundDo: 0, FoundPage: 1, FoundHelp: 2}
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := rank[out[i].Kind], rank[out[j].Kind]; a != b {
			return a < b
		}
		return out[i].Score > out[j].Score
	})
	return out, left
}

// places returns everything the search by task knows on this server: the journeys whose page is
// served, the pages of the menu, the help.
func (s *Server) places() []Found {
	s.placesOnce.Do(func() {
		served := map[string]bool{}
		for _, p := range s.patterns {
			served[strings.TrimSuffix(strings.TrimPrefix(p, "GET "), "{$}")] = true
		}
		for _, j := range journeys {
			path, _, _ := strings.Cut(j.Path, "?")
			if !served[path] {
				continue
			}
			f := Found{Kind: FoundDo, Title: j.Title, Text: j.Text, Icon: j.Icon, Art: j.Art, Path: j.Path, Tool: j.Tool, perm: j.Perm}
			f.index(j.Words)
			s.found = append(s.found, f)
		}
		for _, e := range s.tasks() {
			f := Found{Kind: FoundPage, Title: e.Label, Text: e.Text, Icon: e.Icon, Path: e.Path, Tool: e.Tool, perm: e.Perm}
			f.index(e.Words)
			s.found = append(s.found, f)
		}
		s.found = append(s.found, helpFound()...)
	})
	return s.found
}

// Find answers a request typed in the box, for an account that has the rights can (nil: every
// right), and returns the words no answer holds.
func (s *Server) Find(q string, can func(adminauth.Permission) bool) (out []Found, left []string) {
	all := s.places()
	if can != nil {
		all = slices.DeleteFunc(slices.Clone(all), func(f Found) bool { return f.perm != "" && !can(f.perm) })
	}
	out, left = match(all, q)
	// A journey and the menu entry of the same page: the journey says it better.
	done := map[string]bool{}
	for _, f := range out {
		if f.Kind == FoundDo {
			path, _, _ := strings.Cut(f.Path, "?")
			done[path] = true
		}
	}
	return slices.DeleteFunc(out, func(f Found) bool { return f.Kind == FoundPage && done[f.Path] }), left
}

// Find answers a request typed in the box, with what the account may open.
func (c *Ctx) Find(q string) ([]Found, []string) {
	if c.s == nil || c.Account == nil {
		return nil, nil
	}
	return c.s.Find(q, c.Account.Can)
}

// Suggested returns the journeys proposed before anything is typed.
func (c *Ctx) Suggested(most int) []Found {
	if c.s == nil || c.Account == nil {
		return nil
	}
	var out []Found
	for _, f := range c.s.places() {
		if f.Kind == FoundDo && c.Account.Can(f.perm) && len(out) < most {
			out = append(out, f)
		}
	}
	return out
}

// SettingFound is an environment variable that matches a request.
type SettingFound struct {
	Name string
	Help i18n.Msg
	Path string
}

// FindSettings returns the variables of the Configuration page whose name or description holds
// every word of the request; nothing without the right to read them. Never a value.
func (c *Ctx) FindSettings(q string, most int) []SettingFound {
	if c.s == nil || c.s.cfg.Settings == nil || c.Account == nil || !c.Account.Can(adminauth.PermConfig) {
		return nil
	}
	req := asked(q)
	if len(req) == 0 {
		return nil
	}
	var out []SettingFound
	for _, v := range c.s.cfg.Settings() {
		hay := append(words(strings.ReplaceAll(v.Name, "_", " ")), inBoth(v.Help)...)
		all := true
		for _, w := range req {
			all = all && len(w) >= 3 && slices.ContainsFunc(hay, func(h string) bool { return strings.HasPrefix(h, w) })
		}
		if all && len(out) < most {
			out = append(out, SettingFound{Name: v.Name, Help: v.Help, Path: "/system#" + v.Name})
		}
	}
	return out
}

// SearchTools returns the MCP tools the answers name (tests: each must exist).
func SearchTools() []string {
	var out []string
	add := func(tool string) {
		if tool != "" && !slices.Contains(out, tool) {
			out = append(out, tool)
		}
	}
	for _, j := range journeys {
		add(j.Tool)
	}
	for _, n := range pageNotes {
		add(n.Tool)
	}
	slices.Sort(out)
	return out
}

// SearchPaths returns where the journeys, the notes and the help lead (tests).
func SearchPaths() []string {
	var out []string
	for _, j := range journeys {
		out = append(out, j.Path)
	}
	for p := range pageNotes {
		out = append(out, p)
	}
	for _, sec := range helpSections {
		for _, e := range sec.Entries {
			if e.Path != "" {
				out = append(out, e.Path)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// HelpAnchors returns the anchors of /help the headers and the search link to (tests).
func HelpAnchors() []string {
	var out []string
	for _, n := range pageNotes {
		if n.Help != "" {
			out = append(out, n.Help)
		}
	}
	for _, f := range helpFound() {
		out = append(out, strings.TrimPrefix(f.Path, "/help#"))
	}
	slices.Sort(out)
	return slices.Compact(out)
}
