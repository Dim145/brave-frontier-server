package workshop

import (
	"bytes"
	"image"
	"image/color"
	"os"
	"strings"
	"testing"

	"bfserver/internal/unitsprite"
)

// Batch UN5: the battle animation generated from a sprite.

// spritePNG returns a 24 × 48 character (the top lighter) on a 32 × 56 transparent background.
func spritePNG(t *testing.T, c color.NRGBA) []byte {
	t.Helper()
	img := charImage(32, 56, image.Rect(4, 4, 28, 52), c)
	for y := 4; y < 16; y++ {
		for x := 4; x < 28; x++ {
			img.SetNRGBA(x, y, color.NRGBA{240, 200, 170, 255})
		}
	}
	return encodePNGBytes(t, img)
}

// TestUnitSpriteGenerate checks a new unit (template 10011) whose battle animation is generated
// from a sprite, its artworks copied from the template in the same write: five ordinary slot
// files (source "generated:sprite"), ready; the kept sprite and its resolved settings in the
// form; the preview tries other settings without writing anything. Then changed settings redo
// the files, the same ones redo nothing, "Generate" redoes the animation after a frame-by-frame
// import; another sprite replaces the first, which leaves the overlay.
func TestUnitSpriteGenerate(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	form["name"] = "Atelier Sprite"
	form[SpriteTuneField] = "size:|breath:3|walk:hop|rush:20|lean:8|color:#ff8800|intensity:90|flip:0"
	first := spritePNG(t, cRed)
	d, err := f.s.CreateWith(ctx, f.actor, "unit", form, Sent{Sprite: &SpriteSent{Name: "perso.png", Data: first}, CopyModel: true})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if len(d.Files) != 8 || !filesReady(t, f, d) {
		t.Fatalf("created: %d files, %s (%s)", len(d.Files), d.Verdict, d.VerdictText)
	}
	for _, slot := range []string{"anime", "cgg", "cgs-idle", "cgs-move", "cgs-atk"} {
		if file, _ := d.File(slot); file.Source != SourceSprite {
			t.Errorf("%s: source %q", slot, file.Source)
		}
	}
	sha := d.Form.Get(SpriteField)
	// 48 pixels high: kept as is (the proposed height written in the settings).
	if sha != shaHex(first) || !strings.HasPrefix(d.Form.Get(SpriteTuneField), "size:48|flip:0|breath:3|walk:hop|rush:20|lean:8|color:#ff8800|intensity:90") {
		t.Fatalf("form: %q %q", sha, d.Form.Get(SpriteTuneField))
	}
	if !f.exists(SpriteDir + "/" + sha + ".png") {
		t.Fatal("sprite not kept")
	}
	if atk := seqOf(t, f, d, "atk"); atk.Layout.Origin.Y < 48 || atk.Layout.Ticks < 26 {
		t.Fatalf("attack: %+v", atk.Layout)
	}
	st, ok := f.s.UnitSprite(ctx, d, nil)
	if !ok || !st.Has || !st.Active || st.Locked || st.W != 24 || st.H != 48 || st.Params.Breath != 3 || len(st.Seqs) != 3 || len(st.Hits) != 1 || st.Hits[0] != 26 {
		t.Fatalf("state: %+v", st)
	}
	// The preview: other settings, nothing written; the sprite itself; rejected settings.
	before := f.count("SELECT COUNT(*) AS n FROM admin_workshop_files WHERE draft_id = $1;", d.ID)
	b, err := f.s.UnitSpritePreview(ctx, d.ID, "atk", "size:96|walk:glide|intensity:0")
	if err != nil || !bytes.HasPrefix(b, []byte("\x89PNG")) {
		t.Fatalf("preview: %v", err)
	}
	if b, err := f.s.UnitSpritePreview(ctx, d.ID, "", ""); err != nil || !bytes.Equal(b, first) {
		t.Fatalf("sprite: %v", err)
	}
	if _, err := f.s.UnitSpritePreview(ctx, d.ID, "idle", "rush:500"); err == nil || !strings.Contains(enErr(err), "Rush") {
		t.Fatalf("preview rejected: %v", err)
	}
	if _, err := f.s.UnitSpritePreview(ctx, d.ID, "danse", ""); err != ErrNotFound {
		t.Fatalf("unknown sequence: %v", err)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_workshop_files WHERE draft_id = $1;", d.ID); n != before {
		t.Fatal("the preview wrote")
	}

	save := func(form Form, sent Sent) (*Draft, error) {
		t.Helper()
		nd, err := f.s.SaveWith(ctx, f.actor, d.ID, d.Revision, form, sent)
		if err == nil {
			d = nd
		}
		return nd, err
	}
	// The same settings (written differently): nothing changes.
	same := d.Form.Clone()
	same[SpriteTuneField] = "intensity:90|color:FF8800|lean:8|rush:20|walk:hop|breath:3|size:48"
	rev := d.Revision
	anime, _ := d.File("anime")
	if _, err := save(same, Sent{}); err != nil || d.Revision != rev {
		t.Fatalf("same settings: %v, revision %d", err, d.Revision)
	}
	// The size doubled: the five files redone, the old one leaves the store.
	bigger := d.Form.Clone()
	bigger[SpriteTuneField] = strings.Replace(d.Form.Get(SpriteTuneField), "size:48", "size:96", 1)
	if _, err := save(bigger, Sent{}); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if now, _ := d.File("anime"); now.SHA == anime.SHA || now.Source != SourceSprite || f.exists(UploadDir+"/"+anime.SHA) {
		t.Fatalf("sprite sheet remade: %+v", now)
	}
	if idle := seqOf(t, f, d, "idle"); idle.Layout.Origin.Y < 96 {
		t.Fatalf("magnified idle: %+v", idle.Layout)
	}
	// Rejected settings, each on its field; nothing is written.
	bad := d.Form.Clone()
	bad[SpriteTuneField] = "size:9000|couleur:rose"
	if msg := fieldErrors(func() error { _, err := save(bad, Sent{}); return err }()); !strings.Contains(msg, "sprite_size: Sprite, size: an integer from 16 to 512") ||
		!strings.Contains(msg, "sprite_color:") {
		t.Fatalf("settings rejected: %q", msg)
	}
	// A frame-by-frame import replaces the animation; the sprite stays, inactive; "Generate"
	// redoes it from the sprite.
	if _, err := save(d.Form, Sent{Frames: framesOf(t)}); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if st, _ := f.s.UnitSprite(ctx, d, nil); st.Active || !st.Has {
		t.Fatalf("after the import: %+v", st)
	}
	if _, err := save(d.Form, Sent{Sprite: &SpriteSent{Generate: true}}); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if st, _ := f.s.UnitSprite(ctx, d, nil); !st.Active {
		t.Fatalf("\"Generate\": %+v", st)
	}
	// The sprite and an import together, or a file for the sprite sheet: one or the other.
	if msg := fieldErrors(func() error {
		_, err := save(d.Form, Sent{Frames: framesOf(t), Sprite: &SpriteSent{Name: "b.png", Data: spritePNG(t, cBlue)}})
		return err
	}()); !strings.Contains(msg, "sprite_image: The sprite and the frame-by-frame import") {
		t.Fatalf("two ways: %q", msg)
	}
	if msg := fieldErrors(func() error {
		_, err := save(d.Form, Sent{Sprite: &SpriteSent{Generate: true}, Files: []SentFile{{Name: "unit_anime_10011.png", Data: pngOf(t, 8, 8, 200)}}})
		return err
	}()); !strings.Contains(msg, "which the sprite already makes") {
		t.Fatalf("sprite sheet sent: %q", msg)
	}
	// Another sprite: the first leaves the overlay (no other content names it).
	second := spritePNG(t, cBlue)
	if _, err := save(d.Form, Sent{Sprite: &SpriteSent{Name: "blue.png", Data: second}}); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if d.Form.Get(SpriteField) != shaHex(second) || f.exists(SpriteDir+"/"+sha+".png") || !f.exists(SpriteDir+"/"+shaHex(second)+".png") {
		t.Fatalf("sprite replaced: %q", d.Form.Get(SpriteField))
	}
	// Deleted, the draft takes its sprite with it.
	if err := f.s.Delete(ctx, f.actor, d.ID, d.Revision); err != nil {
		t.Fatal(err)
	}
	if f.exists(SpriteDir + "/" + shaHex(second) + ".png") {
		t.Fatal("sprite left after the deletion")
	}
}

