package webpublic

// Home page: the hero (server name, editable tagline and text, server status), "this week" in
// summary, the latest announcements, "how to play".

import (
	"context"
	"html/template"
	"net/url"
	"strings"

	"bfserver/internal/catalog"
	"bfserver/internal/web"
)

// factView is an "at a glance" tile of the home page.
type factView struct {
	Icon    string
	Eyebrow string
	Title   string
	Href    string // "": no link
	Text    string
}

// newsItemView is a summarized announcement.
type newsItemView struct {
	ISO   string
	Day   string
	Month string
	Title string
	Href  string
	Text  string
}

type homeView struct {
	Lang string

	Kicker     string
	Name       string // "": the name from the i18n catalog
	Tagline    string
	HeroText   template.HTML
	Discord    string
	StatusHref string
	Players    string // "": unknown
	Active     string

	WeekEyebrow string
	Seal        sealView
	Gates       []gateCardView
	Facts       []factView
	WeekHref    string
	Calendar    string

	News     []newsItemView
	NewsHref string

	HowTitle string
	How      template.HTML // the list from the editable text; empty: the three steps of the catalog
	Guide    *linkView     // the install guide (/p/guide); nil: the page does not exist
	Transfer *linkView     // the account transfer (/p/transfer)

	// Find: search for a unit, and shortcuts to the filtered list (batch 132b).
	Find homeFindView
}

// homeFindView is the unit search of the home page (a GET form to /units) and its shortcuts,
// each with its number of units.
type homeFindView struct {
	Action    string
	LangCode  string
	Shortcuts []shortcutView
}

type shortcutView struct {
	Icon  string
	Label string
	Count string
	Href  string
}

// homeFind returns the search and its shortcuts: the best tier (with a rating file), the units
// obtainable now, the Omni units in their final form, the comparison. One pass over the
// catalog gives all the counts.
func (c *pageCtx) homeFind() homeFindView {
	v := homeFindView{Action: "/units"}
	if c.lang != c.s.cfg.Lang {
		v.LangCode = c.lang
	}
	avail := c.w.obtainable()
	var rating catalog.Rating
	if c.s.power != nil {
		rating = c.s.power.rate
	}
	counts := c.w.snap.FacetUnits(catalog.UnitFilter{Avail: &avail, Rating: rating}, c.now).Counts
	omni := c.w.snap.FacetUnits(catalog.UnitFilter{Avail: &avail, Final: true, Rarities: []int32{8}}, c.now).Units
	link := func(v url.Values) string { return c.hrefIn(c.lang, "/units", v) }
	if p := c.s.power; p != nil && len(p.tiers) > 0 {
		v.Shortcuts = append(v.Shortcuts, shortcutView{Icon: "activity", Label: c.t("home.find.tier", p.tiers[0]), Count: c.num(counts.Tier[0]),
			Href: link(url.Values{"tier": {p.tiers[0]}, "sort": {catalog.SortPower}})})
	}
	now := url.Values{"where": {catalog.SourceNow}}
	if c.s.power != nil {
		now.Set("sort", catalog.SortPower)
	}
	v.Shortcuts = append(v.Shortcuts,
		shortcutView{Icon: "circle-check", Label: c.t("home.find.now"), Count: c.num(counts.Source[catalog.SourceNow]), Href: link(now)},
		shortcutView{Icon: "crown", Label: c.t("home.find.omni"), Count: c.num(len(omni)), Href: link(url.Values{"rarity": {"8"}, "final": {"1"}})},
		shortcutView{Icon: "git-compare", Label: c.t("compare.title"), Href: c.href("/units/compare")})
	return v
}

// pageLink returns the link to a free page that exists (its title as label), nil otherwise.
func (c *pageCtx) pageLink(slug string) *linkView {
	title, body, _, ok := c.text("page." + slug)
	if !ok || strings.TrimSpace(body) == "" {
		return nil
	}
	if title == "" {
		title = slug
	}
	return &linkView{Title: title, Href: c.href("/p/" + slug)}
}

// newsItem returns a summarized announcement for a list.
func (c *pageCtx) newsItem(p Post, n int) newsItemView {
	v := newsItemView{Title: p.Title, Href: c.newsHref(p), Text: excerpt(plainText(p.Body), n)}
	if p.Start > 0 {
		t := web.InZone(p.Start)
		v.ISO, v.Day, v.Month = t.Format("2006-01-02"), t.Format("02"), c.monthShort(t.Month())
	}
	return v
}

