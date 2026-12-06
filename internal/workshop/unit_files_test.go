package workshop

// Batch UN3: the template's zero-duration sequence (10011's walk) and the bounds of a unit's
// sprite sheet.

import (
	"bytes"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/storage"
)

// realOr10011 provides 10011's animation files in the fixture's game: those of the game
// (BF_UNITANIM_DATA, the content/ directory; its walk is "12,0,0,0"), otherwise files made in its
// image: thirteen frames, the walk being one zero-duration step on frame 12.
func realOr10011(t *testing.T, f *fixture) (fromGame bool) {
	t.Helper()
	dir := filepath.Join(f.game, "content", "unit")
	if root := os.Getenv("BF_UNITANIM_DATA"); root != "" {
		for _, rel := range []string{"img/unit_anime_10011.png", "cgg/unit_cgg_10011.csv", "cgs/unit_idle_cgs_10011.csv",
			"cgs/unit_move_cgs_10011.csv", "cgs/unit_atk_cgs_10011.csv"} {
			b, err := storage.ReadFile(filepath.Join(root, "unit", filepath.FromSlash(rel)))
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, filepath.FromSlash(rel)), b)
		}
		return true
	}
	writeFile(t, filepath.Join(dir, "cgg", "unit_cgg_10011.csv"), []byte(strings.Repeat(testCGG, 12)+"0,1,-8,-16,0,0,100,0,32,32,16,16,0,\r\n"))
	writeFile(t, filepath.Join(dir, "cgs", "unit_move_cgs_10011.csv"), []byte("12,0,0,0,\r\n"))
	return false
}

