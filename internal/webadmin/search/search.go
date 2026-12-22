// Package search is the "Search" module of the web admin (batch W2,
// docs/web/catalog.md; extended in batch 133): the searches of the entity pickers and
// a search page across the whole catalog, the reference tables and the players.
//
//	GET /search                     search page (everything, or one kind: ?in=)
//	GET /search?q=&format=json      grouped JSON of the box "What do you want to do?":
//	    [{"key","label","icon","items":[…],"more"}] (5 results per kind); the groups "do",
//	    "pages" and "help" come from the search by task (tasks.go, webadmin/finder.go)
//	GET /search/{kind}?q=          JSON of the pickers (Accept: application/json, or
//	    format=json): [{"id","label","sub","thumb","href"}]; header X-Plus: 1 when a
//	    next page exists. Otherwise the search page of that kind, for a browser
//	    without script. JSON parameters: q (empty: browse the table in its order), id
//	    (the exact entity: preview of a field), page and limit (60 at most), element and
//	    rarity (units), type (item_type of items).
//	GET /search/images?folder=&q=   JSON of the image picker (batch 135, images.go): the
//	    files of a content/ directory; id (the exact name), workshop (workshop files).
//
// In a workshop form (parameter workshop=<id of the open entry, 0 for a new one>,
// docs/web/workshop.md § "Pickers"), the JSON of a kind that has its equivalent in the workshop
// (areas, dungeons, missions, units, items, tokens, tickets, raid quests, bosses and maps)
// mixes into the game's entries those of the workshop not yet in service
// (Config.WorkshopEntries), marked ("workshop" in the JSON); published=1: published ones only
// (the template field). Without this parameter (palette, search page, other pages), nothing
// changes.
//
// Kinds: units, items, missions, dungeons, zones, gates, players, tokens, tickets, selectors,
// keys, medals, arms, skills, bb, leaders. Read-only ("view" permission): the in-memory catalog
// (internal/catalog), the reference tables (Config.Refs) and the database for players
// (admincore.FilterPlayers). A thumbnail is offered only if the file exists.
package search

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Result limits.
const (
	jsonLimit    = 20 // pickers, default page
	pageLimit    = 50 // page of a single kind
	allLimit     = 8  // "all" page, per kind
	paletteLimit = 5  // command palette, per kind
)

// Config is what the module reads from the server.
type Config struct {
	Engine *web.Engine
	// Catalog returns the catalog snapshot (catalog.Current).
	Catalog func() *catalog.Snapshot
	// Refs returns the reference tables (keys, medals, V2 tickets, selectors, arms,
	// skills); nil: these kinds return nothing.
	Refs func() *Refs
	// Players is the player search (admincore); nil: no players.
	Players *admincore.Service
	// HasContent reports whether the file content/<rel> exists (content.Store.Has); nil: no
	// thumbnail.
	HasContent func(rel string) bool
	// ContentDir returns the file names of content/<dir> (content.Store.Dir); nil: the
	// image picker offers nothing (batch 135).
	ContentDir func(dir string) []string
	// Workshop returns the workshop files under content/<dir>: published ones, and those
	// pending for the draft entry (0: none); nil: none (batch 135).
	Workshop func(ctx context.Context, dir string, draft int64) ([]WorkshopImage, error)
	// WorkshopEntries returns the workshop entries of kind kind (URL key: "zones"…), except
	// the entry except (the open entry; 0: none); nil, or nothing for a kind without
	// equivalent: none.
	WorkshopEntries func(ctx context.Context, kind string, except int64) ([]WorkshopEntry, error)
	Log             *slog.Logger
}

// WorkshopEntry is a workshop entry that a picker of a workshop form offers.
type WorkshopEntry struct {
	ID, Name string
	// State is what the chip and the list say about it ("waiting for "Publish""); Published:
	// it has been published (the template field offers only those).
	State     string
	Published bool
	// Detail is what the row says under the name; Href: its page in the admin.
	Detail, Href string
	// Thumb is the address of its thumbnail in the admin (a workshop file); failing that,
	// GameThumb: a game file, relative to content/ (shown if it exists).
	Thumb, GameThumb string
	// The filters: Type (the kind of an item; the land of an area or a dungeon), Element and
	// Rarity of a unit.
	Type    int
	Element string
	Rarity  int
}

