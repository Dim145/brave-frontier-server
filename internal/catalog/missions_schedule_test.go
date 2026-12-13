package catalog

import (
	"testing"

	"bfserver/internal/forge"
)

func ptr(v int64) *int64 { return &v }

// TestWindowIntervals checks that the returned periods cover exactly the instants where the
// forge says the window is open (10-minute sampling over three weeks), bounds included.
func TestWindowIntervals(t *testing.T) {
	const monday = int64(1_799_625_600) // Monday 2027-01-11 00:00:00 UTC
	if mondayOf(monday+5*86400+123) != monday || mondayOf(monday) != monday || mondayOf(monday-1) != monday-weekSeconds {
		t.Fatal("mondayOf")
	}
	rules := map[string]*forge.ScheduleRule{
		"toujours": {},
		"dates":    {Open: ptr(monday + 3600), Close: ptr(monday + 9*86400)},
		"weekend":  {Weekly: []forge.WeeklySpan{{From: 5 * 1440, To: 7*1440 - 1}}},
		"enjambe":  {Weekly: []forge.WeeklySpan{{From: 6*1440 + 600, To: 120}, {From: 2 * 1440, To: 2*1440 + 60}}},
		"contigus": {Weekly: []forge.WeeklySpan{{From: 0, To: 1440}, {From: 1440, To: 2880}}, Close: ptr(monday + 8*86400 + 30)},
		"full":     {Weekly: []forge.WeeklySpan{{From: 0, To: 5000}, {From: 5000, To: 0}}, Open: ptr(monday + 86400)},
		"done":     {Close: ptr(monday - 10)},
		// Extension X33 (server time: UTC in the tests).
		"midi":   {Daily: []forge.DailySpan{{From: 720, To: 780}, {From: 1380, To: 60}}},
		"mois":   {Monthly: []forge.MonthlySpan{{From: 14, To: 20}}},
		"samedi": {Monthly: []forge.MonthlySpan{{Nth: -1, Weekday: 5, Days: 2}}},
		"hiver":  {Yearly: []forge.YearlySpan{{From: forge.YearPoint{Month: 12, Day: 1}, To: forge.YearPoint{Month: 1, Day: 20}}}},
		"soirs":  {Yearly: []forge.YearlySpan{{From: forge.YearPoint{Month: 1, Day: 15}, To: forge.YearPoint{Month: 3, Day: 1}}}, Daily: []forge.DailySpan{{From: 1140, To: 1260}}},
		// Extension X34: the second of five items, two at a time, every 3 days.
		"rotation": {Rotation: &forge.RotationSlot{Unit: 'd', Every: 3, Anchor: monday + 3600, Slots: 2, Pool: 5, Index: 1}},
	}
	from, to := monday, monday+21*86400
	for name, rule := range rules {
		ivs := WindowIntervals(rule, from, to, 0)
		for i := 1; i < len(ivs); i++ {
			if ivs[i].From <= ivs[i-1].To {
				t.Errorf("%s: overlapping periods %v", name, ivs)
			}
		}
		in := func(x int64) bool {
			for _, iv := range ivs {
				if iv.Contains(x) {
					return true
				}
			}
			return false
		}
		for x := from; x < to; x += 600 {
			if got, want := in(x), forge.IsOpen(rule, x); got != want {
				t.Fatalf("%s: at %d, period %v, forge %v (%v)", name, x-monday, got, want, ivs)
			}
		}
		for _, iv := range ivs {
			if iv.HasStart() && iv.From > from-weekSeconds && forge.IsOpen(rule, iv.From-1) {
				t.Errorf("%s: open before the start %d", name, iv.From-monday)
			}
			if iv.HasEnd() && iv.To < to+weekSeconds && forge.IsOpen(rule, iv.To) {
				t.Errorf("%s: open at the end %d", name, iv.To-monday)
			}
		}
	}
	if iv := WindowIntervals(rules["toujours"], from, to, 0); len(iv) != 1 || iv[0].HasStart() || iv[0].HasEnd() {
		t.Errorf("always: %v", iv)
	}
	if iv := WindowIntervals(rules["dates"], from, to, 0); len(iv) != 1 || iv[0].From != monday+3600 || iv[0].To != monday+9*86400 {
		t.Errorf("dates: %v", iv)
	}
	if iv := WindowIntervals(rules["full"], from+3*86400, to, 0); len(iv) != 1 || iv[0].From != monday+86400 || iv[0].HasEnd() {
		t.Errorf("full: %v", iv)
	}
	if iv := WindowIntervals(rules["weekend"], from, to, 2); len(iv) != 2 || iv[0].From != monday+5*86400 || iv[0].To != monday+7*86400-60 {
		t.Errorf("weekend: %v", iv)
	}

	st := WindowAt(rules["weekend"], monday+3600)
	if st.Open || st.Ended || st.Next != monday+5*86400 || st.NextEnd != monday+7*86400-60 {
		t.Errorf("weekend, Monday: %+v", st)
	}
	st = WindowAt(rules["weekend"], monday+5*86400+10)
	if !st.Open || st.Until != monday+7*86400-60 {
		t.Errorf("weekend, Saturday: %+v", st)
	}
	if st = WindowAt(rules["done"], monday); st.Open || !st.Ended {
		t.Errorf("done: %+v", st)
	}
	if st = WindowAt(rules["toujours"], monday); !st.Open || st.Until != 0 {
		t.Errorf("always: %+v", st)
	}
}

