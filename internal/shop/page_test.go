package shop

import "testing"

// TestPageCatalog (batch B3) checks that the player's page catalog also shows what they
// cannot buy yet, with the reason (level, upcoming sale); Catalog does not change.
func TestPageCatalog(t *testing.T) {
	s, _, c := newShop(t)
	open := sell(t, s, basic())
	in := basic()
	in.TitleEN, in.MinLevel = "Veteran pack", 60 // P1 is level 50
	high := sell(t, s, in)
	in = basic()
	in.TitleEN, in.Always = "Weekend pack", false
	in.Periods = []Period{{t0 - 7200, t0 - 3600}, {t0 + 3600, t0 + 7200}}
	in.PlayerLimit = 2
	soon := sell(t, s, in)
	in = basic()
	in.TitleEN, in.Always, in.Periods = "Past pack", false, []Period{{t0 - 7200, t0 - 3600}}
	sell(t, s, in) // past period only: never shown
	in = basic()
	in.TitleEN, in.Always, in.Periods, in.Sandbox = "Sandbox soon", false, []Period{{t0 + 60, t0 + 120}}, true
	sandboxSoon := sell(t, s, in)

	ids := func(cat Catalog) map[int64]string {
		out := map[int64]string{}
		for _, sec := range cat.Sections {
			for _, v := range sec.Offers {
				code := ""
				if v.Blocked != nil {
					code = v.Blocked.Code
				}
				out[v.ID] = code
			}
		}
		return out
	}
	cat, err := s.Catalog(ctx, "P1", ChannelPage)
	if got := ids(cat); err != nil || len(got) != 1 || got[open.ID] != "" {
		t.Fatalf("Catalog unchanged: %v, %v", got, err)
	}
	page, err := s.PageCatalog(ctx, "P1")
	got := ids(page)
	if err != nil || len(got) != 4 || got[open.ID] != "" || got[high.ID] != RefuseLevel || got[soon.ID] != RefuseOutOfPeriod ||
		got[sandboxSoon.ID] != RefuseOutOfPeriod {
		t.Fatalf("PageCatalog: %v, %v", got, err)
	}
	for _, v := range page.Sections[0].Offers {
		switch v.ID {
		case high.ID:
			if v.Blocked.N != 60 || v.Blocked.Text("fr") != "Atteignez le niveau 60 pour acheter cette offre." {
				t.Errorf("level: %+v", v.Blocked)
			}
		case soon.ID:
			// The opening view: the next period, the full limit.
			if v.Period != (Period{t0 + 3600, t0 + 7200}) || v.PlayerLeft != 2 || v.RenewsAt != 0 {
				t.Errorf("upcoming: %+v", v)
			}
		}
	}
	// Sandbox mode: an upcoming offer that excludes it is not shown; one that allows it is.
	sb, err := s.PageCatalog(ctx, "P3")
	if got := ids(sb); err != nil || len(got) != 1 || got[sandboxSoon.ID] != RefuseOutOfPeriod {
		t.Fatalf("Sandbox: %v, %v", got, err)
	}
	// Once the period has come, the offer can be bought; native never sees blocked offers.
	c.set(t0 + 3600)
	page, _ = s.PageCatalog(ctx, "P1")
	if got := ids(page); got[soon.ID] != "" {
		t.Errorf("open period: %v", got)
	}
	if native, _ := s.Catalog(ctx, "P1", ChannelNative); !native.Empty() {
		t.Errorf("native: %+v", native)
	}
}
