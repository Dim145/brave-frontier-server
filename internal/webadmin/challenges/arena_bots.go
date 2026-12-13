package challenges

// Generated Arena bots (Go extension X27, server/arena_bots.json: docs/intended-deviations.md,
// docs/web/challenges.md). Without the file the Arena keeps the two npc_mst bots, like the C++
// server; the "Bots" panel of the Arena page writes the file through the overlay (dry-run
// validation by the server's reader, version, audit). The server reads it again at the next
// Arena search, without a restart.

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/webadmin"
)

const arenaPath = "/challenges/arena"

// arenaBotsForm is the form as entered (texts) or as read from the file.
type arenaBotsForm struct {
	Enabled, Share, Level, Stats, RarityMin, RarityMax, Style, Elements, Names string
}

func arenaBotsFormOf(b forge.ArenaBots) arenaBotsForm {
	on := "0"
	if b.Enabled {
		on = "1"
	}
	n := func(v int32) string { return strconv.Itoa(int(v)) }
	return arenaBotsForm{Enabled: on, Share: n(b.SharePct), Level: n(b.LevelPct), Stats: n(b.StatsPct),
		RarityMin: n(b.RarityMin), RarityMax: n(b.RarityMax), Style: b.Style, Elements: b.Elements,
		Names: strings.Join(b.Names, "\n")}
}

// arenaBotsView is the "Bots" panel of the Arena page.
type arenaBotsView struct {
	Enabled  bool // the overlay is in service
	CanWrite bool
	// InForce: generated bots are in service right now (the server took an enabled file).
	InForce bool
	Present bool
	// FileError: the file is there but its reader rejects it (or it does not read).
	FileError string
	Base      string
	Form      arenaBotsForm
	Rarities  []option
	Styles    []option
	Elements  []option
	Files     []fileView
	Errors    errList
	Report    *overlay.Report
}

func (m *module) arenaBotsView(r *http.Request, c *webadmin.Ctx) (arenaBotsView, error) {
	s := m.overlay()
	v := arenaBotsView{Enabled: s != nil, CanWrite: s != nil && c.Account.Can(adminauth.PermContentWrite)}
	_, v.InForce = forge.GetArenaBots()
	for rarity := 1; rarity <= 8; rarity++ {
		label := c.T("%d★", rarity)
		if rarity == 8 {
			label = c.T("Omni (8)")
		}
		v.Rarities = append(v.Rarities, option{strconv.Itoa(rarity), label})
	}
	v.Styles = []option{{forge.ArenaBotStyleBalanced, c.T("Balanced: any unit of the pool")},
		{forge.ArenaBotStyleOffensive, c.T("Offensive: the strongest attackers (best third by ATK)")},
		{forge.ArenaBotStyleDefensive, c.T("Defensive: the sturdiest units (best third by HP + DEF)")}}
	v.Elements = []option{{forge.ArenaBotElementsMixed, c.T("Mixed elements")},
		{forge.ArenaBotElementsMono, c.T("One element per squad, drawn at random")},
		{forge.ArenaBotElementsCounter, c.T("The element strong against the player's leader")}}
	if s == nil {
		v.Form = arenaBotsFormOf(forge.DefaultArenaBots())
		return v, nil
	}
	st, err := s.ArenaBots()
	if err != nil {
		return v, err
	}
	v.Present, v.Base, v.FileError, v.Form = st.Present, st.SHA, st.Error, arenaBotsFormOf(st.Bots)
	v.Files, _ = m.fileViews(r, s, overlay.PathArenaBots)
	return v, nil
}

