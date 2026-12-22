package mcpadmin

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"bfserver/internal/gme"
	"bfserver/internal/mcpkeys"
)

func TestAnnounceTools(t *testing.T) {
	e := newEnv(t, withDiag, false)
	_, secret := e.key(allScopes()...)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		out, refused := callTool(t, cs, name, args)
		if refused != "" {
			t.Fatalf("%s: %s", name, refused)
		}
		b, _ := json.Marshal(out)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m
	}
	text := func(m map[string]any) string { b, _ := json.Marshal(m); return string(b) }

	start := gme.GameTime(e.clk.now().Unix() + 86400).Format("2006-01-02 15:04")
	draft := call("announcement_save", map[string]any{"title": "Winter gate", "text": "Come and **see**", "link": "https://example.com/g", "start": start})
	if draft["state"] != "draft" || draft["news"] != true || !strings.Contains(draft["text"].(string), "[Read more](https://example.com/g)") {
		t.Fatalf("%v", draft)
	}
	id := draft["id"]
	if d := call("announcement_save", map[string]any{"id": id, "push": true, "push_category": "gift"}); d["title"] != "Winter gate" ||
		d["notification"].(map[string]any)["text"] != "Come and see" {
		t.Errorf("a field that was not given changed: %v", d)
	}
	if got := text(call("announcement_review", map[string]any{"id": id})); !strings.Contains(got, "announce.no_end") || !strings.Contains(got, "push.off") {
		t.Errorf("review: %s", got)
	}
	if got := text(call("push_audience", map[string]any{"category": "gift"})); !strings.Contains(got, "push.off") || !strings.Contains(got, `"enabled":false`) {
		t.Errorf("audience: %s", got)
	}
	pre := call("announcement_publish", map[string]any{"id": id})
	if pre["status"] != "preview" || !strings.Contains(text(pre), "push.off") {
		t.Fatalf("preview: %v", pre)
	}
	if got := text(call("announcements", nil)); !strings.Contains(got, `"state":"draft"`) {
		t.Errorf("the preview published: %s", got)
	}
	done := call("announcement_publish", map[string]any{"id": id, "confirmation": pre["confirmation"]})
	if done["state"] != "published" || done["news_id"] != float64(1) || done["notification"].(map[string]any)["state"] != "scheduled" {
		t.Errorf("published: %v", done)
	}

	// The draft changed between the two steps, within the same second.
	id = call("announcement_save", map[string]any{"title": "Quick"})["id"]
	pre = call("announcement_publish", map[string]any{"id": id})
	call("announcement_save", map[string]any{"id": id, "title": "Quicker"})
	if _, refused := callTool(t, cs, "announcement_publish", map[string]any{"id": id, "confirmation": pre["confirmation"]}); !strings.Contains(refused, "changed since") {
		t.Errorf("published unseen: %q", refused)
	}

	// Or later.
	id = call("announcement_save", map[string]any{"title": "Other"})["id"]
	pre = call("announcement_publish", map[string]any{"id": id})
	e.clk.add(time.Minute)
	call("announcement_save", map[string]any{"id": id, "title": "Changed"})
	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"announcement_publish", map[string]any{"id": id, "confirmation": pre["confirmation"]}, "changed since"},
		{"announcement_publish", map[string]any{"id": 99}, "does not exist"},
		{"announcement_save", map[string]any{"title": "x", "start": "tomorrow"}, "server time"},
		{"announcement_save", map[string]any{"title": "x", "link": "ftp://x"}, "https://"},
		{"push_audience", map[string]any{"category": "spam"}, "category"},
	} {
		if out, refused := callTool(t, cs, c.tool, c.args); out != nil || !strings.Contains(refused, c.want) {
			t.Errorf("%s %v: %v %q", c.tool, c.args, out, refused)
		}
	}
	if d := call("announcement_delete", map[string]any{"id": id}); d["status"] != "deleted" {
		t.Error(d)
	}
}

// A notification reaches phones: publishing one asks for the right to write to players.
func TestAnnouncePushScope(t *testing.T) {
	e := newEnv(t, nil, false)
	_, secret := e.key(mcpkeys.ScopeOverlayWrite)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, refused := callTool(t, cs, "announcement_save", map[string]any{"title": "x", "push": true}); refused != "" {
		t.Fatal(refused)
	}
	if _, refused := callTool(t, cs, "announcement_publish", map[string]any{"id": 1}); !strings.Contains(refused, "players.write") {
		t.Errorf("%q", refused)
	}
}
