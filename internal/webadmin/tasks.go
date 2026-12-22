package webadmin

// Menu by task (redesign of December 2026, docs/web.md "Menu"): seven groups named after what
// one comes to do, each with its accent colour, its scenery and its guide. A module declares its
// place with Module.Tasks, on its registration line. The former groups (Module.Group) stay as
// the "Advanced" view, a preference of the browser (preferences.go).

import (
	"net/http"
	"sort"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

// Task groups, in the order of the menu. The key is also the "place" of the page: its accent
// (--place-<key> in admin-tokens.css) and its scenery (internal/web/adminart.go).
const (
	TaskHome     = "home"
	TaskPlayers  = "players"
	TaskSchedule = "schedule"
	TaskTalk     = "talk"
	TaskCreate   = "create"
	TaskEconomy  = "economy"
	TaskServer   = "server"
)

// taskGroups holds the title of each group and the guide of its pages (guides.go), unless an
// entry names its own.
var taskGroups = []struct {
	key   string
	title i18n.Msg
	guide string
}{
	{TaskHome, tr.N("Home"), "home"},
	{TaskPlayers, tr.N("Players"), "players"},
	{TaskSchedule, tr.N("Schedule##menu"), "missions"},
	{TaskTalk, tr.N("Communicate"), "talk"},
	{TaskCreate, tr.N("Create##menu"), "create"},
	{TaskEconomy, tr.N("Economy"), "economy"},
	{TaskServer, tr.N("Server##menu"), "server"},
}

// TaskEntry is an entry of the menu by task. The zero Label, Icon, Path and Perm take those of
// the module.
type TaskEntry struct {
	Group string // TaskHome…; "" with Under
	Order int    // place in the group
	Label i18n.Msg
	Icon  string
	Path  string
	Perm  adminauth.Permission
	// Under attaches the page to the entry of that path instead of giving it a line of its own:
	// it shows below it while one is there, and the palette always finds it.
	Under string
	// Guide names the guide of these pages (guides.go); "": the group's.
	Guide string
	// For the search by task and the help (docs/web/help.md), each completed by pageNotes when
	// zero: what the page is for, in a line; words one would type to find it, besides its label;
	// the MCP tool that reads or does the same; the section of /help its header links to.
	Text, Words i18n.Msg
	Tool, Help  string
}

// allModules returns the core's entries and the modules.
func (s *Server) allModules() []Module {
	return append(append([]Module(nil), builtin...), s.modules...)
}

// tasks returns every entry of the menu by task, defaults filled in; a module that declares none
// goes at the end of the Server group.
func (s *Server) tasks() []TaskEntry {
	var out []TaskEntry
	for _, m := range s.allModules() {
		entries := m.Tasks
		if len(entries) == 0 {
			entries = []TaskEntry{{Group: TaskServer, Order: 1000 + m.Order}}
		}
		for _, e := range entries {
			if e.Label.ID == "" {
				e.Label = m.Label
			}
			if e.Icon == "" {
				e.Icon = m.Icon
			}
			if e.Path == "" {
				e.Path = m.Path
			}
			if e.Perm == "" {
				e.Perm = m.Perm
			}
			if e.Perm == "" {
				e.Perm = adminauth.PermView
			}
			out = append(out, e.note())
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}

// under reports whether path is href or one of its sub-pages.
func under(path, href string) bool {
	return path == href || (href != "/" && strings.HasPrefix(path, href+"/"))
}

// closest returns the entry whose path is the longest that holds path, or "".
func closest(path string, hrefs []string) string {
	best := ""
	for _, h := range hrefs {
		if len(h) > len(best) && under(path, h) {
			best = h
		}
	}
	return best
}

// menuPath returns the path the menu shows as current: the page itself, except for those of one's
// own account, which the menu does not list, and for the password asked again, which keeps the
// place of what it was asked for.
func menuPath(r *http.Request) string {
	switch path := r.URL.Path; path {
	case "/reauth", "/reauth/resume":
		if next, _, _ := strings.Cut(safeNext(r.FormValue("next")), "?"); next != "" && next != "/" {
			return next
		}
		return "/sessions"
	case "/password", "/two-factor":
		return "/sessions"
	default:
		return path
	}
}

// place returns the task group of a path and its guide's key.
func place(tasks []TaskEntry, path string) (group, guide string) {
	hrefs := make([]string, len(tasks))
	for i, e := range tasks {
		hrefs[i] = e.Path
	}
	at := closest(path, hrefs)
	for hops := 0; at != "" && hops < 3; hops++ {
		next := ""
		for _, e := range tasks {
			if e.Path != at {
				continue
			}
			if guide == "" {
				guide = e.Guide
			}
			if e.Group != "" {
				if guide == "" {
					for _, g := range taskGroups {
						if g.key == e.Group {
							guide = g.guide
						}
					}
				}
				return e.Group, guide
			}
			next = e.Under
		}
		at = next
	}
	return "", guide
}

// helpOf returns the section of /help of a path: that of the closest entry that names one.
func helpOf(tasks []TaskEntry, path string) string {
	best, section := "", ""
	for _, e := range tasks {
		if e.Help != "" && under(path, e.Path) && len(e.Path) > len(best) {
			best, section = e.Path, e.Help
		}
	}
	return section
}

// taskNav returns the menu by task of the signed-in account.
func (s *Server) taskNav(c *Ctx, tasks []TaskEntry, path string, badges map[string]int) []web.NavGroup {
	var seen []TaskEntry
	top := map[string]bool{}
	var hrefs []string
	for _, e := range tasks {
		if c.Account == nil || !c.Account.Can(e.Perm) {
			continue
		}
		seen = append(seen, e)
		hrefs = append(hrefs, e.Path)
		if e.Under == "" {
			top[e.Path] = true
		}
	}
	at := closest(path, hrefs)
	item := func(e TaskEntry) web.NavItem {
		return web.NavItem{Label: c.Text(e.Label), Href: e.Path, Icon: e.Icon, Current: e.Path == at, Badge: badges[e.Path]}
	}
	var out []web.NavGroup
	for _, g := range taskGroups {
		ng := web.NavGroup{Title: c.Text(g.title), Fold: true}
		for _, e := range seen {
			if e.Under != "" && top[e.Under] || e.Group != g.key {
				continue
			}
			it := item(e)
			for _, sub := range seen {
				if sub.Under != e.Path {
					continue
				}
				si := item(sub)
				if si.Current {
					it.Current, it.Aria = true, "true"
				}
				it.Sub = append(it.Sub, si)
			}
			ng.Open = ng.Open || it.Current
			ng.Badge += it.Badge
			ng.Items = append(ng.Items, it)
		}
		if len(ng.Items) > 0 {
			out = append(out, ng)
		}
	}
	return out
}
