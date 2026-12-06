// Package bounty keeps the bounties of the public site (docs/web/public-site.md): what the
// server is missing and the community can help find. A bounty has a public id ("COMBAT-1"), a
// category, a state (wanted, partly found, found), a priority, its texts in English and in
// French (restricted Markdown), a full list served as plain text and the "where it was found"
// links.
//
// Bounties live in the database (table web_bounties, migration 12112026_WebBounties): they
// change without a restart, each write is recorded in the audit log in the same transaction,
// and all instances of a server read them from the same place. The public site reloads them
// in one block, at most every 30 seconds (internal/webpublic); the admin writes them
// (internal/webadmin/bounties).
//
// The site receives no file: a bounty says what to look for, not where to upload it.
package bounty

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/i18n"
)

// States of a bounty.
const (
	StateWanted  = "wanted"  // wanted
	StatePartial = "partial" // partly found
	StateFound   = "found"   // found
)

// States lists the states, in the order the page counts them.
var States = []string{StateWanted, StatePartial, StateFound}

// Priorities of a bounty.
const (
	PriorityHigh   = "high"
	PriorityMedium = "medium"
	PriorityLow    = "low"
)

// Priorities lists the priorities, from the highest to the lowest.
var Priorities = []string{PriorityHigh, PriorityMedium, PriorityLow}

// Langs lists the languages of a bounty's texts.
var Langs = []string{"en", "fr"}

// Category is a category. The list is fixed: each category has its icon, its label in the
// admin (here) and on the site (i18n catalogue, key "bounty.cat.<key>").
type Category struct {
	Key   string
	Icon  string
	Label i18n.Msg // admin label
}

// Categories lists the categories, in page order.
var Categories = []Category{
	{"battles", "swords", tr.N("Battles")},
	{"ai", "activity", tr.N("Enemy AI")},
	{"raids", "shield-alert", tr.N("Raids")},
	{"modes", "trophy", tr.N("Other game modes")},
	{"units", "users", tr.N("Units")},
	{"effects", "sparkles", tr.N("Effects")},
	{"art", "image", tr.N("Art and interface")},
	{"story", "book-open", tr.N("Story and scripts")},
	{"tables", "layers", tr.N("Tables and archives")},
	{"other", "flag", tr.N("Other")},
}

// CategoryRank returns the rank of a category in the page; false: unknown category.
func CategoryRank(key string) (int, bool) {
	for i, c := range Categories {
		if c.Key == key {
			return i, true
		}
	}
	return len(Categories), false
}

// StateLabel returns the name of a state in the admin.
func StateLabel(state string) i18n.Msg {
	switch state {
	case StatePartial:
		return tr.N("partly found")
	case StateFound:
		return tr.N("found")
	}
	return tr.N("wanted")
}

// PriorityLabel returns the name of a priority in the admin.
func PriorityLabel(priority string) i18n.Msg {
	switch priority {
	case PriorityHigh:
		return tr.N("high")
	case PriorityLow:
		return tr.N("low")
	}
	return tr.N("medium")
}

// Text holds the texts of a bounty in one language. The title is one line; the other fields
// are in restricted Markdown (internal/web.Markdown).
type Text struct {
	Title  string `json:"title"`
	What   string `json:"what,omitempty"`   // what it is
	Where  string `json:"where,omitempty"`  // where it is used
	Look   string `json:"look,omitempty"`   // what to look for
	Accept string `json:"accept,omitempty"` // what we accept
	Found  string `json:"found,omitempty"`  // found so far
}

// Empty reports whether there is no text in this language.
func (t Text) Empty() bool {
	return t.Title == "" && t.What == "" && t.Where == "" && t.Look == "" && t.Accept == "" && t.Found == ""
}

// Link is a source where a piece was found.
type Link struct {
	Label string `json:"label,omitempty"`
	URL   string `json:"url"`
}

// Notice is a bounty.
type Notice struct {
	ID       int64
	Code     string // public id, "COMBAT-1"; its anchor is the same in lowercase
	Category string
	Order    int // rank in the list (sort_order)
	State    string
	Priority string
	EN, FR   Text
	// List is the full list (file names, ids), one entry per line; "": none. Served as plain
	// text by /bounty/lists/<anchor>.txt.
	List      string
	Links     []Link
	CreatedAt int64
	UpdatedAt int64
	UpdatedBy int64
}

// Anchor returns the anchor of the bounty on the page, and the name of its text list.
func (n Notice) Anchor() string { return strings.ToLower(n.Code) }