// kind is a kind of entity.
type kind struct {
	Key   string   // URL segment
	Label i18n.Msg // "Units"
	One   i18n.Msg // "unit": a row without a name is "<one> <id>"
	Icon  string
	Group string // family, for the page: game, reference, players
}

var kinds = []kind{
	{"units", tr.N("Units"), tr.N("unit"), "swords", "game"},
	{"items", tr.N("Items"), tr.N("item"), "gem", "game"},
	{"missions", tr.N("Missions"), tr.N("mission"), "map-pin", "game"},
	// Batch AT7b (workshop, Vortex places): dungeons and areas; ":99" restricts them to the
	// Vortex land.
	{"dungeons", tr.N("Dungeons"), tr.N("dungeon"), "castle", "game"},
	{"zones", tr.N("Areas"), tr.N("area"), "map", "game"},
	{"gates", tr.N("Gates"), tr.N("gate"), "sparkles", "game"},
	{"players", tr.N("Players"), tr.N("player"), "users", "players"},
	{"tokens", tr.N("Event tokens"), tr.N("token"), "party-popper", "ref"},
	{"tickets", tr.N("V2 summon tickets"), tr.N("ticket"), "star", "ref"},
	{"selectors", tr.N("Selector tickets"), tr.N("selector"), "list-ordered", "ref"},
	{"keys", tr.N("Dungeon keys"), tr.N("key"), "key-round", "ref"},
	{"medals", tr.N("Medals"), tr.N("medal"), "badge-check", "ref"},
	{"arms", tr.N("Summoner arms"), tr.N("arm"), "crown", "ref"},
	{"skills", tr.N("Elgif skills"), tr.N("skill"), "flag", "ref"},
	// Batch AT5 (workshop, units): Brave Bursts (BB, SBB, UBB) and leader skills.
	{"bb", tr.N("Brave Burst"), tr.N("Brave Burst"), "sparkles", "ref"},
	{"leaders", tr.N("Leader skills"), tr.N("leader skill"), "crown", "ref"},
	// Batch AT8b (workshop, raids): raid quests, bosses and maps.
	{"raid_quests", tr.N("Raid quests"), tr.N("raid quest"), "flag", "ref"},
	{"raid_bosses", tr.N("Raid bosses"), tr.N("raid boss"), "shield-alert", "ref"},
	{"raid_maps", tr.N("Raid maps"), tr.N("raid map"), "layers", "ref"},
}

func findKind(key string) (kind, bool) {
	for _, k := range kinds {
		if k.Key == key {
			return k, true
		}
	}
	return kind{}, false
}

// Item is a result, as the picker script reads it.
type Item struct {
	ID    string `json:"id,omitempty"`
	Label string `json:"label"`
	Sub   string `json:"sub,omitempty"`
	Thumb string `json:"thumb,omitempty"`
	// Href is the entity's page in the admin (player, mission, gate; workshop entry).
	Href string `json:"href,omitempty"`
	// Workshop marks a workshop entry not yet in service, with its state ("waiting for
	// "Publish""); empty for a game entry.
	Workshop string `json:"workshop,omitempty"`
	// Icon stands for the thumbnail of something to do, a page or a help entry.
	Icon string `json:"icon,omitempty"`
	// For the HTML page only.
	Info    string `json:"-"` // details without what the row already shows (rarity, element, id)
	Rarity  int    `json:"-"`
	Element string `json:"-"`
	Tags    []Tag  `json:"-"`
}

// Tag is a badge of a result (HTML page).
type Tag struct {
	Kind string // badge class: info, gold, ok, off…
	Text string
	Icon string
}

type module struct {
	cfg  Config
	log  *slog.Logger
	seen presence
}

// Module returns the "Search" module, to be registered by cmd/bfserver/web_search.go. Its
// templates are embedded and parsed here: an error is a programming mistake (the tests
// parse them), it stops startup (panic).
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, log: cfg.Log}
	if m.log == nil {
		m.log = slog.Default()
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/search/templates"); err != nil {
			panic("search module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "search", Group: webadmin.GroupTop, Label: tr.N("Search"), Icon: "search",
		Path: "/search", Order: 5, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskHome, Order: 10}}}
}

