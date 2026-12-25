package contentexport

import (
	"strings"
	"testing"

	"bfserver/internal/admincore"
)

// TestCampaignFrenchCarried: the French of a campaign goes from one server to another; a campaign
// without any writes the document an older server reads.
func TestCampaignFrenchCarried(t *testing.T) {
	src := migrated(t)
	campaign(t, src, "Plain", admincore.CampaignDraft, admincore.CampaignTarget{All: true}, 0, 0)
	if raw, _, _ := export(t, src); strings.Contains(string(raw), "description_fr") {
		t.Error("a campaign without French writes French fields")
	}
	campaign(t, src, "Winter", admincore.CampaignDraft, admincore.CampaignTarget{All: true}, 0, 0)
	exec(t, src, "UPDATE admin_gift_campaigns SET title_fr = 'Hiver', description_fr = 'Couvrez-vous' WHERE title = 'Winter';")
	raw, _, _ := export(t, src)
	dst := migrated(t)
	if _, err := Import(ctx, dst, raw, opts); err != nil {
		t.Fatal(err)
	}
	if n := count(t, dst, "SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE title = 'Winter' AND title_fr = 'Hiver' AND description_fr = 'Couvrez-vous';"); n != 1 {
		t.Error("the French is lost")
	}
	if n := count(t, dst, "SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE title = 'Plain' AND title_fr = '' AND description_fr = '';"); n != 1 {
		t.Error("the campaign without French changed")
	}
}
