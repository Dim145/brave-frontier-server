package workshop

// A unit's battle animation generated from a sprite (batch UN5, docs/web/workshop.md § "UN5"): in
// the "Images and animations" step, the "From a sprite" mode: the sprite (a PNG on a transparent
// background), its settings (size, breathing, move, rush, lean, color and intensity of the
// lightning bolt), the template's hits the attack is timed on; on the draft, the preview of the
// three animations, which follows the tried settings (the script reloads the images; nothing is
// saved before "Generate and save" or "Save the draft").

import (
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"bfserver/internal/unitsprite"
	core "bfserver/internal/workshop"
)

// spriteView is a unit's "From a sprite" mode.
type spriteView struct {
	New bool
	// Has: a sprite is kept; Missing: named, no longer in the overlay; Active: the battle
	// animation comes from it; Locked: a file of the animation is published; CanWrite: the fields
	// are offered.
	Has, Missing, Active, Locked, CanWrite bool
	// W, H: the kept sprite, cropped; Auto: the proposed height for it.
	W, H, Auto int
	// SpriteSrc: the kept sprite; Seqs: the previews of the animations (Src without settings: the
	// draft's; the script adds the page's).
	SpriteSrc string
	Seqs      []spriteSeqView
	// The field values (those sent, after a rejection).
	Size, Respiration, Walk, Rush, Lean, Color, Intensity string
	Flip                                                  bool
	// SizeHint: the size help (the proposed height for the kept sprite).
	SizeHint string
	// Err: the rejections, by setting key, "image" (the sprite) and "settings" (the rest).
	Err map[string]string
	// The template's hits (in words), and the attack ruler: its duration, one mark per hit.
	HitsText string
	EndText  string
	Ruler    *rulerView
}

// spriteSeqView is the preview of a generated animation.
type spriteSeqView struct{ Name, Title, Src string }

// rulerView is the attack ruler (a drawing): its length, one diamond per hit.
type rulerView struct {
	Title string
	Marks []float64 // x positions of the hits, from 0 to 600
}

// Errs counts the rejected fields of the mode.
func (s *spriteView) Errs() int {
	if s == nil {
		return 0
	}
	return len(s.Err)
}

// spriteTune returns a sprite's settings sent by the page (sprite_<key>, in values), formatted
// for the hidden "sprite_settings" field; false: the page sends none.
func spriteTune(values url.Values) (string, bool) {
	return tuneOf(values, core.SpriteParamPrefix, unitsprite.Keys)
}

// tuneOf returns the settings sent by the page (prefix and each of keys, in values), formatted for
// their hidden field ("key:value|…"); false: the page sends none. An unchecked "flip" box is not
// sent: no.
func tuneOf(values url.Values, prefix string, keys []string) (string, bool) {
	found := false
	clean := strings.NewReplacer("|", "", ":", "")
	parts := make([]string, 0, len(keys))
	flip := "0"
	for _, key := range keys {
		v, ok := values[prefix+key]
		if !ok {
			continue // missing: the default value (an unchecked box: no)
		}
		found = true
		s := ""
		if len(v) > 0 {
			s = clean.Replace(strings.TrimSpace(v[0]))
		}
		if len(s) > 16 {
			s = s[:16]
		}
		if key == "flip" {
			flip = map[bool]string{true: "1", false: "0"}[s != "" && s != "0"]
			continue
		}
		parts = append(parts, key+":"+s)
	}
	return strings.Join(append(parts, "flip:"+flip), "|"), found
}

// attachedImage returns the first file attached to field field of a form (nil: none).
func attachedImage(r *http.Request, field string) (string, []byte, error) {
	if r.MultipartForm == nil {
		return "", nil, nil
	}
	for _, h := range r.MultipartForm.File[field] {
		if h.Filename == "" && h.Size == 0 {
			continue
		}
		file, err := h.Open()
		if err != nil {
			return "", nil, err
		}
		data, err := io.ReadAll(io.LimitReader(file, core.MaxFileBytes+1))
		file.Close()
		return h.Filename, data, err
	}
	return "", nil, nil
}

// spriteSent returns the sprite attached to a unit's form (sprite_image), and "Generate"
// (sprite_generate); nil: neither.
func spriteSent(r *http.Request) (*core.SpriteSent, error) {
	name, data, err := attachedImage(r, core.SpriteImageField)
	if err != nil {
		return nil, err
	}
	sp := &core.SpriteSent{Name: name, Data: data, Generate: r.PostFormValue("sprite_generate") != ""}
	if !sp.Generate && len(sp.Data) == 0 {
		return nil, nil
	}
	return sp, nil
}