func (m *module) mount(mux *webadmin.Mux) {
	mux.Page("/search", adminauth.PermView, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		if wantsJSON(r) {
			m.palette(w, r, c)
			return
		}
		m.page(mux, w, r, c, kind{})
	})
	mux.Page("/search/{kind}", adminauth.PermView, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		if r.PathValue("kind") == "images" {
			m.images(w, r, c) // JSON only: the image picker exists only with the script
			return
		}
		k, ok := findKind(r.PathValue("kind"))
		if !ok {
			if wantsJSON(r) {
				writeJSON(w, http.StatusNotFound, []Item{})
				return
			}
			p := mux.NewPage(r, c, c.T("Search"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Search"), Href: "/search"})
			p.Problem = c.T("This kind of entity does not exist: %s.", kindList())
			p.Data = m.view(kind{}, "")
			mux.Render(w, r, http.StatusNotFound, "search/search", p)
			return
		}
		if wantsJSON(r) {
			items, more, err := m.search(r.Context(), k, parseReq(r, jsonLimit, reqLang(c)))
			if err != nil {
				m.log.Error("search", "kind", k.Key, "error", err)
				writeJSON(w, http.StatusInternalServerError, []Item{})
				return
			}
			if more {
				w.Header().Set("X-Plus", "1")
			}
			writeJSON(w, http.StatusOK, items)
			return
		}
		m.page(mux, w, r, c, k)
	})
}

// kindList returns the kinds, for a message.
func kindList() string {
	keys := make([]string, 0, len(kinds))
	for _, k := range kinds {
		keys = append(keys, k.Key)
	}
	return strings.Join(keys, ", ")
}

// reqLang returns the language of the request (that of the admin for a Ctx built without
// the chain).
func reqLang(c *webadmin.Ctx) string {
	if c == nil || c.Lang == "" {
		return webadmin.DefaultLang
	}
	return c.Lang
}

