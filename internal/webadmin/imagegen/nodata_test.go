package imagegen

import (
	"net/http"
	"strings"
	"testing"

	"bfserver/internal/adminauth"
)

// TestNothingSetUp: neither a key, nor an overlay root, nor a worker, nor a workshop: every page
// answers, for the owner and the viewer, and says what to set up and who can.
func TestNothingSetUp(t *testing.T) {
	e := newEnv(t, false)
	e.root = ""
	owner, viewer := e.owner(), e.as("vic", adminauth.RoleViewer)
	for _, p := range []string{path, path + "?draft=7", path + "?page=9", path + "/settings", path + "/workflows", path + "/generate",
		path + "/generate?draft=7&slot=unit_ills_full_1.png", path + "/jobs/1", path + "/files/none.png", path + "/imagegen.js"} {
		for who, b := range map[string]*browser{"owner": owner, "viewer": viewer} {
			if r := b.get(p); r.code >= http.StatusInternalServerError {
				t.Errorf("%s (%s): %d", p, who, r.code)
			}
		}
	}
	for b, wants := range map[*browser][]string{
		owner:  {"Nothing can be drawn yet", "a server of your own", "Open the settings", "No overlay root (BF_BALANCE_ROOT)"},
		viewer: {"Nothing can be drawn yet", "an owner sets it in the settings"},
	} {
		body := b.get(path).body
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%q missing", want)
			}
		}
	}
	if strings.Contains(viewer.get(path).body, `href="/imagegen/settings"`) {
		t.Error("the viewer is sent to the settings, which are the owner's")
	}
	if body := owner.get(path + "/generate").body; !strings.Contains(body, "What to set up") {
		t.Error("the form does not say where to set the key")
	}
}
