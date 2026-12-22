package mcpadmin

import (
	"strings"
	"testing"

	"bfserver/internal/diag"
	"bfserver/internal/mcpkeys"
)

// TestDiagThemesTools checks the plan and the review, a proposal and its refusals included;
// nothing is written.
func TestDiagThemesTools(t *testing.T) {
	e := themesEnv(t, false)
	base := e.h.cfg
	base.Diag = diag.New(diag.Config{DB: base.DB, Themes: base.Themes, Log: quiet})
	e2 := newEnv(t, func(cfg *Config) { cfg.Themes, cfg.Diag = base.Themes, base.Diag }, false)
	_, secret := e2.key(mcpkeys.ScopeThemesRead)
	cs, err := e2.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	out, msg := callTool(t, cs, "themes_plan", nil)
	if msg != "" || !strings.Contains(toJSON(out), `"reason":"default"`) {
		t.Fatalf("themes_plan: %s %s", msg, toJSON(out))
	}
	if _, msg = callTool(t, cs, "themes_plan", map[string]any{"weeks": 99}); !strings.Contains(msg, "weeks") {
		t.Errorf("99 weeks: %q", msg)
	}
	out, msg = callTool(t, cs, "theme_review", map[string]any{"preset": "christmas2016", "proposal": map[string]any{"rule": "yearly", "start": "12-24 00:00", "end": "12-26 23:59"}})
	if msg != "" || !strings.Contains(toJSON(out), "theme.file_missing") || !strings.Contains(toJSON(out), `"summary":`) {
		t.Fatalf("theme_review: %s %s", msg, toJSON(out))
	}
	if out, msg = callTool(t, cs, "theme_review", map[string]any{"preset": "christmas2016", "proposal": map[string]any{"rule": "now"}}); msg != "" {
		t.Errorf("now: %s %s", msg, toJSON(out))
	}
	for name, args := range map[string]map[string]any{
		"neither":         {},
		"no proposal":     {"preset": "christmas2016"},
		"unknown rule":    {"preset": "christmas2016", "proposal": map[string]any{"rule": "someday"}},
		"unreadable date": {"preset": "christmas2016", "proposal": map[string]any{"rule": "window", "start": "soon", "end": "later"}},
		"unknown theme":   {"theme": 99},
	} {
		if _, msg := callTool(t, cs, "theme_review", args); msg == "" {
			t.Errorf("%s: accepted", name)
		}
	}
	if l, _ := base.Themes().List(ctx); len(l) != 0 {
		t.Error("a review wrote a theme")
	}
}