// wantsJSON reports whether the request comes from the script (Accept: application/json,
// or format=json).
func wantsJSON(r *http.Request) bool {
	return r.URL.Query().Get("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Add("Vary", "Accept")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// paletteGroup holds the results of one group, for the palette. Its Items lead somewhere by
// their Href; without one, to the search page of the kind Key.
type paletteGroup struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Icon  string `json:"icon"`
	Items []Item `json:"items"`
	More  bool   `json:"more,omitempty"`
}

// palette serves the grouped JSON of the box (Ctrl+K), the same groups as the page /search: to
// do, players, content of the game, pages and settings, help. Without a request: what one does
// most.
func (m *module) palette(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	rq := parseReq(r, paletteLimit, reqLang(c))
	rq.ID, rq.Offset = "", 0
	rq.Workshop = false // the palette only searches in the game
	out := []paletteGroup{}
	t := m.tasks(c, rq.Q.Raw)
	add := func(key string, items []Item) {
		if len(items) > 0 {
			g := taskGroups[key]
			out = append(out, paletteGroup{Key: key, Label: c.Text(g.label), Icon: g.icon, Items: items})
		}
	}
	add("do", t.Do)
	if !rq.Q.Empty() {
		for _, k := range orderedKinds() {
			items, more, err := m.search(r.Context(), k, rq)
			if err == nil && k.Key == "players" {
				items, err = m.playersToo(r.Context(), c, rq, items, t.Left)
			}
			if err != nil {
				m.log.Error("search", "kind", k.Key, "error", err, "request", c.RequestID)
				continue
			}
			if k.Key == "players" {
				items = withGive(c, items)
			}
			if len(items) > 0 {
				out = append(out, paletteGroup{Key: k.Key, Label: c.Text(k.Label), Icon: k.Icon, Items: items, More: more})
			}
		}
	}
	add("pages", t.Pages)
	add("help", t.Help)
	writeJSON(w, http.StatusOK, out)
}

// Group holds the results of one kind.
type Group struct {
	Kind  kind
	Items []Item
	More  bool // the limit is reached: refine the search
	Error string
}

// pageView is the search page.
type pageView struct {
	Q      string
	Kind   kind
	Kinds  []kind
	Groups []Group
	Total  int
	Counts catalog.Counts
	Refs   []refCount
	Built  int64
	Asked  bool
	Tasks  taskAnswers // "everything" only (tasks.go)
	Give   bool        // the account may give to a player
}

// refCount is the size of a reference table (page without a query).
type refCount struct {
	Kind kind
	N    int
}

func (m *module) view(k kind, q string) pageView {
	v := pageView{Q: q, Kind: k, Kinds: kinds, Asked: strings.TrimSpace(q) != ""}
	if s := m.snapshot(); s != nil {
		v.Counts = s.Counts()
		v.Built = s.Built().Unix()
		if n := len(s.Tokens()); n > 0 {
			kk, _ := findKind("tokens")
			v.Refs = append(v.Refs, refCount{kk, n})
		}
	}
	if m.cfg.Refs != nil {
		refs := m.cfg.Refs()
		for _, kk := range kinds {
			if kk.Group == "ref" && kk.Key != "tokens" {
				if n := len(refs.list(kk.Key)); n > 0 {
					v.Refs = append(v.Refs, refCount{kk, n})
				}
			}
		}
	}
	return v
}

func (m *module) page(mux *webadmin.Mux, w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, k kind) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > catalog.MaxQuery {
		q = catalog.ParseQuery(q).Raw
	}
	// The kind comes from the path, or from the choice in the /search form.
	if k.Key == "" {
		if kk, ok := findKind(r.URL.Query().Get("in")); ok {
			k = kk
		}
	}
	v := m.view(k, q)
	if k.Key == "" {
		v.Tasks = m.tasks(c, q)
		v.Total += len(v.Tasks.Do) + len(v.Tasks.Pages) + len(v.Tasks.Help)
	}
	v.Give = c.Account != nil && c.Account.Can(adminauth.PermPlayersWrite)
	if v.Asked {
		for _, kk := range orderedKinds() {
			if k.Key != "" && kk.Key != k.Key {
				continue
			}
			if kk.Key == "players" && m.cfg.Players == nil {
				continue
			}
			limit := allLimit
			if k.Key != "" {
				limit = pageLimit
			}
			rq := req{Q: catalog.ParseQuery(q), Limit: limit, lang: reqLang(c)}
			items, more, err := m.search(r.Context(), kk, rq)
			if err == nil && kk.Key == "players" && k.Key == "" {
				items, err = m.playersToo(r.Context(), c, rq, items, v.Tasks.Left)
			}
			g := Group{Kind: kk, Items: items, More: more}
			if err != nil {
				m.log.Error("search", "kind", kk.Key, "error", err, "request", c.RequestID)
				g.Error = c.T("The search failed (ref. %s).", c.RequestID)
			}
			v.Total += len(items)
			if len(items) > 0 || g.Error != "" || k.Key != "" {
				v.Groups = append(v.Groups, g)
			}
		}
	}
	title := c.T("Search")
	crumbs := []web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Search"), Href: "/search"}}
	if k.Key != "" {
		title = c.T("Search: %s", strings.ToLower(c.Text(k.Label)))
		crumbs = append(crumbs, web.Crumb{Label: c.Text(k.Label)})
	} else {
		crumbs[1].Href = ""
	}
	p := mux.NewPage(r, c, title, crumbs...)
	p.Lead = c.T("Say what you want to do, or type a name or a number.")
	webadmin.NoGuide(p)
	p.Data = v
	mux.Render(w, r, http.StatusOK, "search/search", p)
}

func (m *module) snapshot() *catalog.Snapshot {
	if m.cfg.Catalog == nil {
		return nil
	}
	return m.cfg.Catalog()
}

