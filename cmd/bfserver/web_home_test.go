package main

// Home page of the admin: what web_home.go puts in the four weeks and in the drafts.

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/announce"
	"bfserver/internal/gme"
	"bfserver/internal/overlay"
	"bfserver/internal/webadmin"
)

func TestHomeGifts(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := migratedDB(t)
	ctx := context.Background()
	now := time.Now()
	core := admincore.New(admincore.Options{DB: d, Log: quiet})
	weeks := catalogWeeks(now, nil)
	if len(weeks) != homeWeeks || weeks[0].Starts > now.Unix() || weeks[0].Ends <= now.Unix() {
		t.Fatalf("weeks: %+v", weeks)
	}
	for i := 1; i < len(weeks); i++ {
		if weeks[i].Starts != weeks[i-1].Ends {
			t.Fatalf("week %d does not follow the one before", i)
		}
	}
	until := weeks[len(weeks)-1].Ends
	in := func(title string, at int64, repeat string) admincore.CampaignInput {
		return admincore.CampaignInput{Title: title, Rewards: []admincore.CampaignReward{{Type: "gems", Count: 1}},
			Target: admincore.CampaignTarget{All: true}, ScheduledAt: at, Repeat: repeat}
	}
	actor := admincore.AdminActor(1, "admin", "127.0.0.1")
	// In the middle of the second week, so that no date falls on a boundary.
	at := weeks[1].Starts + 3*24*3600
	for title, repeat := range map[string]string{"Weekly": admincore.CampaignWeekly, "Once": ""} {
		c, err := core.SaveCampaign(ctx, actor, 0, in(title, at, repeat))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := core.ScheduleCampaign(ctx, actor, c.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := core.SaveCampaign(ctx, actor, 0, in("Draft", at, "")); err != nil {
		t.Fatal(err)
	}
	h := webadmin.Home{Weeks: weeks}
	if err := homeGifts(ctx, core, WebModuleDeps{DB: d, Log: quiet}, &h, now.Unix(), until); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{0, 2, 1, 1} {
		if got := len(h.Weeks[i].Gifts); got != want {
			t.Errorf("week %d: %d gift(s), want %d", i, got, want)
		}
	}
	if len(h.Drafts) != 1 || h.Drafts[0].Name != "Draft" || h.Drafts[0].From < now.Unix()-5 {
		t.Errorf("drafts: %+v", h.Drafts)
	}
	if got := gme.GameTime(h.Weeks[2].Gifts[0].From).Weekday(); got != gme.GameTime(at).Weekday() {
		t.Errorf("repeated campaign on a %s", got)
	}

	// An announcement begun and not published is one of the drafts to resume.
	if _, err := announce.New(announce.Config{DB: d, Log: quiet}).Save(ctx, overlay.Actor{ID: 1, Login: "admin"}, &announce.Announcement{Title: "Winter gate", News: true}); err != nil {
		t.Fatal(err)
	}

	// The whole source without a content store, a theme service nor a workshop.
	full := homePage(WebModuleDeps{DB: d, Log: quiet})(ctx, now)
	if len(full.Weeks) != homeWeeks || full.MissingFiles != -1 || full.Art("common/gift_thum.png") != "" || len(full.Drafts) != 2 ||
		!slices.ContainsFunc(full.Drafts, func(i webadmin.HomeItem) bool { return i.Name == "Winter gate" && i.Href == "/news/announce/1" }) {
		t.Errorf("home without services: %+v", full)
	}
}