// TestVortexTable checks the matrix derived from the permits: own days, weekend effect,
// always-open dungeons, keyed ones; and the state of a mission (battle, window, day).
func TestVortexTable(t *testing.T) {
	s := Build(Sources{})
	src := VortexSources{Always: []int32{50}, AlwaysGated: []int32{51}, Keyed: []int32{60}, Forced: []int32{50}, WeekendAll: true,
		Banners: map[int32]string{10: "sp_quest_banner_monday"}}
	src.Day[0] = []int32{10}
	src.Day[2] = []int32{12}
	src.DayGated[2] = []int32{13}
	src.Day[5] = []int32{10, 12, 30}
	src.Day[6] = []int32{10, 12, 30}
	tab := s.VortexTable(src)
	ids := func(list []VortexDungeon) (out []int32) {
		for _, d := range list {
			out = append(out, d.ID)
		}
		return
	}
	if got := ids(tab.Rotation); len(got) != 4 || got[0] != 10 || got[1] != 12 || got[2] != 13 || got[3] != 30 {
		t.Fatalf("rotation: %v", got)
	}
	d10, _ := tab.Dungeon(10)
	if !d10.Days[0] || !d10.Days[5] || !d10.Weekend[5] || !d10.Weekend[6] || d10.Weekend[0] || d10.Banner == "" || d10.OpenOn(1) || !d10.OpenOn(6) {
		t.Errorf("dungeon 10: %+v", d10)
	}
	if d30, _ := tab.Dungeon(30); d30.Weekend[5] || !d30.Days[6] || d30.firstDay() != 5 {
		t.Errorf("dungeon 30 (weekend): %+v", d30)
	}
	if d13, _ := tab.Dungeon(13); !d13.Gated || !d13.Days[2] {
		t.Errorf("dungeon 13: %+v", d13)
	}
	if got := ids(tab.Always); len(got) != 2 || got[0] != 50 || !tab.Always[0].Forced || !tab.Always[1].Gated || !tab.Always[0].OpenOn(3) {
		t.Errorf("always: %v", got)
	}
	if got := ids(tab.Keyed); len(got) != 1 || got[0] != 60 {
		t.Errorf("key dungeon: %v", got)
	}
	if _, ok := tab.Dungeon(99); ok {
		t.Error("unknown dungeon")
	}
}