// search returns the requested page of a kind (more: the next page exists).
func (m *module) search(ctx context.Context, k kind, rq req) ([]Item, bool, error) {
	items := []Item{}
	if k.Key == "players" {
		return m.searchPlayers(ctx, rq)
	}
	if k.Group == "ref" && k.Key != "tokens" {
		out, more := m.searchRefs(ctx, k, rq)
		return out, more, nil
	}
	s := m.snapshot()
	if s == nil {
		return items, false, nil
	}
	switch k.Key {
	case "units":
		units := s.Units()
		cands := make([]cand, 0, len(units))
		for i, u := range units {
			if (rq.Element != "" && u.Element != rq.Element) || (rq.Rarity != 0 && int(u.Rarity) != rq.Rarity) {
				continue
			}
			cands = append(cands, cand{id: int64(u.ID), name: u.Name, index: i})
		}
		items, more := m.pick(ctx, k, rq, cands, func(i int) Item { return m.unitItem(rq.lang, units[i]) },
			func(id int32) bool { _, ok := s.Unit(id); return ok })
		return items, more, nil
	case "items":
		all := s.Items()
		cands := make([]cand, 0, len(all))
		for i, it := range all {
			if rq.Type != 0 && int(it.Type) != rq.Type {
				continue
			}
			cands = append(cands, cand{id: int64(it.ID), name: it.Name, index: i})
		}
		items, more := m.pick(ctx, k, rq, cands, func(i int) Item { return m.objectItem(rq.lang, all[i]) },
			func(id int32) bool { _, ok := s.Item(id); return ok })
		return items, more, nil
	case "missions":
		all := s.Missions()
		cands := make([]cand, 0, len(all))
		for i, ms := range all {
			cands = append(cands, cand{id: int64(ms.ID), name: ms.Name, alt: ms.DungeonName + " " + ms.AreaName, index: i})
		}
		items, more := m.pick(ctx, k, rq, cands, func(i int) Item { return missionItem(rq.lang, all[i]) },
			func(id int32) bool { _, ok := s.Mission(id); return ok })
		return items, more, nil
	case "dungeons":
		all := s.Dungeons()
		cands := make([]cand, 0, len(all))
		for i, d := range all {
			if rq.Type != 0 && int(d.Land) != rq.Type {
				continue
			}
			c := cand{id: int64(d.ID), name: d.Name, index: i}
			if a, ok := s.Area(d.Area); ok {
				c.alt = a.Name
			}
			cands = append(cands, c)
		}
		items, more := m.pick(ctx, k, rq, cands, func(i int) Item {
			d := all[i]
			sub := landText(rq.lang, d.Land)
			if a, ok := s.Area(d.Area); ok && a.Name != "" {
				sub += " › " + a.Name
			}
			sub += " · " + tr.T(rq.lang, "%d mission(s)", len(d.Missions)) + " · " + strconv.Itoa(int(d.ID))
			return Item{ID: strconv.Itoa(int(d.ID)), Label: d.Name, Sub: sub, Info: sub}
		}, func(id int32) bool { _, ok := s.Dungeon(id); return ok })
		return items, more, nil
	case "zones":
		all := s.Areas()
		cands := make([]cand, 0, len(all))
		for i, a := range all {
			if rq.Type != 0 && int(a.Land) != rq.Type {
				continue
			}
			cands = append(cands, cand{id: int64(a.ID), name: a.Name, index: i})
		}
		items, more := m.pick(ctx, k, rq, cands, func(i int) Item {
			a := all[i]
			sub := landText(rq.lang, a.Land) + " · " + tr.T(rq.lang, "%d dungeon(s)", len(s.DungeonsOf(a.ID))) +
				" · " + strconv.Itoa(int(a.ID))
			return Item{ID: strconv.Itoa(int(a.ID)), Label: a.Name, Sub: sub, Info: sub}
		}, func(id int32) bool { _, ok := s.Area(id); return ok })
		return items, more, nil
	case "gates":
		all := s.Gates()
		cands := make([]cand, 0, len(all))
		for i, g := range all {
			// The title, then the gate name if it differs.
			c := cand{id: int64(g.ID), name: g.Title, index: i}
			if g.Name != g.Title {
				c.alt = g.Name
			}
			cands = append(cands, c)
		}
		places, more := choose(rq, cands)
		for _, i := range places {
			items = append(items, m.gateItem(rq.lang, all[i]))
		}
		return items, more, nil
	case "tokens":
		all := s.Tokens()
		// The rotation event that pays out the token (a token belongs to only one).
		events := map[int32]string{}
		for _, ev := range s.Events() {
			if _, seen := events[ev.Token]; !seen && ev.Name != "" {
				events[ev.Token] = ev.Name
			}
		}
		cands := make([]cand, 0, len(all))
		for i, t := range all {
			cands = append(cands, cand{id: int64(t.ID), name: t.Name, index: i})
		}
		items, more := m.pick(ctx, k, rq, cands, func(i int) Item {
			t := all[i]
			id := strconv.Itoa(int(t.ID))
			label := t.Name
			if label == "" {
				label = k.One.In(rq.lang) + " " + id
			}
			info := tr.T(rq.lang, "outside the event rotation")
			if ev := events[t.ID]; ev != "" {
				info = tr.T(rq.lang, "event \"%s\"", ev)
			}
			return Item{ID: id, Label: label, Sub: info + " · " + id, Info: info, Thumb: m.thumb(t.Thumb())}
		}, s.KnownToken)
		return items, more, nil
	}
	return items, false, nil
}

