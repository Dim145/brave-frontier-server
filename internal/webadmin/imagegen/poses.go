package imagegen

// The pose sheets of a unit's battle animation (batch IG7, docs/web/imagegen.md § "Pose sheets"):
// the texts prefilled for the three sheets, and what their form and their job change. The texts are
// those of the pilots of 2026-12-25 (a private study § 20 and 21), which gave
// sheets the workshop cuts without help; the poses and the effects they ask for, in this order, are
// the ones the scores of internal/unitsprite (poses_score.go) play.

import (
	"fmt"
	"strings"

	"bfserver/internal/i18n"
	ig "bfserver/internal/imagegen"
	"bfserver/internal/unitsprite"
	"bfserver/internal/webadmin"
	"bfserver/internal/workshop"
)

// sheetOf returns the pose sheet a slot path names ("idle"…; "": an artwork).
func sheetOf(slot string) string {
	kind, ok := strings.CutPrefix(slot, workshop.PosesTarget)
	if !ok {
		return ""
	}
	return kind
}

// sheetReasoning is the reasoning effort asked for a pose sheet, of a model that has one (the
// pilots': the grid, the poses and the scale come out right).
const sheetReasoning = "high"

// sheetModel returns the model a pose sheet's form opens on: the default model when it runs on a
// local server (free) or draws a transparent background itself, otherwise the first enabled model
// that does (GPT Image, the model of the pilots: it keeps the grid, for less than the others).
func (m *module) sheetModel(st ig.Settings, def ig.Model) ig.Model {
	alpha := func(md ig.Model) bool {
		fam, ok := m.s.Family(md)
		return ok && fam.Caps.Transparency
	}
	if ig.IsLocal(def.Provider) || alpha(def) {
		return def
	}
	for _, md := range st.Enabled() {
		if !ig.IsLocal(md.Provider) && alpha(md) {
			return md
		}
	}
	return def
}

// slotKind returns what a slot path holds, as shown in the lists.
func slotKind(c *webadmin.Ctx, slot string) string {
	switch kind := sheetOf(slot); {
	case kind != "":
		return c.Text(workshop.SheetTitle(kind))
	case isAlt(slot):
		return c.T("alternate artwork")
	}
	return c.T("artwork")
}

// useLabel returns the button that puts a candidate into a slot.
func useLabel(slot string) i18n.Msg {
	switch sheetOf(slot) {
	case unitsprite.SheetIdle:
		return tr.N("Use as idle sheet")
	case unitsprite.SheetAttack:
		return tr.N("Use as attack sheet")
	case unitsprite.SheetEffects:
		return tr.N("Use as effects sheet")
	}
	if isAlt(slot) {
		return tr.N("Use as alternate artwork")
	}
	return tr.N("Use as artwork")
}

// attackMoments are the eight poses of an attack sheet, by kind of attack.
var attackMoments = map[string][8]string{
	unitsprite.AttackStrike: {
		"battle stance, exactly as in image 1",
		"wind-up: weight on the back foot, the weapon lifted up behind the head, on the right",
		"top of the swing: on tiptoe, weapon vertical above the head, body stretched",
		"strike: big step to the left, the weapon comes down in front, its head on the left at chest height, body lunging, hair left behind",
		"end of the first swing: crouched low, the head of the weapon near the ground on the left",
		"second strike: the weapon sweeps back up, its head high on the left, body rising",
		"thrust: the weapon held horizontal, pushed straight to the left at arm's length, back leg stretched",
		"back to the battle stance, exactly as in image 1"},
	unitsprite.AttackShot: {
		"battle stance, exactly as in image 1",
		"the weapon is raised towards the left, body turned to the side",
		"aiming to the left: weapon level at shoulder height, body steady, arm drawn back",
		"first shot: the weapon pointed straight to the left, arms stretched, hair thrown back",
		"recoil: leaning back, weight on the back foot, the tip of the weapon slightly raised",
		"aiming again, lower: knees bent, weapon level to the left",
		"second, powerful shot: legs wide apart, the weapon pushed to the left, hair and clothes blown back to the right",
		"back to the battle stance, exactly as in image 1"},
	unitsprite.AttackSpell: {
		"battle stance, exactly as in image 1",
		"start of the spell: head lowered, the weapon or the hands brought against the chest",
		"gathering power: the weapon or both arms raised high above the head, hair and clothes lifted by the wind",
		"casting: a step to the left, the weapon or the arm thrown forward, pointing to the left",
		"holding the spell: leaning forward, arm still stretched to the left, hair blown back",
		"gathering again: crouched, the weapon or the hands drawn back on the right",
		"final cast: big step to the left, both arms pushed forward to the left, body stretched",
		"back to the battle stance, exactly as in image 1"},
}

// attackEffects are the eight effects of an effects sheet, by kind of attack ("%s": the matter).
var attackEffects = map[string][8]string{
	unitsprite.AttackStrike: {
		"a wide crescent slash of %s, swung from the top right down to the left, thick white core, start of the swing",
		"the same crescent slash at its fullest",
		"the same slash breaking up into shreds",
		"a star-shaped burst of %s hitting to the left, white core",
		"a ball of %s",
		"the same ball exploding",
		"a low wave of %s running along the ground, seen from the side",
		"a few small sparks"},
	unitsprite.AttackShot: {
		"a small flash of %s, starting",
		"the same flash at its brightest, star shaped, white core",
		"a projectile of %s flying to the left: bright white head on the left, long tail on the right",
		"a star-shaped burst of %s hitting to the left, white core",
		"a larger, heavier projectile of %s flying to the left",
		"a large round explosion of %s",
		"a low wave of %s running along the ground, seen from the side",
		"a few small sparks"},
	unitsprite.AttackSpell: {
		"a magic circle of %s lying flat on the ground, seen from the side as a wide flat ellipse, faint",
		"the same magic circle at its brightest",
		"a column of %s falling from the sky, vertical",
		"a star-shaped burst of %s, white core",
		"a ball of %s",
		"a large round explosion of %s",
		"a low wave of %s running along the ground, seen from the side",
		"a few small sparks"},
}

