package webpublic

// Home page: the hero (server name, editable tagline and text, server status), "this week" in
// summary, the latest announcements, "how to play".

import (
	"context"
	"html/template"
	"net/url"
	"strings"
	"unicode/utf8"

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
	TitleFit   string // class that scales the title down for a long word (titleFit)
	Tagline    string
	HeroText   template.HTML
	Discord    string
	StatusHref string
	Players    string // "": unknown
	Active     string
	Start      string // primary call: the install guide, otherwise "how to play"
	Party      *partyView

	// The week as a route.
	WeekEyebrow string
	WeekLead    string
	Plate       template.HTML // countdown to the weekly rollover
	Route       routeView
	Always      []string
	AlwaysMore  string
	DailyLeft   template.HTML
	Facts       []factView
	WeekHref    string
	Calendar    string

	// Gates as versus columns.
	Versus   versusRowView
	Featured bool // false: the columns are the gates open every day
	Sealed   *sealedView
	GatesRef string

	News     []newsItemView
	NewsHref string

	HowTitle string
	How      template.HTML // the list from the editable text; empty: the three steps of the catalog
	Guide    *linkView     // the install guide (/p/guide); nil: the page does not exist
	Transfer *linkView     // the account transfer (/p/transfer)

	// Find: search for a unit, and shortcuts to the filtered list (batch 132b).
	Find homeFindView
}

// maxShelf is the most units on the shelf of the unit search.
const maxShelf = 12

// shelfView is a unit on the shelf of the unit search.
type shelfView struct {
	Src  string
	Name string
	Href string
}

// homeFindView is the unit search of the home page (a GET form to /units) and its shortcuts,
// each with its number of units.
type homeFindView struct {
	Title     string // "2,622 units, each with its page"
	Shelf     []shelfView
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
	v := homeFindView{Action: "/units", Title: c.t("home.find.count", c.num(c.w.namedUnits()))}
	if c.lang != c.s.cfg.Lang {
		v.LangCode = c.lang
	}
	// The shelf: the units of this week's featured gates, each once, twelve at most.
	seen := map[int32]bool{}
shelf:
	for _, g := range c.featuredGates() {
		for _, p := range g.Pool {
			if len(v.Shelf) == maxShelf {
				break shelf
			}
			u, ok := c.w.snap.Unit(p.UnitID)
			if seen[p.UnitID] || !ok || catalog.PlaceholderName(u.Name) || !c.s.images.hasThumb(p.UnitID, c.now) {
				continue
			}
			seen[p.UnitID] = true
			v.Shelf = append(v.Shelf, shelfView{Src: thumbSrc(p.UnitID), Name: c.names().Unit(p.UnitID, u.Name), Href: c.unitHref(p.UnitID)})
		}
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
	title, body, _ := p.in(c.lang)
	v := newsItemView{Title: c.frText(title), Href: c.newsHref(p), Text: c.frText(excerpt(plainText(body), n))}
	if p.Start > 0 {
		t := web.InZone(p.Start)
		v.ISO, v.Day, v.Month = t.Format("2006-01-02"), t.Format("02"), c.monthShort(t.Month())
	}
	return v
}

// titleFit returns the class that scales the hero title down so that the longest word of the
// server name holds on one line of the hero (public-home.css, .hero-title.fit-*): from 9
// characters "fit-l", from 11 "fit-xl", from 13 "fit-xxl"; "" for shorter words. A word longer
// still wraps inside itself rather than overflow.
func titleFit(name string) string {
	longest := 0
	for _, w := range strings.Fields(name) {
		longest = max(longest, utf8.RuneCountInString(w))
	}
	switch {
	case longest >= 13:
		return "fit-xxl"
	case longest >= 11:
		return "fit-xl"
	case longest >= 9:
		return "fit-l"
	}
	return ""
}

func (c *pageCtx) home(ctx context.Context) built {
	st := c.s.statusNow(ctx)
	m := c.w.moment
	v := homeView{Lang: c.lang, Name: c.siteName(), Tagline: c.tagline(), Discord: c.link(keyDiscord), StatusHref: c.href("/status"),
		WeekEyebrow: c.t("week.eyebrow", c.weekRange(m.Starts, m.Ends)), Plate: c.countdown(m.Ends),
		WeekHref: c.href("/week"), Calendar: c.href("/calendar"), NewsHref: c.href("/news"), GatesRef: c.href("/gates")}
	if v.Name != "" {
		v.TitleFit = titleFit(v.Name)
	} else {
		v.TitleFit = titleFit(c.t("site.name"))
	}
	if st.Players > 0 {
		v.Players = c.t("hero.players", c.num(st.Players))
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
	v.Guide, v.Transfer = c.pageLink("guide"), c.pageLink("transfer")
	v.Start = "#how"
	if v.Guide != nil {
		v.Start = v.Guide.Href
	}
	v.Party = c.party()
	var lead int32
	if v.Party != nil {
		lead = v.Party.Units[0].ID
		c.s.kickWarm()
	}

	// The week as a route, then what it does not say.
	v.Route = c.route(lead)
	v.WeekLead = c.t("route.lead")
	v.Always, v.AlwaysMore = c.alwaysDungeons()
	v.DailyLeft = c.countdown(m.Vortex.Next)
	event := factView{Icon: "party-popper", Eyebrow: c.t("home.week.event"), Title: c.t("home.week.noevent")}
	if e := m.Event; e != nil {
		event.Title, event.Href = e.Name, c.href("/week#event")
		event.Text = c.t("home.week.event.text", e.TokenName, c.num(len(e.Payouts)), c.num(len(c.w.snap.BazaarOffers(e.Token))))
	}
	selector := factView{Icon: "users", Eyebrow: c.t("reset.selector"), Title: c.t("route.selector.when", c.shortDay(m.Selector.Next)),
		Href: c.href("/week#resets"), Text: c.t("reset.selector.what")}
	v.Facts = []factView{event, selector}
	if m.Login != nil {
		v.Facts = append(v.Facts, factView{Icon: "calendar-check", Eyebrow: c.t("calendar.login"), Title: c.t("route.login.ends", c.shortDay(m.Login.Ends)),
			Href: c.href("/calendar")})
	}

	// The gates: the featured ones as columns, next week's behind their doors.
	v.Versus, v.Featured = c.homeVersus()
	v.Sealed = c.sealed(true, true)

	for i, p := range c.w.posts {
		if i == 3 {
			break
		}
		v.News = append(v.News, c.newsItem(p, 140))
	}

	// How to play: the numbered list of the editable text, otherwise the catalog steps.
	v.HowTitle = c.t("home.how.title")
	if title, body, _, ok := c.text(keyHowto); ok && strings.TrimSpace(body) != "" {
		if title != "" {
			v.HowTitle = title
		}
		v.How = c.markdown(body)
	}

	v.Find = c.homeFind()
	p := c.page("home", "", c.tagline(), nil)
	p.Data = v
	return built{name: "home", page: p, status: 200, ttl: shortTTL}
}
