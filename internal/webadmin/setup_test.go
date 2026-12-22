package webadmin

import (
	"context"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/diag"
)

// Every step of internal/diag/setup.go has its texts.
func TestSetupTexts(t *testing.T) {
	src, err := os.ReadFile("../diag/setup.go")
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]bool{}
	for _, m := range regexp.MustCompile(`Code: "(setup\.[a-z_]+)"`).FindAllStringSubmatch(string(src), -1) {
		codes[m[1]] = true
		if _, ok := setupTexts[m[1]]; !ok {
			t.Errorf("%s has no text", m[1])
		}
	}
	if len(codes) != len(setupTexts) {
		t.Errorf("%d codes, %d texts", len(codes), len(setupTexts))
	}
}

func TestSetupBlock(t *testing.T) {
	st := diag.Setup{Steps: []diag.SetupStep{{Code: "setup.tables", Done: true}, {Code: "setup.backups", Facts: diag.Facts{Reason: "backup.no_destination"},
		Action: &diag.Action{Path: "/system"}}}, Done: 1}
	e := newEnv(t, func(cfg *Config) { cfg.Setup = func(context.Context) diag.Setup { return st } })
	b := e.ownerBrowser()
	if body := b.get("/").body; !strings.Contains(body, `class="setup"`) || !strings.Contains(body, "Set up the backups") || !strings.Contains(body, "No destination is chosen") || strings.Contains(body, "Put this away") {
		t.Fatalf("first steps absent:\n%.2000s", body)
	}
	// One line, folded as soon as a step is done.
	if body := b.get("/").body; !strings.Contains(body, `<details class="setup">`) || strings.Count(body, `<i class="on"></i>`) != 1 || !strings.Contains(body, "1 of 2 done") {
		t.Error("the block is not folded in one line")
	}
	st.Steps[0].Done, st.Done = false, 0
	e.web.dropStates()
	if body := b.get("/").body; !strings.Contains(body, `<details class="setup" open>`) {
		t.Error("the block is not open while nothing is done")
	}
	st.Steps[0].Done = true
	// All done: it can be put away…
	st.Steps[1].Done, st.Done = true, 2
	b.post("/", "/preferences", url.Values{"menu": {"tasks"}, "next": {"/"}}) // any write reads the state again
	e.web.dropStates()
	if body := b.get("/").body; !strings.Contains(body, "Put this away") {
		t.Fatal("no way to put the block away once all is done")
	}
	b.post("/", "/preferences", url.Values{"setup": {"hidden"}, "next": {"/"}})
	if body := b.get("/").body; strings.Contains(body, `class="setup"`) {
		t.Error("the block is still there")
	}
	// …and it comes back when a point stops being true.
	st.Steps[1].Done, st.Done = false, 1
	e.web.dropStates()
	if body := b.get("/").body; !strings.Contains(body, "Set up the backups") {
		t.Error("the block does not come back")
	}
}
