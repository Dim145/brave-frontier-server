package themes

import (
	"archive/zip"
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

// testKind is a test condition kind with fixed occurrences (batch T4): "a" the weeks of
// December 7 and 14, 2026 (consecutive) and that of January 4, 2027, "b" December 1st.
const testKind = "test_links"

func registerTest() {
	day := func(m time.Month, d, y int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	occ := []Occurrence{
		{Ref: "a", Label: "Test A", Interval: Interval{day(12, 7, 2026), day(12, 14, 2026)}},
		{Ref: "a", Label: "Test A", Interval: Interval{day(12, 14, 2026), day(12, 21, 2026)}},
		{Ref: "b", Label: "Test B", Interval: Interval{day(12, 1, 2026), day(12, 2, 2026)}},
		{Ref: "a", Label: "Test A", Interval: Interval{day(1, 4, 2027), day(1, 11, 2027)}},
	}
	RegisterCondition(ConditionKind{
		Kind:  testKind,
		Label: tr.N("Test"),
		Active: func(ref string, now time.Time) bool {
			for _, o := range occ {
				if o.Ref == ref && !now.Before(o.Start) && now.Before(o.End) {
					return true
				}
			}
			return false
		},
		Options: func() []ConditionOption {
			return []ConditionOption{{Ref: "a", Label: "Test A"}, {Ref: "b", Label: "Test B"}}
		},
		Describe: func(ref string) string { return "Test " + strings.ToUpper(ref) },
		Timeline: func(from, to time.Time) []Occurrence {
			var out []Occurrence
			for _, o := range occ {
				if o.End.After(from) && o.Start.Before(to) {
					out = append(out, o)
				}
			}
			return out
		},
		Href: func(ref string) string { return "/test/" + ref },
	})
}

// TestPredictedOccurrences (batch T4) checks the predicted occurrences of a condition, joined
// when consecutive, in the calendar and the next switch; a kind without Timeline stays
// unpredictable.
func TestPredictedOccurrences(t *testing.T) {
	registerTest()
	RegisterCondition(ConditionKind{Kind: "test_unpredictable", Label: tr.N("Unpredictable"), Active: func(string, time.Time) bool { return false }})
	from, to := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	ivs := ConditionOccurrences(Condition{Kind: testKind, Ref: "a"}, from, to)
	if len(ivs) != 2 || !ivs[0].Start.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) ||
		!ivs[0].End.Equal(time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("joined occurrences: %+v", ivs)
	}
	if !Predictable(testKind) || Predictable("test_unpredictable") || Predictable("unknown") {
		t.Error("Predictable")
	}
	if got := ConditionOccurrences(Condition{Kind: "test_unpredictable", Ref: "x"}, from, to); got != nil {
		t.Errorf("unpredictable: %+v", got)
	}

	f := newFixture(t)
	svc := f.start()
	th, _, err := svc.FromPreset(ctx, admin, "christmas2016")
	if err != nil {
		t.Fatal(err)
	}
	if th, err = svc.Update(ctx, admin, th.ID, th.Revision, Input{Name: th.Name, Enabled: true, Rule: RuleEvent,
		Condition: Condition{Kind: testKind, Ref: "a"}}); err != nil {
		t.Fatal(err)
	}
	cal, err := svc.Calendar(ctx, from, to)
	if err != nil || len(cal) != 2 || !cal[0].Predicted || cal[0].Theme.ID != th.ID {
		t.Fatalf("calendar: %+v, %v", cal, err)
	}
	st, _ := svc.State(ctx)
	if !st.Next.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("next predicted change: %v", st.Next)
	}
	// The service follows the condition itself: served on December 8.
	f.now = time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if sw := mustServed(t, svc); sw.ThemeID != th.ID {
		t.Errorf("on 8 December: %+v", sw)
	}
}

