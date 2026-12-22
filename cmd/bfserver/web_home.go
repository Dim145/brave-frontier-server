package main

// Home page of the web admin (docs/web.md "Dashboard"): what it shows beyond the figures of
// startWebAdmin (web.go), read from the catalog, the gift campaigns, the seasonal themes, the
// scheduled changes, the workshop, the backups and the game files; and its queue "To do", which
// is that of the MCP tool "todo" (internal/diag).

import (
	"context"
	"log/slog"
	"sort"
	"strconv"
	"sync"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/announce"
	"bfserver/internal/audit"
	"bfserver/internal/backup"
	"bfserver/internal/catalog"
	"bfserver/internal/content"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/overlay"
	"bfserver/internal/themes"
	"bfserver/internal/webadmin"
)

// homeWeeks is the number of weeks of the timeline.
const homeWeeks = 4

// homeTodo returns the source of webadmin.Config.Todo.
func homeTodo(d WebModuleDeps) func(context.Context, diag.TodoOptions) diag.Todo {
	svc := newDiagnostics(d)
	return func(ctx context.Context, o diag.TodoOptions) diag.Todo { return svc.Todo(ctx, time.Now(), o) }
}

// firstSteps returns the source of webadmin.Config.Setup.
func firstSteps(d WebModuleDeps) func(context.Context) diag.Setup {
	svc := newDiagnostics(d)
	return func(ctx context.Context) diag.Setup { return svc.Setup(ctx, time.Now(), diag.SetupOptions{}) }
}

// homePage returns the source of webadmin.Config.Home. What cannot be read is left out and
// logged: the page shows the rest.
func homePage(d WebModuleDeps) func(context.Context, time.Time) webadmin.Home {
	core, checks := admincore.New(admincore.Options{DB: d.DB, Log: d.Log}), newDiagnostics(d)
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	art := func(rel string) string {
		if rel == "" || d.Content == nil || !d.Content.Has(rel) {
			return ""
		}
		return "/content/" + rel
	}
	return func(ctx context.Context, _ time.Time) webadmin.Home {
		warn := func(what string, err error) {
			if err != nil {
				log.Warn("home page", "what", what, "error", err)
			}
		}
		now := time.Now()
		h := webadmin.Home{Art: art, MissingFiles: -1, ThemesOff: true}
		// Read only when a featured gate has no tile: the page asks for it then.
		pictures := sync.OnceValue(func() map[int32]diag.GatePicture {
			list, err := checks.GatePictures(ctx)
			warn("pictures of the gates", err)
			return list
		})
		h.GatePicture = func(id int32) string { return art(pictures()[id].Path) }
		if d.Content != nil {
			h.MissingFiles, _ = d.Content.MissStats()
		}
		if b := backup.Current().Snapshot(); b.Read {
			h.BackupsOn, h.LastBackup = b.Settings.Enabled, b.LastBackup.FinishedAt
		}
		h.Weeks = catalogWeeks(now, d.Content)
		until := h.Weeks[len(h.Weeks)-1].Ends
		h.Vortex = vortexBanners(now, art)
		warn("gift campaigns", homeGifts(ctx, core, d, &h, now.Unix(), until))
		if svc := themes.Current(); svc != nil {
			h.ThemesOff = false
			warn("themes", homeThemes(ctx, svc, &h, now, until))
		}
		if o := overlayService.Load(); o != nil && o.Enabled() {
			list, err := o.ScheduledUpcoming(ctx, time.Unix(until-1, 0))
			warn("scheduled changes", err)
			for _, c := range list {
				if c.State == overlay.SchedulePending {
					inWeek(h.Weeks, c.At, func(w *webadmin.HomeWeek) {
						w.Changes = append(w.Changes, webadmin.HomeItem{Name: c.Title(), Href: "/overlay/scheduled", From: c.At})
					})
				}
			}
		}
		if ws := workshopService(); ws != nil && ws.Enabled() {
			list, err := ws.List(ctx)
			warn("workshop", err)
			for _, x := range list {
				if !x.Pending() {
					continue
				}
				it := webadmin.HomeItem{Name: x.Name(), Href: "/workshop/" + strconv.FormatInt(x.ID, 10), From: x.UpdatedAt, Icon: "pencil"}
				if k, ok := ws.Kind(x.Kind); ok {
					it.Kind, it.Icon = k.Info().Label, k.Info().Icon
				}
				if x.Kind == "unit" && x.HasFile("ills-thum") {
					it.Art = it.Href + "/file/ills-thum"
				}
				h.Drafts = append(h.Drafts, it)
			}
		}
		news, err := announce.New(announce.Config{DB: d.DB, Overlay: overlayService.Load, Log: d.Log}).List(ctx)
		warn("announcements", err)
		for _, a := range news {
			if a.State == announce.Draft {
				id := strconv.FormatInt(a.ID, 10)
				it := webadmin.HomeItem{Name: a.Title, Kind: tr.N("Announcement"), Href: "/news/announce/" + id, Icon: "megaphone", From: a.UpdatedAt}
				if it.Name == "" {
					it.Name = "#" + id
				}
				if a.Image != "" {
					it.Art = art(a.Image)
				}
				h.Drafts = append(h.Drafts, it)
			}
		}
		sort.SliceStable(h.Drafts, func(i, j int) bool { return h.Drafts[i].From > h.Drafts[j].From })
		return h
	}
}

