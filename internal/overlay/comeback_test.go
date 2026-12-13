package overlay

// The comeback gift (extension X29, server/comeback_gift.json): the registry, the file written
// by the overlay, its dry-run verdict (the server's reader), its effects, its state once the
// server has read it again, and the import of a single file by its shape.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/forge"
)

func TestComebackGiftChange(t *testing.T) {
	f := newFixture(t, nil)
	s := f.s
	prev := forge.BalanceRoot()
	forge.SetBalanceRoot(f.root)
	t.Cleanup(func() {
		forge.SetBalanceRoot(prev)
		forge.GetComebackGift()
	})

	if spec, ok := Lookup(PathComebackGift); !ok || spec.Kind.ID != KindComebackGift || spec.Kind.Apply != ApplyHot ||
		!spec.Writable || spec.Domain != DomainBonus || !slices.Contains(FixedPaths(), PathComebackGift) {
		t.Fatalf("registry: %+v %v", spec, ok)
	}
	st, err := s.ComebackGift()
	// Without a file the form starts from what is in force: off, nothing is given.
	if err != nil || st.Present || st.Gift.Enabled || st.Gift.AbsentDays != forge.ComebackDefaultDays || len(st.Gift.Gifts) != 0 {
		t.Fatalf("no file: %+v %v", st, err)
	}
	if fs, err := s.State(ctx, PathComebackGift); err != nil || fs.State != StateAbsent || inEN(fs.Detail) != "No comeback gift." {
		t.Fatalf("state without a file: %+v %v", fs, err)
	}

	g := forge.ComebackGift{Enabled: true, AbsentDays: 10, Text: "Welcome back!",
		Gifts: []forge.ComebackGiftLine{{Type: "gems", Count: 5}, {Type: "unit", ID: "60143", Count: 1}}}
	ch := s.ComebackGiftChange(g, false, "")
	if ch.Path != PathComebackGift || !strings.HasPrefix(string(ch.Content), "{\n  \"format\": 1,\n  \"enabled\": true,\n  \"absent_days\": 10,") {
		t.Fatalf("change: %+v", ch)
	}
	rep, err := s.Validate(ctx, []Change{ch})
	if err != nil || rep.Blocked || rep.Files[0].After.Status != VerdictOK ||
		inEN(rep.Files[0].After.Summary) != "comeback gift in service: 2 gift(s) after 10 day(s) of absence" {
		t.Fatalf("dry run: %+v %v", rep, err)
	}
	if e := strings.Join(inENs(rep.Files[0].Effects), "\n"); !strings.Contains(e,
		`Comeback gift: no comeback gift → ×5 gems, ×1 unit 60143, at the first login after 10 day(s) of absence, with the text "Welcome back!".`) ||
		!strings.Contains(e, "Taken by the server at the next login") {
		t.Fatalf("effects: %s", e)
	}
	// What the server's reader rejects is blocked.
	bad := Change{Path: PathComebackGift, Content: []byte(`{"format": 1, "enabled": true, "gifts": [{"type": "gems", "count": 0}]}`)}
	if rep, _ := s.Validate(ctx, []Change{bad}); !rep.Blocked ||
		rep.Files[0].After.Error != "gifts[0]: count must be a whole number from 1 to 9999 for gems." {
		t.Fatalf("rejected: %+v", rep.Files[0].After)
	}
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{bad}); err == nil {
		t.Fatal("written despite the refusal")
	}

	// Written: taken at the next login, then applied.
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	if st, err = s.ComebackGift(); err != nil || !st.Present || st.SHA != sha(ch.Content) || st.Gift.AbsentDays != 10 || len(st.Gift.Gifts) != 2 {
		t.Fatalf("after writing: %+v %v", st, err)
	}
	if got, ok := forge.GetComebackGift(); !ok || got.Text != "Welcome back!" {
		t.Fatalf("server: %+v %v", got, ok)
	}
	if fs, err := s.State(ctx, PathComebackGift); err != nil || fs.State != StateApplied {
		t.Fatalf("state: %+v %v", fs, err)
	}

	// Disabled: nothing given any more.
	g.Enabled = false
	off := s.ComebackGiftChange(g, false, sha(ch.Content))
	rep, _ = s.Validate(ctx, []Change{off})
	if inEN(rep.Files[0].After.Summary) != "comeback gift disabled: nothing is given" ||
		!strings.Contains(strings.Join(inENs(rep.Files[0].Effects), "\n"), "→ no comeback gift (disabled).") {
		t.Fatalf("disabled: %+v", rep.Files[0])
	}

	// A single imported file is placed by its shape, the short one too.
	var v any
	_ = json.Unmarshal(ch.Content, &v)
	if p, ok := deducePath(v); !ok || p != PathComebackGift {
		t.Fatalf("import by shape: %q %v", p, ok)
	}
	_ = json.Unmarshal([]byte(`{"format": 1, "enabled": true, "gifts": []}`), &v)
	if p, ok := deducePath(v); !ok || p != PathComebackGift {
		t.Fatalf("import by shape, short file: %q %v", p, ok)
	}

	// Removed: the file goes, no comeback gift.
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{s.ComebackGiftChange(g, true, sha(ch.Content))}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.read(PathComebackGift); ok {
		t.Fatal("file still there")
	}
	if _, ok := forge.GetComebackGift(); ok {
		t.Fatal("comeback gift still in service")
	}
}
