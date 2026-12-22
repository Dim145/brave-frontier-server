package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"regexp"
	"testing"
)

// gameCSSHash is the SHA-256 of the served game.css bundle. The in-game pages (WebView) share
// their tokens and components with the admin, whose look is redefined in admin-only sheets
// (admin-tokens.css, admin-theme.css…): a change of a shared sheet shows here first. Update the
// value only for a change meant for the game, checked on the client.
const gameCSSHash = "179cdc0fc1dba7b7dab6d869909942b31dce6b0e3edb544b3458188a87394ac1"

func TestGameCSSUnchanged(t *testing.T) {
	a := newEngine(t).Assets()
	f, ok := a.files[a.URL("game.css")]
	if !ok {
		t.Fatal("no game.css bundle")
	}
	sum := sha256.Sum256(f.body)
	if got := hex.EncodeToString(sum[:]); got != gameCSSHash {
		t.Errorf("game.css changed: %s, expected %s", got, gameCSSHash)
	}
}

// WCAG contrasts of the admin's token layer (admin-tokens.css): every text colour on every
// surface it sits on at 4.5:1, the edge of the fields and the marks at 3:1.
func TestAdminTokenContrast(t *testing.T) {
	tokens := map[string]string{}
	for _, f := range []string{"static/css/tokens.css", "static/css/admin-tokens.css"} {
		css, err := fs.ReadFile(staticFS, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`(--(?:bf|color|place)-[a-z0-9-]+):\s*(#[0-9a-fA-F]{6});`).FindAllStringSubmatch(string(css), -1) {
			tokens[m[1]] = m[2]
		}
	}
	check := func(fg, bg string, min float64) {
		if tokens[fg] == "" || tokens[bg] == "" {
			t.Errorf("token %s or %s missing", fg, bg)
			return
		}
		if r := contrast(tokens[fg], tokens[bg]); r < min {
			t.Errorf("%s (%s) on %s (%s): %.2f:1 < %.1f", fg, tokens[fg], bg, tokens[bg], r, min)
		}
	}
	surfaces := []string{"--bf-night-950", "--bf-night-900", "--bf-navy-800", "--bf-navy-700", "--bf-navy-600", "--color-menu"}
	for _, bg := range surfaces {
		for _, fg := range []string{"--bf-ink-50", "--bf-ink-200", "--bf-ink-400", "--bf-gold-300", "--bf-gold-400", "--bf-blue-300",
			"--bf-ok", "--bf-warn", "--bf-err", "--bf-info", "--bf-el-fire", "--bf-el-water", "--bf-el-earth", "--bf-el-thunder",
			"--bf-el-light", "--bf-el-dark", "--bf-rarity-silver", "--bf-rarity-gold", "--bf-rarity-6", "--bf-rarity-7", "--bf-rarity-omni"} {
			check(fg, bg, 4.5)
		}
	}
	for _, p := range [][2]string{{"--bf-gold-400", "--color-select"}, {"--bf-ink-400", "--color-select"}, {"--bf-ink-200", "--color-calm"},
		{"--bf-ink-400", "--color-calm"}, {"--bf-info", "--color-calm"}, {"--bf-ok", "--color-calm-ok"}, {"--bf-ink-400", "--color-calm-ok"},
		{"--bf-warn", "--color-calm-warn"}, {"--bf-ink-50", "--color-calm-warn"}, {"--bf-err", "--color-calm-err"},
		{"--bf-gold-ink", "--bf-gold-400"}, {"--bf-gold-ink", "--bf-gold-300"}, {"--bf-night-900", "--bf-red-500"}, {"--bf-night-900", "--bf-warn"}} {
		check(p[0], p[1], 4.5)
	}
	for _, place := range []string{"home", "players", "schedule", "talk", "create", "economy", "server"} {
		check("--place-"+place, "--bf-navy-700", 4.5) // the guide's name
	}
	for _, bg := range surfaces[:4] {
		check("--bf-line-500", bg, 3)
	}
}
