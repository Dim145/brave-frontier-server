package summon

// The pool by intentions: a share per rarity and a boost per featured unit, instead of raw
// weights. The game only knows weights (P(unit) = weight ÷ total); this file converts both
// ways. The model: inside a rarity, each unit takes a part of the share in proportion to its
// boost (1 for an ordinary unit), so a ×3 comes out three times as often as an ordinary unit of
// the same rarity.

import (
	"math"
	"math/big"
	"math/rand/v2"
	"slices"
)

// fullShare is 100 %: the shares are counted in hundredths of a percent.
const fullShare = 10_000

// maxTotal bounds the total of the weights: the server refuses more than 2,147,483,647.
const maxTotal = 2_000_000_000

// boosts are the boosts the form offers; 1 is an ordinary unit.
var boosts = []int{1, 2, 3, 5}

// weighted is a unit of a pool with its weight.
type weighted struct {
	Unit   uint32
	Rarity int32
	Weight uint64
}

// intentUnit is a unit of the pool and its boost.
type intentUnit struct {
	Unit   uint32
	Rarity int32
	Boost  int
}

// intent is a pool by intentions. Shares: hundredths of a percent by rarity; a rarity at 0 never
// comes out.
type intent struct {
	Units  []intentUnit
	Shares map[int32]int
}

// total returns the sum of the shares, fullShare when everything is placed.
func (in intent) total() int {
	sum := 0
	for _, s := range in.Shares {
		sum += s
	}
	return sum
}

// parts returns, for each rarity, the sum of the boosts of its units.
func (in intent) parts() map[int32]int {
	out := map[int32]int{}
	for _, u := range in.Units {
		out[u.Rarity] += u.Boost
	}
	return out
}

// rarities returns the rarities of the units, from the highest.
func (in intent) rarities() []int32 {
	var out []int32
	for _, u := range in.Units {
		if !slices.Contains(out, u.Rarity) {
			out = append(out, u.Rarity)
		}
	}
	slices.Sort(out)
	slices.Reverse(out)
	return out
}

// chance returns the chance of a unit (0 to 1) and what it would be without its boost, the other
// units keeping theirs.
func (in intent) chance(u intentUnit, parts map[int32]int) (with, without float64) {
	share, sum := float64(in.Shares[u.Rarity])/fullShare, parts[u.Rarity]
	if sum == 0 {
		return 0, 0
	}
	return share * float64(u.Boost) / float64(sum), share / float64(sum-u.Boost+1)
}

// weights returns the weight of each unit, in the order of Units: exactly the chances of the
// intentions when whole weights up to maxWeight can say them, otherwise weights that keep every
// boost exact and every share right to the hundredth of a percent. A unit of a rarity at 0 gets 0:
// it leaves the pool. ok is false when the shares do not make 100 %, when a rarity has a share
// but no unit, or when no such weights exist.
func (in intent) weights() (out []uint32, ok bool) {
	parts := in.parts()
	if in.total() != fullShare {
		return nil, false
	}
	for r, s := range in.Shares {
		if s < 0 || (s > 0 && parts[r] == 0) {
			return nil, false
		}
	}
	// base[r] is the weight of an ordinary unit of rarity r.
	base, ok := in.exactBase(parts)
	if !ok {
		if base, ok = in.closestBase(parts); !ok {
			return nil, false
		}
	}
	out = make([]uint32, len(in.Units))
	for i, u := range in.Units {
		out[i] = uint32(base[u.Rarity] * int64(u.Boost))
	}
	return out, true
}

// maxBoost returns the highest boost of each rarity.
func (in intent) maxBoost() map[int32]int64 {
	out := map[int32]int64{}
	for _, u := range in.Units {
		out[u.Rarity] = max(out[u.Rarity], int64(u.Boost))
	}
	return out
}

// fits reports whether the server takes the weights made from base.
func fits(base map[int32]int64, parts map[int32]int, highest map[int32]int64) bool {
	var total int64
	for r, b := range base {
		if b < 1 || b > maxWeight/highest[r] {
			return false
		}
		total += b * int64(parts[r])
	}
	return total <= maxTotal
}

// exactBase returns the smallest whole weights in the exact proportions, false if they are too
// large. An ordinary unit of r has the chance share/parts: all of them on one denominator.
func (in intent) exactBase(parts map[int32]int) (map[int32]int64, bool) {
	common := big.NewInt(1)
	for r, s := range in.Shares {
		if s > 0 {
			d := big.NewInt(int64(parts[r]))
			g := new(big.Int).GCD(nil, nil, common, d)
			common.Mul(common, d.Div(d, g))
		}
	}
	nums, all := map[int32]*big.Int{}, new(big.Int)
	for r, s := range in.Shares {
		if s > 0 {
			n := new(big.Int).Mul(common, big.NewInt(int64(s)))
			nums[r] = n.Div(n, big.NewInt(int64(parts[r])))
			all.GCD(nil, nil, all, nums[r])
		}
	}
	base := map[int32]int64{}
	for r, n := range nums {
		if n.Div(n, all); !n.IsInt64() {
			return nil, false
		}
		base[r] = n.Int64()
	}
	return base, fits(base, parts, in.maxBoost())
}

