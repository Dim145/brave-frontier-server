package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/content"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/summon"
	"bfserver/internal/server"
	"bfserver/internal/themes"
)

// startThemes starts the seasonal themes (Go extension X19, docs/web/themes.md). The service
// reads the game's F_RELOAD_FILE_MST table, resumes the last recorded switch, serves the
// theme files at the canonical /content paths and re-examines its rules every 30 seconds
// until ctx is cancelled. Without a theme or a switch: nothing changes (C++ responses). It also
// publishes the repair rows of the replacement images found again (extension X25), unless
// BF_PLACEHOLDER_REPAIR=false.
func startThemes(ctx context.Context, a *app, cs *content.Store, balanceRoot string, log *slog.Logger) {
	registerThemeConditions()
	var repairs themes.RepairSource
	if a.cfg.PlaceholderRepair {
		repairs = cs
	}
	svc, err := themes.New(ctx, themes.Config{
		DB:          a.db,
		BalanceRoot: balanceRoot,
		AssetRoots:  a.cfg.AssetRoots,
		MstRoot:     a.cfg.MstRoot,
		TableKey:    a.cfg.ClientMstKeys[themes.ReloadTableID],
		Find:        cs.Find,
		Log:         log,
		Repairs:     repairs,
	})
	if err != nil {
		log.Error("themes: not started", "error", err)
		return
	}
	themes.Use(svc)
	cs.SetOverride(themes.ContentOverride)
	svc.Start(ctx)
}

// themedDls serves /dls with the title screen background of the served theme (bgimage);
// without a theme, base as is. One body per background, built on the first request.
func themedDls(base func(*http.Request) ([]byte, error), cfg server.DlsConfig) func(*http.Request) ([]byte, error) {
	var mu sync.Mutex
	byWallpaper := map[string]func(*http.Request) ([]byte, error){}
	return func(r *http.Request) ([]byte, error) {
		wp := themes.TitleWallpaper()
		if wp == "" || wp == cfg.Wallpaper {
			return base(r)
		}
		mu.Lock()
		f, ok := byWallpaper[wp]
		if !ok {
			c := cfg
			c.Wallpaper = wp
			var err error
			if f, err = server.NewDls(c); err != nil {
				mu.Unlock()
				// A background too long for SREE (512 characters): the server's one.
				return base(r)
			}
			byWallpaper[wp] = f
		}
		mu.Unlock()
		return f(r)
	}
}

