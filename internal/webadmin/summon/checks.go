package summon

// The publication checklist of a gate (diag.GateCheck) in the reader's language, and what a gate
// is to the players: on show, planned, off the rail. The pages word the codes and the facts of
// the diagnostics; the MCP tool gate_check gives the same points.

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// endingSoon: a featured gate that leaves within this time is "Ending soon".
const endingSoon = 48 * time.Hour

// places says where the image of a gate's tile is chosen.
type places struct {
	rotation map[uint32]int    // gate -> its line in the rotation pool
	tiles    map[uint32]int    // gate -> the line of its first fixed tile
	gates    map[uint32]string // gate -> its fixed tiles, "2, 5"
}

func (m *module) places() places {
	p := places{map[uint32]int{}, map[uint32]int{}, map[uint32]string{}}
	if rot, err := m.s.SummonRotation(); err == nil {
		for i, e := range rot.Rotation.Pool {
			p.rotation[e.Gate] = i
		}
	}
	if t, err := m.s.SummonTable("gacha_category_mst.json"); err == nil {
		for i, row := range t.Rows {
			for _, part := range strings.Split(row.Text(overlay.ColTileGates), ",") {
				id, ok := parseUint(part)
				if !ok {
					continue
				}
				if _, seen := p.tiles[id]; seen {
					p.gates[id] += ", " + row.Text(overlay.ColTileID)
					continue
				}
				p.tiles[id], p.gates[id] = i, row.Text(overlay.ColTileID)
			}
		}
	}
	return p
}

// image returns the page and the field where the image of the gate's tile is chosen.
func (p places) image(id uint32) string {
	if _, ok := p.rotation[id]; ok {
		return "/rotation?gate=" + strconv.FormatUint(uint64(id), 10) + "#edit"
	}
	if i, ok := p.tiles[id]; ok {
		return "/gates/tiles#tile-image-" + strconv.Itoa(i)
	}
	return "/rotation"
}

// checkFix returns where a point of the checklist is settled.
func checkFix(id uint32, p places, c diag.Check) string {
	gate := "/gates/" + strconv.FormatUint(uint64(id), 10)
	switch c.Code {
	case diag.PointName:
		return gate + "#name"
	case diag.PointImage:
		return p.image(id)
	case diag.PointPool:
		return gate + "#pool-add"
	case diag.PointText:
		return gate + "#detail"
	case diag.PointUnits:
		return gate + "#pool-units"
	}
	if c.Facts.Reason == "tutorial" {
		return "/gates/tiles"
	}
	return "/rotation"
}

// missing says in a few words what a point lacks: "5 of 6: the tile image is missing".
func missing(c *webadmin.Ctx, ck diag.Check) string {
	switch ck.Code {
	case diag.PointName:
		if ck.Facts.Reason == "no_price" {
			return c.T("the price is missing")
		}
		return c.T("the name and the price need fixing")
	case diag.PointImage:
		if ck.State == diag.CheckUnknown {
			return c.T("the tile image cannot be checked here")
		}
		return c.T("the tile image is missing")
	case diag.PointPool:
		return c.T("the pool is empty")
	case diag.PointText:
		switch ck.Facts.Reason {
		case "handwritten":
			return c.T("the rates text was written by hand, compare it")
		case "stale":
			return c.T("the rates text is out of date")
		case "no_rates":
			return c.T("the rates text cannot be computed")
		}
		return c.T("the rates text is missing")
	case diag.PointUnits:
		return c.T("the pool has units the game does not know")
	}
	switch ck.Facts.Reason {
	case "tutorial":
		return c.T("only the tutorial shows it")
	case "later":
		return c.T("it is featured from %s", i18n.DayMonth(web.InZone(int64(ck.Facts.At))))
	}
	return c.T("it has no place on the rail")
}

