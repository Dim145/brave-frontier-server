package workshop

// Publishing: what goes, read back in a sentence before the click, and what to do once it is
// done. A draft that is not ready can be left out (core.PlanOf).

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	core "bfserver/internal/workshop"
)

// choice is a draft the publication can take.
type choice struct {
	draftCard
	Taken bool
	// Ready: the last dry run accepted it.
	Ready bool
}

type publishView struct {
	Plan    *core.Plan
	Restart bool
	Choices []choice // every pending draft
	Partial bool     // some are left out
	// Added are those that go because another names them.
	Added []string
	// Sentence, Writes: the read-back; what is written, in words.
	Sentence, Writes, Undo string
	// About names the contents on the page that asks for the password (internal/webadmin/kept_post.go).
	About string
	Size  string // what each player downloads again; "": nothing
	IDs   []int64
}

// taken returns the drafts of the request (c=1&c=2); nil: no choice made.
func taken(values []string) []int64 {
	var out []int64
	for _, v := range values {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && id > 0 && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// planView writes the read-back of a plan.
func (m *module) planView(_ *http.Request, c *webadmin.Ctx, plan *core.Plan) publishView {
	v := publishView{Plan: plan, Restart: m.svc().RestartEnabled()}
	if n := plan.TablesBytes(); n >= 100_000 {
		v.Size = c.T("%s MB", i18n.Num(n/1_000_000).In(c.Lang))
		if n < 10_000_000 {
			v.Size = c.T("%s MB", decimal(c.Lang, float64(n)/1e6))
		}
	} else if n > 0 {
		v.Size = c.T("less than 0.1 MB")
	}
	var names []string
	fresh, again := 0, 0
	altart := false
	for _, d := range plan.Contents {
		v.IDs = append(v.IDs, d.ID)
		kind := d.Kind
		if k, ok := m.svc().Kind(d.Kind); ok {
			kind = c.Text(k.Info().Label)
		}
		names = append(names, c.T("%s \"%s\" (no. %s)", kind, d.Name(), d.Ident))
		if d.IsPublished() {
			again++
		} else {
			fresh++
		}
		altart = altart || d.Kind == "altart" || d.Form.Get("alt_art") == "1"
	}
	list := strings.Join(names, ", ")
	v.About = list
	switch {
	case fresh > 0 && again > 0:
		v.Sentence = c.T("Publishing adds to the game, or updates: %s. Players will see it after a server restart.", list)
	case again > 0:
		v.Sentence = c.T("Publishing updates in the game: %s. Players will see it after a server restart.", list)
	case len(plan.Contents) == 1 && plan.Contents[0].Kind == "unit":
		v.Sentence = c.T("Publishing adds to the game: %s. Players will see it after a server restart, in the gates that list it.", list)
	default:
		v.Sentence = c.T("Publishing adds to the game: %s. Players will see it after a server restart.", list)
	}
	files := 0
	for _, f := range plan.Files {
		if f.State == core.FileToWrite {
			files++
		}
	}
	v.Writes = tr.Plural(c.Lang, len(plan.Changes), "%d file of the overlay is written", "%d files of the overlay are written", len(plan.Changes)) + ", " +
		tr.Plural(c.Lang, files, "%d picture or animation is added to the game's files.", "%d pictures or animations are added to the game's files.", files)
	v.Undo = c.T("A published creation cannot be withdrawn, because a player may hold it. You can change it and publish it again; its number and its pictures stay.")
	if altart {
		v.Undo = c.T("An alternate artwork can be withdrawn from its page: close its offer, and its holders keep it, or take it back from them. Anything else stays published, because a player may hold it.")
	}
	return v
}

// decimal writes a number with one decimal.
func decimal(lang string, v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	if lang == "fr" {
		s = strings.Replace(s, ".", ",", 1)
	}
	return s
}

func (m *module) publishPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, plan *core.Plan, ids []int64, problem string) {
	v := m.planView(r, c, plan)
	drafts, err := m.svc().List(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	for _, d := range drafts {
		if !d.Pending() {
			continue
		}
		x := choice{draftCard: m.cardOf(c, d, nil), Taken: slices.Contains(v.IDs, d.ID), Ready: d.Verdict == core.VerdictReady}
		if x.Taken && ids != nil && !slices.Contains(ids, d.ID) {
			v.Added = append(v.Added, x.Name)
		}
		v.Partial = v.Partial || !x.Taken
		v.Choices = append(v.Choices, x)
	}
	p := m.page(r, c, c.T("Publish"), web.Crumb{Label: c.T("Publish")})
	p.Lead = c.T("Choose what goes into the game, read it back, then publish.")
	switch {
	case len(v.Choices) == 0:
		webadmin.Guide(p, c.T("Nothing waits here. Create something first!"), web.MoodNeutral)
	case plan.Blocked():
		webadmin.Guide(p, c.T("One of them would be refused. Leave it out, or correct it first."), web.MoodWorried)
	default:
		webadmin.Guide(p, c.T("The server has tried it all without writing anything: it accepts. Read the sentence, then publish."), web.MoodHappy)
	}
	if problem != "" {
		p.Problem = problem
	}
	p.Data = v
	m.render(w, r, status, "publish", p)
}

func (m *module) preview(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	q := r.URL.Query()
	ids := taken(q["c"])
	if ids == nil && !q.Has("choose") { // first visit: what is ready; nothing is: everything, and why not
		drafts, err := m.svc().List(r.Context())
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		for _, d := range drafts {
			if d.Pending() && d.Verdict == core.VerdictReady {
				ids = append(ids, d.ID)
			}
		}
	} else if ids == nil {
		ids = []int64{}
	}
	plan, err := m.svc().PlanOf(r.Context(), ids)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.publishPage(w, r, c, http.StatusOK, plan, ids, "")
}

func (m *module) publish(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	_ = r.ParseForm()
	ids := taken(r.PostForm["c"])
	pub, err := m.svc().PublishOf(r.Context(), actorOf(c), ids, r.PostFormValue("plan"))
	var changed *core.PlanChangedError
	var refused *core.RefusedError
	var ovConflict *overlay.ConflictError
	var ovRefused *overlay.RefusedError
	switch {
	case errors.As(err, &changed):
		m.publishPage(w, r, c, http.StatusConflict, changed.Plan, ids,
			c.T("What goes has changed since the preview (a draft, a file or the overlay): nothing was published. Review this new preview."))
	case errors.As(err, &refused):
		m.publishPage(w, r, c, http.StatusUnprocessableEntity, refused.Plan, ids,
			c.T("Publication rejected: nothing was written. The reasons are listed below."))
	case errors.As(err, &ovConflict), errors.As(err, &ovRefused):
		plan, perr := m.svc().PlanOf(r.Context(), ids)
		if perr != nil {
			m.fail(w, r, c, perr)
			return
		}
		m.publishPage(w, r, c, http.StatusConflict, plan, ids, c.T("The overlay refused the write: nothing was published (%s).", c.Localize(err)))
	case errors.Is(err, core.ErrNothing):
		http.Redirect(w, r, "/workshop", http.StatusSeeOther)
	case err != nil:
		m.fail(w, r, c, err)
	default:
		http.Redirect(w, r, "/workshop/published/"+strconv.FormatInt(pub.ID, 10), http.StatusSeeOther)
	}
}

// ---- Once it is done ----------------------------------------------------------------------

type publishedItem struct {
	draftCard
	Next []nextStep
	// Owners is the number of players who hold it (OwnersKnown); Gates, where to summon it.
	Owners      int64
	OwnersKnown bool
}

type nextStep struct{ Href, Title, Text, Icon string }

type publishedView struct {
	Pub     core.Publication
	Items   []publishedItem
	Waiting bool // the server has not restarted since
	Restart bool
}

// published is the page after a publication: what is in, and what comes next.
func (m *module) published(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	pubs, err := m.svc().Publications(r.Context(), 200)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	at := slices.IndexFunc(pubs, func(p core.Publication) bool { return p.ID == id })
	if at < 0 {
		m.fail(w, r, c, core.ErrNotFound)
		return
	}
	v := publishedView{Pub: pubs[at], Restart: m.svc().Enabled() && m.svc().RestartEnabled()}
	var titles []string
	for _, x := range v.Pub.Contents {
		d, err := m.svc().Get(r.Context(), x.Draft)
		if err != nil {
			continue
		}
		it := publishedItem{draftCard: m.cardOf(c, d, nil)}
		it.Href = "/workshop/" + strconv.FormatInt(d.ID, 10)
		it.Owners, it.OwnersKnown = m.cfg.Diag.ContentOwners(r.Context(), d.Kind, d.Ident)
		it.Next = nextOf(c, d)
		v.Waiting = v.Waiting || it.State == diag.ContentScheduled
		v.Items = append(v.Items, it)
		titles = append(titles, d.Name())
	}
	p := m.page(r, c, c.T("Published!"), web.Crumb{Label: c.T("Publication no. %d", id)})
	p.Lead = c.T("Publication no. %d: %s.", id, strings.Join(titles, ", "))
	if v.Waiting {
		webadmin.Guide(p, c.T("It is written. Restart the server so that players see it, then tell them!"), web.MoodHappy)
	} else {
		webadmin.Guide(p, c.T("It is in the game. Time to tell the players!"), web.MoodHappy)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "published", p)
}

// nextOf returns what one usually does with a new creation.
func nextOf(c *webadmin.Ctx, d *core.Draft) []nextStep {
	var out []nextStep
	add := func(href string, title, text i18n.Msg, icon string) {
		if !c.Opens(href) {
			return
		}
		out = append(out, nextStep{href, c.Text(title), c.Text(text), icon})
	}
	base := "/workshop/" + strconv.FormatInt(d.ID, 10)
	switch d.Kind {
	case "unit":
		add(base+"/next/gate", tr.N("Put it in a gate"), tr.N("Choose the gate: its pool opens with the unit found and ticked."), "sparkles")
		add(base+"/next/player", tr.N("Give it to a player"), tr.N("Choose the player: the gift is filled in."), "gift")
		add(giftLink(d), tr.N("Give it to several players"), tr.N("A gift campaign, already filled in."), "users")
	case "item", "ticket", "token":
		if d.Kind == "item" {
			add(base+"/next/player", tr.N("Give it to a player"), tr.N("Choose the player: the gift is filled in."), "gift")
		}
		add(giftLink(d), tr.N("Give it to several players"), tr.N("A gift campaign, already filled in."), "users")
		if d.Kind == "token" {
			add("/events", tr.N("Plan its event"), tr.N("The week when missions pay it."), "party-popper")
		} else {
			add("/shop", tr.N("Sell it in the shop"), tr.N("An offer, with its price and its dates."), "gem")
		}
	case "zone":
		add("/workshop/new?kind=dungeon&zone="+d.Ident, tr.N("Create a dungeon in it"), tr.N("An area without a dungeon does not show."), "plus")
	case "dungeon":
		add("/workshop/new?kind=mission&dungeon="+d.Ident, tr.N("Create a mission in it"), tr.N("A dungeon without a mission does not show."), "plus")
		add("/missions", tr.N("Choose when it is open"), tr.N("Dates, days and hours of the dungeon."), "clock")
	case "mission":
		add("/missions", tr.N("Choose when it is open"), tr.N("Dates, days and hours of its dungeon."), "clock")
	}
	add(announceLink(d.Name()), tr.N("Announce it"), tr.N("A news post, a notification, or both."), "megaphone")
	return out
}
