package workshop

import (
	"bytes"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/unitsprite"
	"bfserver/internal/unitsprite/spritetest"
)

// Batch IG7: the battle animation made from pose sheets.

// TestUnitPoses: the sheets are kept one by one, the animation is made with the idle and the attack
// ones; changed settings, "Generate" and another sheet redo it; one way at a time; published, it no
// longer changes.
func TestUnitPoses(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	form["name"] = "Atelier Poses"
	d, err := f.s.CreateWith(ctx, f.actor, "unit", form, Sent{CopyModel: true})
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	save := func(in Form, sent Sent) error {
		nd, err := f.s.SaveWith(ctx, f.actor, d.ID, d.Revision, in, sent)
		if err == nil {
			d = nd
		}
		return err
	}
	send := func(kind string, data []byte) Sent {
		return Sent{Poses: &PosesSent{Sheets: map[string][]byte{kind: data}}}
	}
	refused := func(what string, err error, want string) {
		t.Helper()
		if msg := fieldErrors(err); !strings.Contains(msg, want) {
			t.Errorf("%s: %q (%v), want %q", what, msg, err, want)
		}
	}
	idle, atk, fx := spritetest.Idle(4), spritetest.Attack(8), spritetest.Effects(0)

	// Nothing yet: the default settings do not stay, others do (the kind of attack is chosen before
	// the sheets are drawn).
	in := d.Form.Clone()
	in[PosesTuneField] = unitsprite.PoseDefaults().String()
	rev := d.Revision
	if err := save(in, Sent{}); err != nil || d.Revision != rev || d.Form.Get(PosesTuneField) != "" {
		t.Fatalf("default settings: %v %q", err, d.Form.Get(PosesTuneField))
	}
	in = d.Form.Clone()
	in[PosesTuneField] = "attack:shot"
	if err := save(in, Sent{}); err != nil || !strings.Contains(d.Form.Get(PosesTuneField), "attack:shot") {
		t.Fatalf("kind of attack: %v %q", err, d.Form.Get(PosesTuneField))
	}
	refused("generate without a sheet", save(d.Form, Sent{Poses: &PosesSent{Generate: true}}), "poses_settings: From pose sheets: the idle sheet and the attack sheet come first")

	// The idle sheet: kept, the animation still the template's.
	refused("a sheet of three poses", save(d.Form, send("attack", spritetest.Attack(3))), "poses_image_attack: Attack sheet: 3 separate poses found, 8 expected")
	if err := save(d.Form, send("idle", idle)); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if file, _ := d.File("anime"); file.Source == SourcePoses || !f.exists(SpriteDir+"/"+shaHex(idle)+".png") {
		t.Fatalf("after the idle sheet: %+v", file)
	}
	st, ok := f.s.UnitPoses(ctx, d, nil)
	if !ok || st.Ready || st.Active || !st.Sheets[0].Has || st.Sheets[0].W != spritetest.IdleW || st.Sheets[1].Has || st.Template != 32 || st.Foot != 32 || st.Large != unitsprite.LargeTall || st.Params.Attack != unitsprite.AttackShot {
		t.Fatalf("state: %+v", st)
	}
	refused("generate with one sheet", save(d.Form, Sent{Poses: &PosesSent{Generate: true}}), "are both needed")
	if _, err := f.s.UnitPosesPreview(ctx, d.ID, "atk", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("preview with one sheet: %v", err)
	}

	// The attack sheet: the animation is made, ready.
	if err := save(d.Form, send("attack", atk)); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if !filesReady(t, f, d) {
		t.Fatalf("%s (%s)", d.Verdict, d.VerdictText)
	}
	for _, slot := range []string{"anime", "cgg", "cgs-idle", "cgs-move", "cgs-atk"} {
		if file, _ := d.File(slot); file.Source != SourcePoses {
			t.Errorf("%s: source %q", slot, file.Source)
		}
	}
	if st, _ = f.s.UnitPoses(ctx, d, nil); !st.Ready || !st.Active || st.Locked {
		t.Fatalf("state: %+v", st)
	}
	if atk := seqOf(t, f, d, "atk"); atk.Layout.Ticks < 26 || atk.Layout.Origin.Y < 32 {
		t.Fatalf("attack: %+v", atk.Layout)
	}

	// The same settings, written otherwise: nothing changes. The effects, then a size: redone.
	in = d.Form.Clone()
	in[PosesTuneField] = "attack:shot|advance:16"
	rev = d.Revision
	if err := save(in, Sent{}); err != nil || d.Revision != rev {
		t.Fatalf("same settings: %v, revision %d", err, d.Revision)
	}
	first, _ := d.File("anime")
	if err := save(d.Form, send("effects", fx)); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	second, _ := d.File("anime")
	in = d.Form.Clone()
	in[PosesTuneField] = "attack:strike|size:80"
	if err := save(in, Sent{}); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	third, _ := d.File("anime")
	if first.SHA == second.SHA || second.SHA == third.SHA || seqOf(t, f, d, "idle").Layout.Origin.Y < 80 {
		t.Fatalf("redone: %s %s %s", first.SHA, second.SHA, third.SHA)
	}
	in = d.Form.Clone()
	in[PosesTuneField] = "size:9|attack:dance"
	refused("settings", save(in, Sent{}), "poses_size: Pose sheets, size: an integer from 32 to 256")

	// The previews: other settings, nothing written; the sheets reduced; the reference images.
	for name, tune := range map[string]string{"idle": "", "atk": "attack:spell|effects:40", "sheet-idle": "", "sheet-effects": "", "model": "", "style": ""} {
		b, err := f.s.UnitPosesPreview(ctx, d.ID, name, tune)
		if name == "style" { // the test game has none of the style units
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("style: %v", err)
			}
			continue
		}
		if err != nil || !bytes.HasPrefix(b, []byte("\x89PNG")) {
			t.Errorf("preview %s: %v", name, err)
		}
	}
	if _, err := f.s.UnitPosesPreview(ctx, d.ID, "sheet-wings", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown sheet: %v", err)
	}
	if _, err := f.s.UnitPosesPreview(ctx, d.ID, "atk", "size:1"); err == nil || !strings.Contains(enErr(err), "Size") {
		t.Errorf("rejected settings: %v", err)
	}

	// Another way takes the animation; "Generate" takes it back; two at once are refused.
	if err := save(d.Form, Sent{Sprite: &SpriteSent{Name: "s.png", Data: spritePNG(t, cRed)}}); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if st, _ = f.s.UnitPoses(ctx, d, nil); st.Active || !st.Ready {
		t.Fatalf("after the sprite: %+v", st)
	}
	refused("two ways", save(d.Form, Sent{Sprite: &SpriteSent{Generate: true}, Poses: &PosesSent{Generate: true}}), "send one or the other")
	refused("frames", save(d.Form, Sent{Frames: framesOf(t), Poses: &PosesSent{Generate: true}}), "The pose sheets and the frame-by-frame import")
	refused("a sprite sheet", save(d.Form, Sent{Poses: &PosesSent{Generate: true}, Files: []SentFile{{Name: "unit_anime_10011.png", Data: pngOf(t, 8, 8, 200)}}}), "which the pose sheets already make")
	if err := save(d.Form, Sent{Poses: &PosesSent{Generate: true}}); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if st, _ = f.s.UnitPoses(ctx, d, nil); !st.Active {
		t.Fatal("\"Generate\" did not take the animation back")
	}

	// Another idle sheet: the first one leaves the overlay; the sprite stays.
	other := spritetest.Idle(3)
	if err := save(d.Form, send("idle", other)); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if f.exists(SpriteDir+"/"+shaHex(idle)+".png") || !f.exists(SpriteDir+"/"+shaHex(other)+".png") || !f.exists(SpriteDir+"/"+d.Form.Get(SpriteField)+".png") {
		t.Fatal("the kept images")
	}

	// A copy has the files, not the sheets.
	dup, err := f.s.Duplicate(ctx, f.actor, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if file, ok := dup.File("anime"); !ok || file.Width == 0 || dup.Form.Get(PosesSheetPrefix+"idle") != "" || dup.Form.Get(PosesTuneField) != "" {
		t.Fatalf("copy: %+v %q", file, dup.Form.Get(PosesTuneField))
	}

	// A lost sheet says so; published, nothing is made any more.
	p := f.s.spritePath(d.Form.Get(PosesSheetPrefix + "attack"))
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	refused("lost sheet", save(d.Form, Sent{Poses: &PosesSent{Generate: true}}), "poses_image_attack: Attack sheet: no longer in the overlay")
	if st, _ = f.s.UnitPoses(ctx, d, nil); !st.Sheets[1].Missing || st.Ready {
		t.Fatalf("state of the lost sheet: %+v", st)
	}
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_files SET published_at = 1 WHERE draft_id = $1 AND slot = 'cgg';", d.ID); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	refused("published", save(d.Form, send("attack", atk)), "poses_settings: Pose sheets rejected: \"Frame layout (CGG)\" is published")
}

