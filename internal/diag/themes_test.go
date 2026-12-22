package diag

import (
	"bytes"
	"context"
	"encoding/json"
	img "image"
	"image/jpeg"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/themes"
)

// themesFixture is a themes service whose game holds the 2016 Christmas pictures but the squad
// frame, and the diagnostics on it.
func themesFixture(t *testing.T, at time.Time) (*Service, *themes.Service) {
	t.Helper()
	f := newFixture(t)
	assets, mst := t.TempDir(), t.TempDir()
	write := func(p string, b []byte) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var pic bytes.Buffer
	if err := jpeg.Encode(&pic, img.NewGray(img.Rect(0, 0, 640, 1136)), nil); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(mst, "version_info_mst.json"),
		[]byte(`{"KeC10fuL":[{"moWQ30GH":"F_RELOAD_FILE_MST","e3QNsuZ8":"RELOAD FILE","d2RFtP8T":"779","H6k1LIxC":"1","5kbnkTp0":"2"}]}`))
	write(filepath.Join(assets, "mst", "Ver779_kpN3M6tK.dat"), forge.EncodeClientPart([]json.RawMessage{json.RawMessage(`{"92VHUDEC":"3133","6qjD4Jdh":"a.png"}`)}, "1U9ouXzP"))
	for _, rel := range []string{"common/base.jpg", "_Holiday2016/common/base.jpg", "wallpaper/xmas_title_zeruiah.jpg"} {
		write(filepath.Join(assets, "content", rel), pic.Bytes())
	}
	svc, err := themes.New(context.Background(), themes.Config{DB: f.cfg.DB, BalanceRoot: t.TempDir(), AssetRoots: []string{assets}, MstRoot: mst,
		Find: func(rel string) (string, bool) {
			p := filepath.Join(assets, "content", rel)
			_, err := os.Stat(p)
			return p, err == nil
		}, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return at }, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	f.cfg.Themes = func() *themes.Service { return svc }
	return New(f.cfg), svc
}

func themeCodes(fs []Finding) (out []string) {
	for _, f := range fs {
		out = append(out, f.Code)
	}
	return out
}

