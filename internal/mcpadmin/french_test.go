package mcpadmin

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestFrenchTools: the French of an announcement and of a campaign, written, read back, kept when
// a later call says nothing of it, emptied when it says so.
func TestFrenchTools(t *testing.T) {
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

	a := call("announcement_save", map[string]any{"title": "Winter gate", "text": "Come", "link": "/week", "title_fr": "Portail d'hiver", "text_fr": "Venez", "push": true})
	n := a["notification"].(map[string]any)
	if a["title_fr"] != "Portail d'hiver" || a["text_fr"] != "Venez\n\n[En savoir plus](/week)" || n["title"] != "Winter gate" || n["title_fr"] != "Portail d'hiver" ||
		!strings.HasPrefix(n["text_fr"].(string), "Venez") {
		t.Fatalf("%v", a)
	}
	id := a["id"]
	if a = call("announcement_save", map[string]any{"id": id, "push_title_fr": "Ouvert", "push_text_fr": "Vite"}); a["title_fr"] != "Portail d'hiver" ||
		a["notification"].(map[string]any)["title_fr"] != "Ouvert" || a["notification"].(map[string]any)["text_fr"] != "Vite" {
		t.Errorf("%v", a)
	}
	pre := call("announcement_publish", map[string]any{"id": id})
	if !strings.Contains(text(pre), "Portail d'hiver") {
		t.Errorf("preview: %v", pre)
	}
	if done := call("announcement_publish", map[string]any{"id": id, "confirmation": pre["confirmation"]}); done["title_fr"] != "Portail d'hiver" {
		t.Errorf("published: %v", done)
	}
	if got := text(call("news", nil)); !strings.Contains(got, "Portail d'hiver") {
		t.Errorf("news: %s", got)
	}
	if a = call("announcement_save", map[string]any{"title": "Plain", "push": true}); strings.Contains(text(a), "_fr") {
		t.Errorf("an announcement without French: %v", a)
	}

	// A player in French: the reviews say what they will read in English.
	if _, err := e.d.Exec(ctx, "INSERT INTO player_languages (user_id, lang, updated_at) VALUES ('P1', 'fr', 1);"); err != nil {
		t.Fatal(err)
	}
	if got := text(call("announcement_review", map[string]any{"title": "Gate", "text": "Come"})); !strings.Contains(got, "announce.french_missing") {
		t.Errorf("review: %s", got)
	}
	if got := text(call("announcement_review", map[string]any{"title": "Gate", "text": "Come", "title_fr": "Portail"})); !strings.Contains(got, "announce.french_partial") {
		t.Errorf("review, half: %s", got)
	}

	gift := map[string]any{"title": "Party", "description": "Hi", "title_fr": "Fête", "description_fr": "Salut",
		"rewards": []any{map[string]any{"type": "zel", "id": "", "count": 100}}, "target": map[string]any{"all": true}}
	camp := func(m map[string]any) map[string]any { return m["campaign"].(map[string]any) }
	c := camp(call("campaign_save", gift))
	if c["TitleFR"] != "Fête" || c["DescriptionFR"] != "Salut" {
		t.Fatalf("%v", c)
	}
	gift["id"], gift["title"] = c["ID"], "Big party"
	delete(gift, "title_fr")
	gift["description_fr"] = ""
	call("campaign_save", gift)
	if c = camp(call("campaign_view", map[string]any{"id": c["ID"]})); c["Title"] != "Big party" || c["TitleFR"] != "Fête" || c["DescriptionFR"] != "" {
		t.Errorf("kept, then emptied: %v", c)
	}
	if got := text(call("campaign_review", map[string]any{"id": c["ID"]})); !strings.Contains(got, "campaign.french_partial") {
		t.Errorf("campaign review: %s", got)
	}
	if c = camp(call("campaign_from_template", map[string]any{"template": "outage"})); c["TitleFR"] == "" || c["DescriptionFR"] == "" {
		t.Errorf("template: %v", c)
	}
	if c = camp(call("campaign_from_template", map[string]any{"template": "outage", "title": "Tonight"})); c["Title"] != "Tonight" || c["TitleFR"] != "" {
		t.Errorf("template with a title: %v", c)
	}
}