// TestPosesDelete: a deleted draft takes its sheets with it, except those another draft names.
func TestPosesDelete(t *testing.T) {
	f := unitFixture(t)
	idle, atk := spritetest.Idle(4), spritetest.Attack(8)
	make1 := func(id string, sheets map[string][]byte) *Draft {
		form, err := f.s.NewForm(ctx, "unit", "10011")
		if err != nil {
			t.Fatal(err)
		}
		form["id"], form["name"] = id, "Unit "+id
		d, err := f.s.CreateWith(ctx, f.actor, "unit", form, Sent{Poses: &PosesSent{Sheets: sheets}})
		if err != nil {
			t.Fatal(fieldErrors(err), err)
		}
		return d
	}
	a := make1("910051", map[string][]byte{"idle": idle, "attack": atk})
	make1("910061", map[string][]byte{"idle": idle})
	if file, ok := a.File("cgs-atk"); !ok || file.Source != SourcePoses {
		t.Fatalf("made at the creation: %+v", file)
	}
	if err := f.s.Delete(ctx, f.actor, a.ID, a.Revision); err != nil {
		t.Fatal(err)
	}
	if !f.exists(SpriteDir+"/"+shaHex(idle)+".png") || f.exists(SpriteDir+"/"+shaHex(atk)+".png") {
		t.Fatal("the sheets after the deletion")
	}
}