// A pure copy of 10011 (Fencer Vargas) used to be rejected: its walk, one zero-duration step,
// passed for empty. It is accepted, as the game plays it, and the preview shows its still frame.
func TestUnitZeroDurationWalk(t *testing.T) {
	f := unitFixture(t)
	fromGame := realOr10011(t, f)
	walk, err := storage.ReadFile(filepath.Join(f.game, "content", "unit", "cgs", "unit_move_cgs_10011.csv"))
	if err != nil || strings.TrimSpace(string(walk)) != "12,0,0,0," {
		t.Fatalf("template walk: %q %v", walk, err)
	}
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.s.Create(ctx, f.actor, "unit", form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if n, err := f.s.CopyModelFiles(ctx, f.actor, d.ID); err != nil || n != 6 {
		t.Fatalf("template copy: %d %v", n, err)
	}
	// The fixture does not have the whole game (validation of the client tables fails there): we
	// look at the files together; TestUnit10011LikeBoot validates the copy as ready, on the
	// oracle's data.
	d, problems := problemsOf(t, f, d.ID)
	k, _ := f.s.Kind("unit")
	if got := f.s.filesProblems(f.s.env(ctx), k, d); len(got) != 0 || strings.Contains(problems, "animation") {
		t.Fatalf("plain copy of 10011 (game files: %v): %q", fromGame, got)
	}
	still, err := f.s.UnitPreview(ctx, d.ID, "move")
	if err != nil {
		t.Fatalf("walk preview: %v", err)
	}
	if !bytes.HasPrefix(still, pngMagic) || bytes.Contains(still, []byte("acTL")) {
		t.Fatal("walk preview: not a still image")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(still))
	want := [2]int{16, 16} // the made frame 12: a 16 × 16 piece
	if fromGame {
		want = [2]int{53, 42} // frame 12 of 10011
	}
	if err != nil || cfg.Width != want[0] || cfg.Height != want[1] {
		t.Errorf("walk preview: %d × %d, want %d × %d (%v)", cfg.Width, cfg.Height, want[0], want[1], err)
	}
	// Idle and attack stay animated (the game's files).
	if fromGame {
		for _, seq := range []string{"idle", "atk"} {
			if b, err := f.s.UnitPreview(ctx, d.ID, seq); err != nil || !bytes.Contains(b, []byte("acTL")) {
				t.Errorf("preview %s: %v", seq, err)
			}
		}
	}
}

// A unit's sprite sheet (decision 2 of 2026-11-28): rejected beyond 4,096 pixels on a side, at
// upload as at validation; accepted with a warning beyond 2,048. The unit's other images have
// no warning.
func TestUnitSheetBounds(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.s.Create(ctx, f.actor, "unit", form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if n, err := f.s.CopyModelFiles(ctx, f.actor, d.ID); err != nil || n != 6 {
		t.Fatalf("template copy: %d %v", n, err)
	}
	var sheet Slot
	for _, sl := range (unitKind{}).Slots(f.s.env(ctx), d.Form) {
		if sl.Name == "anime" {
			sheet = sl
		} else if sl.SafeSide != 0 {
			t.Errorf("%s: safe side %d, only the sprite sheet has one", sl.Name, sl.SafeSide)
		}
	}
	if sheet.SafeSide != SafeSheetSide {
		t.Fatalf("sprite sheet: safe side %d", sheet.SafeSide)
	}

	// At upload: rejected beyond 4,096, with the reason given.
	var fe *FileError
	for _, dims := range [][2]int{{4097, 16}, {16, 4100}} {
		_, err := f.s.Deposit(ctx, f.actor, d.ID, "anime", pngOf(t, dims[0], dims[1], 7), "upload")
		if !errors.As(err, &fe) || !strings.Contains(en(fe.Msg), "The sprite sheet is") || !strings.Contains(en(fe.Msg), "4,096 per side at most") ||
			!strings.Contains(en(fe.Msg), "closes") {
			t.Errorf("sprite sheet of %d × %d: %v", dims[0], dims[1], err)
		}
	}
	// The shared file check (batch UN1's bulk upload goes through it too).
	if _, _, err := checkSlotData(sheet, pngOf(t, 4097, 8, 7)); !errors.As(err, &fe) || !strings.Contains(en(fe.Msg), "The sprite sheet is 4097 × 8 pixels") {
		t.Errorf("checkSlotData, 4097: %v", err)
	}
	if _, _, err := checkSlotData(Slot{Type: SlotPNG}, pngOf(t, 4097, 8, 7)); !errors.As(err, &fe) || strings.Contains(en(fe.Msg), "sprite sheet") {
		t.Errorf("another image of 4097: %v", err)
	}

	// Up to 2,048: nothing to say.
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "anime", pngOf(t, 2048, 2048, 7), "upload"); err != nil {
		t.Fatal(err)
	}
	j := judge(t, f, d.ID)
	if st := slotState(t, j, "anime"); st.Warn || !st.Problem.IsZero() || strings.Contains(en(j.Text), "warning") {
		t.Fatalf("sprite sheet of 2,048: %+v, %q", st, j.Text)
	}

	// Beyond 2,048: accepted, with a warning in the validation.
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "anime", pngOf(t, 2049, 64, 7), "upload"); err != nil {
		t.Fatalf("sprite sheet of 2049 × 64: %v", err)
	}
	j = judge(t, f, d.ID)
	st := slotState(t, j, "anime")
	if !st.Warn || st.State != FileToWrite || !strings.HasPrefix(en(st.Problem), "Warning (the publication stays allowed): the sprite sheet is 2049 × 64 pixels") {
		t.Fatalf("sprite sheet of 2049 × 64: %+v", st)
	}
	for _, p := range ens(j.Problems) { // the warning does not block
		if strings.Contains(p, "sprite sheet") || strings.Contains(p, "2049") {
			t.Fatalf("judgement: %q", j.Problems)
		}
	}
	// Another image beyond 2,048: no sprite sheet warning.
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "ills-battle", pngOf(t, 2100, 10, 7), "upload"); err != nil {
		t.Fatal(err)
	}
	if st := slotState(t, judge(t, f, d.ID), "ills-battle"); st.Warn || !st.Problem.IsZero() {
		t.Errorf("portrait of 2100 × 10: %+v", st)
	}

	// At validation: a sheet larger than 4,096 that did not go through upload (a game file, or
	// published) is rejected, with the reason given.
	big := pngOf(t, 4100, 8, 7)
	data := func(name string) ([]byte, bool) {
		switch name {
		case "anime":
			return big, true
		case "cgg":
			return []byte(testCGG), true
		}
		return nil, false
	}
	if got := (unitKind{}).CheckFiles(f.s.env(ctx), d.Form, data); len(got) != 1 || !strings.HasPrefix(en(got[0]), "The sprite sheet is 4100 × 8 pixels: 4,096 per side at most.") {
		t.Errorf("judgement of a sprite sheet of 4100 × 8: %q", got)
	}
}