// closestBase tries many totals and keeps the one whose shares are the closest to those asked;
// false if one of them would not read the same to the hundredth of a percent.
func (in intent) closestBase(parts map[int32]int) (map[int32]int64, bool) {
	highest := in.maxBoost()
	top := float64(maxTotal)
	for r, s := range in.Shares {
		if s > 0 {
			top = min(top, float64(maxWeight/highest[r])*float64(parts[r])*fullShare/float64(s))
		}
	}
	const tries = 4000
	var best map[int32]int64
	bestGap := math.Inf(1)
	for i := range tries {
		want := top * (1 - 0.9*float64(i)/tries)
		base, total := map[int32]int64{}, 0.0
		for r, s := range in.Shares {
			if s > 0 {
				base[r] = max(1, int64(math.Round(want*float64(s)/fullShare/float64(parts[r]))))
				total += float64(base[r] * int64(parts[r]))
			}
		}
		if !fits(base, parts, highest) {
			continue
		}
		gap := 0.0
		for r, b := range base {
			gap = max(gap, math.Abs(fullShare*float64(b*int64(parts[r]))/total-float64(in.Shares[r])))
		}
		if gap < bestGap {
			best, bestGap = base, gap
		}
	}
	return best, bestGap < 0.49
}

// fit says how the intentions read from a pool compare with its weights.
type fit struct {
	// Exact: the intentions give back the same proportions.
	Exact bool
	// Moved: the units whose chance would change by more than half a hundredth of a percent if
	// the intentions were saved; Shift: the largest change, in points of percentage.
	Moved int
	Shift float64
}

// intentOf reads the intentions of a pool from its weights. Lines of the same unit are added up;
// a unit without weight never comes out and is left out.
func intentOf(pool []weighted) (intent, fit) {
	in := intent{Shares: map[int32]int{}}
	var units []weighted
	at := map[uint32]int{}
	var total uint64
	for _, w := range pool {
		if w.Weight == 0 {
			continue
		}
		total += w.Weight
		if i, seen := at[w.Unit]; seen {
			units[i].Weight += w.Weight
			continue
		}
		at[w.Unit] = len(units)
		units = append(units, w)
	}
	if total == 0 {
		return in, fit{Exact: true}
	}
	sums, groups := map[int32]uint64{}, map[int32][]uint64{}
	for _, u := range units {
		sums[u.Rarity] += u.Weight
		groups[u.Rarity] = append(groups[u.Rarity], u.Weight)
	}
	base := map[int32]float64{}
	for r, list := range groups {
		base[r] = baseWeight(list)
	}
	for _, u := range units {
		in.Units = append(in.Units, intentUnit{Unit: u.Unit, Rarity: u.Rarity, Boost: nearestBoost(float64(u.Weight) / base[u.Rarity])})
	}
	in.Shares = shareOut(sums, total)

	f := fit{Exact: true}
	back, ok := in.weights()
	var backTotal uint64
	for _, w := range back {
		backTotal += uint64(w)
	}
	parts := in.parts()
	for i, u := range units {
		if !ok || u.Weight*backTotal != uint64(back[i])*total { // at most 5·10⁹ × 2·10⁹: fits in 64 bits
			f.Exact = false
		}
		with, _ := in.chance(in.Units[i], parts)
		shift := 100 * math.Abs(with-float64(u.Weight)/float64(total))
		f.Shift = max(f.Shift, shift)
		if shift > 0.005 {
			f.Moved++
		}
	}
	if f.Exact {
		f.Moved, f.Shift = 0, 0
	}
	return in, f
}

// baseWeight returns the weight of an ordinary unit of a rarity: the one that makes every weight
// one of the boosts, otherwise the most frequent weight (the lowest of them).
func baseWeight(list []uint64) float64 {
	low := slices.Min(list)
	for _, k := range boosts {
		if !slices.ContainsFunc(list, func(w uint64) bool {
			return w*uint64(k)%low != 0 || !slices.Contains(boosts, int(min(w*uint64(k)/low, 100)))
		}) {
			return float64(low) / float64(k)
		}
	}
	count := map[uint64]int{}
	for _, w := range list {
		count[w]++
	}
	best := low
	for w, n := range count {
		if n > count[best] || (n == count[best] && w < best) {
			best = w
		}
	}
	return float64(best)
}

func nearestBoost(ratio float64) int {
	best := boosts[0]
	for _, b := range boosts {
		if math.Abs(ratio-float64(b)) < math.Abs(ratio-float64(best)) {
			best = b
		}
	}
	return best
}

// shareOut returns the share of each rarity, in hundredths of a percent that add up to 100 %: the
// largest remainders take what rounding leaves.
func shareOut(sums map[int32]uint64, total uint64) map[int32]int {
	type rest struct {
		rarity int32
		left   float64
	}
	out, left, rests := map[int32]int{}, fullShare, []rest{}
	for r, s := range sums {
		exact := fullShare * float64(s) / float64(total)
		out[r] = int(math.Floor(exact + 1e-9))
		left -= out[r]
		rests = append(rests, rest{r, exact - float64(out[r])})
	}
	slices.SortFunc(rests, func(a, b rest) int {
		switch {
		case a.left > b.left:
			return -1
		case a.left < b.left:
			return 1
		}
		return int(b.rarity - a.rarity)
	})
	for i := 0; i < left; i++ {
		out[rests[i%len(rests)].rarity]++
	}
	return out
}

// draw simulates count summons of the pool with the chances of the intentions, like SummonFrom:
// independent pulls. The same seed gives the same units. nil until the shares make 100 %.
func (in intent) draw(count int, seed uint64) []intentUnit {
	if in.total() != fullShare {
		return nil
	}
	rng := rand.New(rand.NewPCG(seed, 0))
	parts := in.parts()
	var out []intentUnit
	for range count {
		x := rng.Float64()
		last := -1
		for i, u := range in.Units {
			p, _ := in.chance(u, parts)
			if p == 0 {
				continue
			}
			last = i
			if x -= p; x < 0 {
				break
			}
		}
		if last < 0 {
			return nil
		}
		out = append(out, in.Units[last])
	}
	return out
}
