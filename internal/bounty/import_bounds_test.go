package bounty

// Import of bounties (batch 128, reviews 5-08 and 5-09): the MaxNotices bound also holds for
// a merge import, and the applied plan is the one that was confirmed.

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"bfserver/internal/db"
)

// Two merge imports of 500 new bounties left 1000 bounties in the database; only Create
// held the bound. ApplyRecords (full import) goes through the same apply.
func TestImportHoldsMaxNotices(t *testing.T) {
	d := testDB(t)
	s := NewStore(d, clock())
	batch := func(prefix string) []Notice {
		out := make([]Notice, 0, MaxNotices)
		for i := 1; i <= MaxNotices; i++ {
			out = append(out, notice(prefix+"-"+strconv.Itoa(i), "battles", StateWanted))
		}
		return out
	}
	if _, err := s.Import(ctx, actor, batch("COMBAT"), false, ""); err != nil {
		t.Fatalf("first import: %v", err)
	}
	second := batch("UNITE")
	if _, err := s.Plan(ctx, second, false); !errors.Is(err, ErrFull) {
		t.Errorf("dry-run check of the second import: %v (ErrFull expected)", err)
	}
	if _, err := s.Import(ctx, actor, second, false, ""); !errors.Is(err, ErrFull) {
		t.Errorf("second import in merge mode: %v (ErrFull expected)", err)
	}
	raw, err := json.Marshal(func() []docNotice {
		var out []docNotice
		for _, n := range second {
			out = append(out, toDoc(n))
		}
		return out
	}())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CheckRecords(ctx, d, raw); !errors.Is(err, ErrFull) {
		t.Errorf("section of the full import, check: %v (ErrFull expected)", err)
	}
	if err := db.RunInTx(ctx, d, func(tx *db.Tx) error { return ApplyRecords(ctx, tx, raw, 1) }); !errors.Is(err, ErrFull) {
		t.Errorf("section of the full import, apply: %v (ErrFull expected)", err)
	}
	// Replacement stays allowed: the list does not grow.
	if _, err := s.Import(ctx, actor, second, true, ""); err != nil {
		t.Errorf("import in replace mode: %v", err)
	}
	list, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) > MaxNotices {
		t.Fatalf("%d bounties in the database after the imports; the bound is %d", len(list), MaxNotices)
	}
}

// Account A checks an import (COMBAT-1 "unchanged"); account B sets COMBAT-1 to
// "found"; A applies its token: nothing must overwrite B's change.
func TestImportRejectsStalePlan(t *testing.T) {
	d := testDB(t)
	s := NewStore(d, clock())
	if _, err := s.Create(ctx, actor, notice("COMBAT-1", "battles", StateWanted)); err != nil {
		t.Fatal(err)
	}
	doc := []Notice{notice("COMBAT-1", "battles", StateWanted), notice("EFFET-1", "effects", StateWanted)}
	p, err := s.Plan(ctx, doc, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Same != 1 || p.Created != 1 || p.Replaced != 0 || p.State == "" {
		t.Fatalf("plan shown: %+v", p)
	}
	state, err := RecordsState(ctx, d)
	if err != nil || state != p.State {
		t.Fatalf("fingerprint of the section: %q, %v (plan: %q)", state, err, p.State)
	}

	list, _ := s.List(ctx)
	edited := list[0]
	edited.State = StateFound
	if err := s.Update(ctx, Actor{ID: 8, Login: "b"}, edited, edited.UpdatedAt); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Import(ctx, actor, doc, false, p.State); !errors.Is(err, ErrChanged) {
		t.Fatalf("applying a stale plan: %v (ErrChanged expected)", err)
	}
	after, _, err := s.Get(ctx, edited.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != StateFound {
		t.Fatalf("B's edit is lost: COMBAT-1 is %q", after.State)
	}
	if state, _ := RecordsState(context.Background(), d); state == p.State {
		t.Fatal("the fingerprint of the list did not follow B's edit")
	}
	// A plan redone on the current list applies.
	p2, err := s.Plan(ctx, doc, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Import(ctx, actor, doc, false, p2.State); err != nil {
		t.Fatalf("plan up to date: %v", err)
	}
}
