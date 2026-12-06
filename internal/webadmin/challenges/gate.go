package challenges

// Frontier Gate: the gates and their rewards read-only, a player's progress (gates, open
// run) and its reset (re-authentication, audit).

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// presentKinds holds the present types of the game (10: the Frontier Hunter's Hunter Rank,
// never a present).
var presentKinds = map[int64]i18n.Msg{3: tr.N("zel"), 4: tr.N("item"), 5: tr.N("material"), 6: tr.N("unit"), 7: tr.N("sphere"),
	8: tr.N("gems"), 9: tr.N("dungeon key"), 10: tr.N("Hunter Rank"), 11: tr.N("karma"), 12: tr.N("medal"),
	17: tr.N("Summoner SP"), 18: tr.N("Summoner weapon"), 8000: tr.N("summon ticket"), 8001: tr.N("summon ticket (v2)"),
	8002: tr.N("guild tokens"), 8004: tr.N("event token"), 8005: tr.N("selector ticket")}

// presentLabel describes a present in plain text, in the language lang ("1,000 zel", "2 ×
// Potion (item 21000)").
func presentLabel(lang string, cat *catalog.Snapshot, typ int64, target string, count int64) string {
	var kind string
	if k, known := presentKinds[typ]; known {
		kind = k.In(lang)
	} else {
		kind = tr.T(lang, "type %d", typ)
	}
	n := web.Number(lang, count)
	id, err := strconv.ParseInt(strings.TrimSpace(target), 10, 32)
	name := ""
	if err == nil && id > 0 && cat != nil {
		switch typ {
		case 4, 5, 6, 7:
			if t := cat.OfferTarget(int32(typ), int32(id)); !strings.HasPrefix(t.Name.String(), "#") {
				name = t.Name.String()
			}
		case 8004:
			name = cat.TokenName(int32(id))
		}
	}
	switch {
	case typ == 10:
		return tr.T(lang, "Hunter Rank +%s", n)
	case typ == 3 || typ == 8 || typ == 11 || typ == 17 || typ == 8000 || typ == 8002:
		return n + " " + kind
	case name != "":
		return n + " × " + name + " (" + kind + " " + itoa(id) + ")"
	case err == nil && id > 0:
		return n + " × " + kind + " " + itoa(id)
	}
	return n + " × " + kind
}

// gatesPerPage is the number of gates per page (1,452 rewards for 94 gates in the image).
const gatesPerPage = 20

type gateRewardView struct {
	admincore.GateReward
	Label string
}

type gateView struct {
	admincore.GateInfo
	Rewards []gateRewardView
}

type gatesView struct {
	Tabs    []tab
	Gates   []gateView
	Total   int
	Offered int
	Rewards int
	Filter  string
	Open    int64 // the expanded gate (?gate=)
	Stats   admincore.FrontierGateStats
	Pager   pager
}

func (m *module) gates(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	st, err := m.core.FrontierGateStats(r.Context())
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	all := admincore.FrontierGates()
	v := gatesView{Tabs: tabs(sectionChallenges, "/challenges/frontier-gate"), Total: len(all), Stats: st,
		Filter: strings.TrimSpace(r.URL.Query().Get("filter"))}
	v.Open, _ = strconv.ParseInt(r.URL.Query().Get("gate"), 10, 64)
	needle := catalog.Fold(v.Filter)
	var shown []admincore.GateInfo
	for _, g := range all {
		if g.Offered {
			v.Offered++
		}
		v.Rewards += g.PaidRewards()
		if needle == "" || strings.Contains(catalog.Fold(g.Name), needle) || itoa(g.ID) == v.Filter {
			shown = append(shown, g)
		}
	}
	page := pageParam(r)
	if v.Open > 0 && r.URL.Query().Get("page") == "" {
		// The page of the requested gate.
		for i, g := range shown {
			if g.ID == v.Open {
				page = i/gatesPerPage + 1
			}
		}
	}
	var from, to int
	v.Pager, from, to = paginate(len(shown), gatesPerPage, page, func(page int) string {
		q := url.Values{}
		if v.Filter != "" {
			q.Set("filter", v.Filter)
		}
		q.Set("page", strconv.Itoa(page))
		return "/challenges/frontier-gate?" + q.Encode()
	})
	cat := m.catalog()
	for _, g := range shown[from:to] {
		gv := gateView{GateInfo: g}
		for _, rw := range g.Rewards {
			gv.Rewards = append(gv.Rewards, gateRewardView{GateReward: rw, Label: presentLabel(c.Lang, cat, rw.PresentType, rw.TargetID, rw.Count)})
		}
		v.Gates = append(v.Gates, gv)
	}
	p := m.page(r, c, sectionChallenges, "Frontier Gate", web.Crumb{Label: "Frontier Gate"})
	p.Data = v
	m.render(w, r, http.StatusOK, "frontier-gate", p)
}

// ---- A player's Frontier Gate tab -------------------------------------------------------

type gateForm struct {
	Scope, Gate, Reason string
}

func (m *module) loadPlayerGate(r *http.Request, v *playerView) error {
	p, err := m.core.PlayerFrontierGate(r.Context(), v.ID)
	if err != nil {
		return err
	}
	v.Gate = p
	return nil
}

// gateScopes are the values of the form for the scopes of admincore (the same words since
// 2026-12-06; journal rows written before keep "course", "porte", "tout").
var gateScopes = map[string]string{"run": admincore.FrontierResetRun, "gate": admincore.FrontierResetGate,
	"all": admincore.FrontierResetAll}

// resetPlayerGate resets the player's Frontier Gate (the run, one gate, everything).
func (m *module) resetPlayerGate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	var v playerView
	if !m.playerOf(w, r, c, &v) {
		return
	}
	v.GateForm = gateForm{Scope: strings.TrimSpace(r.PostFormValue("scope")), Gate: strings.TrimSpace(r.PostFormValue("gate")),
		Reason: strings.TrimSpace(r.PostFormValue("reason"))}
	req := admincore.FrontierReset{Scope: v.GateForm.Scope, Reason: v.GateForm.Reason}
	if scope, ok := gateScopes[v.GateForm.Scope]; ok {
		req.Scope = scope
	}
	field := "scope-run"
	status, problem := http.StatusUnprocessableEntity, ""
	if req.Scope == admincore.FrontierResetGate {
		gate, err := strconv.ParseInt(v.GateForm.Gate, 10, 32)
		if err != nil || gate <= 0 {
			v.Errors.add("gate", c.T("Choose the gate to reset."))
		}
		req.Gate = gate
	}
	if len(v.Errors) == 0 {
		_, err := m.core.ResetFrontierGate(r.Context(), actorOf(c), v.ID, req)
		if err == nil {
			code := "gate"
			if req.Scope == admincore.FrontierResetRun {
				code = "run"
			}
			seeOther(w, r, playerHref(v.ID, "frontier-gate")+"?done="+code)
			return
		}
		msg := refusal(c, err)
		if msg == "" {
			m.fail(w, r, c, sectionChallenges, err)
			return
		}
		v.Errors.add(field, msg)
		problem = refusedNotice(c)
		if e := admincore.AsError(err); e != nil && e.Status == admincore.StatusConflict {
			status = http.StatusConflict
		}
	}
	m.showPlayer(w, r, c, v, "frontier-gate", status, problem)
}
