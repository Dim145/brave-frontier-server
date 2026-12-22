package gifts

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestPrefill: another page opens the journey with a gift, words, a player or a model; reading
// the page writes nothing, and what is wrong is said beside its field.
func TestPrefill(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	for _, c := range []struct {
		name, query string
		want        []string
	}{
		{"item by id", "kind=item&id=21000&count=2", []string{`name="lot0_type" value="item"`, `value="21000"`, `name="lot0_n" min="1" max="9999" value="2"`}},
		{"ticket, short name", "kind=ticket&ticket=8", []string{`name="lot0_type" value="summon_ticket_v2"`, `value="8"`}},
		{"token, short name", "kind=token&id=3", []string{`name="lot0_type" value="event_token"`}},
		{"words", "kind=gems&count=5&title=Party&message=Hi+%3Cb%3E", []string{`value="Party"`, "Hi &lt;b&gt;</textarea>", `name="lot0_type" value="gems"`}},
		{"player", "kind=gems&count=5&player=P1", []string{`name="player" value="P1"`}},
		{"model", "model=outage", []string{`name="template" value="outage"`, `value="50000"`}},
		{"model, other gift", "model=outage&kind=karma&count=7", []string{`name="lot0_type" value="karma"`, `value="7"`}},
	} {
		checkPage(t, c.name, b.get("/gifts/new?"+c.query), 200, c.want...)
	}
	if r := b.get("/gifts/new?model=outage&kind=karma&count=7"); strings.Contains(r.body, "lot1_type") {
		t.Error("the gift of the address does not replace those of the model")
	}
	for _, q := range []string{"kind=cake&id=1", "kind=gems&count=lots", "kind=item&id=nothing", "player=nobody"} {
		if r := b.get("/gifts/new?" + q); r.code != 200 || strings.Contains(r.body, `name="player" value="nobody"`) {
			t.Errorf("%s: %d", q, r.code)
		}
	}
	if n := e.drafts(); n != 0 {
		t.Fatalf("reading the page wrote %d draft(s)", n)
	}
	// The player goes with the first save: the second step has them ticked, a Sandbox player too.
	for i, p := range []string{"P1", "P3"} {
		f := gemsOf("For one", "5")
		f.Set("player", p)
		r := b.post("/gifts/new?player="+p, "/gifts/new", f)
		if r.code != http.StatusSeeOther {
			t.Fatalf("save for %s: %d\n%s", p, r.code, r.body)
		}
		checkPage(t, "who, "+p, b.get(r.loc), 200, `value="one" checked`, `value="`+p+`"`)
		if n := e.drafts(); n != int64(i+1) {
			t.Errorf("%d draft(s)", n)
		}
	}
}

// TestNextOnePlayer: a gift to one player leads to a notification to them, not to the news.
func TestNextOnePlayer(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	id := b.draft(gemsOf("Alice", "5"), url.Values{"audience": {"one"}, "player": {"P1"}}, url.Values{"rhythm": {"now"}})
	r := b.post("/gifts/campaigns/"+id+"/check", "/gifts/campaigns/"+id+"/launch", url.Values{})
	r = b.get(r.loc)
	checkPage(t, "and now", r, 200, "Well done! The Presents box of Alice is where it lands.", "player=P1", "to=one")
	if strings.Contains(r.body, "/news/announce") {
		t.Error("a gift to one player is announced to all")
	}
}

// TestSettingUndo: the receipt puts back the version before the last write, whatever it was; a
// write made since is not undone.
func TestSettingUndo(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	const path, file = "/gifts/settings", "server/tuning.json"
	save := func(v string) string {
		t.Helper()
		r := b.post(path, path, url.Values{"op": {"save"}, "capture_floor_pct": {v}})
		if r.loc != path+"?done=saved" {
			t.Fatalf("save %s: %d %s", v, r.code, r.loc)
		}
		return baseRe.FindStringSubmatch(b.get(r.loc).body)[1]
	}
	undo := func(base string) resp { return b.post(path, path, url.Values{"op": {"undo"}, "base": {base}}) }
	first := save("50")
	base := save("60")
	checkPage(t, "stale", undo(first), 409, "Conflict: the file changed")
	if r := undo(base); r.loc != path+"?done=undone" || !strings.Contains(e.read(file), "50") {
		t.Fatalf("undo: %d %s %s", r.code, r.loc, e.read(file))
	}
	if r := b.get(path + "?done=undone"); !strings.Contains(r.body, "The previous settings are back.") || strings.Contains(r.body, `value="undo"`) {
		t.Error("receipt of the undo")
	}
	// Back to the server's values, then undone.
	if r := b.post(path, path, url.Values{"op": {"default"}}); r.loc != path+"?done=default" || e.read(file) != "" {
		t.Fatalf("default: %d %s", r.code, r.loc)
	}
	if r := undo(""); r.loc != path+"?done=undone" || !strings.Contains(e.read(file), "50") {
		t.Fatalf("undo of the default: %d %s", r.code, r.loc)
	}
	// The first write of a file, undone, leaves no file.
	r := b.post("/gifts/comeback", "/gifts/comeback", url.Values{"op": {"save"}, "enabled": {"on"}, "days": {"7"}, "text": {"Hi"}, "gift0_type": {"gems"}, "gift0_n": {"5"}})
	base = baseRe.FindStringSubmatch(b.get(r.loc).body)[1]
	if r = b.post("/gifts/comeback", "/gifts/comeback", url.Values{"op": {"undo"}, "base": {base}}); r.code != http.StatusSeeOther || e.read("server/comeback_gift.json") != "" {
		t.Fatalf("undo of the first write: %d %s", r.code, r.body)
	}
	if r = e.viewer().post(path, path, url.Values{"op": {"undo"}, "base": {""}}); r.code != http.StatusForbidden {
		t.Errorf("viewer: %d", r.code)
	}
}