func (m *module) unitItem(lang string, u catalog.Unit) Item {
	sub := rarityText(u.Rarity)
	if name := elementName(u.Element); !name.IsZero() {
		sub += " · " + name.In(lang)
	}
	sub += " · " + tr.T(lang, "cost %d", u.Cost) + " · " + strconv.Itoa(int(u.ID))
	info := tr.T(lang, "cost %d · max lv. %d · HP %s · ATK %s · DEF %s · REC %s", u.Cost, u.MaxLevel,
		web.Number(lang, u.HP), web.Number(lang, u.ATK), web.Number(lang, u.DEF), web.Number(lang, u.REC))
	it := Item{ID: strconv.Itoa(int(u.ID)), Label: u.Name, Sub: sub, Info: info, Thumb: m.thumb(u.Thumb()),
		Rarity: int(u.Rarity), Element: u.Element}
	if len(u.Gates) > 0 {
		it.Tags = append(it.Tags, Tag{Kind: "gold", Text: tr.T(lang, "summonable"), Icon: "sparkles"})
	}
	if !u.InArchive {
		it.Tags = append(it.Tags, Tag{Kind: "off", Text: tr.T(lang, "not in the archive"), Icon: "ban"})
	}
	if u.AltArt {
		it.Tags = append(it.Tags, Tag{Kind: "info", Text: tr.T(lang, "alternate art"), Icon: "image"})
	}
	return it
}

// itemTypes are the types of items (item_type of item_mst).
var itemTypes = map[int32]i18n.Msg{
	1: tr.N("item"),
	2: tr.N("material"),
	3: tr.N("sphere"),
	4: tr.N("evolution"),
	5: tr.N("booster"),
	6: tr.N("crafted sphere"),
}

// itemTypeText returns the type of an item (item_type of item_mst).
func itemTypeText(lang string, t int32) string {
	if m, ok := itemTypes[t]; ok {
		return m.In(lang)
	}
	return tr.T(lang, "type %d", t)
}

func (m *module) objectItem(lang string, it catalog.Item) Item {
	sub := itemTypeText(lang, it.Type)
	if it.Rarity > 0 {
		sub += " · " + tr.T(lang, "rarity %d", it.Rarity)
	}
	info := sub
	if it.MaxStack > 0 {
		info += " · " + tr.T(lang, "stack of %s", web.Number(lang, it.MaxStack))
	}
	if d := strings.TrimSpace(it.Description); d != "" {
		info += " · " + tr.T(lang, "\"%s\"##quote", web.Shorten(90, d))
	}
	return Item{ID: strconv.Itoa(int(it.ID)), Label: it.Name, Sub: sub + " · " + strconv.Itoa(int(it.ID)),
		Info: info, Thumb: m.thumb(it.Thumb())}
}

func missionItem(lang string, ms catalog.Mission) Item {
	place := ms.DungeonName
	if ms.AreaName != "" && ms.AreaName != ms.DungeonName {
		place = strings.Trim(ms.AreaName+" › "+ms.DungeonName, " ›")
	}
	info := place
	if info != "" {
		info += " · "
	}
	info += tr.T(lang, "%d energy", ms.Energy)
	if ms.Battles > 0 {
		info += " · " + tr.T(lang, "%d battle(s)", ms.Battles)
	}
	id := strconv.Itoa(int(ms.ID))
	it := Item{ID: id, Label: ms.Name, Sub: info + " · " + id, Info: info, Href: "/missions/" + id}
	if it.Label == "" {
		it.Label = "#" + it.ID
	}
	if ms.Vortex {
		it.Tags = append(it.Tags, Tag{Kind: "info", Text: "Vortex", Icon: "circle-dot"})
	}
	return it
}

func (m *module) gateItem(lang string, g catalog.Gate) Item {
	sub := tr.T(lang, "%d units", len(g.Pool))
	switch {
	case g.Gems > 0:
		sub = tr.T(lang, "%d gems", g.Gems) + " · " + sub
	case g.Honor > 0:
		sub = tr.T(lang, "%d honor", g.Honor) + " · " + sub
	}
	info := sub
	for i, r := range g.ByRarity {
		if i >= 3 || r.Rarity <= 0 {
			break
		}
		info += " · " + rarityText(r.Rarity) + " " + web.Percent(lang, r.Percent)
	}
	art := g.Button
	if art == "" {
		art = g.Banner
	}
	id := strconv.Itoa(int(g.ID))
	it := Item{ID: id, Label: g.Title, Sub: sub + " · " + id, Info: info, Thumb: m.thumb(art), Href: "/gates/" + id}
	if g.Rotating {
		it.Tags = append(it.Tags, Tag{Kind: "gold", Text: tr.T(lang, "rotation"), Icon: "rotate-ccw"})
	}
	if len(g.Tiles) > 0 {
		it.Tags = append(it.Tags, Tag{Kind: "info", Text: tr.T(lang, "rail"), Icon: "layers"})
	}
	return it
}