// checkView returns a point of the checklist, as the page shows it.
func checkView(c *webadmin.Ctx, id uint32, p places, ck diag.Check) web.Check {
	out := web.Check{OK: ck.State == diag.CheckOK}
	if !out.OK {
		out.Href = checkFix(id, p, ck)
	}
	reason, day := ck.Facts.Reason, func(t diag.Time) any { return i18n.DayMonth(web.InZone(int64(t))) }
	switch ck.Code {
	case diag.PointName:
		out.Label = c.T("Name and price")
		switch {
		case out.OK:
		case reason == "no_name":
			out.Note = c.T("The gate has no name.")
		case reason == "no_price":
			out.Note = c.T("The gate has no price, and no summon ticket opens it.")
		case reason == "rejected":
			out.Note = c.T("The server sets this gate aside: its reason is under \"Rail and dates\".")
		default:
			out.Note = c.T("The gate has no gacha_mst row: it is not on sale.")
		}
	case diag.PointImage:
		out.Label = c.T("Tile image")
		switch {
		case reason == "default":
			out.Note = c.T("The default image of the rotation.")
		case ck.State == diag.CheckUnknown:
			out.Note = c.T("The game files cannot be read here.")
		case reason == "missing":
			out.Note = c.T("\"%s\" is not among the game files.", ck.Facts.Name)
		case !out.OK:
			out.Note = c.T("No tile gives this gate an image.")
		}
	case diag.PointPool:
		out.Label = c.T("Pool at 100%##point")
		if !out.OK {
			out.Note = c.T("No unit can come out: add some.")
		}
	case diag.PointText:
		out.Label = c.T("Rates text up to date")
		switch reason {
		case "stale":
			out.Note = c.T("Players read other rates than those of the pool. Saving the pool rewrites the text.")
		case "none":
			out.Note = c.T("Players read no rates. Saving the pool writes the text.")
		case "handwritten":
			out.Note = c.T("Written by hand: the server cannot compare it, read it again.")
		case "no_rates":
			out.Note = c.T("The rates cannot be computed from this pool.")
		}
	case diag.PointUnits:
		out.Label = c.T("Units known to the players' game")
		if !out.OK {
			var names []string
			for _, u := range ck.Facts.Items[:min(3, len(ck.Facts.Items))] {
				names = append(names, strings.TrimSpace(u.Name+" #"+u.ID))
			}
			if n := len(ck.Facts.Items) - len(names); n > 0 {
				names = append(names, c.T("%d more##units", n))
			}
			out.Note = c.T("To remove: %s", strings.Join(names, ", "))
		}
	default:
		out.Label = c.T("Place on the rail")
		switch reason {
		case "fixed":
			out.Note = c.T("Its own tile, all year round.")
		case "this_week":
			out.Note = c.T("Featured this week.")
		case "next_week":
			out.Note = c.T("Featured next week, from %s.", day(ck.Facts.At))
		case "later":
			out.Note = c.T("Neither this week nor next: featured from %s.", day(ck.Facts.At))
		case "tutorial":
			out.Note = c.T("Shown during the tutorial only.")
		case "never":
			out.Note = c.T("In the rotation, but it comes up in none of the next two years.")
		default:
			out.Note = c.T("On no tile and not in the rotation: players cannot reach it.")
		}
	}
	return out
}

// problems returns the points to fix: those that failed, the place on the rail aside. A gate kept
// off the rail is a choice, with its own tab; it has no tile, so no image is expected either.
func problems(g diag.GateCheck) []diag.Check {
	var out []diag.Check
	placed := !slices.ContainsFunc(g.Checks, func(ck diag.Check) bool {
		return ck.Code == diag.PointRail && ck.Facts.Reason == "nowhere"
	})
	for _, ck := range g.Checks {
		if ck.State != diag.CheckFailed || ck.Code == diag.PointRail || (ck.Code == diag.PointImage && !placed) {
			continue
		}
		out = append(out, ck)
	}
	return out
}

// onShow is what a gate is to the players.
type onShow struct {
	Tab   string // tabShow, tabPlanned, tabOff
	State string // web.StateLive…
	When  string // "until 27 Dec"
	At    int64  // sort key: when it opens
}

