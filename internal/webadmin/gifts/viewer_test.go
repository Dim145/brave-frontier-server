package gifts

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var postFormRe = regexp.MustCompile(`(?s)<form[^>]*method="post"[^>]*action="([^"]*)".*?</form>`)

// TestViewerPages opens every page of the module as a viewer: they read all of it (the settings as
// read-only fields), and nothing that writes can be sent.
func TestViewerPages(t *testing.T) {
	e := newEnv(t)
	e.owner().draft(gemsOf("Test gift", "5"), url.Values{"audience": {"all"}}, url.Values{"rhythm": {"now"}})
	v := e.viewer()
	for _, path := range []string{"/gifts", "/gifts/campaigns/1", "/gifts/settings", "/gifts/capture", "/gifts/starter", "/gifts/comeback", "/gifts/boss"} {
		r := v.get(path)
		checkPage(t, "viewer "+path, r, 200)
		_, main, _ := strings.Cut(r.body, "<main")
		for _, f := range postFormRe.FindAllStringSubmatch(main, -1) {
			if f[1] != "/preferences" && strings.Contains(f[0], `type="submit"`) {
				t.Errorf("viewer %s: a form can be sent to %s", path, f[1])
			}
		}
		if strings.Contains(main, "btn-gold") {
			t.Errorf("viewer %s: a main action is offered", path)
		}
	}
}