// searchPlayers returns the players (admincore.FilterPlayers): the search, the exact id, or
// without a query the most recently active first.
func (m *module) searchPlayers(ctx context.Context, rq req) ([]Item, bool, error) {
	items := []Item{}
	if m.cfg.Players == nil {
		return items, false, nil
	}
	f := admincore.PlayerFilter{Query: rq.Q.Raw, Limit: rq.Limit, Offset: rq.Offset}
	if rq.ID != "" {
		f = admincore.PlayerFilter{Query: rq.ID, Limit: maxLimit}
	}
	total, rows, err := m.cfg.Players.FilterPlayers(ctx, f)
	if err != nil {
		return items, false, err
	}
	for _, h := range rows {
		if rq.ID != "" && h.ID != rq.ID && h.FriendID != rq.ID {
			continue
		}
		info := tr.T(rq.lang, "lv. %d", h.Level)
		if h.FriendID != "" {
			info += " · Friend ID " + h.FriendID
		}
		if h.AccountName != "" {
			info += " · " + tr.T(rq.lang, "username %s", h.AccountName)
		}
		it := Item{ID: h.ID, Label: h.Username, Sub: info + " · " + h.ID, Info: info, Href: "/players/" + url.PathEscape(h.ID)}
		if h.Username == "" {
			it.Label = h.ID
		}
		if h.Online {
			it.Tags = append(it.Tags, Tag{Kind: "ok", Text: tr.T(rq.lang, "online"), Icon: "circle-dot"})
		}
		if h.Match != "" && h.Match != "name" {
			it.Tags = append(it.Tags, Tag{Kind: "info", Text: tr.T(rq.lang, "by %s", h.MatchLabel()), Icon: "search"})
		}
		items = append(items, it)
	}
	if rq.ID != "" {
		return items, false, nil
	}
	return items, rq.Offset+len(rows) < total, nil
}

// rarityText returns "5★", "Omni" for rarity 8.
func rarityText(r int32) string {
	if r == 8 {
		return "Omni"
	}
	return strconv.Itoa(int(r)) + "★"
}

// landText returns the land of a dungeon or an area: "land N", or "Vortex" for land 99.
func landText(lang string, land int32) string {
	if land == 99 {
		return "Vortex"
	}
	return tr.T(lang, "land %d", land)
}

// elements are the names of the elements, in lowercase (in a list of details).
var elements = map[string]i18n.Msg{
	"fire":    tr.N("fire"),
	"water":   tr.N("water"),
	"earth":   tr.N("earth"),
	"thunder": tr.N("thunder"),
	"light":   tr.N("light"),
	"dark":    tr.N("dark"),
}

// elementName returns the name of an element (zero: not an element).
func elementName(key string) i18n.Msg { return elements[key] }

// thumb returns the address of a content image (under the admin's /content/), "" if
// the file does not exist (internal/content would render a generated image).
func (m *module) thumb(rel string) string {
	if rel == "" || m.cfg.HasContent == nil {
		return ""
	}
	if !m.seen.has(rel, m.cfg.HasContent) {
		return ""
	}
	return "/content/" + rel
}

// presence holds the answers of HasContent, cached (bounded table, emptied when it is
// full): a search-as-you-type does not redo a stat per thumbnail.
type presence struct {
	mu sync.Mutex
	m  map[string]bool
}

const maxPresence = 20000

func (p *presence) has(rel string, f func(string) bool) bool {
	p.mu.Lock()
	if v, ok := p.m[rel]; ok {
		p.mu.Unlock()
		return v
	}
	p.mu.Unlock()
	v := f(rel)
	p.mu.Lock()
	if p.m == nil || len(p.m) >= maxPresence {
		p.m = map[string]bool{}
	}
	p.m[rel] = v
	p.mu.Unlock()
	return v
}