func (c *pageCtx) home(ctx context.Context) built {
	st := c.s.statusNow(ctx)
	m := c.w.moment
	v := homeView{Lang: c.lang, Name: c.siteName(), Tagline: c.tagline(), Discord: c.link(keyDiscord), StatusHref: c.href("/status"),
		WeekEyebrow: c.t("week.eyebrow", c.weekRange(m.Starts, m.Ends)), Seal: c.seal(m.Week, false),
		WeekHref: c.href("/week"), Calendar: c.href("/calendar"), NewsHref: c.href("/news")}
	if st.Players > 0 {
		v.Players = c.t("hero.summoners", c.num(st.Players))
	}
	if st.Active24h > 0 {
		v.Active = c.t("hero.active24", c.num(st.Active24h))
	}

	// The hero: the title of the "home.hero" text as overline, its body under the tagline.
	v.Kicker = c.t("hero.kicker")
	if title, body, _, ok := c.text(keyHero); ok {
		if title != "" {
			v.Kicker = title
		}
		if strings.TrimSpace(body) != "" {
			v.HeroText = c.markdown(body)
		}
	}

	// This week: the featured gates, then the event, the Vortex and what comes next.
	states := c.w.gateStates()
	for _, ref := range m.Featured {
		g, ok := c.w.snap.Gate(ref.ID)
		if !ok || !states[g.ID].Visible() {
			continue // unknown, or hidden in the game (closed by a rule)
		}
		v.Gates = append(v.Gates, c.gateCard(g, true, c.stateFlag(states[g.ID])))
	}
	event := factView{Icon: "party-popper", Eyebrow: c.t("home.week.event"), Title: c.t("home.week.noevent")}
	if e := m.Event; e != nil {
		event.Title, event.Href = e.Name, c.href("/week#event")
		event.Text = c.t("home.week.event.text", e.TokenName, c.num(len(e.Payouts)), c.num(len(c.w.snap.BazaarOffers(e.Token))))
	}
	vortex := factView{Icon: "circle-dot", Eyebrow: c.t("home.week.vortex"), Title: c.t("home.week.novortex"), Href: c.href("/week#vortex"),
		Text: c.t("home.week.vortexhint")}
	if d := m.Vortex.Dungeons; len(d) > 0 {
		names := make([]string, 0, 2)
		for i, x := range d {
			if i == 2 {
				break
			}
			names = append(names, c.names().Dungeon(x.ID, x.Name))
		}
		vortex.Title = strings.Join(names, ", ")
	}
	if a := m.Vortex.Always; len(a) > 0 {
		names := make([]string, 0, 3)
		for i, x := range a {
			if i == 3 {
				break
			}
			names = append(names, c.names().Dungeon(x.ID, x.Name))
		}
		vortex.Text = c.t("home.week.alwayslabel") + " " + strings.Join(names, ", ")
		if len(a) > len(names) {
			vortex.Text += " " + c.t("home.week.vortexmore")
		}
		vortex.Text += "."
	}
	next := factView{Icon: "calendar-days", Eyebrow: c.t("home.week.nextlabel"), Title: c.t("home.week.nonext")}
	if len(m.Next) > 0 {
		next.Title, next.Href = m.Next[0].Title, c.href("/week#next")
		var others []string
		for _, g := range m.Next[1:] {
			others = append(others, g.Title)
		}
		switch {
		case len(others) > 0:
			next.Text = c.t("home.week.then", strings.Join(others, ", "))
		case m.NextEvent != nil:
			next.Text = c.t("week.next.event", m.NextEvent.Name, m.NextEvent.TokenName)
		}
	} else if e := m.NextEvent; e != nil {
		next.Title, next.Href = e.Name, c.href("/week#next")
		next.Text = c.t("home.week.token", e.TokenName)
	}
	v.Facts = []factView{event, vortex, next}

	for i, p := range c.w.posts {
		if i == 3 {
			break
		}
		v.News = append(v.News, c.newsItem(p, 180))
	}

	// How to play: the numbered list of the editable text, otherwise the catalog steps.
	v.HowTitle = c.t("home.how.title")
	if title, body, _, ok := c.text(keyHowto); ok && strings.TrimSpace(body) != "" {
		if title != "" {
			v.HowTitle = title
		}
		v.How = c.markdown(body)
	}
	v.Guide, v.Transfer = c.pageLink("guide"), c.pageLink("transfer")

	v.Find = c.homeFind()
	p := c.page("home", "", c.tagline(), nil)
	p.Data = v
	return built{name: "home", page: p, status: 200, ttl: shortTTL}
}
