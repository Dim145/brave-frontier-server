package mcpadmin

// The Vortex calendar (batch V5, the tool of the admin's "Vortex calendar" page): when the
// windows and rotations of rules.json open each Vortex dungeon and summon gate they reach,
// over a period, and the next periods of each rotation (forge.RulesSnapshot.Plan).

import (
	"context"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/mcpkeys"
)

type vortexCalendarInput struct {
	From    string `json:"from,omitempty" jsonschema:"first day (server time, YYYY-MM-DD); empty: the Monday of this week"`
	Days    int    `json:"days,omitempty" jsonschema:"days covered (1 to 371, default 91)"`
	Periods int    `json:"periods,omitempty" jsonschema:"periods listed for each rotation, from the current one (1 to 26, default 8)"`
}

type vortexStretch struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type vortexCalendarRow struct {
	Kind         string          `json:"kind"` // dungeon or gate
	ID           int32           `json:"id"`
	Name         string          `json:"name,omitempty"`
	Area         int32           `json:"area,omitempty"`
	AreaName     string          `json:"area_name,omitempty"`
	Category     int32           `json:"category,omitempty"`
	CategoryName string          `json:"category_name,omitempty"`
	Rules        []string        `json:"rules"`
	Kinds        []string        `json:"kinds"`
	Featured     bool            `json:"featured,omitempty"`
	OpenNow      bool            `json:"open_now"`
	Open         []vortexStretch `json:"open"`
}

type vortexRotationPeriod struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Items []string `json:"items"`
}

type vortexRotation struct {
	ID      string                 `json:"id"`
	Every   string                 `json:"every"`
	Slots   int32                  `json:"slots"`
	Pool    []string               `json:"pool"`
	Periods []vortexRotationPeriod `json:"periods"`
}

const vortexTimeLayout = "2006-01-02 15:04"

func (h *Handler) vortexTools() []tool {
	return []tool{
		add(h, spec{Name: "vortex_calendar", Title: "Vortex calendar", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "When the windows and rotations of server/rules.json open each Vortex dungeon and summon gate they reach (a dungeon also through its area, " +
				"and during the week its event is featured), as open stretches in server time over a period, and the next periods of each rotation " +
				"with the items of its pool open in each, like the Vortex calendar page. Conditions on cleared quests and windows on a single quest are left out. " +
				"To change them: missions_rules, then overlay_write on server/rules.json."},
			func(ctx context.Context, c *call, in vortexCalendarInput) (any, error) {
				zone := gme.LocalZone()
				now := h.now().In(zone)
				start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, zone)
				start = start.AddDate(0, 0, -((int(start.Weekday()) + 6) % 7))
				if in.From != "" {
					d, err := time.ParseInLocation("2006-01-02", in.From, zone)
					if err != nil {
						return nil, refusal{"unreadable date: YYYY-MM-DD (server time)"}
					}
					start = d
				}
				days, periods := in.Days, in.Periods
				if days == 0 {
					days = 91
				}
				if periods == 0 {
					periods = 8
				}
				if days < 1 || days > 371 || periods < 1 || periods > 26 {
					return nil, refusal{"days: 1 to 371; periods: 1 to 26"}
				}
				end := start.AddDate(0, 0, days)
				rules := forge.Rules()
				if h.cfg.Rules != nil {
					rules = h.cfg.Rules()
				}
				var cat *catalog.Snapshot
				if h.cfg.Catalog != nil {
					cat = h.cfg.Catalog()
				}
				stamp := func(t int64) string { return time.Unix(t, 0).In(zone).Format(vortexTimeLayout) }
				areaName := func(id int32) string {
					if cat == nil || id == 0 {
						return ""
					}
					if a, ok := cat.Area(id); ok {
						return a.Name
					}
					return ""
				}
				rows := []vortexCalendarRow{}
				for _, p := range rules.Plan(start.Unix(), end.Unix()) {
					row := vortexCalendarRow{Kind: "dungeon", ID: p.ID, Area: p.Area, Category: p.Parent, Rules: p.Rules, Kinds: p.Kinds,
						Featured: p.Featured, Open: []vortexStretch{}}
					if p.Gate {
						row.Kind = "gate"
					}
					if cat != nil {
						if p.Gate {
							row.Name = cat.GateTitle(p.ID)
						} else {
							row.Name = cat.DungeonName(p.ID)
						}
					}
					row.AreaName, row.CategoryName = areaName(p.Area), areaName(p.Parent)
					for _, s := range p.Open {
						row.Open = append(row.Open, vortexStretch{stamp(s.From), stamp(s.To)})
						row.OpenNow = row.OpenNow || (now.Unix() >= s.From && now.Unix() < s.To)
					}
					rows = append(rows, row)
				}
				rotations := []vortexRotation{}
				if rules != nil {
					for _, r := range rules.Rotations {
						rot := vortexRotation{ID: r.ID, Every: itoa(int64(r.Every)) + string(r.Unit), Slots: r.Slots, Periods: []vortexRotationPeriod{}}
						for i, item := range r.Pool {
							name := item.Label
							if name == "" {
								name = "#" + itoa(int64(i+1))
							}
							rot.Pool = append(rot.Pool, name)
						}
						for _, p := range rules.RotationPeriods(r.ID, now.Unix(), periods) {
							rp := vortexRotationPeriod{From: stamp(p.From), To: stamp(p.To), Items: []string{}}
							for _, i := range p.Items {
								rp.Items = append(rp.Items, rot.Pool[i])
							}
							rot.Periods = append(rot.Periods, rp)
						}
						rotations = append(rotations, rot)
					}
				}
				return map[string]any{"zone": zone.String(), "from": stamp(start.Unix()), "to": stamp(end.Unix()), "now": stamp(now.Unix()),
					"rows": rows, "rotations": rotations}, nil
			}),
	}
}