// TestGenerationPoses: the three sheets as targets of the image generation: their references, in the
// order the prompts name them, and "use".
func TestGenerationPoses(t *testing.T) {
	f := unitFixture(t)
	// A style unit in the game: the files of 10011 under its id.
	content := filepath.Join(f.game, "content", "unit")
	for _, c := range [][2]string{{"img/unit_anime_%.png", ""}, {"cgg/unit_cgg_%.csv", ""}, {"cgs/unit_idle_cgs_%.csv", ""}, {"cgs/unit_atk_cgs_%.csv", ""}} {
		b, err := os.ReadFile(filepath.Join(content, strings.Replace(c[0], "%", "20011", 1)))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(content, strings.Replace(c[0], "%", "10017", 1)), b)
	}
	small, large := styleSmall, styleLarge
	styleSmall, styleLarge = []string{"10011", "10017", "999999"}, []string{"20011"}
	t.Cleanup(func() { styleSmall, styleLarge = small, large })

	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	form[PosesTuneField] = "attack:spell|size:70"
	d, err := f.s.Create(ctx, f.actor, "unit", form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	_, tgt, err := f.s.GenerationTarget(ctx, d.ID, "poses/idle")
	if err != nil || tgt.Sheet != "idle" || tgt.W != 2048 || tgt.H != 1360 || tgt.Attack != "spell" || tgt.Tall != 70 {
		t.Fatalf("target: %+v %v", tgt, err)
	}
	refs := func(slot string) []GenReference {
		t.Helper()
		out, err := f.s.GenerationReferences(ctx, d.ID, slot)
		if err != nil {
			t.Fatalf("%s: %v", slot, err)
		}
		for _, r := range out {
			if b, err := f.s.GenerationReferenceData(ctx, d.ID, r.Key); err != nil {
				t.Errorf("%s: %v", r.Key, err)
			} else if _, err := png.DecodeConfig(bytes.NewReader(b)); err != nil {
				t.Errorf("%s: %v", r.Key, err)
			}
		}
		return out
	}
	// The template's own line (10011) is left out of the style, and the unit the game lacks.
	idle := refs("poses/idle")
	if refKeys(idle) != "game:unit/img/unit_ills_full_10011.png poses:style" || idle[1].Source != "sprites:10017,20011" || !idle[1].Whole || idle[0].Whole {
		t.Fatalf("idle references: %+v", idle)
	}
	// Mounted or massive: the size and the units shown for the style follow.
	env := f.s.env(ctx)
	if ids, _ := f.s.styleUnits(env, Form{"template": "10011", PosesTuneField: "build:large"}); strings.Join(ids, ",") != "20011,10017" {
		t.Fatalf("style of a massive unit: %v", ids)
	}
	k, _ := f.s.Kind("unit")
	if tg := f.s.posesTargets(env, k, &Draft{ID: d.ID, Kind: "unit", Form: Form{"id": d.Form.Get("id"), "template": "10011", PosesTuneField: "build:large"}}); len(tg) != 3 || !tg[0].Large || tg[0].Tall != unitsprite.LargeTall {
		t.Fatalf("targets of a massive unit: %+v", tg)
	}
	if keys := refKeys(refs("poses/effects")); keys != "game:unit/img/unit_ills_full_10011.png" {
		t.Fatalf("effects references: %s", keys)
	}
	if _, err := f.s.GenerationReferences(ctx, d.ID, "poses/attack"); err == nil || !strings.Contains(err.Error(), "put an idle sheet into the draft first") {
		t.Fatalf("attack without an idle sheet: %v", err)
	}
	if _, err := f.s.GenerationReferenceData(ctx, d.ID, "poses:../x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown reference: %v", err)
	}

	// "Use": refused when the poses are not there, kept otherwise; made with the second sheet.
	if _, err := f.s.UseGenerated(ctx, f.actor, d.ID, "poses/idle", spritetest.Effects(0), strings.Repeat("a", 64), false); err == nil || !strings.Contains(err.Error(), "remove its background first") {
		t.Fatalf("opaque sheet: %v", err)
	}
	res, err := f.s.UseGenerated(ctx, f.actor, d.ID, "poses/idle", spritetest.Idle(4), strings.Repeat("a", 64), false)
	if err != nil || res.Sheet != "idle" || res.Animated || res.SHA != shaHex(spritetest.Idle(4)) || res.Fit.W != spritetest.IdleW {
		t.Fatalf("idle used: %+v %v", res, err)
	}
	if keys := refKeys(refs("poses/attack")); keys != "poses:model poses:style" {
		t.Fatalf("attack references: %s", keys)
	}
	res, err = f.s.UseGenerated(ctx, f.actor, d.ID, "poses/attack", spritetest.Attack(8), strings.Repeat("b", 64), false)
	if err != nil || !res.Animated {
		t.Fatalf("attack used: %+v %v", res, err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	if file, ok := d.File("anime"); !ok || file.Source != SourcePoses || d.Form.Get(PosesTuneField) == "" {
		t.Fatalf("animation: %+v", file)
	}
	// A published animation is never replaced; the artwork still can be.
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_files SET published_at = 5 WHERE draft_id = $1 AND slot = 'anime';", d.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.GenerationTarget(ctx, d.ID, "poses/idle"); err == nil || !strings.Contains(err.Error(), "is published") {
		t.Fatalf("frozen: %v", err)
	}
	if g, _ := f.s.GenerationDraft(ctx, d.ID); g.Targets[0].Frozen || !g.Targets[1].Frozen {
		t.Fatalf("frozen flags: %+v", g.Targets)
	}
}

// TestModelTimingStays: the template's attack move type says whether the unit attacks from its place.
func TestModelTimingStays(t *testing.T) {
	f := unitFixture(t)
	env := f.s.env(ctx)
	for id, want := range map[string]bool{"10011": false, "20011": true, "": false} {
		if got := f.s.modelTiming(env, id).Stays; got != want {
			t.Errorf("template %q: stays %v, want %v", id, got, want)
		}
	}
}