// TestUnitSpriteRefusals checks an opaque sprite, a JPEG, too wide; without a sprite, the sent
// settings do not stay; once published, the animation is no longer regenerated; a lost sprite
// says so.
func TestUnitSpriteRefusals(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	form["name"] = "Refusal"
	opaque := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for i := range opaque.Pix {
		opaque.Pix[i] = 255
	}
	wide := charImage(300, 22, image.Rect(1, 1, 299, 21), cRed)
	for name, c := range map[string]struct {
		data []byte
		tune string
		want string
	}{
		"opaque": {encodePNGBytes(t, opaque), "", "sprite_image: Sprite rejected: the sprite has no transparent background"},
		"jpeg":   {[]byte("\xff\xd8\xff\xe0 nothing"), "", "sprite_image: Sprite rejected: this is a JPEG"},
		"large":  {encodePNGBytes(t, wide), "size:100", "sprite_size: From a sprite: at 100 pixels high, the character would be 1490 wide"},
	} {
		in := form.Clone()
		in[SpriteTuneField] = c.tune
		_, err := f.s.CreateWith(ctx, f.actor, "unit", in, Sent{Sprite: &SpriteSent{Name: name + ".png", Data: c.data}})
		if msg := fieldErrors(err); !strings.Contains(msg, c.want) {
			t.Errorf("%s: %q", name, msg)
		}
	}
	// Without a sprite: the settings sent by the page do not stay in the draft.
	in := form.Clone()
	in[SpriteTuneField] = unitsprite.Defaults().String()
	d, err := f.s.CreateWith(ctx, f.actor, "unit", in, Sent{CopyModel: true})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if d.Form.Get(SpriteTuneField) != "" || d.Form.Get(SpriteField) != "" {
		t.Fatalf("settings without a sprite: %q", d.Form.Get(SpriteTuneField))
	}
	if st, ok := f.s.UnitSprite(ctx, d, nil); !ok || st.Has || st.Active || st.Params != unitsprite.Defaults() {
		t.Fatalf("state without a sprite: %+v", st)
	}
	// Copy of the template published: the sprite is rejected.
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_files SET published_at = 1 WHERE draft_id = $1 AND slot = 'cgg';", d.ID); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	_, err = f.s.SaveWith(ctx, f.actor, d.ID, d.Revision, d.Form, Sent{Sprite: &SpriteSent{Name: "s.png", Data: spritePNG(t, cRed)}})
	if msg := fieldErrors(err); !strings.Contains(msg, "Generation rejected: \"Frame layout (CGG)\" is published") {
		t.Fatalf("published: %q", msg)
	}
	// A sprite named but lost (the overlay restored without it).
	other := form.Clone()
	other["id"] = "910051"
	d2, err := f.s.CreateWith(ctx, f.actor, "unit", other, Sent{Sprite: &SpriteSent{Name: "s.png", Data: spritePNG(t, cRed)}})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if err := os.Remove(f.s.spritePath(d2.Form.Get(SpriteField))); err != nil {
		t.Fatal(err)
	}
	_, err = f.s.SaveWith(ctx, f.actor, d2.ID, d2.Revision, d2.Form, Sent{Sprite: &SpriteSent{Generate: true}})
	if msg := fieldErrors(err); !strings.Contains(msg, "is no longer in the overlay") {
		t.Fatalf("sprite lost: %q", msg)
	}
	if st, _ := f.s.UnitSprite(ctx, d2, nil); !st.Missing || st.Has {
		t.Fatalf("state of the lost sprite: %+v", st)
	}
}