func TestThemeReviewAndPlan(t *testing.T) {
	ctx, at := context.Background(), time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	d, svc := themesFixture(t, at)

	// Nothing: the original look, for the whole period.
	p, err := d.ThemesPlan(ctx, at, 5)
	if err != nil || len(p.Spans) != 1 || p.Spans[0].Reason != WearDefault || p.Spans[0].Theme != nil {
		t.Fatalf("empty plan: %v %+v", err, p)
	}
	// An archived look proposed for Christmas: some of its files are missing here.
	prop := ThemeProposal{Preset: "christmas2016", Rule: themes.RuleWindow, Starts: "2026-12-24 00:00", Ends: "2026-12-26 23:59"}
	r, err := d.ThemeProposalReview(ctx, prop, at)
	if err != nil || r.Ready || len(r.Findings) != 1 || r.Findings[0].Code != "theme.file_missing" || r.Findings[0].Severity != Soon {
		t.Fatalf("proposal: %v %+v", err, r)
	}
	if got := r.Until.Time().UTC().Format(time.DateTime); got != "2026-12-27 00:00:00" {
		t.Errorf("until %s", got)
	}
	if l, _ := svc.List(ctx); len(l) != 0 {
		t.Fatal("a review wrote a theme")
	}
	past := prop
	past.Starts, past.Ends = "2026-11-01 00:00", "2026-11-02 23:59"
	if r, err = d.ThemeProposalReview(ctx, past, at); err != nil || !contains(themeCodes(r.Findings), "theme.over") {
		t.Errorf("past: %v %+v", err, r.Findings)
	}
	past.Starts = "never"
	if _, err = d.ThemeProposalReview(ctx, past, at); err == nil {
		t.Error("an unreadable date was accepted")
	}

	// The same look created twice: the one with priority wins, and the review says so.
	save := func(name string, prio int64, start, end string) int64 {
		x, _, err := svc.FromPreset(ctx, themes.Actor{}, "christmas2016")
		if err == nil {
			_, err = svc.Update(ctx, themes.Actor{}, x.ID, x.Revision, themes.Input{Name: name, Enabled: true, Priority: prio, Rule: themes.RuleWindow, Starts: start, Ends: end})
		}
		if err != nil {
			t.Fatal(err)
		}
		return x.ID
	}
	snow := save("Snow", 5, "2026-12-01 00:00", "2026-12-31 23:59")
	holly := save("Holly", 0, "2026-12-24 00:00", "2026-12-26 23:59")
	if r, err = d.ThemeReview(ctx, snow, at); err != nil || !r.Ready || r.State != ThemeLive || r.Summary != "6 of 6" {
		t.Fatalf("snow: %v %+v", err, r)
	}
	if r, _ = d.ThemeReview(ctx, holly, at); !contains(themeCodes(r.Findings), "theme.never_shown") || r.Findings[0].Severity != Urgent || r.Findings[0].Facts.Items[0].Name != "Snow" {
		t.Errorf("holly: %+v", r.Findings)
	}
	high := int64(6)
	if r, _ = d.ThemeProposalReview(ctx, ThemeProposal{Theme: holly, Rule: themes.RuleWindow, Starts: "2026-12-24 00:00", Ends: "2026-12-26 23:59", Priority: &high}, at); len(r.Findings) != 1 ||
		r.Findings[0].Code != "theme.hides" || r.Findings[0].Severity != Info {
		t.Errorf("holly above: %+v", r.Findings)
	}
	p, _ = d.ThemesPlan(ctx, at, 5)
	if len(p.Spans) != 4 || p.Spans[0].Theme.Name != "Snow" || len(p.Spans[1].Hidden) != 1 || p.Spans[3].Theme != nil {
		t.Errorf("plan: %+v", p.Spans)
	}
	// Stopped by hand: hidden all along.
	if err := svc.SetForce(ctx, themes.Actor{}, themes.ForceNone, 0, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if p, _ = d.ThemesPlan(ctx, at, 1); p.Spans[0].Reason != WearStopped || len(p.Spans[0].Hidden) != 1 {
		t.Errorf("stopped: %+v", p.Spans)
	}
	if r, _ = d.ThemeReview(ctx, snow, at); len(r.Findings) != 1 || r.Findings[0].Facts.Reason != "by_hand" {
		t.Errorf("snow, stopped: %+v", r.Findings)
	}
	if _, err = d.ThemeReview(ctx, 99, at); err != ErrNotFound {
		t.Errorf("unknown theme: %v", err)
	}
}

// A planned theme that changes nothing, or lacks a file, is in the "To do" list; a draft is not.
func TestTodoThemes(t *testing.T) {
	ctx, at := context.Background(), time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	d, svc := themesFixture(t, at)
	in := themes.Input{Name: "Empty", Enabled: true, Rule: themes.RuleWindow, Starts: "2026-12-20 00:00", Ends: "2026-12-22 23:59"}
	if _, err := svc.Create(ctx, themes.Actor{}, in); err != nil {
		t.Fatal(err)
	}
	in.Name, in.Enabled = "Draft", false
	if _, err := svc.Create(ctx, themes.Actor{}, in); err != nil {
		t.Fatal(err)
	}
	in.Name, in.Enabled, in.Starts, in.Ends = "Far", true, "2027-06-01 00:00", "2027-06-02 23:59"
	if _, err := svc.Create(ctx, themes.Actor{}, in); err != nil {
		t.Fatal(err)
	}
	got, err := d.todoThemes(ctx, at.Unix())
	if err != nil || len(got) != 1 || got[0].Code != "theme.no_picture" || got[0].Severity != Soon || got[0].Facts.Name != "Empty" || got[0].Facts.At == 0 {
		t.Fatalf("%v %+v", err, got)
	}
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
