package workshop

// What a draft still lacks (internal/diag, ContentCheck), written for the page: the code of each
// point, its facts and the refusals behind it, in the language of the request.

import (
	"net/http"
	"strconv"
	"strings"

	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	core "bfserver/internal/workshop"
)

// checkView is the checklist of a draft.
type checkView struct {
	State         string // component c-state
	Checks        []web.Check
	Passed, Total int
	Ready         bool
	Changed       bool
	// Missing names the first points to settle, for a card; MissingHref: where.
	Missing, MissingHref string
	// With are the drafts published with it; Notes, what would not show in the game.
	With  []diag.Ref
	Notes []noteView
	Gates []diag.Ref
}

type noteView struct{ Text, Href, Link string }

// placeOf returns where a point is settled: a step of the journey for a unit, the part of the
// page otherwise.
func placeOf(kind string, id int64, code string) string {
	base := "/workshop/" + strconv.FormatInt(id, 10)
	if kind == "unit" {
		switch code {
		case "content.pictures", "content.picture_fit":
			return base + "/step/images"
		case "content.accepted":
			return base + "/step/check"
		}
		return base + "/step/identity"
	}
	switch code {
	case "content.pictures", "content.picture_fit":
		return base + "#files"
	case "content.battle":
		return base + "#battle"
	case "content.accepted":
		return base + "#step-preview"
	}
	return base + "#step-content"
}

// checkOf writes a checklist in the language of the request.
func checkOf(c *webadmin.Ctx, r diag.ContentCheck) *checkView {
	v := &checkView{State: r.State, Passed: r.Passed, Total: r.Total, Ready: r.Ready, Changed: r.Changed, With: r.With, Gates: r.Gates}
	var missing []string
	for _, p := range r.Checks {
		k := web.Check{OK: p.State == diag.CheckOK, Href: placeOf(r.Kind, r.ID, p.Code)}
		n, total := int(p.Facts.Count), int(p.Facts.Total)
		short := ""
		switch p.Code {
		case "content.fields":
			k.Label, short = c.T("The fields are right"), c.T("fields to correct")
		case "content.id":
			k.Label, short = c.T("Its number, %s, is free", r.Ident), c.T("a number to change")
			if !k.OK {
				k.Label = c.T("Its number, %s, cannot be used", r.Ident)
			}
		case "content.references":
			k.Label, short = c.T("What it names exists in the game"), c.T("something it names does not exist")
		case "content.pictures":
			k.Label = c.T("%d of %d files are there", n, total)
			short = tr.Plural(c.Lang, total-n, "%d file to provide", "%d files to provide", total-n)
		case "content.picture_fit":
			k.Label, short = c.T("The files go together, at the right size"), c.T("files that do not go together")
			switch p.Facts.Reason {
			case "large":
				k.Note = tr.Plural(c.Lang, n, "%d file may be too large for some phones.", "%d files may be too large for some phones.", n)
			case "other_size":
				k.Note = tr.Plural(c.Lang, n, "%d file does not have the size of its model's.", "%d files do not have the size of their model's.", n)
			}
			if p.State == diag.CheckUnknown {
				k.Note, short = c.T("Checked once they are all there."), ""
			}
		case "content.battle":
			k.Label, short = c.T("It has a battle: %d waves, %d enemies", n, total), c.T("no battle")
			if !k.OK {
				k.Label = c.T("It has a battle")
			}
		case "content.accepted":
			k.Label, short = c.T("The server starts with it"), c.T("the server refuses it")
			if k.OK {
				k.Note = c.T("Tried without writing anything.")
			}
			if p.State == diag.CheckUnknown {
				k.Note, short = c.T("Tried once the fields are right."), ""
			}
		default:
			k.Label = p.Text
		}
		if p.State == diag.CheckFailed {
			k.Note = joined(c, p.Details)
		}
		if !k.OK && short != "" {
			if missing = append(missing, short); v.MissingHref == "" {
				v.MissingHref = k.Href
			}
		}
		v.Checks = append(v.Checks, k)
	}
	v.Missing = strings.Join(missing, ", ")
	for _, f := range r.Notes {
		n := noteView{Text: f.Text}
		if f.Action != nil {
			n.Href, n.Link = f.Action.Path, f.Action.Label
		}
		switch f.Code {
		case "content.area_empty":
			n.Text, n.Link = c.T("It holds no dungeon yet: players do not see it."), c.T("Create a dungeon in it")
		case "content.dungeon_empty":
			n.Text, n.Link = c.T("It holds no mission yet: players do not see it."), c.T("Create a mission in it")
		}
		v.Notes = append(v.Notes, n)
	}
	return v
}

// joined writes the refusals of a point, three at most.
func joined(c *webadmin.Ctx, list []i18n.Msg) string {
	var out []string
	for i, m := range list {
		if i == 3 {
			out = append(out, c.T("and %d more##refusals", len(list)-3))
			break
		}
		out = append(out, c.Text(m))
	}
	return strings.Join(out, " · ")
}

// readiness puts the checklist of draft d, judged j, in its page.
func (m *module) readiness(r *http.Request, c *webadmin.Ctx, v *contentView, d *core.Draft, j *core.Judgment) {
	drafts, err := m.svc().List(r.Context())
	if err != nil {
		m.log.Warn("atelier: checklist without the other drafts", "error", err)
	}
	v.Check = checkOf(c, m.cfg.Diag.ContentCheck(r.Context(), d, j, drafts))
}

// guideFor gives the guide of a content's page something to say about it.
func (m *module) guideFor(p *web.Page, c *webadmin.Ctx, v contentView) {
	k := v.Check
	switch {
	case v.New:
		webadmin.Guide(p, c.T("Start from something close to your idea: its values fill the form, you only change what differs."), web.MoodNeutral)
	case k == nil:
	case k.State == diag.ContentFix:
		webadmin.Guide(p, c.T("Something here is refused. The checklist says what, and takes you there."), web.MoodWorried)
	case k.State == diag.ContentLive:
		webadmin.Guide(p, c.T("It is in the game. You can still change it: players see the new version after the next publication and a restart."), web.MoodHappy)
	case k.State == diag.ContentScheduled:
		webadmin.Guide(p, c.T("Published! It comes into the game at the next restart of the server."), web.MoodHappy)
	case k.Ready:
		webadmin.Guide(p, c.T("Everything is there. Read it once more, then publish."), web.MoodHappy)
	default:
		webadmin.Guide(p, c.T("Still missing: %s.", k.Missing), web.MoodNeutral)
	}
}
