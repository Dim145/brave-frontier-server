package gifts

import (
	"net/http"
	"net/url"
	"testing"

	"bfserver/internal/forge"
)

// TestComebackEditor: the comeback gift editor (extension X29): rejections next to their
// field, dry run, write in the server's strict format, reread, off, reset to defaults, viewer.
func TestComebackEditor(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	const path = "/gifts/comeback"
	// Without a file nothing is given: the form says so ("off"), as the values in force.
	checkPage(t, "page", b.get(path), 200, "Comeback gift", `name="days" value="14"`, `name="gift0_type"`,
		`<option value="gems">gems</option>`, "server/comeback_gift.json", `<option value="off" selected>`)
	checkPage(t, "tab", b.get("/gifts/starter"), 200, `href="/gifts/comeback"`)

	// Rejections: absence, text, unknown unit, count out of bounds, unknown type.
	r := b.post(path, path, url.Values{"op": {"save"}, "enabled": {"on"}, "days": {"1"}, "text": {""},
		"gift0_type": {"unit"}, "gift0_id": {"abc"}, "gift0_n": {"1"},
		"gift1_type": {"gems"}, "gift1_n": {"10000"}, "gift2_type": {"cake"}, "gift2_n": {"1"}})
	checkPage(t, "rejection", r, 422, "Absence: a whole number from 2 to 365.",
		"Gift text: from 1 to 200 characters, without a line break or a tab.", "Gift 1: &#34;id&#34; required and valid for the type unit.", `id="gift0_id-err"`,
		"Gift 2: count: between 1 and 9999 for gems.", "Gift 3: unknown gift type", `id="gift2_type-err"`)
	r = b.post(path, path, url.Values{"op": {"save"}, "enabled": {"on"}, "days": {"7"}, "text": {"Hi"}})
	checkPage(t, "no gift", r, 422, "Add at least one gift.")
	if got := e.read("server/comeback_gift.json"); got != "" {
		t.Fatalf("a rejection wrote the file: %s", got)
	}

	ok := url.Values{"op": {"check"}, "enabled": {"on"}, "days": {"7"}, "text": {"Welcome back!"},
		"gift0_type": {"gems"}, "gift0_n": {"5"}, "gift3_type": {"item"}, "gift3_id": {"21000"}, "gift3_n": {"2"}}
	checkPage(t, "dry run", b.post(path, path, ok), 200, "Comeback gift: no comeback gift → ×5 gems, ×2 item 21000")
	if got := e.read("server/comeback_gift.json"); got != "" {
		t.Fatalf("the dry run wrote the file: %s", got)
	}
	ok.Set("op", "save")
	if r = b.post(path, path, ok); r.code != http.StatusSeeOther || r.loc != path+"?done=saved" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, r.body)
	}
	got := e.read("server/comeback_gift.json")
	p := forge.ParseComebackGift([]byte(got))
	if p.Gift == nil || !p.Gift.Enabled || p.Gift.AbsentDays != 7 || p.Gift.Text != "Welcome back!" || len(p.Gift.Gifts) != 2 ||
		p.Gift.Gifts[0] != (forge.ComebackGiftLine{Type: "gems", Count: 5}) ||
		p.Gift.Gifts[1] != (forge.ComebackGiftLine{Type: "item", ID: "21000", Count: 2}) {
		t.Fatalf("comeback_gift.json: %s\n%+v", got, p)
	}
	checkPage(t, "reread", b.get(path), 200, `name="days" value="7"`, `name="gift1_id" value="21000"`, "<strong>Potion</strong>",
		`<option value="on" selected>`)

	// Off: the file stays, the gift is not given.
	ok.Set("enabled", "off")
	ok.Del("base")
	if r = b.post(path, path, ok); r.code != http.StatusSeeOther {
		t.Fatalf("off: %d\n%s", r.code, r.body)
	}
	if p := forge.ParseComebackGift([]byte(e.read("server/comeback_gift.json"))); p.Gift == nil || p.Gift.Enabled {
		t.Fatalf("off: %+v", p)
	}

	// A viewer reads, writes nothing.
	v := e.viewer()
	checkPage(t, "viewer", v.get(path), 200, "Comeback gift")
	if r = v.post(path, path, ok); r.code != http.StatusForbidden {
		t.Errorf("write by a viewer: %d", r.code)
	}

	// Reset to defaults: the file leaves the overlay.
	if r = b.post(path, path, url.Values{"op": {"default"}}); r.code != http.StatusSeeOther {
		t.Fatalf("defaults: %d", r.code)
	}
	if got := e.read("server/comeback_gift.json"); got != "" {
		t.Fatalf("file still there: %s", got)
	}
	checkPage(t, "defaults", b.get(path), 200, `name="days" value="14"`, `<option value="off" selected>`)
}