// In returns the texts in language lang, or, if the bounty is written only in the other one,
// those of the other; used: the language of the returned texts.
func (n Notice) In(lang string) (t Text, used string) {
	first, second, other := n.EN, n.FR, "fr"
	if lang == "fr" {
		first, second, other = n.FR, n.EN, "en"
	}
	if first.Title != "" || second.Title == "" {
		return first, lang
	}
	return second, other
}

// ListLines returns the number of entries in the list (non-empty lines).
func (n Notice) ListLines() int {
	if n.List == "" {
		return 0
	}
	count := 0
	for _, l := range strings.Split(n.List, "\n") {
		if strings.TrimSpace(l) != "" {
			count++
		}
	}
	return count
}

// Bounds of a bounty.
const (
	MaxTitle     = 160       // characters of a title
	MaxField     = 4000      // characters of a text field
	MaxListBytes = 512 << 10 // bytes of the full list
	MaxListLines = 20000
	MaxListLine  = 400 // characters of a line of the list
	MaxLinks     = 12
	MaxLinkLabel = 120
	MaxLinkURL   = 512
	MaxNotices   = 500 // bounties in the database
)

// codeRe matches the public id: a prefix of 1 to 12 capital letters or digits (the first is
// a letter), a hyphen, a number of 1 to 4 digits.
var codeRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,11}-[0-9]{1,4}$`)

// ValidCode reports whether code is a bounty id.
func ValidCode(code string) bool { return codeRe.MatchString(code) }

// ValidAnchor reports whether name is the anchor of a bounty (its id in lowercase).
func ValidAnchor(name string) bool {
	return name == strings.ToLower(name) && codeRe.MatchString(strings.ToUpper(name))
}

func validState(s string) bool {
	return s == StateWanted || s == StatePartial || s == StateFound
}

func validPriority(p string) bool {
	return p == PriorityHigh || p == PriorityMedium || p == PriorityLow
}

// Problem is a validation rejection, tied to a form field.
type Problem struct {
	Field string   // code, section, state, priority, title-en, what-fr…, list, links
	Msg   i18n.Msg // the reason
}

func (p Problem) Error() string { return p.Msg.String() }

// Unwrap returns the reason as an *i18n.Error, for i18n.Localize.
func (p Problem) Unwrap() error { return &i18n.Error{Msg: p.Msg} }

// clean returns a text without carriage returns or surrounding spaces.
func clean(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\r\n", "\n"), "")
	return strings.TrimSpace(strings.ReplaceAll(s, "\r", "\n"))
}

func (t *Text) normalize() {
	t.Title = strings.Join(strings.Fields(clean(t.Title)), " ")
	t.What, t.Where, t.Look = clean(t.What), clean(t.Where), clean(t.Look)
	t.Accept, t.Found = clean(t.Accept), clean(t.Found)
}

// NormalizeList returns the list without carriage returns, without trailing spaces on lines,
// without empty lines at the start or end.
func NormalizeList(list string) string {
	list = strings.ToValidUTF8(strings.ReplaceAll(list, "\r\n", "\n"), "")
	lines := strings.Split(strings.ReplaceAll(list, "\r", "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// Normalize formats the bounty before validation: id in capitals, texts without surrounding
// spaces, list cleaned, empty links removed.
func (n *Notice) Normalize() {
	n.Code = strings.ToUpper(strings.TrimSpace(n.Code))
	n.Category, n.State, n.Priority = strings.TrimSpace(n.Category), strings.TrimSpace(n.State), strings.TrimSpace(n.Priority)
	n.EN.normalize()
	n.FR.normalize()
	n.List = NormalizeList(n.List)
	links := n.Links[:0:0]
	for _, l := range n.Links {
		l.Label, l.URL = strings.Join(strings.Fields(clean(l.Label)), " "), strings.TrimSpace(l.URL)
		if l.Label == "" && l.URL == "" {
			continue
		}
		links = append(links, l)
	}
	n.Links = links
}

// checkURL checks an absolute http or https address, without credentials; zero: valid.
func checkURL(raw string) i18n.Msg {
	if len(raw) > MaxLinkURL {
		return tr.M("The address exceeds %d characters.", MaxLinkURL)
	}
	if strings.ContainsAny(raw, " \t\r\n\"<>\\") {
		return tr.N("The address contains a space or a forbidden character.")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return tr.N("A full http or https address is expected.")
	}
	if u.User != nil {
		return tr.N("An address does not carry login credentials.")
	}
	return i18n.Msg{}
}

func (t Text) check(lang string, name i18n.Msg, out *[]Problem) {
	if utf8.RuneCountInString(t.Title) > MaxTitle {
		*out = append(*out, Problem{"title-" + lang, tr.M("The title (%s) exceeds %d characters.", name, MaxTitle)})
	}
	for _, f := range []struct {
		id    string
		label i18n.Msg
		v     string
	}{
		{"what", tr.N("\"What it is\""), t.What}, {"usage", tr.N("\"Where it is used\""), t.Where}, {"seek", tr.N("\"What to look for\""), t.Look},
		{"accepted", tr.N("\"What we accept\""), t.Accept}, {"found", tr.N("\"Found so far\""), t.Found},
	} {
		if utf8.RuneCountInString(f.v) > MaxField {
			*out = append(*out, Problem{f.id + "-" + lang, tr.M("%s (%s) exceeds %d characters.", f.label, name, MaxField)})
		}
	}
}

// Check validates a formatted bounty (Normalize); no problem: it can be written.
func (n *Notice) Check() []Problem {
	var out []Problem
	if !ValidCode(n.Code) {
		out = append(out, Problem{"code", tr.N("The id is a prefix in capitals, a hyphen and a number: \"COMBAT-1\", \"UNITE-12\".")})
	}
	if _, ok := CategoryRank(n.Category); !ok {
		out = append(out, Problem{"section", tr.N("Unknown category.")})
	}
	if !validState(n.State) {
		out = append(out, Problem{"state", errUnknownState})
	}
	if !validPriority(n.Priority) {
		out = append(out, Problem{"priority", tr.N("Unknown priority: high, medium or low.")})
	}
	if n.EN.Title == "" && n.FR.Title == "" {
		out = append(out, Problem{"title-en", tr.N("A bounty has a title, in English or in French.")})
	}
	for _, l := range []struct {
		lang string
		name i18n.Msg
		t    Text
	}{{"en", tr.N("English##language"), n.EN}, {"fr", tr.N("French##language"), n.FR}} {
		if l.t.Title == "" && !l.t.Empty() {
			out = append(out, Problem{"title-" + l.lang, tr.M("The %s texts need a title.", l.name)})
		}
		l.t.check(l.lang, l.name, &out)
	}
	if msg := checkList(n.List); !msg.IsZero() {
		out = append(out, Problem{"list", msg})
	}
	if len(n.Links) > MaxLinks {
		out = append(out, Problem{"links", tr.N("Twelve links at most.")})
	}
	for i, l := range n.Links {
		field := "link-url-" + strconv.Itoa(i+1)
		if utf8.RuneCountInString(l.Label) > MaxLinkLabel {
			out = append(out, Problem{"link-label-" + strconv.Itoa(i+1), tr.M("The label of link %d exceeds %d characters.", i+1, MaxLinkLabel)})
		}
		if l.URL == "" {
			out = append(out, Problem{field, tr.M("Link %d has no address.", i+1)})
		} else if msg := checkURL(l.URL); !msg.IsZero() {
			out = append(out, Problem{field, tr.M("Link %d: %s", i+1, msg)})
		}
	}
	return out
}

// checkList reports whether the list stays within its bounds; zero: yes.
func checkList(list string) i18n.Msg {
	if len(list) > MaxListBytes {
		return tr.M("The list exceeds %d KiB.", MaxListBytes>>10)
	}
	lines := strings.Split(list, "\n")
	if len(lines) > MaxListLines {
		return tr.M("The list exceeds %d lines.", MaxListLines)
	}
	for i, l := range lines {
		if utf8.RuneCountInString(l) > MaxListLine {
			return tr.M("Line %d of the list: more than %d characters.", i+1, MaxListLine)
		}
		for _, r := range l {
			if (r < 0x20 && r != '\t') || r == 0x7f {
				return tr.M("Line %d of the list: forbidden control character.", i+1)
			}
		}
	}
	return i18n.Msg{}
}

// errUnknownState is the rejection of an unknown state.
var errUnknownState = tr.N("Unknown state: wanted, partly found or found.")

// Less is the page order: the category, then the rank, then the row id.
func Less(a, b Notice) bool {
	ra, _ := CategoryRank(a.Category)
	rb, _ := CategoryRank(b.Category)
	if ra != rb {
		return ra < rb
	}
	if a.Order != b.Order {
		return a.Order < b.Order
	}
	return a.ID < b.ID
}