// showing says when players see the gate: its place on the rail, a closed window of rules.json, a
// restart it waits for.
func (m *module) showing(c *webadmin.Ctx, g diag.GateCheck, windows map[uint32]int64, now time.Time) onShow {
	rail := diag.Facts{Reason: "nowhere"}
	for _, ck := range g.Checks {
		if ck.Code == diag.PointRail {
			rail = ck.Facts
		}
	}
	day := func(unix int64) any { return i18n.DayMonth(web.InZone(unix)) }
	last := int64(rail.Until) - 1 // the last day of the week, not the Monday it ends on
	var out onShow
	switch rail.Reason {
	case "fixed":
		out = onShow{Tab: tabShow, State: web.StateLive, When: c.T("all year round")}
	case "this_week":
		out = onShow{Tab: tabShow, State: web.StateLive, When: c.T("until %s##day", day(last)), At: int64(rail.At)}
		if int64(rail.Until)-now.Unix() < int64(endingSoon/time.Second) {
			out.State = web.StateEnding
		}
	case "next_week", "later":
		return onShow{tabPlanned, web.StateScheduled, c.T("from %s to %s##days", day(int64(rail.At)), day(last)), int64(rail.At)}
	case "tutorial":
		return onShow{Tab: tabOff, State: web.StateDraft, When: c.T("during the tutorial only")}
	default:
		return onShow{Tab: tabOff, State: web.StateDraft, When: c.T("no date")}
	}
	if !m.cfg.InService(uint32(g.ID)) {
		return onShow{Tab: tabPlanned, State: web.StateScheduled, When: c.T("after the next server restart"), At: now.Unix()}
	}
	if next, closed := windows[uint32(g.ID)]; closed {
		if next == 0 {
			return onShow{Tab: tabOff, State: web.StateEnded, When: c.T("closed by a rule")}
		}
		return onShow{tabPlanned, web.StateScheduled, c.T("opens on %s", dayTime(c.Lang, next)), next}
	}
	return out
}

// closedWindows returns the gates a window of rules.json keeps closed, and when it opens (0: never
// again).
func (m *module) closedWindows(now time.Time) map[uint32]int64 {
	out := map[uint32]int64{}
	for _, w := range m.catalog().At(now).Windows {
		for _, g := range w.Gates {
			if !w.Open {
				out[uint32(g)] = max(out[uint32(g)], w.Next)
			}
		}
	}
	return out
}

// gateBand fills the header band of a gate's page: when players see it, its price, the guide's
// line; and the checklist of the page.
func (m *module) gateBand(r *http.Request, c *webadmin.Ctx, p *web.Page, v *gateView) {
	id, _ := parseUint(v.D.ID)
	if m.cfg.Diag == nil {
		return
	}
	now := m.now()
	g, err := m.cfg.Diag.GateCheck(r.Context(), int32(id), now)
	if err != nil {
		m.log.Warn("gates: checklist unavailable", "gate", id, "error", err)
		return
	}
	at := m.places()
	for _, ck := range g.Checks {
		v.Checks = append(v.Checks, checkView(c, id, at, ck))
	}
	show := m.showing(c, g, m.closedWindows(now), now)
	switch {
	case show.State == web.StateLive || show.State == web.StateEnding:
		p.Lead = c.T("On show %s. Price: %s.", show.When, v.Seen)
	case show.Tab == tabPlanned:
		p.Lead = c.T("Planned: %s. Price: %s.", show.When, v.Seen)
	default:
		p.Lead = c.T("Off the rail: players do not see it. Price: %s.", v.Seen)
	}
	bad := problems(g)
	switch {
	case v.Pool != nil && v.Pool.Sent && !v.Pool.TotalOK:
		webadmin.Guide(p, c.T("The shares must make one hundred percent. I kept everything you typed: place the difference, then save."), web.MoodWorried)
	case len(bad) > 0:
		webadmin.Guide(p, c.T("One thing first: %s. The checklist takes you to it.", missing(c, bad[0])), web.MoodWorried)
	case show.State == web.StateLive || show.State == web.StateEnding:
		webadmin.Guide(p, c.T("Players are summoning here right now. What you save reaches them after a server restart."), web.MoodNeutral)
	case g.Ready:
		webadmin.Guide(p, c.T("Everything is ready. Draw ten times to see what a player gets."), web.MoodHappy)
	default:
		webadmin.Guide(p, c.T("A featured unit at ×3 comes out three times as often as an ordinary unit of the same rarity."), web.MoodNeutral)
	}
}
