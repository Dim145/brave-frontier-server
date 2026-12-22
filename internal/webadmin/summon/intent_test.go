package summon

import (
	"math"
	"slices"
	"testing"
)

func pool(rarity int32, first uint32, weights ...uint64) []weighted {
	var out []weighted
	for i, w := range weights {
		out = append(out, weighted{Unit: first + uint32(i), Rarity: rarity, Weight: w})
	}
	return out
}

func boostsOf(in intent) []int {
	var out []int
	for _, u := range in.Units {
		out = append(out, u.Boost)
	}
	return out
}

func repeat(w uint64, n int) []uint64 { return slices.Repeat([]uint64{w}, n) }

// TestIntentRoundTrip: intentions give weights that read back as the same intentions, exactly.
func TestIntentRoundTrip(t *testing.T) {
	units := func(rarity int32, first uint32, b ...int) []intentUnit {
		var out []intentUnit
		for i, x := range b {
			out = append(out, intentUnit{Unit: first + uint32(i), Rarity: rarity, Boost: x})
		}
		return out
	}
	join := func(l ...[]intentUnit) []intentUnit { return slices.Concat(l...) }
	ones := func(n int, b ...int) []int { return append(slices.Repeat([]int{1}, n), b...) }
	for name, in := range map[string]intent{
		"one unit":         {Units: units(8, 1, 1), Shares: map[int32]int{8: 10000}},
		"mockup":           {Units: join(units(8, 1, ones(9, 5, 3, 2)...), units(7, 100, 1, 1), units(6, 200, 1, 1), units(5, 300, 1, 1, 1, 1)), Shares: map[int32]int{8: 1900, 7: 2400, 6: 2700, 5: 3000}},
		"a rare hundredth": {Units: join(units(8, 1, 1), units(3, 100, ones(700)...)), Shares: map[int32]int{8: 1, 3: 9999}},
		// The exact weights of these would be far beyond 1,000,000.
		"primes": {Units: join(units(8, 1, ones(96, 5)...), units(7, 1000, ones(84, 3, 2)...), units(6, 2000, ones(80, 3)...), units(5, 3000, ones(79)...), units(4, 4000, ones(73)...)),
			Shares: map[int32]int{8: 333, 7: 1667, 6: 2001, 5: 2999, 4: 3000}},
	} {
		w, ok := in.weights()
		if !ok {
			t.Errorf("%s: no weights", name)
			continue
		}
		var list []weighted
		var total uint64
		for i, u := range in.Units {
			if w[i] < 1 || w[i] > maxWeight {
				t.Fatalf("%s: weight %d", name, w[i])
			}
			list = append(list, weighted{u.Unit, u.Rarity, uint64(w[i])})
			total += uint64(w[i])
		}
		if total > maxTotal {
			t.Errorf("%s: total %d", name, total)
		}
		back, f := intentOf(list)
		if !f.Exact || f.Moved != 0 || !slices.Equal(boostsOf(back), boostsOf(in)) {
			t.Errorf("%s: %+v, boosts %v", name, f, boostsOf(back))
		}
		for r, s := range in.Shares {
			if back.Shares[r] != s {
				t.Errorf("%s: %d★ at %d, want %d", name, r, back.Shares[r], s)
			}
		}
		// The chances the form shows are those of the weights.
		parts := in.parts()
		for i, u := range in.Units {
			p, _ := in.chance(u, parts)
			if math.Abs(p-float64(w[i])/float64(total)) > 0.00005 {
				t.Errorf("%s: unit %d at %v, weight %d of %d", name, u.Unit, p, w[i], total)
			}
		}
	}
}