// elementMatter is what the effects of each element are made of (the English label of the
// element).
var elementMatter = map[string]string{
	"Fire":    "bright orange and red flames",
	"Water":   "clear cyan and blue water",
	"Earth":   "bright green wind and leaves",
	"Thunder": "yellow and pale gold lightning",
	"Light":   "golden and white holy light",
	"Dark":    "violet and magenta dark flames",
}

// numbered returns "(1) a; (2) b."
func numbered(list [8]string) string {
	parts := make([]string, len(list))
	for i, s := range list {
		parts[i] = fmt.Sprintf("(%d) %s", i+1, s)
	}
	return strings.Join(parts, "; ") + "."
}

// sheetPrompt returns the text prefilled for the pose sheet of dv (English): its references named in
// their order; what the workshop's cutting needs (separate figures, one scale, one ground line, a
// background it can remove); transparent: the model draws a transparent background itself.
func sheetPrompt(dv *draftView, transparent bool) string {
	style := ""
	for i, r := range dv.Refs {
		if r.Key == "poses:style" {
			style = fmt.Sprintf("image %d", i+1)
		}
	}
	background := "Background fully transparent, hard edges."
	if !transparent {
		background = "Background: one plain solid light grey (#E6E6E6) everywhere, to be cut out, hard edges."
	}
	end := "The same character and the same weapon at exactly the same scale in every cell, same colours, same details, always facing LEFT, feet on the same ground line in each row, whole body and whole weapon visible, no pose touching another one. " +
		"No motion trails, no effects, no ground shadow, no scenery, no grid lines, no text. " + background
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	switch dv.Sheet {
	case unitsprite.SheetEffects:
		matter := elementMatter[dv.element]
		if matter == "" {
			matter = "bright magic energy"
		}
		list := attackEffects[dv.Attack]
		for i, s := range list {
			list[i] = strings.ReplaceAll(s, "%s", matter)
		}
		line("Draw a sheet of attack effects for a 2D mobile RPG battle, in the colours and the theme of the character of image 1: %s. No character, no weapon.", matter)
		line("Layout: a strict grid of 4 columns and 2 rows, 8 equal cells, one effect per cell, centred, nothing touching the cell borders.")
		line("%s", numbered(list))
		b.WriteString("Style: painted game effects with glow, crisp shapes, bright saturated colours and white, very high contrast. They will be ADDED as light over the scene: the background is perfectly flat pure black (#000000) everywhere, and everything fades to black. No scenery, no text, no grid lines.")
	case unitsprite.SheetAttack:
		line("Draw a battle sprite sheet: one attack of ONE character of a 2D mobile RPG, in 8 successive moments.")
		s := "Image 1 is the approved battle sprite of the character, at rest and running: keep exactly the same design, proportions, size, thin outline, clear colours and level of detail, and the same weapon."
		if style != "" {
			s += " " + strings.ToUpper(style[:1]) + style[1:] + " shows OTHER characters of the same game: use it only for the style and the energy of the poses."
		}
		line("%s", s)
		line("Layout: a strict grid of 4 columns and 2 rows, 8 equal cells, one full-body pose per cell, centred, with empty space around it.")
		line("%s", numbered(attackMoments[dv.Attack]))
		b.WriteString(end)
	default:
		line("Draw a battle sprite sheet of ONE character for a 2D mobile RPG.")
		line("The character is the one of image 1, a splash artwork: take from it only the design (face, hair, headdress, outfit, and the mount if there is one). Do not draw the scenery, the effects or the companions around it.")
		line("Weapon: only what its hands hold in image 1 (chains, tails, ribbons and ornaments around the character are not weapons), complete, both ends visible in every cell; with nothing in its hands, bare hands.")
		s := "Style: "
		if style != "" {
			s = "Style, from " + style + " (OTHER characters of the same game; copy only the style and the proportions): "
		}
		s += fmt.Sprintf("hand-made pixel art for a small battle sprite, about %d pixels tall in the game. It must stay readable once reduced to that size: ", dv.Tall)
		if dv.Large { // the second pilot's
			s += "compact, stocky proportions with a big head, few large details instead of many small ones, few flat shades per colour, THIN dark outline, one game pixel wide, around the character only, no large black areas: dark parts are drawn in clear greys and blues, with bright edges."
		} else {
			s += "BIG head (one third of the body height), short legs, compact body, LARGE simple eyes with a dark upper lid and one white highlight, THIN dark outline, one game pixel wide, around the character only, no black areas inside the body, few flat shades per colour, light, luminous colours as in image 1, few large details instead of many small ones."
		}
		line("%s", s)
		line("Layout: a strict grid of 3 columns and 2 rows, 6 equal cells, one full-body pose per cell, centred, with empty space around it.")
		line("Cells 1 to 4 are the four successive frames of a slow breathing loop, battle stance, weapon held ready: (1) rest; (2) chest and head slightly up, hair and clothes start to lift; (3) highest point, hair and clothes lifted by the wind; (4) going back down. The feet, the legs and the weapon almost do not move between these four cells.")
		line("Cells 5 and 6 are two frames of a fast dash to the left, body leaning low forward, weapon trailing behind: (5) legs stretched; (6) legs gathered under the body.")
		b.WriteString(end)
	}
	return b.String()
}