// parse reads the form; errs says what is wrong, field by field.
func (f arenaBotsForm) parse(c *webadmin.Ctx) (forge.ArenaBots, errList) {
	b := forge.DefaultArenaBots()
	var errs errList
	b.Enabled = f.Enabled == "1"
	whole := func(field, text string, lo, hi int64, into *int32, msg string) {
		n, ok := wholeNumber(strings.TrimSpace(text))
		if !ok || n < lo || n > hi {
			errs.add(field, msg)
			return
		}
		*into = int32(n)
	}
	whole("bots-share", f.Share, 0, 100, &b.SharePct, c.T("A whole number from 0 to 100."))
	whole("bots-level", f.Level, 10, 200, &b.LevelPct, c.T("A whole number from 10 to 200."))
	whole("bots-stats", f.Stats, 50, 300, &b.StatsPct, c.T("A whole number from 50 to 300."))
	whole("bots-rarity-min", f.RarityMin, 1, 8, &b.RarityMin, c.T("Pick a rarity from the list."))
	whole("bots-rarity-max", f.RarityMax, 1, 8, &b.RarityMax, c.T("Pick a rarity from the list."))
	if errs.For("bots-rarity-min") == "" && errs.For("bots-rarity-max") == "" && b.RarityMin > b.RarityMax {
		errs.add("bots-rarity-max", c.T("The highest rarity cannot be below the lowest one."))
	}
	switch f.Style {
	case forge.ArenaBotStyleBalanced, forge.ArenaBotStyleOffensive, forge.ArenaBotStyleDefensive:
		b.Style = f.Style
	default:
		errs.add("bots-style", c.T("Pick a style from the list."))
	}
	switch f.Elements {
	case forge.ArenaBotElementsMixed, forge.ArenaBotElementsMono, forge.ArenaBotElementsCounter:
		b.Elements = f.Elements
	default:
		errs.add("bots-elements", c.T("Pick an element mode from the list."))
	}
	var names []string
	for _, line := range strings.Split(strings.ReplaceAll(f.Names, "\r\n", "\n"), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if forge.ArenaBotNameProblem(line) != "" {
			errs.add("bots-names", c.T("\"%s\": a name has 1 to %d characters, without control characters.", line, forge.ArenaBotNameRunes))
			break
		}
		names = append(names, line)
	}
	if len(names) > forge.ArenaBotNamesMax {
		errs.add("bots-names", c.T("%d names: %d at most.", len(names), forge.ArenaBotNamesMax))
	}
	b.Names = names
	return b, errs
}

func (m *module) saveArenaBots(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.overlay()
	if s == nil {
		m.message(w, r, c, sectionChallenges, http.StatusConflict, messageView{Icon: "layers", Title: c.T("Overlay disabled"),
			Text: c.T("BF_BALANCE_ROOT is empty: the balance overlay is disabled, the admin writes no file. The Arena keeps the npc_mst bots."),
			Href: arenaPath, Link: c.T("Arena")})
		return
	}
	op := r.PostFormValue("op")
	base := r.PostFormValue("base")
	form := arenaBotsForm{Enabled: r.PostFormValue("bots-enabled"), Share: r.PostFormValue("bots-share"),
		Level: r.PostFormValue("bots-level"), Stats: r.PostFormValue("bots-stats"),
		RarityMin: r.PostFormValue("bots-rarity-min"), RarityMax: r.PostFormValue("bots-rarity-max"),
		Style: r.PostFormValue("bots-style"), Elements: r.PostFormValue("bots-elements"), Names: r.PostFormValue("bots-names")}
	var errs errList
	var report *overlay.Report
	render := func(status int, problem string) {
		m.renderArena(w, r, c, status, func(v *arenaBotsView) {
			v.Base, v.Form, v.Errors, v.Report = base, form, errs, report
		}, problem)
	}
	actor := overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
	remove := op == "remove"
	summary := i18n.Encode(tr.M("Arena bots: back to the npc_mst bots"))
	var bots forge.ArenaBots
	if remove {
		if st, _ := s.ArenaBots(); !st.Present {
			render(http.StatusUnprocessableEntity, c.T("No file sets the bots: the Arena already keeps the npc_mst bots."))
			return
		}
	} else {
		bots, errs = form.parse(c)
		if len(errs) > 0 {
			render(http.StatusUnprocessableEntity, "")
			return
		}
		summary = i18n.Encode(tr.M("Arena bots: generated squads"))
		if !bots.Enabled {
			summary = i18n.Encode(tr.M("Arena bots: generated squads disabled"))
		}
	}
	change := s.ArenaBotsChange(bots, remove, base)
	rep, err := s.Validate(r.Context(), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	report = rep
	if rep.Blocked {
		for _, f := range rep.Files {
			if f.Blocking {
				errs = append(errs, fieldErr{Field: "bots-enabled", Msg: f.After.Error})
			}
		}
		render(http.StatusUnprocessableEntity, "")
		return
	}
	if op != "save" && !remove {
		render(http.StatusOK, "")
		return
	}
	results, rep, err := s.Write(r.Context(), actor, overlay.OriginAdmin, summary, []overlay.Change{change})
	if err != nil {
		if rep != nil {
			report = rep
		}
		var conflict *overlay.ConflictError
		var refused *overlay.RefusedError
		switch {
		case errors.As(err, &conflict):
			render(http.StatusConflict, hunterEventConflict(c))
		case errors.As(err, &refused):
			render(http.StatusUnprocessableEntity, dryRunRefused(c))
		default:
			m.fail(w, r, c, sectionChallenges, err)
		}
		return
	}
	code := "bots"
	switch {
	case len(results) == 0:
		code = "unchanged"
	case remove:
		code = "bots-off"
	}
	seeOther(w, r, arenaPath+"?"+url.Values{"done": {code}}.Encode()+"#title-bots")
}