// registerThemeConditions registers the event conditions of a theme (batch T4): the event
// of the week (rotation, batch W8), an open schedule rule of rules.json (batch W6), a
// featured gate (gate rotation, batch W7), a visible announcement (news/posts.json). The
// same kinds designate what goes with a theme (links). Each one tells its planned
// occurrences (Timeline, by the game clocks) and the admin page of what it designates.
func registerThemeConditions() {
	themes.RegisterCondition(themes.ConditionKind{
		Kind:  "week_event",
		Label: tr.N("Event of the week"),
		Active: func(ref string, now time.Time) bool {
			ev := events.EventScheduleAt(now.Unix()).Event
			return ev != nil && strconv.Itoa(int(ev.Token)) == ref
		},
		Options: func() []themes.ConditionOption {
			var out []themes.ConditionOption
			seen := map[int32]bool{}
			for _, e := range events.EventRotation().Events {
				if !seen[e.Token] {
					seen[e.Token] = true
					out = append(out, themes.ConditionOption{Ref: strconv.Itoa(int(e.Token)), Label: e.Name})
				}
			}
			return out
		},
		Describe: func(ref string) string {
			for _, e := range events.EventRotation().Events {
				if strconv.Itoa(int(e.Token)) == ref {
					return e.Name
				}
			}
			return ""
		},
		Timeline: func(from, to time.Time) []themes.Occurrence {
			pool := events.EventRotation().Events
			var out []themes.Occurrence
			for week := range themeWeeks(from, to) {
				if i, ok := events.FeaturedEventIndex(week); ok && i >= 0 && i < len(pool) {
					out = append(out, themes.Occurrence{Ref: strconv.Itoa(int(pool[i].Token)), Label: pool[i].Name,
						Interval: themeWeek(week)})
				}
			}
			return out
		},
		// The page of an event is its place in the written rotation, which may differ from the
		// rotation in service: the whole rotation.
		Href: func(string) string { return "/events" },
	})
	themes.RegisterCondition(themes.ConditionKind{
		Kind:  "rules_window",
		Label: tr.N("Open schedule rule (rules.json)"),
		Active: func(ref string, now time.Time) bool {
			for i := range forge.Rules().Schedules {
				if r := &forge.Rules().Schedules[i]; r.ID == ref {
					return forge.IsOpen(r, now.Unix())
				}
			}
			return false
		},
		Options: func() []themes.ConditionOption {
			var out []themes.ConditionOption
			for _, r := range forge.Rules().Schedules {
				if r.ID != "" {
					out = append(out, themes.ConditionOption{Ref: r.ID, Label: r.ID})
				}
			}
			return out
		},
		Timeline: func(from, to time.Time) []themes.Occurrence {
			var out []themes.Occurrence
			rules := forge.Rules().Schedules
			for i := range rules {
				r := &rules[i]
				if r.ID == "" {
					continue
				}
				for _, iv := range catalog.WindowIntervals(r, from.Unix(), to.Unix(), 400) {
					a, b := from, to
					if iv.HasStart() && iv.From > from.Unix() {
						a = time.Unix(iv.From, 0)
					}
					if iv.HasEnd() && iv.To < to.Unix() {
						b = time.Unix(iv.To, 0)
					}
					out = append(out, themes.Occurrence{Ref: r.ID, Label: r.ID, Interval: themes.Interval{Start: a, End: b}})
				}
			}
			return out
		},
		Href: func(ref string) string { return "/missions/rules/window?id=" + url.QueryEscape(ref) },
	})
	themes.RegisterCondition(themes.ConditionKind{
		Kind:  "featured_gate",
		Label: tr.N("Gate featured this week"),
		Active: func(ref string, now time.Time) bool {
			for _, g := range summon.SummonRotationAt(now.Unix()).Featured {
				if strconv.FormatUint(uint64(g.Gate), 10) == ref {
					return true
				}
			}
			return false
		},
		Options: func() []themes.ConditionOption {
			// The featured gates in the coming year, the length of the timeline.
			var out []themes.ConditionOption
			seen := map[uint32]bool{}
			now := time.Now()
			for w := 0; w < 53; w++ {
				for _, g := range summon.SummonRotationAt(now.AddDate(0, 0, 7*w).Unix()).Featured {
					if !seen[g.Gate] {
						seen[g.Gate] = true
						out = append(out, themes.ConditionOption{Ref: strconv.FormatUint(uint64(g.Gate), 10), Label: gateLabel(g)})
					}
				}
			}
			return out
		},
		Describe: func(ref string) string {
			id, err := strconv.ParseInt(ref, 10, 32)
			if cat := catalog.Current(); err == nil && cat != nil {
				return cat.GateTitle(int32(id))
			}
			return ""
		},
		Timeline: func(from, to time.Time) []themes.Occurrence {
			var out []themes.Occurrence
			for week := range themeWeeks(from, to) {
				iv := themeWeek(week)
				for _, g := range summon.SummonRotationAt(iv.Start.Unix() + 3600).Featured {
					out = append(out, themes.Occurrence{Ref: strconv.FormatUint(uint64(g.Gate), 10), Label: gateLabel(g), Interval: iv})
				}
			}
			return out
		},
		Href: func(ref string) string { return "/gates/" + url.PathEscape(ref) },
	})
	themes.RegisterCondition(themes.ConditionKind{
		Kind:  "news_post",
		Label: tr.N("Visible announcement"),
		Active: func(ref string, now time.Time) bool {
			for _, p := range gmeboot.VisibleNewsPosts(uint64(max(now.Unix(), 0))) {
				if strconv.Itoa(int(p.ID)) == ref {
					return true
				}
			}
			return false
		},
		Options: func() []themes.ConditionOption {
			var out []themes.ConditionOption
			for _, p := range gmeboot.AllNewsPosts() {
				out = append(out, themes.ConditionOption{Ref: strconv.Itoa(int(p.ID)), Label: newsLabel(p)})
			}
			return out
		},
		Describe: func(ref string) string {
			for _, p := range gmeboot.AllNewsPosts() {
				if strconv.Itoa(int(p.ID)) == ref {
					return newsLabel(p)
				}
			}
			return ""
		},
		Timeline: func(from, to time.Time) []themes.Occurrence {
			var out []themes.Occurrence
			for _, p := range gmeboot.AllNewsPosts() {
				a, b := time.Unix(gmeboot.ParseNewsTime(p.Start), 0), to
				if p.End != "" {
					b = time.Unix(gmeboot.ParseNewsTime(p.End), 0)
				}
				if !b.After(from) || !a.Before(to) || !a.Before(b) {
					continue
				}
				if a.Before(from) {
					a = from
				}
				if b.After(to) {
					b = to
				}
				out = append(out, themes.Occurrence{Ref: strconv.Itoa(int(p.ID)), Label: newsLabel(p), Interval: themes.Interval{Start: a, End: b}})
			}
			return out
		},
		Href: func(ref string) string { return "/news/" + url.PathEscape(ref) },
	})
}

// themeWeeks returns the game weeks that touch [from, to).
func themeWeeks(from, to time.Time) func(yield func(int64) bool) {
	return func(yield func(int64) bool) {
		for week := gme.GameWeekAt(from.Unix()); gme.GameWeekStart(week) < to.Unix(); week++ {
			if !yield(week) {
				return
			}
		}
	}
}

// themeWeek returns game week week, from Monday to the next Monday (server time zone).
func themeWeek(week int64) themes.Interval {
	return themes.Interval{Start: time.Unix(gme.GameWeekStart(week), 0), End: time.Unix(gme.GameWeekStart(week+1), 0)}
}

func gateLabel(g summon.FeaturedGate) string {
	if g.Title != "" {
		return g.Title
	}
	return "gate " + strconv.FormatUint(uint64(g.Gate), 10)
}

func newsLabel(p gmeboot.NewsPost) string {
	if t := strings.TrimSpace(p.Title); t != "" {
		return t
	}
	return "news post " + strconv.Itoa(int(p.ID))
}
