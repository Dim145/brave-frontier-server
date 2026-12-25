package gifts

import (
	"net/url"
	"strings"
	"testing"

	"bfserver/internal/admincore"
)

// TestJourneyFrench: the French of a campaign from the first step to its page, and what the last
// step says when it is missing.
func TestJourneyFrench(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "model", b.get("/gifts/new?template=christmas"), 200, `name="title" value="Christmas gift"`, `name="title_fr" value="Cadeau de Noël"`,
		"Merry Christmas to all summoners!", "Joyeux Noël à tous les invocateurs !", "For a game in French:")
	checkPage(t, "from another page", b.get("/gifts/new?"+url.Values{"template": {"christmas"}, "message": {"Hello"}}.Encode()), 200, ">Hello</textarea>", `name="title_fr" value="Cadeau de Noël"`)
	if r := b.get("/gifts/new?" + url.Values{"template": {"christmas"}, "message": {"Hello"}}.Encode()); strings.Contains(r.body, "Joyeux") {
		t.Error("the French of the model stays under the message of another page")
	}
	checkPage(t, "with its French", b.get("/gifts/new?"+url.Values{"message": {"Hello"}, "message_fr": {"Bonjour"}, "title_fr": {"Titre"}}.Encode()), 200, ">Bonjour</textarea>", `name="title_fr" value="Titre"`)

	const page = "/gifts/new"
	f := gemsOf("Party", "5")
	f.Set("title_fr", strings.Repeat("x", 81))
	checkPage(t, "too long", b.post(page, page, f), 422, "The French title is 80 characters at most.", `id="title_fr-err"`, `class="nw-fr" open`)
	f.Set("title_fr", "Fête")
	id := b.draft(f, url.Values{"audience": {"all"}}, url.Values{"rhythm": {"now"}})
	base := "/gifts/campaigns/" + id

	if r := b.get(base + "/check"); strings.Contains(r.body, "has the game in French") {
		t.Error("nobody plays in French")
	}
	if _, err := e.db.Exec(ctx, "INSERT INTO player_languages (user_id, lang, updated_at) VALUES ('P1', 'fr', 1);"); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "text missing", b.get(base+"/check"), 200, "1 of these players has the game in French", "and the message in English.", "gc-note-info", ">Send now to")
	f.Set("description_fr", "Tenez, un cadeau")
	b.post(base+"/edit", base+"/edit", f)
	r := b.get(base + "/check")
	checkPage(t, "whole", r, 200, "Tenez, un cadeau")
	if strings.Contains(r.body, "has the game in French") {
		t.Error("the remark stays although the French is there")
	}
	checkPage(t, "campaign page", b.get(base), 200, "Message in French:", "Tenez, un cadeau", "Title in French:", "Fête")
	if r = b.post(base+"/check", base+"/launch", url.Values{}); r.loc != base+"/next" {
		t.Fatalf("launch: %d %s", r.code, r.loc)
	}
	checkPage(t, "same again", b.get("/gifts/new?template="+id), 200, "Tenez, un cadeau", `name="title_fr" value="Fête"`)
	for _, m := range Models() {
		if m.Input.TitleFR == "" || m.Input.DescriptionFR == "" || m.Input.TitleFR == m.Input.Title || m.Input.DescriptionFR == m.Input.Description {
			t.Errorf("model %s without French: %+v", m.ID, m.Input)
		}
		if _, problems := admincore.CheckCampaign(m.Input); len(problems) != 0 {
			t.Errorf("model %s: %+v", m.ID, problems)
		}
	}
}
