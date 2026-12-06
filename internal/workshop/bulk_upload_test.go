package workshop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// unitSent returns the eight files of a game unit (fixture: those of 20011), under their game
// names, the artwork replaced by another figure (its frames are recomputed).
func unitSent(t *testing.T, f *fixture) []SentFile {
	t.Helper()
	read := func(rel string) []byte {
		b, err := os.ReadFile(filepath.Join(f.game, "content", filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	return []SentFile{
		{Name: "unit_anime_20011.png", Data: read("unit/img/unit_anime_20011.png")},
		{Name: "UNIT_CGG_20011.CSV", Data: read("unit/cgg/unit_cgg_20011.csv")},
		{Name: "unit_idle_cgs_20011.csv", Data: read("unit/cgs/unit_idle_cgs_20011.csv")},
		{Name: "unit_move_cgs_20011.csv", Data: read("unit/cgs/unit_move_cgs_20011.csv")},
		{Name: "unit_atk_cgs_20011.csv", Data: read("unit/cgs/unit_atk_cgs_20011.csv")},
		{Name: "unit_ills_full_20011.png", Data: figurePNG(t, 512, 512, 100, 50, 300, 500)},
		{Name: "unit_ills_battle_20011.png", Data: read("unit/img/unit_ills_battle_20011.png")},
		{Name: "unit_ills_thum_20011.png", Data: read("unit/img/unit_ills_thum_20011.png")},
	}
}

// filesReady reports whether the files of d are all there and compose (the overlay validation,
// which the fixture cannot do without the client tables, set aside).
func filesReady(t *testing.T, f *fixture, d *Draft) bool {
	t.Helper()
	j, err := f.s.Judge(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range j.Files {
		if !st.Ready() {
			return false
		}
	}
	return len(j.Errors) == 0 && len(j.FileProblems) == 0
}

// uploadCount returns the number of pending uploaded files.
func (f *fixture) uploadCount() int {
	f.t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.root, filepath.FromSlash(UploadDir)))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return len(entries)
}

// TestSlotPattern (batch UN1) checks that a file is recognised by its name, the id replaced by any
// number, ignoring case; neither another name, nor a name two slots would take.
func TestSlotPattern(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	slots := (unitKind{}).Slots(f.s.env(ctx), form)
	id := form.Get("id")
	if p := SlotPattern(slots[0], id); p != `^unit_anime_\d+\.png$` {
		t.Fatalf("sprite sheet pattern: %s", p)
	}
	for name, want := range map[string]string{
		"unit_anime_10011.png": "anime", "unit_anime_" + id + ".png": "anime", "Unit_CGG_1.CSV": "cgg", "unit_idle_cgs_77.csv": "cgs-idle",
		"unit_move_cgs_77.csv": "cgs-move", "unit_atk_cgs_77.csv": "cgs-atk", "unit_ills_full_5.png": "ills-full", "unit_ills_battle_5.png": "ills-battle",
		"unit_ills_thum_5.PNG": "ills-thum", "unit_anime_10011 (1).png": "", "unit_anime_.png": "", "unit_anime_10011.png.png": "",
		"unit_skill_cgs_1.csv": "", "sheet.png": "", "unit_ills_full_5.jpg": "",
	} {
		if got := MatchSlot(slots, id, name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	twice := []Slot{{Name: "a", Path: "x/a_1.png"}, {Name: "b", Path: "y/a_1.png"}}
	if got := MatchSlot(twice, "1", "a_2.png"); got != "" {
		t.Fatalf("two slots for one name: %q", got)
	}
	if SlotPattern(Slot{}, "1") != "" {
		t.Fatal("slot without a path")
	}
}

// TestCreateWithSentFiles (batch UN1) checks a new unit and its eight files in one write,
// recognised by their name and renamed to the id, frames recomputed; a role chosen in the page;
// copying the missing files from the template; the rejections, which save nothing.
func TestCreateWithSentFiles(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	form["name"] = "Atelier Envoi"
	id := form.Get("id")

	// The rejections: nothing is saved, nothing enters the upload store.
	bad := func(label string, sent Sent, want ...string) {
		t.Helper()
		_, err := f.s.CreateWith(ctx, f.actor, "unit", form, sent)
		msg := fieldErrors(err)
		for _, w := range want {
			if !strings.Contains(msg, w) {
				t.Fatalf("%s: %q (want %q)", label, msg, w)
			}
		}
		if n := f.count("SELECT COUNT(*) AS n FROM admin_workshop_drafts;"); n != 0 {
			t.Fatalf("%s: %d draft(s) saved", label, n)
		}
		if n := f.count("SELECT COUNT(*) AS n FROM admin_workshop_files;"); n != 0 || f.uploadCount() != 0 {
			t.Fatalf("%s: %d file(s), %d in the depot", label, n, f.uploadCount())
		}
	}
	all := unitSent(t, f)
	bad("unknown name", Sent{Files: append(all[:1:1], SentFile{Name: "sheet.png", Data: all[0].Data})},
		"files: \"sheet.png\": name not recognised", "unit_anime_"+id+".png")
	bad("two sprite sheets", Sent{Files: []SentFile{all[0], {Name: "autre.png", Slot: "anime", Data: pngOf(t, 64, 64, 9)}}},
		"Two files for \"Sprite sheet\": \"unit_anime_20011.png\" and \"autre.png\"")
	bad("unreadable PNG", Sent{Files: []SentFile{{Name: "unit_anime_1.png", Data: []byte("GIF89a")}}},
		"\"unit_anime_1.png\" (Sprite sheet): This is not a PNG image")
	bad("unreadable CGG", Sent{Files: []SentFile{{Name: "unit_cgg_1.csv", Data: []byte("a,b,c")}}}, "(Frame layout (CGG)): The CGG animation cannot be read")
	bad("unreadable CGS", Sent{Files: []SentFile{{Name: "unit_idle_cgs_1.csv", Data: []byte("1,2,3")}}}, "The CGS sequence cannot be read")
	bad("unknown role", Sent{Files: []SentFile{{Name: "x.png", Slot: "skill", Field: SlotFieldPrefix + "skill", Data: all[0].Data}}},
		"file_skill: \"x.png\": this content has no slot \"skill\"")
	bad("empty file", Sent{Files: []SentFile{{Name: "unit_ills_thum_1.png", Data: nil}}}, "The file is empty")
	// An error in a field and in a file: both reported together.
	withErr := form.Clone()
	withErr["cost"] = "0"
	_, err = f.s.CreateWith(ctx, f.actor, "unit", withErr, Sent{Files: []SentFile{{Name: "sheet.png", Data: all[0].Data}}})
	if msg := fieldErrors(err); !strings.Contains(msg, "cost: ") || !strings.Contains(msg, "files: \"sheet.png\"") {
		t.Fatalf("field and file rejected: %q", msg)
	}

	// The eight files, recognised by their name.
	d, err := f.s.CreateWith(ctx, f.actor, "unit", form, Sent{Files: all})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if len(d.Files) != 8 || !filesReady(t, f, d) {
		t.Fatalf("created: %d files, verdict %s (%s)", len(d.Files), d.Verdict, d.VerdictText)
	}
	for _, slot := range []string{"anime", "cgg", "cgs-idle", "cgs-move", "cgs-atk", "ills-full", "ills-battle", "ills-thum"} {
		file, ok := d.File(slot)
		if !ok || file.Source != "upload" || !strings.Contains(file.Path, id) {
			t.Fatalf("%s: %+v", slot, file)
		}
	}
	if file, _ := d.File("cgg"); file.Path != "unit/cgg/unit_cgg_"+id+".csv" {
		t.Fatalf("renamed: %s", file.Path)
	}
	if file, _ := d.File("ills-full"); file.Width != 512 {
		t.Fatalf("artwork: %+v", file)
	}
	if d.Form.Get("frame_sheet") == form.Get("frame_sheet") || d.Form.Get("frame_summon") == form.Get("frame_summon") || d.Revision != 1 {
		t.Fatalf("frames recomputed in the same write: %s, revision %d", d.Form.Get("frame_sheet"), d.Revision)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'workshop.file.upload';"); n != 8 {
		t.Fatalf("deposit audit: %d", n)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'workshop.draft.create';"); n != 1 {
		t.Fatalf("creation audit: %d", n)
	}

	// A role chosen in the page, and copying the missing files from the template.
	form2, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	form2["name"] = "Atelier Copie"
	ills := figurePNG(t, 400, 400, 80, 40, 300, 380)
	d2, err := f.s.CreateWith(ctx, f.actor, "unit", form2, Sent{CopyModel: true,
		Files: []SentFile{{Name: "mon-illustration.png", Slot: "ills-full", Field: SlotFieldPrefix + "ills-full", Data: ills}}})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if len(d2.Files) != 8 || !filesReady(t, f, d2) {
		t.Fatalf("copy: %d files, %s (%s)", len(d2.Files), d2.Verdict, d2.VerdictText)
	}
	if file, _ := d2.File("ills-full"); file.Source != "upload" || file.Width != 400 {
		t.Fatalf("artwork sent: %+v", file)
	}
	if file, _ := d2.File("anime"); file.Source != "copy:unit/img/unit_anime_10011.png" {
		t.Fatalf("sprite sheet copied: %+v", file)
	}
	if d2.Form.Get("frame_sheet") == form2.Get("frame_sheet") {
		t.Fatal("frames of the artwork sent")
	}

	// The files a new form would request: to be provided.
	form3, _ := f.s.NewForm(ctx, "unit", "10011")
	states, err := f.s.FormSlots(ctx, "unit", form3)
	if err != nil || len(states) != 8 || states[0].Slot.Name != "anime" || states[0].State != FileMissing || en(states[0].Slot.Group) != "Battle animation" ||
		en(states[7].Slot.Group) != "Artworks" {
		t.Fatalf("slots of a new form: %v %+v", err, states)
	}
}

// TestSaveWithSentFiles (batch UN1) checks files attached when saving a draft, alone or with a
// changed form; a replaced file leaves the upload store; a published file cannot be replaced; the
// same upload changes nothing.
func TestSaveWithSentFiles(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	form["name"] = "Atelier Saved"
	d, err := f.s.Create(ctx, f.actor, "unit", form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	all := unitSent(t, f)
	// The files alone: the form does not change, except the frames of the artwork.
	d2, err := f.s.SaveWith(ctx, f.actor, d.ID, d.Revision, d.Form, Sent{Files: all[:5]})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if len(d2.Files) != 5 || d2.Revision != d.Revision {
		t.Fatalf("five files: %d, revision %d", len(d2.Files), d2.Revision)
	}
	// Another sprite sheet, with a changed name: the previous one leaves the upload store.
	before := f.uploadCount()
	other := pngOf(t, 64, 64, 123)
	form2 := d2.Form.Clone()
	form2["name"] = "Atelier Renamed"
	d3, err := f.s.SaveWith(ctx, f.actor, d.ID, d2.Revision, form2, Sent{Files: []SentFile{{Name: "unit_anime_1.png", Data: other},
		{Name: "unit_ills_full_1.png", Data: all[5].Data}}})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if file, _ := d3.File("anime"); file.SHA != shaHex(other) || d3.Name() != "Atelier Renamed" || d3.Revision != d2.Revision+1 ||
		d3.Form.Get("frame_sheet") == form.Get("frame_sheet") {
		t.Fatalf("sprite sheet replaced: %+v, %s, revision %d", file, d3.Name(), d3.Revision)
	}
	// One sprite sheet less, one sprite sheet and one artwork more, and the portrait and the
	// thumbnail that batch UN2 derives from it.
	if f.uploadCount() != before+3 {
		t.Fatalf("upload: %d, before %d", f.uploadCount(), before)
	}
	// The same upload: nothing changes.
	d4, err := f.s.SaveWith(ctx, f.actor, d.ID, d3.Revision, d3.Form, Sent{Files: []SentFile{{Name: "unit_anime_1.png", Data: other}}})
	if err != nil || d4.Revision != d3.Revision {
		t.Fatalf("same upload: %v, revision %d", err, d4.Revision)
	}
	// A published file cannot be replaced.
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_files SET published_at = 1 WHERE draft_id = $1 AND slot = 'anime';", d.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.s.SaveWith(ctx, f.actor, d.ID, d4.Revision, d4.Form, Sent{Files: []SentFile{{Name: "sheet.png", Slot: "anime", Data: all[0].Data}}})
	if msg := fieldErrors(err); !strings.Contains(msg, "\"sheet.png\": the file of \"Sprite sheet\" is published") {
		t.Fatalf("published file replaced: %q", msg)
	}
	// Copy the missing files from the template, on save.
	d5, err := f.s.SaveWith(ctx, f.actor, d.ID, d4.Revision, d4.Form, Sent{CopyModel: true})
	if err != nil || len(d5.Files) != 8 {
		t.Fatalf("copy on save: %v, %d files", err, len(d5.Files))
	}
	// Batch UN2: the thumbnail is derived from the artwork, not copied from the template.
	if file, _ := d5.File("ills-thum"); file.Source != SourceGenerated {
		t.Fatalf("generated thumbnail: %+v", file)
	}
}