func TestIntentOfWeights(t *testing.T) {
	// ×2 and ×3 without an ordinary unit; ×2 and ×5 with one.
	in, f := intentOf(slices.Concat(pool(8, 1, 20, 30), pool(7, 10, 10, 20, 50)))
	if !slices.Equal(boostsOf(in), []int{2, 3, 1, 2, 5}) || in.total() != fullShare || f.Exact {
		t.Errorf("boosts %v, %+v", boostsOf(in), f) // 50 ÷ 130 is not a round share
	}
	if f.Shift > 0.01 {
		t.Errorf("rounding the shares moves a unit by %v points", f.Shift)
	}
	// Weights that no boost explains: the closest, and how far it is.
	in, f = intentOf(pool(3, 1, append(repeat(100, 6), 20, 180)...))
	if f.Exact || f.Moved != 8 || f.Shift < 1 || !slices.Equal(boostsOf(in), []int{1, 1, 1, 1, 1, 1, 1, 2}) {
		t.Errorf("weights that do not fit: %v %+v", boostsOf(in), f)
	}
	// The same unit twice adds up; a weight of 0 never comes out.
	in, f = intentOf([]weighted{{1, 5, 10}, {1, 5, 10}, {2, 5, 10}, {3, 4, 0}})
	if !f.Exact || !slices.Equal(boostsOf(in), []int{2, 1}) || len(in.Shares) != 1 {
		t.Errorf("same unit twice: %+v %+v", in, f)
	}
	if in, f := intentOf(nil); len(in.Units) != 0 || !f.Exact || in.total() != 0 {
		t.Errorf("empty pool: %+v %+v", in, f)
	}
}

func TestIntentRefusals(t *testing.T) {
	two := []intentUnit{{1, 8, 1}, {2, 5, 1}}
	for name, shares := range map[string]map[int32]int{"97 %": {8: 700, 5: 9000}, "103 %": {8: 1300, 5: 9000}, "no unit": {8: 1000, 5: 8000, 4: 1000}, "negative": {8: -100, 5: 10100}} {
		if _, ok := (intent{Units: two, Shares: shares}).weights(); ok {
			t.Errorf("%s accepted", name)
		}
	}
	// A share at 0: the unit gets no weight.
	if w, ok := (intent{Units: two, Shares: map[int32]int{8: 0, 5: fullShare}}).weights(); !ok || !slices.Equal(w, []uint32{0, 1}) {
		t.Errorf("share at 0: %v %v", w, ok)
	}
	if _, ok := (intent{}).weights(); ok {
		t.Error("empty pool accepted")
	}
}

func TestBoostSentence(t *testing.T) {
	in := intent{Units: []intentUnit{{1, 8, 3}, {2, 8, 1}, {3, 8, 1}, {4, 5, 5}}, Shares: map[int32]int{8: 1500, 5: 8500}}
	parts := in.parts()
	if with, without := in.chance(in.Units[0], parts); math.Abs(with-0.09) > 1e-12 || math.Abs(without-0.05) > 1e-12 {
		t.Errorf("boosted: %v against %v", with, without)
	}
	if with, without := in.chance(in.Units[3], parts); with != without {
		t.Errorf("alone in its rarity: %v against %v", with, without)
	}
}

func TestDraw(t *testing.T) {
	in := intent{Units: []intentUnit{{1, 8, 1}, {2, 5, 3}, {3, 5, 1}, {4, 4, 1}}, Shares: map[int32]int{8: 1000, 5: 9000, 4: 0}}
	if a, b := in.draw(10, 7), in.draw(10, 7); len(a) != 10 || !slices.Equal(a, b) {
		t.Errorf("same seed: %v, %v", a, b)
	}
	got := map[uint32]int{}
	for _, u := range in.draw(20000, 1) {
		got[u.Unit]++
	}
	for id, want := range map[uint32]int{1: 2000, 2: 13500, 3: 4500, 4: 0} {
		if math.Abs(float64(got[id]-want)) > 300 {
			t.Errorf("unit %d drawn %d times, about %d expected", id, got[id], want)
		}
	}
	in.Shares[8] = 700
	if in.draw(10, 1) != nil {
		t.Error("drawn before the shares make 100 %")
	}
}
