package webpublic

// Page of a mission (batch 132b, docs/web/public-site.md): /missions/{id}, where it is, what
// it costs and yields, its Vortex day, the units it lets you capture and those its first clear
// gives (catalog.MissionInfo). The captures and rewards of a unit page lead to it. A mission
// the game hides has no page (404).

import (
	"html/template"
	"net/http"
	"strconv"

	"bfserver/internal/catalog"
)

// missionFactView is a figure of the mission sheet: its value and what it counts.
type missionFactView struct {
	Icon  string
	Value string
	Label string
}

type missionView struct {
	Lang     string
	Crumbs   []crumb
	Eyebrow  string
	Title    string
	Place    string
	State    string
	Facts    []missionFactView
	Captures []unitRowView
	Rewards  []unitRowView
}

// missionHref returns the page of a mission.
func (c *pageCtx) missionHref(id int32) string { return c.href("/missions/" + strconv.Itoa(int(id))) }

func (c *pageCtx) mission(id int32) built {
	info, ok := c.w.snap.MissionInfo(id, c.now)
	if !ok {
		return c.errorPage(http.StatusNotFound, "notfound")
	}
	m := info.Mission
	title := c.names().Mission(id, m.Name)
	if title == "" || catalog.PlaceholderName(title) {
		title = "#" + strconv.Itoa(int(id))
	}
	v := missionView{Lang: c.lang, Title: title, Place: c.place(id, info.Place), Eyebrow: c.t("mission.eyebrow", strconv.Itoa(int(id))),
		Crumbs: []crumb{{c.t("nav.home"), c.href("/")}, {c.t("nav.units"), c.href("/units")}, {title, ""}}}
	switch {
	case info.Vortex && info.Keyed:
		v.State = c.t("unit.src.vortex.key")
	case info.Vortex && info.OffDay:
		v.State = c.t("unit.src.vortex.off")
	case info.Vortex:
		v.State = c.t("unit.src.vortex.today")
	}
	for _, f := range []struct {
		icon, key string
		n         int32
	}{{"activity", "mission.sheet.energy", m.Energy}, {"swords", "mission.sheet.battles", m.Battles}, {"arrow-up", "mission.sheet.exp", m.Exp},
		{"gem", "mission.sheet.zel", m.Zel}, {"sparkles", "mission.sheet.karma", m.Karma}} {
		if f.n > 0 {
			v.Facts = append(v.Facts, missionFactView{Icon: f.icon, Value: c.num(f.n), Label: c.t(f.key)})
		}
	}
	for _, u := range info.Captures {
		form, _ := c.w.snap.Unit(u.Unit)
		row := c.unitRow(u.Unit, form.Name, form.Element, percent(c.lang, float64(u.Percent), 0))
		if u.First {
			row.Sub += template.HTML(esc(dot + c.firstCapture(float64(u.After))))
		}
		v.Captures = append(v.Captures, row)
	}
	for _, u := range info.Rewards {
		form, _ := c.w.snap.Unit(u.Unit)
		v.Rewards = append(v.Rewards, c.unitRow(u.Unit, form.Name, form.Element, "×"+c.num(u.Count)))
	}
	desc := title
	if v.Place != "" {
		desc += " · " + v.Place
	}
	p := c.page("units", title, desc, nil)
	p.Data = v
	return built{name: "mission", page: p, status: http.StatusOK}
}