// TestLinks (batch T4) checks links cleaned and validated, replaced by Update, described,
// exported and imported (a kind unknown to the server is left, and reported).
func TestLinks(t *testing.T) {
	registerTest()
	f := newFixture(t)
	svc := f.start()
	in := Input{Name: "Winter", Rule: RuleManual, Links: []Link{{Kind: testKind, Ref: " a "}, {}, {Kind: testKind, Ref: "a"},
		{Kind: testKind, Ref: "b"}}}
	th, err := svc.Create(ctx, admin, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(th.Links) != 2 || th.Links[0] != (Link{testKind, "a"}) || th.Links[1] != (Link{testKind, "b"}) {
		t.Fatalf("saved links: %+v", th.Links)
	}
	info := DescribeLink(th.Links[0])
	if !info.Known || info.KindLabel.In("en") != "Test" || info.Name != "Test A" || info.Href != "/test/a" {
		t.Errorf("description: %+v", info)
	}
	if u := DescribeLink(Link{Kind: "unknown", Ref: "x"}); u.Known || u.Href != "" || !strings.Contains(u.KindLabel.In("en"), "unknown") {
		t.Errorf("unknown kind: %+v", u)
	}
	if got := LinkOccurrences(th.Links[1], time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)); len(got) != 1 {
		t.Errorf("occurrences of link b: %+v", got)
	}

	// Rejections: unknown kind, empty ref, empty kind, too many links; nothing written.
	many := make([]Link, MaxLinks+1)
	for i := range many {
		many[i] = Link{Kind: testKind, Ref: string(rune('c' + i))}
	}
	for _, bad := range [][]Link{{{Kind: "unknown", Ref: "x"}}, {{Kind: testKind}}, {{Ref: "a"}}, many} {
		_, err := svc.Update(ctx, admin, th.ID, th.Revision, Input{Name: "Winter", Rule: RuleManual, Links: bad})
		var inv *InvalidError
		if !errors.As(err, &inv) || !strings.HasPrefix(inv.Msg.In("en"), "Link") {
			t.Errorf("links %v: %v", bad, err)
		}
	}
	// Update replaces the links: a single one, then none.
	if th, err = svc.Update(ctx, admin, th.ID, th.Revision, Input{Name: "Winter", Rule: RuleManual, Links: []Link{{testKind, "b"}}}); err != nil {
		t.Fatal(err)
	}
	if len(th.Links) != 1 || th.Links[0].Ref != "b" {
		t.Fatalf("after the change: %+v", th.Links)
	}

	// Export then import: the links follow.
	zipped, _, err := svc.Export(ctx, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	imp, warns, err := svc.Import(ctx, admin, zipped)
	if err != nil || len(warns) != 0 || len(imp.Links) != 1 || imp.Links[0] != (Link{testKind, "b"}) {
		t.Fatalf("import: %+v %v %v", imp, warns, err)
	}
	// An export from another server, with a kind this one does not have.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("theme.json")
	_, _ = w.Write([]byte(`{"format":1,"name":"Elsewhere","rule":"manuel","links":[{"kind":"unknown","ref":"x"},{"kind":"` + testKind + `","ref":"a"}],"files":{}}`))
	_ = zw.Close()
	imp, warns, err = svc.Import(ctx, admin, buf.Bytes())
	if err != nil || len(warns) != 1 || !strings.Contains(warns[0].In("en"), "unknown") || len(imp.Links) != 1 || imp.Links[0].Ref != "a" {
		t.Fatalf("import with an unknown kind: %+v %v %v", imp, warns, err)
	}
	// That export was written before 2026-12-06: its French rule reads as the English one.
	if imp.Rule != RuleManual {
		t.Errorf("former rule imported as %q", imp.Rule)
	}
	for old, want := range map[string]string{"fond": "background", "titre": WallpaperSlot, "nouveau2": "new_button2", "x": "x"} {
		if got := CanonSlot(old); got != want {
			t.Errorf("CanonSlot(%q) = %q", old, got)
		}
	}

	// No link: the column stays empty, reading returns nil.
	if th, err = svc.Update(ctx, admin, th.ID, th.Revision, Input{Name: "Winter", Rule: RuleManual}); err != nil || th.Links != nil {
		t.Fatalf("no link: %+v %v", th.Links, err)
	}
}

func TestMergeIntervals(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 1, 1, h, 0, 0, 0, time.UTC) }
	got := MergeIntervals([]Interval{{at(5), at(6)}, {at(0), at(2)}, {at(1), at(3)}, {at(3), at(4)}})
	if len(got) != 2 || !got[0].Start.Equal(at(0)) || !got[0].End.Equal(at(4)) || !got[1].Start.Equal(at(5)) {
		t.Fatalf("%+v", got)
	}
	if MergeIntervals(nil) != nil {
		t.Error("nil")
	}
}
