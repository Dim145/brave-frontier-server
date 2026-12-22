package workshop

// The home of the workshop: what one can create, and the creations, by state. A draft shows its
// picture and what it lacks before it can be published.

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	core "bfserver/internal/workshop"
)

// purpose says what a kind is for, in a sentence, and what to have at hand.
type purpose struct {
	Text, Needs i18n.Msg
	Art         string // a picture of the game, relative to content/
}

var purposes = map[string]purpose{
	"unit": {tr.N("A character players summon, train and fight with."), tr.N("A unit to start from; your own artwork, or its."),
		"unit/img/unit_ills_thum_850328.png"},
	"altart": {tr.N("A second look for a unit of the game, sold for Merit Points or given."), tr.N("One full artwork of the unit."),
		"unit/img/unit_ills_thum_830048.png"},
	"item": {tr.N("A sphere, a material or a potion to win, sell or craft."), tr.N("An item to start from and an icon."), "item/item_0001.png"},
	"token": {tr.N("The money of an event, exchanged in its bazaar."), tr.N("Five small icons, or those of a token to copy."),
		"mytown_top/event_token_8112_item_icon.png"},
	"ticket": {tr.N("A ticket that pays for a summon at the gate you choose."), tr.N("A gate and an icon."),
		"summon_ticket_v2/AuroraTicket_event_icon.png"},
	"zone":       {tr.N("A category of the Vortex, which holds dungeons."), tr.N("A name; then a dungeon to put in it."), "area/area_0001.jpg"},
	"dungeon":    {tr.N("A dungeon of the Vortex, which holds missions."), tr.N("An area, a banner; then a mission to put in it."), "dungeon/dungeon_battle_0001.jpg"},
	"mission":    {tr.N("A battle to play, with its enemies and its rewards."), tr.N("A dungeon and a mission to start from."), "dungeon/dungeon_battle_100000.jpg"},
	"raid_quest": {tr.N("A raid quest players do together."), tr.N("A raid map and a raid boss."), "raid/raid_room_master.png"},
	"raid_boss":  {tr.N("A boss for raid quests, part by part."), tr.N("A raid boss to start from."), "raid/raid_room_shadow_boss_01.png"},
	"raid_map":   {tr.N("The map of a raid quest, with its points and its roads."), tr.N("A raid map to start from."), "raid/raid_map/grand_map000_01.jpg"},
}

// families sort the kinds by what one wants to make.
var families = []struct {
	Title i18n.Msg
	Kinds []string
}{
	{tr.N("A character"), []string{"unit", "altart"}},
	{tr.N("Something to own"), []string{"item", "token", "ticket"}},
	{tr.N("A place to play"), []string{"zone", "dungeon", "mission"}},
	{tr.N("A raid"), []string{"raid_quest", "raid_boss", "raid_map"}},
}

type kindCard struct{ Name, Text, Needs, Href, Art, Icon string }

type familyView struct {
	Title string
	Kinds []kindCard
}

// Tabs of the home, also the value of ?tab=.
const (
	tabWork      = ""
	tabPublished = "published"
	tabFix       = "fix"
)

type tabView struct {
	Label, Href string
	Count       int
	Current     bool
}

type draftCard struct {
	ID               int64
	Name, Kind, Icon string
	Ident            string
	Art              string // the address of its picture; "": the icon
	Href             string // where to go on
	Changed          string
	Check            *checkView // nil: published, nothing pending
	State            string
	Dots             []bool
	Published        string // since when, for a published content
	CanCopy          bool   // it can be duplicated
}

type listView struct {
	CanWrite, CanPublish bool
	Enabled              bool
	Families             []familyView
	Tab                  string
	Tabs                 []tabView
	Cards                []draftCard
	Pending, Ready       int
	Publications         []publicationView
	Unchecked            bool // the dry runs did not finish: cards without checklist
}

// publicationView is a past publication, in words.
type publicationView struct {
	core.Publication
	Names string
}

