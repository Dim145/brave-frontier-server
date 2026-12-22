package bounties

// What helps to write a bounty: the models a new one starts from, the identifier proposed by the
// server, the bounty read back in one sentence and what it still lacks.

import (
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"bfserver/internal/bounty"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// models are the usual searches. Their texts are written in both languages of the site; the words
// between brackets are to be replaced.
var models = []struct {
	ID, Category, Prefix, Icon string
	Priority                   string
	Name, Text                 i18n.Msg
	Title, What, Look, Accept  i18n.Msg
}{
	{"battle", "battles", "BATTLE", "swords", bounty.PriorityHigh, tr.N("A battle to rebuild"), tr.N("Waves or enemies nobody recorded"),
		tr.N("Battles of [quest]"), tr.N("The waves of this quest are lost: the server plays a rebuilt battle instead."),
		tr.N("- a video of the quest, from the first wave to the last\n- a network capture of the time"), tr.N("A link to the video, even a short or blurry one.")},
	{"image", "art", "ART", "image", bounty.PriorityMedium, tr.N("A missing image"), tr.N("A unit, an item, a banner"),
		tr.N("Image of [name]"), tr.N("The game asks for this image and the server does not have it."),
		tr.N("- a copy of the game's files\n- a full size screenshot"), tr.N("The original file. A screenshot helps if there is nothing better.")},
	{"story", "story", "STORY", "book-open", bounty.PriorityMedium, tr.N("A lost text"), tr.N("A dialogue, a chapter, a description"),
		tr.N("Story of [chapter]"), tr.N("These dialogues did not survive: the scene is skipped."),
		tr.N("- a video where the dialogues can be read\n- a transcript"), tr.N("The text, with where it comes from.")},
	{"event", "tables", "EVENT", "party-popper", bounty.PriorityLow, tr.N("A past event"), tr.N("Its dates, its rewards, its rules"),
		tr.N("Event [name]"), tr.N("We know this event took place, not what it gave."),
		tr.N("- the announcement of the time\n- a screenshot of its rewards"), tr.N("A link to the page, or to its copy in a web archive.")},
}

// prefixes are the identifiers of the categories no model covers.
var prefixes = map[string]string{"ai": "AI", "raids": "RAID", "modes": "MODE", "units": "UNIT", "effects": "EFFECT"}

// suggestCode returns a free identifier for a category: the prefix the category already uses, or
// its own, and the number that follows.
func suggestCode(category string, all []bounty.Notice) string {
	prefix := prefixes[category]
	for _, mod := range models {
		if mod.Category == category {
			prefix = mod.Prefix
		}
	}
	if prefix == "" {
		prefix = "FIND"
	}
	for _, n := range all {
		if p, _, ok := strings.Cut(n.Code, "-"); ok && n.Category == category {
			prefix = p
		}
	}
	top := 0
	for _, n := range all {
		if p, num, ok := strings.Cut(n.Code, "-"); ok && p == prefix {
			if v, _ := strconv.Atoi(num); v > top {
				top = v
			}
		}
	}
	return prefix + "-" + strconv.Itoa(top+1)
}

type modelCard struct {
	Href, Icon string
	Name, Text string
	Current    bool
}

func modelCards(c *webadmin.Ctx, current string) []modelCard {
	var out []modelCard
	for _, mod := range models {
		out = append(out, modelCard{"/bounties/new?model=" + mod.ID, mod.Icon, c.Text(mod.Name), c.Text(mod.Text), mod.ID == current})
	}
	return append(out, modelCard{"/bounties/new", "pencil", c.T("Something else"), c.T("Every field is empty"), current == ""})
}

// startOf returns the bounty a new one starts from (?model=, or ?from= another one).
func (m *module) startOf(r *http.Request, all []bounty.Notice) (n bounty.Notice, model string) {
	q := r.URL.Query()
	n = bounty.Notice{Category: bounty.Categories[0].Key, State: bounty.StateWanted, Priority: bounty.PriorityMedium}
	for _, mod := range models {
		if mod.ID == q.Get("model") {
			model, n.Category, n.Priority = mod.ID, mod.Category, mod.Priority
			text := func(lang string) bounty.Text {
				return bounty.Text{Title: mod.Title.In(lang), What: mod.What.In(lang), Look: mod.Look.In(lang), Accept: mod.Accept.In(lang)}
			}
			n.EN, n.FR = text("en"), text("fr")
		}
	}
	if from, err := strconv.ParseInt(q.Get("from"), 10, 64); err == nil {
		for _, x := range all {
			if x.ID == from {
				model, n = "copy", bounty.Notice{Category: x.Category, State: bounty.StateWanted, Priority: x.Priority, EN: x.EN, FR: x.FR}
				n.EN.Found, n.FR.Found = "", ""
			}
		}
	}
	n.Code = suggestCode(n.Category, all)
	return n, model
}

// inLang returns the texts of a bounty the reader understands best, and their language.
func inLang(c *webadmin.Ctx, n bounty.Notice) (bounty.Text, string) { return n.In(c.Lang) }

// firstLine is the first line of a Markdown text, without its marks, short enough for a card.
func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	s = strings.NewReplacer("**", "", "*", "", "`", "").Replace(strings.TrimPrefix(strings.TrimSpace(s), "- "))
	if r := []rune(s); len(r) > 140 {
		s = strings.TrimRightFunc(string(r[:139]), unicode.IsSpace) + "…"
	}
	return s
}

