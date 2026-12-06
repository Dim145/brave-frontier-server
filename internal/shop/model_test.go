package shop

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // Europe/Paris (the server also embeds the time zone database: TZ, E44)
)

// parisZone returns Europe/Paris from the time zone database, the reference for the rule
// of window.go.
func parisZone(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// The Paris time rule (window.go) gives, half-hour by half-hour from 2026 to 2030, the
// offset, the day and the week of the time zone database.
func TestParisRule(t *testing.T) {
	loc := parisZone(t)
	start, end := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix(), time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	for u := start; u < end; u += 1800 {
		ref := time.Unix(u, 0).In(loc)
		_, off := ref.Zone()
		day := time.Date(ref.Year(), ref.Month(), ref.Day(), 0, 0, 0, 0, loc).Unix()
		week := time.Date(ref.Year(), ref.Month(), ref.Day()-(int(ref.Weekday())+6)%7, 0, 0, 0, 0, loc).Unix()
		if ParisOffset(u) != int64(off) || DayStart(u) != day || WeekStart(u) != week ||
			nextDay(u) != time.Date(ref.Year(), ref.Month(), ref.Day()+1, 0, 0, 0, 0, loc).Unix() ||
			nextWeek(u) != time.Unix(week, 0).In(loc).AddDate(0, 0, 7).Unix() {
			t.Fatalf("%s: offset %d (%d), day %d (%d), week %d (%d)", ref, ParisOffset(u), off, DayStart(u), day, WeekStart(u), week)
		}
	}
}

// Each rejection of an offer's validation, field by field.
func TestCheckOfferInput(t *testing.T) {
	gemsLine := func(n int64) Line { return Line{Type: "gems", Count: n} }
	for _, c := range []struct {
		name  string
		edit  func(in *OfferInput)
		field string // "": valid
	}{
		{"valid", func(in *OfferInput) {}, ""},
		{"valid native", func(in *OfferInput) {
			in.Channels, in.Image, in.Cost = ChannelBoth, "banner_01.png", []Line{gemsLine(5)}
		}, ""},
		{"no title", func(in *OfferInput) { in.TitleEN = "  " }, "title_en"},
		{"title too long", func(in *OfferInput) { in.TitleEN = strings.Repeat("x", 81) }, "title_en"},
		{"French title too long", func(in *OfferInput) { in.TitleFR = strings.Repeat("é", 81) }, "title_fr"},
		{"text too long", func(in *OfferInput) { in.TextEN = strings.Repeat("x", 1001) }, "text_en"},
		{"unknown channel", func(in *OfferInput) { in.Channels = "mail" }, "channels"},
		{"native without image", func(in *OfferInput) { in.Channels = ChannelNative }, "image"},
		{"invalid image", func(in *OfferInput) { in.Image = "../secret.png" }, "image"},
		{"invalid icon", func(in *OfferInput) { in.Icon = "a b.png" }, "icon"},
		{"negative category", func(in *OfferInput) { in.CategoryID = -1 }, "category"},
		{"no content", func(in *OfferInput) { in.Rewards = nil }, "reward-0"},
		{"unknown content", func(in *OfferInput) { in.Rewards = []Line{{Type: "diamonds", Count: 1}} }, "reward-0"},
		{"gems beyond their bound", func(in *OfferInput) { in.Rewards = []Line{gemsLine(10000)} }, "reward-0"},
		{"zel with an id", func(in *OfferInput) { in.Rewards = []Line{{Type: "zel", ID: "3", Count: 1}} }, "reward-0"},
		{"unit without id", func(in *OfferInput) { in.Rewards = []Line{{Type: "unit", Count: 1}} }, "reward-0"},
		{"skill outside a unit", func(in *OfferInput) { in.Rewards = []Line{{Type: "zel", Count: 1, Param: 5}} }, "reward-0"},
		{"expansion with an id", func(in *OfferInput) { in.Rewards = []Line{{Type: ExpandUnitBox, ID: "1", Count: 20}} }, "reward-0"},
		{"zero expansion", func(in *OfferInput) { in.Rewards = []Line{{Type: ExpandFriends, Count: 0}} }, "reward-0"},
		{"expansion too large", func(in *OfferInput) { in.Rewards = []Line{{Type: ExpandFriends, Count: 101}} }, "reward-0"},
		{"karma in native", func(in *OfferInput) {
			in.Channels, in.Image, in.Rewards = ChannelNative, "b.png", []Line{{Type: "karma", Count: 5}}
		}, "reward-0"},
		{"expansion in native", func(in *OfferInput) {
			in.Channels, in.Image, in.Rewards = ChannelNative, "b.png", []Line{{Type: ExpandUnitBox, Count: 20}}
		}, "reward-0"},
		{"thirteen contents", func(in *OfferInput) {
			in.Rewards = nil
			for range 13 {
				in.Rewards = append(in.Rewards, Line{Type: "zel", Count: 1})
			}
		}, "reward-0"},
		{"unknown cost", func(in *OfferInput) { in.Cost = []Line{{Type: "dollars", Count: 1}} }, "cost-0"},
		{"zero cost", func(in *OfferInput) { in.Cost = []Line{{Type: CostZel, Count: 0, ID: "x"}} }, "cost-0"},
		{"item cost without id", func(in *OfferInput) { in.Cost = []Line{{Type: CostItem, Count: 1}} }, "cost-0"},
		{"zel cost with an id", func(in *OfferInput) { in.Cost = []Line{{Type: CostZel, ID: "1", Count: 1}} }, "cost-0"},
		{"cost with a parameter", func(in *OfferInput) { in.Cost = []Line{{Type: CostZel, Count: 1, Param: 1}} }, "cost-0"},
		{"duplicate cost", func(in *OfferInput) { in.Cost = []Line{{Type: CostZel, Count: 1}, {Type: CostZel, Count: 2}} }, "cost-1"},
		{"seven costs", func(in *OfferInput) {
			in.Cost = []Line{{Type: CostGems, Count: 1}, {Type: CostZel, Count: 1}, {Type: CostKarma, Count: 1},
				{Type: CostGuildTokens, Count: 1}, {Type: CostItem, ID: "1", Count: 1}, {Type: CostItem, ID: "2", Count: 1},
				{Type: CostEventToken, ID: "3", Count: 1}}
		}, "cost-0"},
		{"zel in native", func(in *OfferInput) {
			in.Channels, in.Image, in.Cost = ChannelNative, "b.png", []Line{{Type: CostZel, Count: 5}}
		}, "cost-0"},
		{"units in native", func(in *OfferInput) {
			in.Channels, in.Image, in.Cost = ChannelBoth, "b.png", []Line{{Type: CostUnit, ID: "10011", Count: 1}}
		}, "cost-0"},
		{"unknown renewal", func(in *OfferInput) { in.LimitReset = "monthly" }, "limit_reset"},
		{"negative limit", func(in *OfferInput) { in.PlayerLimit = -1 }, "player_limit"},
		{"quantity per purchase too large", func(in *OfferInput) { in.MaxPerPurchase = 11 }, "max_per_purchase"},
		{"quantity beyond the limit", func(in *OfferInput) { in.MaxPerPurchase, in.PlayerLimit = 5, 2 }, "max_per_purchase"},
		{"negative stock", func(in *OfferInput) { in.GlobalStock = -3 }, "global_stock"},
		{"minimum level too high", func(in *OfferInput) { in.MinLevel = 10000 }, "min_level"},
		{"order out of bounds", func(in *OfferInput) { in.SortOrder = 2_000_000 }, "sort_order"},
		{"gems × quantity beyond 9,999", func(in *OfferInput) {
			in.Rewards, in.MaxPerPurchase = []Line{gemsLine(2000)}, 5
		}, "reward-0"},
		{"too many gifts", func(in *OfferInput) {
			in.Rewards, in.MaxPerPurchase = []Line{{Type: "unit", ID: "10011", Count: 11}}, 10
		}, "reward-0"},
		{"gems for zel without a limit", func(in *OfferInput) {
			in.Rewards, in.Cost = []Line{gemsLine(10)}, []Line{{Type: CostZel, Count: 100000}}
		}, "player_limit"},
		{"always and periods", func(in *OfferInput) { in.Periods = []Period{{t0, t0 + 10}} }, "periods"},
		{"reversed period", func(in *OfferInput) { in.Always, in.Periods = false, []Period{{t0, t0}} }, "period-0"},
		{"overlapping periods", func(in *OfferInput) {
			in.Always, in.Periods = false, []Period{{t0 + 50, t0 + 200}, {t0, t0 + 100}}
		}, "period-1"},
	} {
		in := basic()
		c.edit(&in)
		_, problems := CheckOfferInput(in)
		switch {
		case c.field == "" && len(problems) > 0:
			t.Errorf("%s: rejected: %v", c.name, problems)
		case c.field != "" && (len(problems) == 0 || problems[0].Field != c.field):
			t.Errorf("%s: first problem %v, field %q expected", c.name, problems, c.field)
		}
	}

	// Normalization: channel, renewal, default quantity; empty lines skipped; periods sorted.
	in := basic()
	in.Always, in.Periods = false, []Period{{t0 + 100, t0 + 200}, {t0, t0 + 50}}
	in.Rewards = append(in.Rewards, Line{})
	out, problems := CheckOfferInput(in)
	if len(problems) > 0 || out.Channels != ChannelPage || out.LimitReset != ResetPeriod || out.MaxPerPurchase != 1 ||
		len(out.Rewards) != 1 || out.Periods[0].Start != t0 {
		t.Errorf("normalization: %+v, %v", out, problems)
	}
	if p := sellable(OfferInput{}); len(p) != 1 || p[0].Field != "periods" {
		t.Errorf("neither a period nor \"always\": %v", p)
	}
}

// The rejections that need the game tables: unit missing from the archive, item missing
// from item_mst, in content as in cost.
func TestCheckOfferAgainstGameData(t *testing.T) {
	withOracle(t)
	for _, c := range []struct {
		name  string
		edit  func(in *OfferInput)
		field string
	}{
		{"unknown unit", func(in *OfferInput) { in.Rewards = []Line{{Type: "unit", ID: "999999", Count: 1}} }, "reward-0"},
		{"unknown item", func(in *OfferInput) { in.Rewards = []Line{{Type: "item", ID: "999999", Count: 1}} }, "reward-0"},
		{"cost in an unknown item", func(in *OfferInput) { in.Cost = []Line{{Type: CostItem, ID: "999999", Count: 1}} }, "cost-0"},
		{"cost in an unknown unit", func(in *OfferInput) { in.Cost = []Line{{Type: CostUnit, ID: "999999", Count: 1}} }, "cost-0"},
	} {
		in := basic()
		c.edit(&in)
		if _, problems := CheckOfferInput(in); len(problems) == 0 || problems[0].Field != c.field {
			t.Errorf("%s: %v, field %q expected", c.name, problems, c.field)
		}
	}
}

// The limit windows in Paris time, clock changes included.
func TestWindows(t *testing.T) {
	loc := parisZone(t)
	paris := func(y, mo, d, h, mi int) int64 {
		return time.Date(y, time.Month(mo), d, h, mi, 0, 0, loc).Unix()
	}
	for _, c := range []struct {
		now, day, week, next, nextWeek int64
	}{
		{t0, paris(2027, 1, 15, 0, 0), paris(2027, 1, 11, 0, 0), paris(2027, 1, 16, 0, 0), paris(2027, 1, 18, 0, 0)},
		// Sunday evening before the switch to summer time (2027-03-28).
		{paris(2027, 3, 28, 23, 30), paris(2027, 3, 28, 0, 0), paris(2027, 3, 22, 0, 0), paris(2027, 3, 29, 0, 0), paris(2027, 3, 29, 0, 0)},
		// Monday 00:00 exactly.
		{paris(2027, 3, 29, 0, 0), paris(2027, 3, 29, 0, 0), paris(2027, 3, 29, 0, 0), paris(2027, 3, 30, 0, 0), paris(2027, 4, 5, 0, 0)},
		// Just before midnight, summer time (UTC+2).
		{paris(2027, 7, 1, 23, 59), paris(2027, 7, 1, 0, 0), paris(2027, 6, 28, 0, 0), paris(2027, 7, 2, 0, 0), paris(2027, 7, 5, 0, 0)},
	} {
		if got := DayStart(c.now); got != c.day {
			t.Errorf("DayStart(%d) = %d, expected %d", c.now, got, c.day)
		}
		if got := WeekStart(c.now); got != c.week {
			t.Errorf("WeekStart(%d) = %d, expected %d", c.now, got, c.week)
		}
		if got := nextDay(c.now); got != c.next {
			t.Errorf("nextDay(%d) = %d, expected %d", c.now, got, c.next)
		}
		if got := nextWeek(c.now); got != c.nextWeek {
			t.Errorf("nextWeek(%d) = %d, expected %d", c.now, got, c.nextWeek)
		}
	}
	o := OfferInput{Periods: []Period{{t0 - 100, t0 + 100}, {t0 + 1000, t0 + 2000}}}
	for _, c := range []struct {
		reset          string
		always         bool
		window, renews int64
	}{
		{ResetNever, false, 0, 0},
		{ResetPeriod, false, t0 - 100, t0 + 1000},
		{ResetPeriod, true, 0, 0},
		{ResetDaily, false, DayStart(t0), nextDay(t0)},
		{ResetWeekly, false, WeekStart(t0), nextWeek(t0)},
	} {
		o.LimitReset, o.Always = c.reset, c.always
		if c.always {
			o.Periods = nil
		}
		if w, r := o.WindowKey(t0), o.RenewsAt(t0); w != c.window || r != c.renews {
			t.Errorf("%s (always %v): window %d, renewal %d; expected %d, %d", c.reset, c.always, w, r, c.window, c.renews)
		}
	}
}

// The messages to the player, in both languages.
func TestRefusalTexts(t *testing.T) {
	for _, c := range []struct {
		r      Refusal
		en, fr string
	}{
		{Refusal{Code: RefuseSoldOut}, "Sold out.", "Épuisé."},
		{Refusal{Code: RefuseNotEnough, What: CostGems}, "Not enough Gems.", "Pas assez de gemmes."},
		{Refusal{Code: RefuseNotEnough, What: CostUnit}, "Not enough units.", "Pas assez d'unités."},
		{Refusal{Code: RefuseNotEnough, What: CostItem}, "Not enough items.", "Pas assez d'objets."},
		{Refusal{Code: RefuseNotEnough, What: CostEventToken}, "Not enough event tokens.", "Pas assez de jetons d'événement."},
		{Refusal{Code: RefuseLevel, N: 20}, "Reach level 20 to buy this offer.", "Atteignez le niveau 20 pour acheter cette offre."},
		{Refusal{Code: RefuseLimit, RenewsAt: time.Date(2027, 1, 16, 0, 0, 0, 0, parisZone(t)).Unix()},
			"Purchase limit reached. It renews on 16 Jan 2027, 00:00 CET.", "Limite d'achat atteinte. Elle se renouvelle le 16/01/2027 à 00:00 CET."},
		{Refusal{Code: RefuseChanged}, "This offer has changed. Please check it again.", "L'offre a changé : vérifiez-la de nouveau."},
		{Refusal{Code: RefuseTooManyGems}, "You would hold more than 9,999 Gems (gifts waiting in your Presents Box included).",
			"Vous dépasseriez 9 999 gemmes (cadeaux en attente dans votre Coffre compris)."},
		{Refusal{Code: RefusePlayer}, "Unknown player. Reopen the shop from the game.", "Joueur inconnu. Rouvrez la boutique depuis le jeu."},
		{Refusal{Code: RefuseQuantity, N: 3}, "Choose a quantity between 1 and 3.", "Choisissez une quantité entre 1 et 3."},
		{Refusal{Code: RefuseUnitChoice, N: 2}, "Choose exactly 2 unit(s) to give.", "Choisissez exactement 2 unité(s) à donner."},
	} {
		if en, fr := c.r.Text("en"), c.r.Text("fr"); en != c.en || fr != c.fr {
			t.Errorf("%s: %q / %q", c.r.Code, en, fr)
		}
	}
}
