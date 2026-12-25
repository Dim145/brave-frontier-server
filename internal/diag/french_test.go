package diag

import (
	"strings"
	"testing"

	"bfserver/internal/admincore"
	"bfserver/internal/announce"
	"bfserver/internal/gme"
)

// TestFrenchReview: a missing or half French version is a remark, said only when players who
// would read it have their game in French, and it never prevents a publication or a sending.
func TestFrenchReview(t *testing.T) {
	e := newFixture(t)
	day0 := now.Unix() + day
	news := announce.Announcement{Title: "Winter gate", Body: "Come", News: true, Start: day0, End: day0 + day}
	half := news
	half.TitleFR = "Portail"
	whole := half
	whole.BodyFR = "Venez"
	only := announce.Announcement{Title: "Winter gate", Body: "Come", Push: true, Start: day0}
	french := func(fs []Finding) string {
		var out []string
		for _, f := range fs {
			if strings.Contains(f.Code, "french") {
				out = append(out, f.Code)
				if f.Severity != Info || f.Facts.Count < 1 || len(f.Facts.Items) == 0 || f.Action == nil {
					t.Errorf("%+v", f)
				}
			}
		}
		return strings.Join(out, " ")
	}
	campaign := func(titleFR, textFR string, target admincore.CampaignTarget) CampaignReview {
		t.Helper()
		r, err := e.s.CampaignInputReview(ctx, admincore.CampaignInput{Title: "Gift", TitleFR: titleFR, DescriptionFR: textFR,
			Rewards: []admincore.CampaignReward{{Type: "gems", Count: 1}}, Target: target}, now)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	all := admincore.CampaignTarget{All: true}

	// Everyone plays in English: nothing to say.
	for _, a := range []announce.Announcement{news, half, whole, only} {
		if got := french(e.review(a, 0).Findings); got != "" {
			t.Errorf("no French player: %s", got)
		}
	}
	if got := french(campaign("", "", all).Findings); got != "" {
		t.Errorf("campaign, no French player: %s", got)
	}

	ids := []string{"P1", "P2"}
	if _, err := gme.RecordPlayerLanguage(ctx, e.d, ids[0], "fr"); err != nil {
		t.Fatal(err)
	}
	if _, err := gme.RecordPlayerLanguage(ctx, e.d, ids[1], "es"); err != nil {
		t.Fatal(err)
	}
	for want, a := range map[string]announce.Announcement{"announce.french_missing": news, "announce.french_partial": half, "": whole} {
		got := e.review(a, 0)
		if french(got.Findings) != want {
			t.Errorf("%q: %+v", want, got.Findings)
		}
	}
	// A notification alone is for those who registered a phone.
	if got := french(e.review(only, 0).Findings); got != "" {
		t.Errorf("no registered phone in French: %s", got)
	}
	if _, err := e.d.Exec(ctx, "INSERT INTO push_endpoints(user_id, endpoint, p256dh, auth, token_hash, created_at, updated_at) VALUES($1, 'https://x/1', 'a', 'b', 'c', 1, 1);", ids[0]); err != nil {
		t.Fatal(err)
	}
	if got := french(e.review(only, 0).Findings); got != "announce.french_missing" {
		t.Errorf("a phone in French: %q", got)
	}

	for _, c := range []struct{ title, text, want, item string }{
		{"", "", "campaign.french_missing", "title_fr"}, {"Cadeau", "", "campaign.french_partial", "description_fr"},
		{"", "Tenez", "campaign.french_partial", "title_fr"}, {"Cadeau", "Tenez", "", ""}} {
		r := campaign(c.title, c.text, all)
		if got := french(r.Findings); got != c.want {
			t.Errorf("campaign %q %q: %q", c.title, c.text, got)
		} else if c.want != "" && find(t, r.Findings, c.want).Facts.Items[0].ID != c.item {
			t.Errorf("campaign %q %q: %+v", c.title, c.text, r.Findings)
		}
	}
	if got := french(campaign("", "", admincore.CampaignTarget{IDs: []string{ids[1]}}).Findings); got != "" {
		t.Errorf("a campaign for a player in Spanish: %s", got)
	}
}