// readBack says a bounty in one sentence: what is wanted, in what shape. There is no reward in a
// bounty: nothing is promised.
func readBack(c *webadmin.Ctx, n bounty.Notice) template.HTML {
	t, _ := inLang(c, n)
	if t.Title == "" {
		return template.HTML(template.HTMLEscapeString(c.T("Nothing to read yet: give the bounty a title.")))
	}
	var cat string
	for _, x := range bounty.Categories {
		if x.Key == n.Category {
			cat = c.Text(x.Label)
		}
	}
	title := template.HTMLEscapeString(t.Title)
	var s string
	switch n.State {
	case bounty.StateFound:
		s = c.T("In \"%s\", the site says that <strong>%s</strong> is found.", template.HTMLEscapeString(cat), title)
	case bounty.StatePartial:
		s = c.T("In \"%s\", the site asks for the rest of <strong>%s</strong>: a part is found.", template.HTMLEscapeString(cat), title)
	default:
		s = c.T("In \"%s\", the site asks for <strong>%s</strong>.", template.HTMLEscapeString(cat), title)
	}
	if a := firstLine(t.Accept); a != "" && n.State != bounty.StateFound {
		s += " " + c.T("What we accept: <strong>%s</strong>", template.HTMLEscapeString(a))
	}
	return template.HTML(s) // every value is escaped above
}

// point is something to improve in a bounty; it refuses nothing.
type point struct{ Href, Text string }

func points(c *webadmin.Ctx, n bounty.Notice) []point {
	var out []point
	lang := "en"
	if n.EN.Empty() && !n.FR.Empty() {
		lang = "fr"
	}
	t, _ := n.In(lang)
	add := func(field, text string) { out = append(out, point{"#" + field, text}) }
	if n.State != bounty.StateFound {
		if t.Look == "" {
			add("seek-"+lang, c.T("Say what to look for: without it, nobody knows where to start."))
		}
		if t.Accept == "" {
			add("accepted-"+lang, c.T("Say what you accept: a link, a file, a screenshot."))
		}
	}
	for _, x := range []struct {
		lang string
		t    bounty.Text
	}{{"en", n.EN}, {"fr", n.FR}} {
		if strings.ContainsAny(x.t.Title, "[]") {
			add("title-"+x.lang, c.T("Replace the words between brackets in the title (%s).", x.lang))
		}
	}
	if n.State == bounty.StateFound && len(n.Links) == 0 && n.EN.Found == "" && n.FR.Found == "" {
		add("found-"+lang, c.T("It is found: say what, or give the link, to thank those who searched."))
	}
	return out
}

// guideForm is the line of the guide above the form.
func guideForm(p *web.Page, c *webadmin.Ctx, v formView) {
	switch {
	case len(v.Errors) > 0:
		webadmin.Guide(p, c.T("What you typed is still there. Fix what is marked, then save again."), web.MoodWorried)
	case v.Receipt != "":
		webadmin.Guide(p, c.T("Well said! Now let people know that you are looking for it."), web.MoodHappy)
	case v.New:
		webadmin.Guide(p, c.T("Write it for someone who never saw the server: what, where to look, what to send."), web.MoodNeutral)
	}
}
