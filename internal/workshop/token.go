package workshop

// The "event token" kind (event_token_mst: an id and a name), the simplest, which tests the core
// end to end: id in 9000-9999, name, five files uploaded or copied from a template token,
// published by merge by key into server/mst/event_token_mst.json.
//
// Seen on the emulator (2026-11-16): the client shows the name from the server row (title of the
// event Bazaar), no dictionary is needed; it requests five files under content/mytown_top/:
// event_token_<four-digit id>_icon.png, _item_icon.png, _small_icon.png, and the event Bazaar
// buttons event_exchange_<id>_label1.png (the button) and _label2.png. Without the labels, the
// Bazaar screen stays stuck on a download error (it requests them at "/content" glued to the
// name: deviation E42). Batch AT3 completes it.

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

// Table and columns of the tokens (packets.EventTokenInfo).
const (
	tokenTable   = "event_token_mst.json"
	colTokenID   = "Slkc395l"
	colTokenName = "s35idar9"
)

type tokenKind struct{}

func (tokenKind) Info() KindInfo {
	return KindInfo{ID: "token", Label: tr.N("Event token"), Plural: tr.N("Event tokens"), Icon: "party-popper", Lo: 9000, Hi: 9999,
		Noun: tr.N("event token"), ModelFromWorkshop: true,
		Fields: []Field{
			{Name: "id", Label: tr.N("Id"), Type: FieldID, Hint: tr.N("From 9000 to 9999. The client derives the name of the icons from the id on four digits; a published content keeps its id.")},
			{Name: "template", Label: tr.N("Template token"), Type: FieldPick, Pick: "tokens", Max: 10, Required: true,
				Hint: tr.N("A token of event_token_mst: its row is copied, its five files (icons, Bazaar labels) are copied in one click.")},
			{Name: "name", Label: tr.N("Name"), Type: FieldText, Max: 64, Required: true,
				Hint: tr.N("The name of the server row (event_token_mst), which the client shows (title of the event Bazaar).")},
		},
		Help: tr.N("event_token_mst: a token is given through the Presents box, earned in the dungeons of an event, spent at the Bazaar.")}
}

func (tokenKind) table(env *Env) ([]tokenRow, error) {
	t, err := env.Table(tokenTable, colTokenID)
	if err != nil {
		return nil, err
	}
	out := make([]tokenRow, 0, len(t.Rows))
	for _, r := range t.Rows {
		out = append(out, tokenRow{id: r.Text(colTokenID), name: r.Text(colTokenName)})
	}
	return out, nil
}

type tokenRow struct{ id, name string }

// tokenNumber reads a token id as the client does (StrToInt: "0008" and "8" are the same).
func tokenNumber(id string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64)
	return n, err == nil && n >= 0
}

func (k tokenKind) New(env *Env, model string) (Form, error) {
	rows, err := k.table(env)
	if err != nil {
		return nil, err
	}
	if model == "" {
		// The last game token in the table (the most recent; outside the workshop range, whose
		// icons are not game files).
		info := k.Info()
		for i := len(rows) - 1; i >= 0; i-- {
			if n, ok := tokenNumber(rows[i].id); ok && (n < info.Lo || n > info.Hi) {
				model = rows[i].id
				break
			}
		}
	}
	return Form{"template": model, "name": ""}, nil
}

func (k tokenKind) Check(env *Env, f Form) []FieldError {
	var errs []FieldError
	rows, err := k.table(env)
	if err != nil {
		return []FieldError{{"template", tr.M("event_token_mst cannot be read: %v", err)}}
	}
	model, ok := tokenNumber(f.Get("template"))
	found := false
	for _, r := range rows {
		if n, ok2 := tokenNumber(r.id); ok && ok2 && n == model {
			found = true
		}
	}
	if f.Get("template") != "" && !found {
		errs = append(errs, FieldError{"template", tr.M("The template token %s is not in event_token_mst.", f.Get("template"))})
	}
	for _, c := range f.Get("name") {
		if !unicode.IsPrint(c) {
			errs = append(errs, FieldError{"name", tr.N("The name cannot contain a control character.")})
			break
		}
	}
	return errs
}

// tokenFiles lists the five files of a token, under content/ (dimensions of the game's ones).
var tokenFiles = []struct {
	name    string
	label   i18n.Msg
	pattern string
}{
	{"icon", tr.N("Bazaar icon (45 × 62)"), "mytown_top/event_token_%04d_icon.png"},
	{"item_icon", tr.N("Item icon (98 × 98)"), "mytown_top/event_token_%04d_item_icon.png"},
	{"small_icon", tr.N("Small icon (31 × 40)"), "mytown_top/event_token_%04d_small_icon.png"},
	{"label1", tr.N("Event Bazaar button (260 × 156)"), "mytown_top/event_exchange_%04d_label1.png"},
	{"label2", tr.N("Second Bazaar label (260 × 156)"), "mytown_top/event_exchange_%04d_label2.png"},
}

func (tokenKind) Slots(_ *Env, f Form) []Slot {
	id, _ := strconv.ParseInt(f.Get("id"), 10, 64)
	model, hasModel := tokenNumber(f.Get("template"))
	var out []Slot
	for _, s := range tokenFiles {
		sl := Slot{Name: s.name, Label: s.label, Path: fmt.Sprintf(s.pattern, id), Type: SlotPNG, Required: true}
		if hasModel {
			sl.Model = fmt.Sprintf(s.pattern, model)
		}
		out = append(out, sl)
	}
	return out
}

func (k tokenKind) Contribute(env *Env, f Form, b *Build) error {
	t, err := env.Table(tokenTable, colTokenID)
	if err != nil {
		return err
	}
	model, _ := tokenNumber(f.Get("template"))
	var row overlay.Row
	for _, r := range t.Rows {
		if n, ok := tokenNumber(r.Text(colTokenID)); ok && n == model {
			row = r.Clone()
		}
	}
	if row == nil {
		return tr.Errorf("the template token %s is not in event_token_mst", f.Get("template"))
	}
	out := row
	if err := out.Set(colTokenID, f.Get("id")); err != nil {
		return err
	}
	if err := out.Set(colTokenName, f.Get("name")); err != nil {
		return err
	}
	b.UpsertRow(tokenTable, colTokenID, out)
	return nil
}

func (k tokenKind) Used(env *Env) (map[int64]bool, error) {
	rows, err := k.table(env)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for _, r := range rows {
		if n, ok := tokenNumber(r.id); ok {
			out[n] = true
		}
	}
	return out, nil
}
