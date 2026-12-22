package shop

import (
	"slices"
	"testing"
)

// The order: one place at a time, within the category, the archived offers left out; the ends
// write nothing, the version does not change, each move is in the log.
func TestMove(t *testing.T) {
	s, d, _ := newShop(t)
	for range 4 {
		if _, err := s.SaveOffer(ctx, admin, 0, 0, basic()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetOfferState(ctx, admin, 2, StateArchived); err != nil {
		t.Fatal(err)
	}
	order := func() (ids []int64) {
		all, err := s.Offers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range all {
			if o.State != StateArchived {
				ids = append(ids, o.ID)
			}
			if o.Version != 1 {
				t.Errorf("offer %d: version %d", o.ID, o.Version)
			}
		}
		return ids
	}
	for _, step := range []struct {
		id        int64
		up, moved bool
		want      []int64
	}{{4, true, true, []int64{1, 4, 3}}, {4, true, true, []int64{4, 1, 3}}, {4, true, false, []int64{4, 1, 3}},
		{1, false, true, []int64{4, 3, 1}}, {1, false, false, []int64{4, 3, 1}}} {
		moved, err := s.MoveOffer(ctx, admin, step.id, step.up)
		if err != nil || moved != step.moved || !slices.Equal(order(), step.want) {
			t.Fatalf("%+v: %v %v %v", step, moved, err, order())
		}
	}
	_, err := s.MoveOffer(ctx, admin, 2, true)
	wantAdmin(t, err, "offer_state")
	_, err = s.MoveOffer(ctx, admin, 99, true)
	wantAdmin(t, err, "offer_not_found")
	for _, name := range []string{"A", "B"} {
		if _, err := s.SaveCategory(ctx, admin, 0, CategoryInput{TitleEN: name}); err != nil {
			t.Fatal(err)
		}
	}
	if moved, err := s.MoveCategory(ctx, admin, 2, true); err != nil || !moved {
		t.Fatalf("category: %v %v", moved, err)
	}
	if cats, _ := s.Categories(ctx); cats[0].ID != 2 {
		t.Errorf("categories: %+v", cats)
	}
	res, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_audit_log WHERE action IN ('shop.offer.order', 'shop.category.order') AND result = 'ok';")
	if err != nil || res.At(0).Int64("n") != 4 {
		t.Errorf("log: %v %v", res, err)
	}
}
