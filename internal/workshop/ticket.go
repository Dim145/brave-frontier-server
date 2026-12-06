package workshop

// The "summon ticket" kind (batch AT3): a row of summon_ticket_v2_mst (id, target gate, name,
// icon), copy of a template ticket (tickets per pull included), published by merge by key into
// server/mst/summon_ticket_v2_mst.json, next to what the Gates › Tickets page writes there. The
// icon is a file of content/summon_ticket_v2/: the template's one (or another game file) reused
// as is, or a new name, uploaded or copied from the template's one.
//
// Seen on the emulator (2026-11-16, ticket 9001): given through the Presents box, the client
// shows "3 Atelier Ticket" and claims it; the client has no table of its own for these tickets.
// The screen where it spends one has not been seen (nor for the game's tickets).

import (
	"strconv"
	"strings"
	"unicode"

	"bfserver/internal/overlay"
)

// Ticket table and directory.
const (
	ticketTable = "summon_ticket_v2_mst.json"
	ticketDir   = "summon_ticket_v2/"
	gateTable   = "gacha_mst.json"
	colGateID   = "7Ffmi96v"
)

type ticketKind struct{}

func (ticketKind) Info() KindInfo {
	return KindInfo{ID: "ticket", Label: tr.N("Summon ticket"), Plural: tr.N("Summon tickets"), Icon: "sparkles", Lo: 9000, Hi: 9999,
		Noun: tr.N("summon ticket"), ModelField: "template", ModelFromWorkshop: true,
		Fields: []Field{
			{Name: "id", Label: tr.N("Id"), Type: FieldID, Hint: tr.N("From 9000 to 9999 (game tickets: 0 to 1000). A published content keeps its id.")},
			{Name: "template", Label: tr.N("Template ticket"), Type: FieldPick, Pick: "tickets", Max: 10, Required: true,
				Hint: tr.N("A ticket of summon_ticket_v2_mst: its row is copied (tickets per pull included); its icon is copied under a new name.")},
			{Name: "gate", Label: tr.N("Target gate"), Type: FieldPick, Pick: "gates", Max: 10,
				Hint: tr.N("The gate the ticket pays for; empty: all gates.")},
			{Name: "name", Label: tr.N("Name"), Type: FieldText, Max: 100, Required: true,
				Hint: tr.N("Shown by the client (Presents box: \"3 Atelier Ticket\").")},
			{Name: "icon", Label: tr.N("Icon"), Type: FieldText, Max: maxIconName, Required: true, Images: "summon_ticket_v2", Upload: "ticket_",
				Hint: tr.N("Three ways to provide the icon: keep the template's, choose another one from the game (files of content/summon_ticket_v2/, through the picker or their name) or send a PNG with this form; nothing goes into the game before \"Publish\".")},
		},
		Help: tr.N("summon_ticket_v2_mst: a ticket is given through the Presents box (type 8001) and spent at a gate (or at all of them).")}
}

// ticketNumber reads a ticket id as a number.
func ticketNumber(id string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64)
	return n, err == nil && n >= 0
}

// modelRow returns the row of the template ticket (nil: absent).
func (ticketKind) modelRow(t *overlay.MstTable, model string) overlay.Row {
	m, ok := ticketNumber(model)
	if !ok {
		return nil
	}
	for _, r := range t.Rows {
		if n, ok := ticketNumber(r.Text(overlay.ColTicketID)); ok && n == m {
			return r
		}
	}
	return nil
}

