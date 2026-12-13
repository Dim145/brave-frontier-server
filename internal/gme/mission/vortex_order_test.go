package mission

// Intended deviation E54: the areas inside a Vortex category in display order
// (vortex_order.go).

import (
	"slices"
	"testing"

	"bfserver/internal/packets"
)

func TestSortVortexSubAreas(t *testing.T) {
	under := func(p string) *string { return &p }
	areas := []packets.AreaMst{
		{AreaID: 1, LandID: 1, DisplayOrder: 1},     // story: stays
		{AreaID: 100, LandID: 99, DisplayOrder: 60}, // root
		{AreaID: 110, LandID: 99, ParentAreaID: under("100"), DisplayOrder: 20141029},
		{AreaID: 120, LandID: 99, ParentAreaID: under("100"), DisplayOrder: 20180401},
		{AreaID: 200, LandID: 99, ParentAreaID: under("0"), DisplayOrder: 50}, // root
		{AreaID: 130, LandID: 99, ParentAreaID: under("100"), DisplayOrder: 20171221},
		{AreaID: 210, LandID: 99, ParentAreaID: under("200"), DisplayOrder: 5},
		{AreaID: 220, LandID: 99, ParentAreaID: under("200"), DisplayOrder: 5},
		{AreaID: 2, LandID: 1, ParentAreaID: under("1"), DisplayOrder: 9}, // not the Vortex
	}
	source := slices.Clone(areas)
	got := SortVortexSubAreas(areas)
	var ids []int32
	for i := range got {
		ids = append(ids, int32(got[i].AreaID))
	}
	// The sub-area rows (places 2, 3, 5, 6, 7) in display order, then by id; the rest stays.
	want := []int32{1, 100, 120, 130, 200, 110, 210, 220, 2}
	if !slices.Equal(ids, want) {
		t.Fatalf("order: got %v, want %v", ids, want)
	}
	for i := range areas {
		if areas[i].AreaID != source[i].AreaID {
			t.Fatalf("the source table changed at %d", i)
		}
	}
	// Category 100 lists 120 (2018), 130 (2017), 110 (2014); category 200 lists 210, 220.
	children := func(table []packets.AreaMst, parent int32) []int32 {
		var out []int32
		for i := range table {
			if parentOf(&table[i]) == parent {
				out = append(out, int32(table[i].AreaID))
			}
		}
		return out
	}
	if c := children(got, 100); !slices.Equal(c, []int32{120, 130, 110}) {
		t.Errorf("category 100: %v", c)
	}
	if c := children(got, 200); !slices.Equal(c, []int32{210, 220}) {
		t.Errorf("category 200: %v", c)
	}

	// Already in order: the same table comes back, not a copy.
	again := SortVortexSubAreas(got)
	if &again[0] != &got[0] {
		t.Error("a table already in order was copied")
	}
}
