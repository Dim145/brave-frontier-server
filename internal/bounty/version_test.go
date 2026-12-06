package bounty

// Version check of bounties (batch 128, review 5-13): the version of a form is the
// modification date, in seconds. Two writes within the same second both went through; the
// first was lost.

import (
	"errors"
	"testing"
	"time"
)

func TestTwoWritesInTheSameSecond(t *testing.T) {
	d := testDB(t)
	at := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	s := NewStore(d, func() time.Time { return at })
	id, err := s.Create(ctx, actor, notice("COMBAT-1", "battles", StateWanted))
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	version := n.UpdatedAt // both forms were opened on this version
	a := n
	a.State = StateFound
	if err := s.Update(ctx, actor, a, version); err != nil {
		t.Fatalf("first write: %v", err)
	}
	b := n
	b.Priority = PriorityHigh
	if err := s.Update(ctx, Actor{ID: 8, Login: "b"}, b, version); !errors.Is(err, ErrConflict) {
		t.Fatalf("second write on the old version, in the same second: %v (ErrConflict expected)", err)
	}
	if after, _, _ := s.Get(ctx, id); after.State != StateFound {
		t.Fatalf("the first write is lost: %+v", after)
	}
}