func (k ticketKind) New(env *Env, model string) (Form, error) {
	t, err := env.Table(ticketTable, overlay.ColTicketID)
	if err != nil {
		return nil, err
	}
	info := k.Info()
	if model == "" {
		// The last game ticket whose icon is a game file (outside the workshop's range).
		for i := len(t.Rows) - 1; i >= 0; i-- {
			r := t.Rows[i]
			n, ok := ticketNumber(r.Text(overlay.ColTicketID))
			img := r.Text(overlay.ColTicketImg)
			if ok && (n < info.Lo || n > info.Hi) && img != "" && iconNameProblem(img).IsZero() && env.GameFile(ticketDir+img) {
				model = r.Text(overlay.ColTicketID)
				break
			}
		}
	}
	f := Form{"template": model, "gate": "", "name": "", "icon": ""}
	if row := k.modelRow(t, model); row != nil {
		f["gate"], f["icon"] = row.Text(overlay.ColTicketGate), row.Text(overlay.ColTicketImg)
	}
	return f, nil
}

func (k ticketKind) Check(env *Env, f Form) []FieldError {
	var errs []FieldError
	t, err := env.Table(ticketTable, overlay.ColTicketID)
	if err != nil {
		return []FieldError{{"template", tr.M("summon_ticket_v2_mst cannot be read: %v", err)}}
	}
	if f.Get("template") != "" && k.modelRow(t, f.Get("template")) == nil {
		errs = append(errs, FieldError{"template", tr.M("The template ticket %s is not in summon_ticket_v2_mst.", f.Get("template"))})
	}
	if g := f.Get("gate"); g != "" {
		n, err := strconv.ParseUint(g, 10, 32)
		switch {
		case err != nil || n == 0 || strconv.FormatUint(n, 10) != g:
			errs = append(errs, FieldError{"gate", tr.N("The gate is a numeric id (empty: all gates).")})
		default:
			gates, err := env.Table(gateTable, colGateID)
			if err != nil {
				errs = append(errs, FieldError{"gate", tr.M("gacha_mst cannot be read: %v", err)})
			} else if _, ok := gates.Row(g); !ok {
				errs = append(errs, FieldError{"gate", tr.M("The gate %s is not in gacha_mst.", g)})
			}
		}
	}
	for _, c := range f.Get("name") {
		if !unicode.IsPrint(c) {
			errs = append(errs, FieldError{"name", tr.N("The name cannot contain a control character.")})
			break
		}
	}
	if f.Get("icon") != "" {
		if why := env.iconProblem(ticketDir, f.Get("icon")); !why.IsZero() {
			errs = append(errs, FieldError{"icon", why})
		}
	}
	return errs
}

func (k ticketKind) Slots(env *Env, f Form) []Slot {
	modelIcon := ""
	if t, err := env.Table(ticketTable, overlay.ColTicketID); err == nil {
		if row := k.modelRow(t, f.Get("template")); row != nil {
			modelIcon = row.Text(overlay.ColTicketImg)
		}
	}
	return env.iconSlot(ticketDir, tr.N("Ticket icon"), f.Get("icon"), modelIcon)
}

func (k ticketKind) Contribute(env *Env, f Form, b *Build) error {
	t, err := env.Table(ticketTable, overlay.ColTicketID)
	if err != nil {
		return err
	}
	row := k.modelRow(t, f.Get("template"))
	if row == nil {
		return errNoModel(tr.N("the ticket"), f.Get("template"), "summon_ticket_v2_mst")
	}
	out := row.Clone()
	for _, s := range []struct{ col, value string }{{overlay.ColTicketID, f.Get("id")}, {overlay.ColTicketGate, f.Get("gate")},
		{overlay.ColTicketName, f.Get("name")}, {overlay.ColTicketImg, f.Get("icon")}} {
		if err := out.Set(s.col, s.value); err != nil {
			return err
		}
	}
	b.UpsertRow(ticketTable, overlay.ColTicketID, out)
	return nil
}

func (k ticketKind) Used(env *Env) (map[int64]bool, error) {
	t, err := env.Table(ticketTable, overlay.ColTicketID)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for _, r := range t.Rows {
		if n, ok := ticketNumber(r.Text(overlay.ColTicketID)); ok {
			out[n] = true
		}
	}
	return out, nil
}