// spriteOf returns the "From a sprite" mode of unit d (nil: new, from form form); nil: it is
// not a unit, or it has no animation slots.
func (m *module) spriteOf(r *http.Request, v *contentView, d *core.Draft, form core.Form) *spriteView {
	if v.Info.ID != "unit" || !v.Enabled {
		return nil
	}
	st, ok := m.svc().UnitSprite(r.Context(), d, form)
	if !ok {
		return nil
	}
	sv := &spriteView{New: d == nil, Has: st.Has, Missing: st.Missing, Active: st.Active, Locked: st.Locked, CanWrite: v.CanWrite,
		W: st.W, H: st.H, Auto: st.Auto, Err: map[string]string{}}
	p := st.Params
	sv.Size, sv.Flip, sv.Respiration, sv.Walk = "", p.Flip, strconv.Itoa(p.Breath), p.Walk
	if p.Height > 0 {
		sv.Size = strconv.Itoa(p.Height)
	}
	sv.Rush, sv.Lean, sv.Color, sv.Intensity = strconv.Itoa(p.Rush), strconv.Itoa(p.Lean), p.Hex(), strconv.Itoa(p.Intensity)
	if r.Method == http.MethodPost {
		if _, posted := spriteTune(r.PostForm); posted {
			get := func(key string) string { return strings.TrimSpace(r.PostFormValue(core.SpriteParamPrefix + key)) }
			sv.Size, sv.Respiration, sv.Walk, sv.Rush = get("size"), get("breath"), get("walk"), get("rush")
			sv.Lean, sv.Intensity, sv.Flip = get("lean"), get("intensity"), get("flip") != ""
			if c := get("color"); len(c) == 7 && c[0] == '#' {
				sv.Color = strings.ToLower(c)
			}
		}
	}
	for _, key := range append([]string{"image", "settings"}, unitsprite.Keys...) {
		if e := v.ErrFor(core.SpriteParamPrefix + key); e != "" {
			sv.Err[key] = e
		}
	}
	sv.SizeHint = v.tx(tr.N("Empty: proposed from the sprite. The game shows it at half size."))
	if st.Auto > 0 {
		sv.SizeHint = v.tx(tr.M("Empty: proposed from the sprite (%d for this one, of %d pixels). The game shows it at half size.", st.Auto, st.H))
	}
	if len(st.Hits) > 0 {
		sv.HitsText = listText(v, st.Hits)
	}
	if st.End > 0 {
		sv.EndText = ticksText(v, st.End)
	}
	if d != nil && st.Has {
		base := "/workshop/" + strconv.FormatInt(d.ID, 10) + "/preview/" + core.PreviewSprite
		sv.SpriteSrc = base
		for _, seq := range st.Seqs {
			sv.Seqs = append(sv.Seqs, spriteSeqView{Name: seq, Title: v.tx(core.SeqTitle(seq)), Src: base + "-" + seq})
		}
	}
	hits, end, marks := rulerOf(st.Hits, st.End)
	sv.Ruler = &rulerView{Title: v.tx(tr.M("The attack, from 0 to %d sixtieths: the bolt strikes at %s", end, listText(v, hits))), Marks: marks}
	return sv
}

// rulerOf returns the attack ruler of a template that hits at hits and lasts end (none, 0: the
// default ones): the hits, its end (the last hit plus 40 without one), one mark per hit.
func rulerOf(hits []int, end int) ([]int, int, []float64) {
	if len(hits) == 0 {
		hits = []int{unitsprite.DefaultHit}
	}
	if end <= hits[len(hits)-1] {
		end = hits[len(hits)-1] + 40
	}
	var marks []float64
	for _, h := range hits {
		marks = append(marks, 12+576*float64(h)/float64(end))
	}
	return hits, end, marks
}

// madeBy reports whether after has a file of source source that before (nil: none) had not.
func madeBy(before, after *core.Draft, source string) bool {
	for _, f := range after.Files {
		if f.Source != source {
			continue
		}
		if before == nil {
			return true
		}
		if was, had := before.File(f.Slot); !had || was.SHA != f.SHA {
			return true
		}
	}
	return false
}

// spriteDone returns the page code after a save that generates the sprite's animation
// ("sprite": one of its files is new); "" otherwise.
func spriteDone(before, after *core.Draft) string {
	if madeBy(before, after, core.SourceSprite) {
		return "sprite"
	}
	return ""
}
