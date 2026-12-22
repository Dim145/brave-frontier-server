package search

// The search by task (webadmin/finder.go) on the page and in the palette: what one can do comes
// before the records, and a player's name also leads to "Give to …".

import (
	"context"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/webadmin"
)

// Most answers shown by group, and journeys suggested before anything is typed.
const (
	mostDo, mostPages, mostHelp = 5, 5, 4
	mostSuggested               = 8
)

// taskGroups are the groups beside the kinds of entity.
var taskGroups = map[string]struct {
	label i18n.Msg
	icon  string
}{
	"do":    {tr.N("Do something"), "check"},
	"pages": {tr.N("Pages and settings"), "settings"},
	"help":  {tr.N("Help"), "book-open"},
}

// taskAnswers are the answers of the search by task. Left are the words of the request that no
// answer holds.
type taskAnswers struct {
	Do, Pages, Help []Item
	Left            []string
}

func (m *module) taskItem(c *webadmin.Ctx, f webadmin.Found) Item {
	it := Item{Label: c.Text(f.Title), Sub: c.Text(f.Text), Icon: f.Icon, Href: f.Path}
	if f.Art != "" {
		it.Thumb = m.thumb(f.Art)
	}
	return it
}

// tasks answers a request with things to do, pages and help; without one, with what is done most.
func (m *module) tasks(c *webadmin.Ctx, q string) taskAnswers {
	var out taskAnswers
	if strings.TrimSpace(q) == "" {
		for _, f := range c.Suggested(mostSuggested) {
			out.Do = append(out.Do, m.taskItem(c, f))
		}
		return out
	}
	found, left := c.Find(q)
	out.Left = left
	for _, f := range found {
		switch {
		case f.Kind == webadmin.FoundDo && len(out.Do) < mostDo:
			out.Do = append(out.Do, m.taskItem(c, f))
		case f.Kind == webadmin.FoundPage && len(out.Pages) < mostPages:
			out.Pages = append(out.Pages, m.taskItem(c, f))
		case f.Kind == webadmin.FoundHelp && len(out.Help) < mostHelp:
			out.Help = append(out.Help, m.taskItem(c, f))
		}
	}
	for _, s := range c.FindSettings(q, mostPages) {
		out.Pages = append(out.Pages, Item{Label: s.Name, Sub: c.Text(s.Help), Icon: "settings", Href: s.Path})
	}
	return out
}

// orderedKinds are the kinds, the players first.
func orderedKinds() []kind {
	out := make([]kind, 0, len(kinds))
	for _, group := range []string{"players", "game", "ref"} {
		for _, k := range kinds {
			if k.Group == group {
				out = append(out, k)
			}
		}
	}
	return out
}

// playersToo looks for a player in the words that name nothing to do ("give Alice"), when the
// whole request finds none.
func (m *module) playersToo(ctx context.Context, c *webadmin.Ctx, rq req, items []Item, left []string) ([]Item, error) {
	name := strings.Join(left, " ")
	if len(items) > 0 || len(name) < 2 || name == strings.ToLower(strings.TrimSpace(rq.Q.Raw)) {
		return items, nil
	}
	rq.Q = catalog.ParseQuery(name)
	k, _ := findKind("players")
	found, _, err := m.search(ctx, k, rq)
	return found, err
}

// withGive adds "Give to …" under each of the first players, for an account that may give.
func withGive(c *webadmin.Ctx, items []Item) []Item {
	if c.Account == nil || !c.Account.Can(adminauth.PermPlayersWrite) {
		return items
	}
	var out []Item
	for i, it := range items {
		out = append(out, it)
		if i < 3 {
			out = append(out, Item{Label: c.T("Give to %s", it.Label), Sub: c.T("Gems, zel, karma, a unit or an item"), Icon: "gift", Href: it.Href + "/give"})
		}
	}
	return out
}