func judge(t *testing.T, f *fixture, id int64) *Judgment {
	t.Helper()
	d, err := f.s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	j, err := f.s.Judge(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func slotState(t *testing.T, j *Judgment, name string) SlotState {
	t.Helper()
	for _, st := range j.Files {
		if st.Slot.Name == name {
			return st
		}
	}
	t.Fatalf("no slot %s", name)
	return SlotState{}
}

// On the oracle's data (skips without them): a pure copy of 10011, its zero-duration walk
// included, is ready to publish, and the walk preview is the game's still frame. Then a sprite
// sheet larger than 2,048: ready, with a warning; larger than 4,096: rejected.
func TestUnit10011LikeBoot(t *testing.T) {
	o := newOracleWorkshop(t, nil)
	s := o.s
	form, err := s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.Create(ctx, o.actor, "unit", form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	walk, ok := s.slotData(s.env(ctx), unitKind{}, d, true)("cgs-move")
	if !ok || strings.TrimSpace(string(walk)) != "12,0,0,0," {
		t.Fatalf("template walk: %q", walk)
	}
	if n, err := s.CopyModelFiles(ctx, o.actor, d.ID); err != nil || n != 6 {
		t.Fatalf("template copy: %d %v", n, err)
	}
	if d, err = s.Get(ctx, d.ID); err != nil || d.Verdict != VerdictReady || enStored(d.VerdictText) != "ready to publish" {
		t.Fatalf("plain copy of 10011: %s %q (%v)", d.Verdict, d.VerdictText, err)
	}
	still, err := s.UnitPreview(ctx, d.ID, "move")
	if err != nil || bytes.Contains(still, []byte("acTL")) {
		t.Fatalf("walk preview: %v", err)
	}
	if cfg, err := png.DecodeConfig(bytes.NewReader(still)); err != nil || cfg.Width != 53 || cfg.Height != 42 {
		t.Errorf("walk preview: %d × %d (%v), want frame 12, 53 × 42", cfg.Width, cfg.Height, err)
	}

	// The template's sprite sheet is 256 on a side: a wider sheet keeps its pieces.
	if _, err := s.Deposit(ctx, o.actor, d.ID, "anime", pngOf(t, 2049, 256, 7), "upload"); err != nil {
		t.Fatal(err)
	}
	if d, err = s.Get(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	j, err := s.Judge(ctx, d)
	if err != nil || j.Status != VerdictReady || en(j.Text) != "ready to publish, with a warning: Sprite sheet" {
		t.Fatalf("sprite sheet of 2049 × 256: %s %q %v (%v)", j.Status, j.Text, j.Problems, err)
	}
	// The same verdict in French: the composed text follows the French catalog and punctuation.
	if got := j.Text.In("fr"); got != "prêt à publier, avec un avertissement : Planche de morceaux" {
		t.Fatalf("French verdict: %q", got)
	}
	if d.Verdict != VerdictReady || !strings.Contains(enStored(d.VerdictText), "warning") {
		t.Errorf("kept verdict: %s %q", d.Verdict, d.VerdictText)
	}
	if plan, err := s.Plan(ctx); err != nil || plan.Blocked() {
		t.Errorf("plan: %v %v", plan.Problems, err)
	}
	var fe *FileError
	if _, err := s.Deposit(ctx, o.actor, d.ID, "anime", pngOf(t, 4097, 256, 7), "upload"); !errors.As(err, &fe) || !strings.Contains(en(fe.Msg), "4,096 per side at most") {
		t.Errorf("sprite sheet of 4097 × 256: %v", err)
	}
}