func (m *module) list(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if id, _ := strconv.ParseInt(r.URL.Query().Get("published"), 10, 64); id > 0 { // the address of before
		http.Redirect(w, r, "/workshop/published/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}
	s := m.svc()
	v := listView{CanWrite: c.Account.Can(adminauth.PermContentWrite), CanPublish: c.Account.Can(adminauth.PermImport), Enabled: s.Enabled()}
	switch t := r.URL.Query().Get("tab"); t {
	case tabPublished, tabFix:
		v.Tab = t
	}
	drafts, err := s.List(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	checks := map[int64]*checkView{}
	list, err := m.cfg.Diag.ContentChecks(r.Context())
	if err != nil {
		m.log.Warn("atelier: checklists unavailable", "error", err)
		v.Unchecked = true
	}
	for _, k := range list {
		checks[k.ID] = checkOf(c, k)
	}
	tabs := map[string][]draftCard{}
	for _, d := range drafts {
		card := m.cardOf(c, d, checks[d.ID])
		if d.Pending() {
			v.Pending++
			if card.Check != nil && card.Check.Ready {
				v.Ready++
			}
			tabs[tabWork] = append(tabs[tabWork], card)
		}
		if card.State == diag.ContentFix {
			tabs[tabFix] = append(tabs[tabFix], card)
		}
		if d.IsPublished() {
			tabs[tabPublished] = append(tabs[tabPublished], card)
		}
	}
	v.Cards = tabs[v.Tab]
	for _, t := range []struct {
		id    string
		label i18n.Msg
	}{{tabWork, tr.N("In progress##tab")}, {tabPublished, tr.N("Published##tab")}, {tabFix, tr.N("With a problem##tab")}} {
		href := "/workshop"
		if t.id != "" {
			href += "?tab=" + t.id
		}
		v.Tabs = append(v.Tabs, tabView{Label: c.Text(t.label), Href: href, Count: len(tabs[t.id]), Current: v.Tab == t.id})
	}
	if v.CanWrite && v.Enabled && v.Tab == tabWork {
		v.Families = m.families(c)
	}
	if v.Tab == tabPublished {
		pubs, err := s.Publications(r.Context(), 20)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		for _, p := range pubs {
			v.Publications = append(v.Publications, publicationView{p, contentNames(p.Contents)})
		}
	}
	p := m.page(r, c, c.T("Workshop"))
	p.Lead = c.T("Create what the game does not have yet. A draft stays here until you publish it: players see nothing before.")
	switch {
	case !v.Enabled:
		webadmin.NoGuide(p)
	case len(tabs[tabFix]) > 0:
		webadmin.Guide(p, tr.Plural(c.Lang, len(tabs[tabFix]), "%d draft cannot be published as it is. Its card says why.",
			"%d drafts cannot be published as they are. Their cards say why.", len(tabs[tabFix])), web.MoodWorried)
	case v.Ready > 0:
		webadmin.Guide(p, tr.Plural(c.Lang, v.Ready, "%d creation is ready. Publish it when you like.", "%d creations are ready. Publish them when you like.", v.Ready), web.MoodHappy)
	case v.Pending > 0:
		webadmin.Guide(p, c.T("Pick up where you left off: each card says what is still missing."), web.MoodNeutral)
	default:
		webadmin.Guide(p, c.T("Start from something close to your idea. For a first try, a token is the simplest."), web.MoodNeutral)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "list", p)
}

func (m *module) families(c *webadmin.Ctx) []familyView {
	var out []familyView
	placed := map[string]bool{}
	card := func(info core.KindInfo) kindCard {
		placed[info.ID] = true
		p := purposes[info.ID]
		k := kindCard{Name: c.Text(info.Label), Text: c.Text(p.Text), Needs: c.Text(p.Needs), Icon: info.Icon, Href: "/workshop/new?kind=" + info.ID}
		if info.ID == "unit" {
			k.Href = "/workshop/unit/new"
		}
		if p.Art != "" && m.cfg.HasFile(p.Art) {
			k.Art = "/content/" + p.Art
		}
		return k
	}
	for _, f := range families {
		fv := familyView{Title: c.Text(f.Title)}
		for _, id := range f.Kinds {
			if k, ok := m.svc().Kind(id); ok {
				fv.Kinds = append(fv.Kinds, card(k.Info()))
			}
		}
		if len(fv.Kinds) > 0 {
			out = append(out, fv)
		}
	}
	other := familyView{Title: c.T("Something else")}
	for _, k := range m.svc().Kinds() { // a kind no family names
		if !placed[k.Info().ID] {
			other.Kinds = append(other.Kinds, card(k.Info()))
		}
	}
	if len(other.Kinds) > 0 {
		out = append(out, other)
	}
	return out
}

// cardOf returns the card of a creation; check: its checklist, nil when nothing is pending or
// when the dry run could not be made.
func (m *module) cardOf(c *webadmin.Ctx, d *core.Draft, check *checkView) draftCard {
	base := "/workshop/" + strconv.FormatInt(d.ID, 10)
	v := draftCard{ID: d.ID, Name: d.Name(), Ident: d.Ident, Href: base, Check: check, State: m.cfg.Diag.DraftState(d), Changed: ago(c, d.UpdatedAt, time.Now()),
		CanCopy: core.CanDuplicate(d.Kind)}
	if k, ok := m.svc().Kind(d.Kind); ok {
		v.Kind, v.Icon = c.Text(k.Info().Label), k.Info().Icon
	}
	if d.Kind == "unit" {
		v.Href = base + "/step/identity"
		if check != nil && check.Ready {
			v.Href = base + "/step/check"
		} else if check != nil && check.MissingHref != "" {
			v.Href = check.MissingHref
		}
	}
	if check != nil {
		v.State = check.State
		for i := range check.Total {
			v.Dots = append(v.Dots, i < check.Passed)
		}
	}
	if d.IsPublished() {
		v.Published = dayOf(c, d.PublishedAt)
	}
	v.Art = m.artOf(d)
	return v
}

// artOf returns the picture of a creation: a file it brings (its thumbnail or its icon first),
// or the game's picture it names; "": none.
func (m *module) artOf(d *core.Draft) string {
	base := "/workshop/" + strconv.FormatInt(d.ID, 10) + "/file/"
	for _, slot := range []string{"ills-thum", "alt-thum", "ills-full", "alt-full"} {
		if d.HasFile(slot) {
			return base + slot
		}
	}
	image := func(f core.File) bool { return strings.HasSuffix(f.Path, ".png") || strings.HasSuffix(f.Path, ".jpg") }
	if i := slices.IndexFunc(d.Files, image); i >= 0 {
		return base + d.Files[i].Slot
	}
	game := ""
	switch d.Kind {
	case "unit", "altart":
		game = "unit/img/unit_ills_thum_" + d.Form.Get("template") + ".png"
	case "item":
		game = "item/" + d.Form.Get("icon")
	case "token":
		game = "mytown_top/event_token_" + d.Form.Get("template") + "_item_icon.png"
	case "ticket":
		game = "summon_ticket_v2/" + d.Form.Get("icon")
	case "dungeon":
		game = "dungeon/" + d.Form.Get("background")
	}
	if game != "" && !strings.HasSuffix(game, "/") && m.cfg.HasFile(game) {
		return "/content/" + game
	}
	return ""
}

// ago writes how long ago something changed, up to a week, then its date.
func ago(c *webadmin.Ctx, at int64, now time.Time) string {
	d := now.Unix() - at
	switch {
	case d < 3600:
		return c.T("less than an hour ago")
	case d < 86400:
		return tr.Plural(c.Lang, int(d/3600), "%d hour ago", "%d hours ago", d/3600)
	case d < 7*86400:
		return tr.Plural(c.Lang, int(d/86400), "%d day ago", "%d days ago", d/86400)
	}
	return c.T("on %s", dayOf(c, at))
}

// dayOf writes a day in server time.
func dayOf(c *webadmin.Ctx, unix int64) string { return i18n.DayMonth(gme.GameTime(unix)).In(c.Lang) }

func contentNames(list []core.PubContent) string {
	out := make([]string, len(list))
	for i, x := range list {
		out[i] = x.Name
		if x.Name == "" {
			out[i] = x.Ident
		}
	}
	return strings.Join(out, ", ")
}
