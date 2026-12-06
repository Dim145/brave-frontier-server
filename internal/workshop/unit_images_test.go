package workshop

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"strings"
	"testing"

	"bfserver/internal/unitanim"
	"bfserver/internal/unitframes"
)

// Batch UN4: the frame-by-frame import.

// charImage returns a transparent w × h image with a character (rectangle r of colour c).
func charImage(w, h int, r image.Rectangle, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func encodePNGBytes(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var (
	cRed  = color.NRGBA{200, 30, 30, 255}
	cBlue = color.NRGBA{30, 30, 200, 255}
)

// idleGIF returns an idle of four frames (the 20 × 40 character breathes: its top drops from 0
// to 2 pixels), on a 40 × 60 canvas, its feet at (20, 60); delays of 10 hundredths.
func idleGIF(t *testing.T) []byte {
	t.Helper()
	pal := color.Palette{color.NRGBA{}, cRed, cBlue}
	g := &gif.GIF{}
	for i, top := range []int{20, 21, 22, 21} {
		pm := image.NewPaletted(image.Rect(0, 0, 40, 60), pal)
		for y := top; y < 60; y++ {
			for x := 10; x < 30; x++ {
				pm.SetColorIndex(x, y, 1)
			}
		}
		g.Image, g.Delay, g.Disposal = append(g.Image, pm), append(g.Delay, 10+i), append(g.Disposal, gif.DisposalBackground)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// moveSuite returns a walk of three PNGs (the character jumps from 0 to 2 pixels).
func moveSuite(t *testing.T) []unitframes.File {
	t.Helper()
	var out []unitframes.File
	for i, dy := range []int{0, 2, 1} {
		out = append(out, unitframes.File{Name: fmt.Sprintf("walk_%d.png", i+1), Data: encodePNGBytes(t, charImage(40, 60, image.Rect(10, 20-dy, 30, 60-dy), cRed))})
	}
	return out
}

// atkAPNG returns an attack of five frames as an animated PNG, made by unitanim (partial frames).
func atkAPNG(t *testing.T) []byte {
	t.Helper()
	sheet := image.NewNRGBA(image.Rect(0, 0, 200, 40))
	var cgg, cgs strings.Builder
	for i := range 5 {
		w := 20 + 4*i
		for y := 0; y < 40; y++ {
			for x := 0; x < w; x++ {
				sheet.SetNRGBA(i*40+x, y, color.NRGBA{30, uint8(40 * i), 200, 255})
			}
		}
		fmt.Fprintf(&cgg, "0,1,-10,-40,0,0,100,0,%d,0,%d,40,0,\r\n", i*40, w)
		fmt.Fprintf(&cgs, "%d,0,0,%d,\r\n", i, 4+i)
	}
	sp, err := unitanim.New(encodePNGBytes(t, sheet), []byte(cgg.String()))
	if err != nil {
		t.Fatal(err)
	}
	seq, err := sp.Sequence([]byte(cgs.String()))
	if err != nil {
		t.Fatal(err)
	}
	return seq.APNG()
}

// framesOf returns an import of the three animations (GIF, PNG series at 8 sixtieths, APNG).
func framesOf(t *testing.T) *FramesImport {
	return &FramesImport{Seqs: map[string]FramesInput{
		"idle": {Files: []unitframes.File{{Name: "attente.gif", Data: idleGIF(t)}}},
		"move": {Files: moveSuite(t), Ticks: "8"},
		"atk":  {Files: []unitframes.File{{Name: "attack.png", Data: atkAPNG(t)}}},
	}}
}

// seqOf returns sequence seq of unit d, composed.
func seqOf(t *testing.T, f *fixture, d *Draft, seq string) *unitanim.Sequence {
	t.Helper()
	k, _ := f.s.Kind(d.Kind)
	data := f.s.slotData(f.s.env(ctx), k, d, false)
	sheet, _ := data("anime")
	cgg, _ := data("cgg")
	cgs, ok := data("cgs-" + seq)
	if !ok {
		t.Fatalf("%s: no sequence", seq)
	}
	sp, err := unitanim.New(sheet, cgg)
	if err != nil {
		t.Fatal(err)
	}
	q, err := sp.Sequence(cgs)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// TestUnitFramesImport checks a new unit whose battle animation comes from a GIF (idle), a
// series of PNGs (walk, shared duration) and an APNG (attack); its artworks copied from the
// template in the same write. The files made are ordinary slot files ("imported" source),
// ready, composed; the anchor is on the ground under the character; the template's hits are
// given. Then the settings: the anchor and the durations of an animation, without sending the
// frames again.
func TestUnitFramesImport(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	form["name"] = "Atelier Import"
	fi := framesOf(t)
	if !fi.HasFiles() || !fi.HasGIF() {
		t.Fatal("HasFiles, HasGIF")
	}
	d, err := f.s.CreateWith(ctx, f.actor, "unit", form, Sent{Frames: fi, CopyModel: true})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if len(d.Files) != 8 || !filesReady(t, f, d) {
		t.Fatalf("created: %d files, %s (%s)", len(d.Files), d.Verdict, d.VerdictText)
	}
	for slot, want := range map[string]string{"anime": "imported", "cgg": "imported", "cgs-idle": "imported:gif", "cgs-move": "imported:png",
		"cgs-atk": "imported:apng", "ills-full": "copy:unit/img/unit_ills_full_10011.png"} {
		if file, _ := d.File(slot); file.Source != want {
			t.Errorf("%s: source %q, want %q", slot, file.Source, want)
		}
	}
	if file, _ := d.File("cgs-idle"); !file.Imported() || file.ImportFormat() != "gif" {
		t.Fatal("Imported, ImportFormat")
	}
	if file, _ := d.File("anime"); file.ImportFormat() != "" || file.Width < 20 || file.Width > unitframes.SafeSheet {
		t.Fatalf("sprite sheet: %+v", file)
	}
	idle := seqOf(t, f, d, "idle")
	// The character's feet (20, 60 of the canvas) are the anchor: the frame starts 10 to the left
	// and 40 above.
	if idle.Layout.Origin != image.Pt(10, 40) || idle.Layout.Ticks != 6+7+7+8 || idle.Len() != 4 {
		t.Fatalf("idle: %+v", idle.Layout)
	}
	if move := seqOf(t, f, d, "move"); move.Layout.Ticks != 24 || move.Layout.Origin != image.Pt(10, 42) {
		t.Fatalf("walk: %+v", move.Layout)
	}
	if atk := seqOf(t, f, d, "atk"); atk.Len() != 5 || atk.Layout.Ticks != 4+5+6+7+8 {
		t.Fatalf("attack: %+v", atk.Layout)
	}
	if b, err := f.s.UnitPreview(ctx, d.ID, "idle"); err != nil || !bytes.HasPrefix(b, []byte("\x89PNG")) {
		t.Fatalf("preview: %v", err)
	}
	st, ok := f.s.UnitFrames(ctx, d, nil)
	if !ok || !st.Imported || st.Locked || len(st.Seqs) != 3 || st.Seqs[0].Format != "gif" || st.Seqs[1].Total != 24 ||
		fmt.Sprint(st.Hits) != "[26]" || st.ModelAttack != 5 || st.SheetW == 0 || st.Images < 9 {
		t.Fatalf("import state: %+v", st)
	}

	// Settings: the idle anchor 3 pixels further right, its frames at 9 sixtieths.
	tune := func(x, y, ticks string) error {
		t.Helper()
		_, err := f.s.SaveWith(ctx, f.actor, d.ID, d.Revision, d.Form, Sent{Frames: &FramesImport{Tune: map[string]FramesTune{"idle": {X: x, Y: y, Ticks: ticks}}}})
		if err == nil {
			d, _ = f.s.Get(ctx, d.ID)
		}
		return err
	}
	before, _ := d.File("cgs-idle")
	if err := tune("13", "40", "9"); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	after, _ := d.File("cgs-idle")
	if after.SHA == before.SHA || after.Source != "imported:gif" {
		t.Fatalf("setting: %+v", after)
	}
	if idle := seqOf(t, f, d, "idle"); idle.Layout.Origin != image.Pt(13, 40) || idle.Layout.Ticks != 36 {
		t.Fatalf("tuned idle: %+v", idle.Layout)
	}
	data, _, _ := f.s.FileData(ctx, d.ID, "cgs-idle")
	if !strings.HasPrefix(string(data), "0,-3,0,9,\r\n") {
		t.Fatalf("tuned sequence: %q", data)
	}
	// The same values: nothing changes.
	if err := tune("13", "40", "9, 9, 9, 9"); err != nil {
		t.Fatal(err)
	}
	if same, _ := d.File("cgs-idle"); same.SHA != after.SHA {
		t.Fatal("identical setting rewritten")
	}
	if msg := fieldErrors(tune("13", "40", "1,2")); !strings.Contains(msg, "setting_idle_durations: Idle, durations: 2 durations for 4 frames") {
		t.Fatalf("wrong number of durations: %q", msg)
	}
	if msg := fieldErrors(tune("a", "40", "")); !strings.Contains(msg, "setting_idle_x: Idle, anchor") {
		t.Fatalf("unreadable anchor: %q", msg)
	}

	// Another import replaces the five files (nothing is published).
	fi2 := framesOf(t)
	fi2.Scale = "2"
	nd, err := f.s.SaveWith(ctx, f.actor, d.ID, d.Revision, d.Form, Sent{Frames: fi2})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if again := seqOf(t, f, nd, "idle"); again.Layout.Origin != image.Pt(20, 80) {
		t.Fatalf("magnified twice: %+v", again.Layout)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_workshop_files WHERE draft_id = $1;", d.ID); n != 8 {
		t.Fatalf("%d files after the second import", n)
	}

	// Once published, they no longer change: the import is rejected, the settings ignored.
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_files SET published_at = 1 WHERE draft_id = $1 AND slot = 'anime';", d.ID); err != nil {
		t.Fatal(err)
	}
	nd, _ = f.s.Get(ctx, d.ID)
	_, err = f.s.SaveWith(ctx, f.actor, d.ID, nd.Revision, nd.Form, Sent{Frames: framesOf(t)})
	if msg := fieldErrors(err); !strings.Contains(msg, "frame_by_frame: Frame-by-frame import rejected: \"Sprite sheet\" is published") {
		t.Fatalf("import of a published sprite sheet: %q", msg)
	}
	if st, _ := f.s.UnitFrames(ctx, nd, nil); !st.Locked {
		t.Fatal("locked state")
	}
}

// asepriteExport returns an Aseprite export (object format) of eight 24 × 32 frames, tags
// "Attente" (0-1), "walk" (2-3) and "Attack" (4-7).
func asepriteExport(t *testing.T) []unitframes.File {
	t.Helper()
	sheet := image.NewNRGBA(image.Rect(0, 0, 8*24, 32))
	var frames []string
	for i := range 8 {
		for y := 4; y < 32; y++ {
			for x := 6; x < 18+i%3; x++ {
				sheet.SetNRGBA(i*24+x, y, color.NRGBA{uint8(30 * i), 90, 160, 255})
			}
		}
		frames = append(frames, fmt.Sprintf(`"perso %d.aseprite":{"frame":{"x":%d,"y":0,"w":24,"h":32},"rotated":false,"trimmed":false,`+
			`"spriteSourceSize":{"x":0,"y":0,"w":24,"h":32},"sourceSize":{"w":24,"h":32},"duration":100}`, i, i*24))
	}
	js := `{"frames":{` + strings.Join(frames, ",") + `},"meta":{"image":"perso.png","frameTags":[` +
		`{"name":"Attente","from":0,"to":1,"direction":"forward"},{"name":"walk","from":2,"to":3,"direction":"forward"},` +
		`{"name":"Attack","from":4,"to":7,"direction":"forward"}]}}`
	return []unitframes.File{{Name: "perso.json", Data: []byte(js)}, {Name: "perso.png", Data: encodePNGBytes(t, sheet)}}
}

// TestUnitFramesAseprite checks that an Aseprite export uploaded once serves the three animations
// by its tags; a tag named in the page; a missing tag, rejected with the list.
func TestUnitFramesAseprite(t *testing.T) {
	f := unitFixture(t)
	form, _ := f.s.NewForm(ctx, "unit", "10011")
	form["name"] = "Atelier Aseprite"
	ex := asepriteExport(t)
	bad := func(fi *FramesImport, want string) {
		t.Helper()
		_, err := f.s.CreateWith(ctx, f.actor, "unit", form, Sent{Frames: fi})
		if msg := fieldErrors(err); !strings.Contains(msg, want) {
			t.Fatalf("%q, want %q", msg, want)
		}
	}
	bad(&FramesImport{Seqs: map[string]FramesInput{"idle": {Files: ex}, "atk": {Tag: "Hit"}}},
		"label_atk: Attack: the export has no tag \"Hit\"; it has \"Attente\", \"walk\", \"Attack\"")
	bad(&FramesImport{Seqs: map[string]FramesInput{"idle": {Files: []unitframes.File{{Name: "a.gif", Data: idleGIF(t)}}, Tag: "x"}}},
		"label_idle: Idle: a tag only serves an Aseprite export")
	d, err := f.s.CreateWith(ctx, f.actor, "unit", form, Sent{Frames: &FramesImport{Seqs: map[string]FramesInput{
		"idle": {Files: ex}, "atk": {Tag: "attack", Ticks: "5"}}}})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	for seq, want := range map[string]int{"idle": 2, "move": 2, "atk": 4} {
		q := seqOf(t, f, d, seq)
		if q.Len() != want {
			t.Errorf("%s: %d steps, want %d", seq, q.Len(), want)
		}
		if file, _ := d.File("cgs-" + seq); file.Source != "imported:aseprite" {
			t.Errorf("%s: source %q", seq, file.Source)
		}
	}
	if atk := seqOf(t, f, d, "atk"); atk.Layout.Ticks != 20 {
		t.Fatalf("attack at 5 sixtieths: %d", atk.Layout.Ticks)
	}
}

// TestUnitFramesRefusals checks an unknown format, a missing animation, too many frames, too
// large an enlargement, a file uploaded for a slot the import makes: nothing is saved. Only the
// walk can be missing: it reuses idle.
func TestUnitFramesRefusals(t *testing.T) {
	f := unitFixture(t)
	form, _ := f.s.NewForm(ctx, "unit", "10011")
	form["name"] = "Atelier Refusal"
	gifIdle := []unitframes.File{{Name: "attente.gif", Data: idleGIF(t)}}
	bad := func(label string, sent Sent, want string) {
		t.Helper()
		_, err := f.s.CreateWith(ctx, f.actor, "unit", form, sent)
		if msg := fieldErrors(err); !strings.Contains(msg, want) {
			t.Fatalf("%s: %q, want %q", label, msg, want)
		}
		if n := f.count("SELECT COUNT(*) AS n FROM admin_workshop_drafts;"); n != 0 || f.uploadCount() != 0 {
			t.Fatalf("%s: %d draft(s), %d in the depot", label, n, f.uploadCount())
		}
	}
	bad("unknown format", Sent{Frames: &FramesImport{Seqs: map[string]FramesInput{"idle": {Files: []unitframes.File{{Name: "a.bmp", Data: []byte("BM-----")}}}}}},
		"images_idle: Idle: \"a.bmp\": unknown format")
	bad("idle missing", Sent{Frames: &FramesImport{Seqs: map[string]FramesInput{"atk": {Files: gifIdle}}}},
		"images_idle: Idle: no frame")
	var many []unitframes.File
	one := encodePNGBytes(t, charImage(8, 8, image.Rect(0, 0, 4, 8), cRed))
	for i := 0; i <= unitframes.MaxImages; i++ {
		many = append(many, unitframes.File{Name: fmt.Sprintf("%03d.png", i), Data: one})
	}
	bad("too many frames", Sent{Frames: &FramesImport{Seqs: map[string]FramesInput{"idle": {Files: gifIdle}, "atk": {Files: many}}}},
		"images_atk: Attack: 257 PNGs; 256 at most per animation")
	big := []unitframes.File{{Name: "grand.png", Data: encodePNGBytes(t, charImage(600, 600, image.Rect(0, 0, 600, 600), cBlue))}}
	bad("too big", Sent{Frames: &FramesImport{Scale: "4", Seqs: map[string]FramesInput{"idle": {Files: big}, "atk": {Files: big}}}},
		"scale: Idle: magnified 4 times, the frames would be 2400 × 2400 pixels")
	bad("scale", Sent{Frames: &FramesImport{Scale: "9", Seqs: map[string]FramesInput{"idle": {Files: gifIdle}}}}, "scale: Magnification: from 1 to 4 times")
	bad("durations", Sent{Frames: &FramesImport{Seqs: map[string]FramesInput{"idle": {Files: gifIdle, Ticks: "1,2,3"}, "atk": {Files: gifIdle}}}},
		"durations_idle: Idle, durations: 3 durations for 4 frames")
	bad("two sources", Sent{Frames: &FramesImport{Seqs: map[string]FramesInput{"idle": {Files: gifIdle}, "atk": {Files: gifIdle}}},
		Files: []SentFile{{Name: "unit_cgg_10011.csv", Data: []byte(testCGG)}}},
		"frame_by_frame: \"unit_cgg_10011.csv\" goes to \"Frame layout (CGG)\", which the frame-by-frame import already makes")

	// The walk is missing: it reuses idle.
	d, err := f.s.CreateWith(ctx, f.actor, "unit", form, Sent{Frames: &FramesImport{Seqs: map[string]FramesInput{"idle": {Files: gifIdle}, "atk": {Files: gifIdle}}}})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	idle, _ := d.File("cgs-idle")
	move, _ := d.File("cgs-move")
	if move.SHA != idle.SHA || move.Source != "imported:gif" {
		t.Fatalf("walk taken from idle: %+v", move)
	}
}
