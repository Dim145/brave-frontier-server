package push

import (
	"context"
	"strings"
	"testing"
)

func TestEventTexts(t *testing.T) {
	g := GiftNotification("  500   Gems\n for you  ")
	if g.Category != Gift || g.text("fr").Body != "Un cadeau est arrivé dans votre boîte : 500 Gems for you" ||
		g.text("es").Body != "A gift has arrived in your gift box: 500 Gems for you" {
		t.Fatalf("gift: %+v", g.Texts)
	}
	if c := CampaignNotification(4, "", ""); c.Tag != "campaign-4" || c.text("en").Title != "Gifts for everyone" {
		t.Fatalf("campaign: %+v", c)
	}
	if c := CampaignNotification(4, "Winter", "Hiver"); c.text("en").Title != "Winter" || c.text("es").Title != "Winter" || c.text("fr").Title != "Hiver" {
		t.Fatalf("campaign with a French title: %+v", c)
	}
	if c := CampaignNotification(4, "Winter", ""); c.text("fr").Title != "Winter" {
		t.Fatalf("campaign without a French title: %+v", c)
	}
	if r := RaidCaptureNotification(false, 2, 9); !r.Urgent || r.Tag != "raid-9" || !strings.Contains(r.text("en").Body, "outpost B") {
		t.Fatalf("outpost: %+v", r)
	}
	w := WeekNotification(12, "Bazaar", []string{"Gate A", "Gate B"})
	if w.text("fr").Body != "Événement vedette : Bazaar. Portails vedettes : Gate A, Gate B." || w.Tag != "week-12" {
		t.Fatalf("week: %+v", w.Texts)
	}
	if s := ServerNotification("Maintenance", "Back at 18:00"); s.Category != Server || s.text("fr").Body != "Back at 18:00" {
		t.Fatalf("server: %+v", s)
	}
	if n := FriendRequestNotification(strings.Repeat("x", 60)); len([]rune(n.text("en").Body)) > 70 {
		t.Fatalf("name not cut: %q", n.text("en").Body)
	}
}

func TestNotifyGuildSkipsPresentMembers(t *testing.T) {
	d := testDB(t)
	pub, priv, _ := GenerateVAPID()
	s, err := New(Config{PublicURL: "https://ntfy.example.org", InternalURL: "http://127.0.0.1:1", VAPIDPublic: pub,
		VAPIDPrivate: priv, Subject: "https://bf.example.org"}, d, quiet)
	if err != nil {
		t.Fatal(err)
	}
	_, _, p, a := testKeys(t)
	for i, u := range []string{"m1", "m2", "m3"} {
		raw := "up1|https://ntfy.example.org/upGuild0000" + string(rune('a'+i)) + "|" + p + "|" + a + "|31"
		if _, err := Register(ctx, d, u, raw, s.public, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Exec(ctx, "INSERT INTO user_guild_members(guild_id, member_id) VALUES(3,'m1'),(3,'m2'),(4,'m3');"); err != nil {
		t.Fatal(err)
	}
	rep := s.NotifyGuild(context.Background(), 3, map[string]bool{"m2": true}, RaidBossNotification(1))
	if rep[resultQueued] != 1 || len(rep) != 1 {
		t.Fatalf("report: %v", rep)
	}
	if _, err := d.Exec(ctx, "INSERT INTO admin_gift_deliveries(campaign_id, user_id, present_ids, delivered_at) VALUES(5,'m1','',1),(5,'m3','',1);"); err != nil {
		t.Fatal(err)
	}
	SetService(s)
	defer SetService(nil)
	NotifyCampaign(5, "Winter", "")
	waitFor(t, "campaign", func() bool { return s.Stats()[Gift][resultQueued] == 2 })
}