// catalogWeeks returns the coming weeks, the current one first, with their gates and events.
func catalogWeeks(now time.Time, cs *content.Store) []webadmin.HomeWeek {
	cat, week := catalog.Current(), gme.GameWeekAt(now.Unix())
	out := make([]webadmin.HomeWeek, homeWeeks)
	for i := range out {
		start := gme.GameWeekStart(week + int64(i))
		w := cat.Week(time.Unix(start+3600, 0))
		gateArts(cs, w.Featured)
		out[i] = webadmin.HomeWeek{Starts: start, Ends: gme.GameWeekStart(week + int64(i) + 1), Gates: w.Featured, Event: w.Event}
	}
	return out
}

// inWeek calls fn with the week that holds the instant at, if one does.
func inWeek(weeks []webadmin.HomeWeek, at int64, fn func(*webadmin.HomeWeek)) {
	for i := range weeks {
		if at >= weeks[i].Starts && at < weeks[i].Ends {
			fn(&weeks[i])
		}
	}
}

// vortexBanners returns the banners of the dungeons of the day that exist in the content.
func vortexBanners(now time.Time, art func(string) string) map[int32]string {
	cat, out := catalog.Current(), map[int32]string{}
	banners := catalog.ServerVortexSources().Banners
	for _, d := range cat.Week(now).Vortex.Dungeons {
		b := banners[d.ID]
		if b == "" {
			continue
		}
		for _, dir := range []string{"dungeon/", "area/"} {
			if u := art(dir + b); u != "" {
				out[d.ID] = u
				break
			}
		}
	}
	return out
}

// homeGifts puts the campaigns that will go out in their weeks, a repeated one at each of its
// dates, and the drafts in the list to resume.
func homeGifts(ctx context.Context, core *admincore.Service, d WebModuleDeps, h *webadmin.Home, now, until int64) error {
	list, err := core.OpenCampaigns(ctx)
	if err != nil {
		return err
	}
	// The table does not keep the date of the last change: the log does.
	changed := map[string]int64{}
	if recs, err := audit.List(ctx, d.DB, audit.Filter{TargetKind: "campaign", Result: audit.ResultOK, Limit: 500}); err == nil {
		for _, r := range recs {
			changed[r.TargetID] = max(changed[r.TargetID], r.CreatedAt)
		}
	}
	for _, c := range list {
		id := strconv.FormatInt(c.ID, 10)
		it := webadmin.HomeItem{Name: c.Title, Href: "/gifts/campaigns/" + id, Icon: "gift", From: c.ScheduledAt}
		if it.Name == "" {
			it.Name = "#" + id
		}
		switch c.State {
		case admincore.CampaignDraft:
			it.Kind, it.From = tr.N("Gift campaign"), max(c.CreatedAt, changed[id])
			h.Drafts = append(h.Drafts, it)
		case admincore.CampaignScheduled:
			for at := c.ScheduledAt; at > 0 && at < until; at = admincore.NextOccurrence(at, c.Repeat, now) {
				it.From = at
				inWeek(h.Weeks, at, func(w *webadmin.HomeWeek) { w.Gifts = append(w.Gifts, it) })
			}
		}
	}
	for i := range h.Weeks {
		g := h.Weeks[i].Gifts
		sort.SliceStable(g, func(a, b int) bool { return g[a].From < g[b].From })
	}
	return nil
}

// homeThemes sets the theme served now and puts the enabled themes in the weeks they touch.
func homeThemes(ctx context.Context, svc *themes.Service, h *webadmin.Home, now time.Time, until int64) error {
	st, err := svc.State(ctx)
	if err != nil {
		return err
	}
	list, err := svc.Calendar(ctx, now, time.Unix(until, 0))
	if err != nil {
		return err
	}
	if st.Served != nil && st.Served.ThemeID != 0 {
		h.Theme = &webadmin.HomeItem{Name: st.Served.ThemeName, Href: "/themes/" + strconv.FormatInt(st.Served.ThemeID, 10)}
		if st.Force.Mode == themes.ForceTheme && st.Force.ThemeID == st.Served.ThemeID {
			h.Theme.To = st.Force.Until
		}
	}
	for _, e := range list {
		from, to := e.Interval.Start.Unix(), e.Interval.End.Unix()
		if h.Theme != nil && st.Force.Mode != themes.ForceTheme && e.Theme.ID == st.Served.ThemeID && from <= now.Unix() && to > now.Unix() {
			h.Theme.To = to
		}
		if !e.Theme.Enabled {
			continue
		}
		it := webadmin.HomeItem{Name: e.Theme.Name, Href: "/themes/" + strconv.FormatInt(e.Theme.ID, 10), From: from, To: to}
		for i := range h.Weeks {
			if w := &h.Weeks[i]; from < w.Ends && to > w.Starts {
				w.Themes = append(w.Themes, it)
			}
		}
	}
	return nil
}
