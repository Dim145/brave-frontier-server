package workshop

// The "alternate artwork" kind (lot AA5, docs/web/workshop.md § "AA5"): an alternate artwork for
// a unit of the game that has none. Its id is the unit's; it publishes the three "_2" images
// (four for a unit with a "_100" thumbnail) and, through the workshop file of X17, the unit's
// server row with its five "Ext" frames set, which extension X38 also republishes to the client
// (the client's own row, those columns added, in place). The Merit Shop offer and the deletion
// are those of the workshop unit (altart.go).

import (
	"strconv"
	"strings"

	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

// altArtKindID is the id of the kind.
const altArtKindID = "altart"

// altArtHi is the highest unit id the kind accepts: below the workshop units (910000), and on six
// digits (the offer id, altOfferBase).
const altArtHi = unitLo - 1

// altArtKind is the kind.
type altArtKind struct{}

func (altArtKind) Info() KindInfo {
	fields := []Field{
		{Name: "id", Label: tr.N("Id"), Type: FieldID,
			Hint: tr.N("The game unit's id: it follows the unit chosen below. The files and the Merit Shop offer are named after it. A published content keeps its id.")},
		{Name: "template", Label: tr.N("Game unit"), Type: FieldPick, Pick: "units", Max: 10, Required: true,
			Hint: tr.N("A unit of the game that the client knows and that has no alternate artwork: no \"Ext\" frame in its row, no \"_2\" file. The game's alternate artworks are mostly on final forms; a purchase unlocks one unit, not its evolution line.")},
		{Name: "name", Label: tr.N("Name"), Type: FieldText, Max: 64, ReadOnly: true,
			Hint: tr.N("The unit's, from unit_mst (the offer is named \"Alternate Art: <name>\").")},
	}
	fields = append(fields, altFields(tr.N("Always \"An alternate artwork\": it is what this content adds. Once published, it is withdrawn only through \"Withdraw the alternate artwork\"; a draft never published is simply deleted."))...)
	sec := altSection(tr.N("Upload the alternate artwork in the files: its five frames (computed from the unit's own, editable) and the square of its portrait and thumbnail follow. Published with the unit's row (its five \"Ext\" columns, X38); once published, it is withdrawn only through \"Withdraw the alternate artwork\"."))
	sec.Title = tr.N("Alternate artwork")
	return KindInfo{ID: altArtKindID, Label: tr.N("Alternate artwork"), Plural: tr.N("Alternate artworks"), Noun: tr.N("alternate artwork"), Icon: "palette",
		Lo: 1, Hi: altArtHi, ModelField: "template", Feminine: true, Fields: fields, Sections: []Section{sec},
		Help: tr.N("An alternate artwork for a unit of the game that has none: three images named after the unit with \"_2\" (four when it has a \"_100\" thumbnail) under content/unit/img/, and its five \"Ext\" frames, published by X38 (the unit's row on the server, and the client's own row with those columns, in place: each player downloads that part of the unit table again). A player who unlocks it (Merit Shop, gift, admin) switches the unit's look in the game (\"Switch Display\"); the battle sprite stays the same."),
	}
}

// gameRow returns the server's unit_mst row of game unit id, as the game gives it (nil: none).
// Extension X38's own row is not in it: the tables of the next startup do not read the X17 files.
func (altArtKind) gameRow(env *Env, id string) overlay.Row {
	if id == "" {
		return nil
	}
	t, err := env.unitTable(unitTable)
	if err != nil {
		return nil
	}
	r, _ := t.row(id)
	return r
}

// gameFrames returns the ordinary frames of row (column -> value; empty without a row).
func gameFrames(row overlay.Row) map[string]string {
	out := map[string]string{}
	for _, fr := range frameFields {
		if row != nil {
			out[fr.col] = row.Text(fr.col)
		}
	}
	return out
}

// unitProblem says why game unit id cannot take an alternate artwork of the workshop (zero Msg:
// it can).
func (k altArtKind) unitProblem(env *Env, id string) i18n.Msg {
	t, err := env.unitTable(unitTable)
	if err != nil {
		return tr.M("The game tables cannot be read: %v", err)
	}
	row, ok := t.row(id)
	switch {
	case !ok:
		return tr.M("Unit %s is not in the server's unit_mst.", id)
	case t.batch[id]:
		return tr.M("Unit %s comes from an imported batch (server/client_units.json): an alternate artwork would go with its batch.", id)
	}
	if _, mine := env.workshopUnits()[id]; mine {
		return tr.M("Unit %s is a workshop unit: its alternate artwork is part of its own form.", id)
	}
	if keys := env.clientTableKeys(unitTable); keys != nil && !keys[id] {
		return tr.M("The client does not know unit %s (its unit table): X38 only completes a row the client has.", id)
	}
	if _, has := row[colExtDetail]; !has {
		return tr.M("The server's unit_mst has no alternate frame columns (%s): an alternate artwork cannot be published.", colExtDetail)
	}
	for _, fr := range altFrameFields {
		if strings.TrimSpace(row.Text(fr.col)) != "" {
			return tr.M("Unit %s already has an alternate artwork of the game (its %s frame): it is never replaced.", id, fr.col)
		}
	}
	for _, name := range []string{"unit_ills_full_", "unit_ills_battle_", "unit_ills_thum_"} {
		if rel := "unit/img/" + name + id + "_2.png"; env.GameFile(rel) {
			return tr.M("The game already has %s: unit %s has an alternate artwork of its own.", rel, id)
		}
	}
	return i18n.Msg{}
}

// with100 reports whether unit id has a "_100" thumbnail (its alternate artwork then needs one).
func with100(env *Env, id string) bool {
	return id != "" && env.GameFile("unit/img/unit_ills_thum_"+id+"_100.png")
}

// New: the first unit of the table that can take one, when model is "" (or one another draft
// does not take); the alternate artwork on, its frames those of the unit.
func (k altArtKind) New(env *Env, model string) (Form, error) {
	t, err := env.unitTable(unitTable)
	if err != nil {
		return nil, err
	}
	if model == "" {
		taken := map[string]bool{}
		if drafts, err := env.drafts(); err == nil {
			for _, d := range drafts {
				if d.Kind == altArtKindID {
					taken[d.Ident] = true
				}
			}
		}
		for _, r := range t.rows {
			id := r.Text(colUnitID)
			if n, err := strconv.ParseInt(id, 10, 64); err != nil || n < 1 || n > altArtHi || taken[id] {
				continue
			}
			if k.unitProblem(env, id).IsZero() {
				model = id
				break
			}
		}
	}
	f := Form{"template": model, "id": model}
	k.PrepareForm(env, f, nil)
	if f.Get("alt_offer_price") == "" {
		f["alt_offer_price"] = "5000" // the game's price for a 7★ form (docs/web/workshop.md § "AA3")
	}
	delete(f, "id") // the workshop suggests it (SuggestID)
	return f, nil
}

// SuggestID: the id is the chosen unit's.
func (altArtKind) SuggestID(_ *Env, f Form, _ func(int64) bool) (int64, bool) {
	n, err := strconv.ParseInt(f.Get("template"), 10, 64)
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

// PrepareForm: the id and the unit are one (either sent: the other follows); the name is the
// unit's; the alternate fields completed (on by default, the frames those of the unit).
func (k altArtKind) PrepareForm(env *Env, f, prev Form) {
	switch {
	case f.Get("template") == "" && f.Get("id") != "":
		f["template"] = f.Get("id")
	case f.Get("id") == "" && f.Get("template") != "":
		f["id"] = f.Get("template")
	}
	row := k.gameRow(env, f.Get("template"))
	if row != nil {
		f["name"] = row.Text(colUnitName)
	}
	altPrepare(f, prev, true, gameFrames(row))
}

// Check: a game unit that can take one (unitProblem), the alternate artwork on (or deleted),
// the alternate fields.
func (k altArtKind) Check(env *Env, f Form) []FieldError {
	var errs []FieldError
	id := f.Get("id")
	if f.Get("template") != id {
		errs = append(errs, FieldError{"template", tr.M("The game unit is the content's id (%s): choose it here, the id follows.", id)})
	} else if why := k.unitProblem(env, id); !why.IsZero() {
		errs = append(errs, FieldError{"template", why})
	}
	if !altIsOn(f) && f.Get("alt_withdraw") != altWithdrawDelete {
		errs = append(errs, FieldError{"alt_art", tr.N("This content is an alternate artwork: keep \"An alternate artwork\". Once published, it goes only through \"Withdraw the alternate artwork\"; a draft never published is simply deleted.")})
	}
	return append(errs, altCheck(f)...)
}

// CheckChange: the rules of a published alternate artwork (altCheckChange).
func (altArtKind) CheckChange(_ *Env, f, published Form) []FieldError {
	return altCheckChange(f, published)
}

// Slots: the files of the alternate artwork (none once it is deleted).
func (altArtKind) Slots(env *Env, f Form) []Slot {
	id := f.Get("id")
	if n, err := strconv.ParseInt(id, 10, 64); err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
		return nil
	}
	return altSlots(id, f, with100(env, id))
}

// FormForFile: the alternate artwork's frames computed from the unit's own (altFormForFile).
func (k altArtKind) FormForFile(env *Env, f Form, slot Slot, data []byte) Form {
	return altFormForFile(f, slot, data, gameFrames(k.gameRow(env, f.Get("id"))))
}

// GenerateFiles: the alternate portrait and thumbnails taken from the alternate artwork, with the
// frames of the unit's element.
func (k altArtKind) GenerateFiles(env *Env, f Form, data func(string) ([]byte, bool)) map[string][]byte {
	id := f.Get("id")
	row := k.gameRow(env, id)
	if row == nil {
		return nil
	}
	el := row.Text(colUnitElement)
	return altGenerate(f, data, env.s.elementFrameOf(env, el, ""), env.s.elementFrameOf(env, el, "_100"), with100(env, id))
}

// Contribute: the unit's game row with its alternate frames (workshop file of X17, extension X38;
// nothing once deleted: the server's row and the client's go back to the game's), and the Merit
// Shop offer.
func (k altArtKind) Contribute(env *Env, f Form, b *Build) error {
	id := f.Get("id")
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return tr.Errorf("invalid id %q", id)
	}
	row := k.gameRow(env, id)
	if row == nil {
		return tr.Errorf("unit %s is not in the server's unit_mst", id)
	}
	if altIsOn(f) {
		out := textRow(row, nil)
		setAltColumns(out, f)
		raw, err := encodeRow(out)
		if err != nil {
			return err
		}
		b.ClientRows(unitTable, raw)
	}
	return altContributeOffer(env, f, n, row.Text(colUnitName), b)
}

// PlayerChange: deleting the published alternate artwork takes it from its holders.
func (altArtKind) PlayerChange(_ *Env, f, published Form) *PlayerChange {
	return altPlayerChange(f.Get("id"), f, published)
}

// Used: none (the id is a unit of the game on purpose; two contents of the kind never share one:
// the workshop checks it).
func (altArtKind) Used(*Env) (map[int64]bool, error) { return map[int64]bool{}, nil }
