package workshop

import (
	"slices"
	"testing"
)

// TestPublishOf: a draft that is not ready does not hold back the one that is; the plan of the
// chosen contents names only them, and only they are published.
func TestPublishOf(t *testing.T) {
	f := newFixture(t)
	ready, held := f.token("9001", "Ready", true), f.token("9002", "No icon", false)
	all, err := f.s.Plan(ctx)
	if err != nil || len(all.Contents) != 2 || !all.Blocked() {
		t.Fatalf("whole plan: %+v %v", all, err)
	}
	p, err := f.s.PlanOf(ctx, []int64{ready.ID})
	if err != nil || len(p.Contents) != 1 || p.Contents[0].ID != ready.ID || p.Blocked() || p.Key == all.Key {
		t.Fatalf("plan of one: %+v %v", p, err)
	}
	if _, err := f.s.PublishOf(ctx, f.actor, []int64{ready.ID}, all.Key); err == nil {
		t.Fatal("the key of another plan was accepted")
	}
	pub, err := f.s.PublishOf(ctx, f.actor, []int64{ready.ID}, p.Key)
	if err != nil || len(pub.Contents) != 1 {
		t.Fatalf("publication: %+v %v", pub, err)
	}
	for id, want := range map[int64]string{ready.ID: StatePublished, held.ID: StatePending} {
		if d, _ := f.s.Get(ctx, id); d.State() != want {
			t.Errorf("%s: %s, want %s", d.Name(), d.State(), want)
		}
	}
	if p, err := f.s.PlanOf(ctx, []int64{ready.ID}); err != nil || len(p.Contents) != 0 {
		t.Fatalf("nothing left for it: %+v %v", p, err)
	}
	if p, err := f.s.PlanOf(ctx, []int64{}); err != nil || len(p.Contents) != 0 {
		t.Fatalf("nothing chosen: %+v %v", p, err)
	}
}

// TestNamedBy: what a form names, by kind (its template and its own id left out).
func TestNamedBy(t *testing.T) {
	refs := namedBy(unitKind{}, Form{"id": "910011", "template": "10011", "evo_to": "910012", "evo_to_materials": "910013,item:800001", "bb": "910014"})
	want := []Ref{{unitKindID, "910012"}, {unitKindID, "910013"}, {"item", "800001"}}
	if !slices.Equal(refs, want) {
		t.Fatalf("unit: %v", refs)
	}
	refs = namedBy(missionKind{}, Form{"id": "1", "template": "2", "dungeon": "197000", "prerequisite": "3,4"})
	if !slices.Equal(refs, []Ref{{dungeonKindID, "197000"}, {missionKindID, "3"}, {missionKindID, "4"}}) {
		t.Fatalf("mission: %v", refs)
	}
}
