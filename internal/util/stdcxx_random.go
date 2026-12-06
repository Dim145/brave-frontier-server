package util

// <random> engines and distributions copied from libstdc++ 14 (GCC 14.2, aarch64, the one that
// compiles the oracle): bits/random.h, bits/random.tcc, bits/uniform_int_dist.h,
// bits/stl_algo.h (shuffle). A seeded draw (seed_seq of a std::hash, fixed seed) gives exactly
// the same numbers as in C++; testdata/stdcxx_vectors.cpp provides the reference vectors.
//
// Faithful-port notes:
//   - the result_type of the standard engines (uint_fast32_t, uint_fast64_t) is
//     unsigned long (64 bits) in LP64; the distributions therefore compute in
//     unsigned 64 bits (__uctype), which uniformU64 does;
//   - floats: Go may fuse a*b+c into an FMA on arm64; the explicit
//     float64(…) conversions prevent it, like the Debug build (-O0) of the
//     oracle, which does not fuse.

import (
	"math"
	"math/bits"
	"sort"
)

// URBG is a uniform random bit generator (UniformRandomBitGenerator) as libstdc++'s
// distributions see it: Next returns operator()(), Min and Max the bounds of the engine.
type URBG interface {
	Next() uint64
	Min() uint64
	Max() uint64
}

// ---------------------------------------------------------------------------
// std::seed_seq

// SeedSeq is std::seed_seq: a sequence of 32-bit seeds.
type SeedSeq struct {
	v []uint32
}

// NewSeedSeq creates std::seed_seq{values...} (values taken modulo 2^32).
func NewSeedSeq(values ...uint32) *SeedSeq {
	return &SeedSeq{v: append([]uint32(nil), values...)}
}

// Size returns seed_seq::size().
func (q *SeedSeq) Size() int { return len(q.v) }

// Generate fills dst like seed_seq::generate(begin, end).
func (q *SeedSeq) Generate(dst []uint32) {
	n := len(dst)
	if n == 0 {
		return
	}
	for i := range dst {
		dst[i] = 0x8b8b8b8b
	}
	s := len(q.v)
	var t int
	switch {
	case n >= 623:
		t = 11
	case n >= 68:
		t = 7
	case n >= 39:
		t = 5
	case n >= 7:
		t = 3
	default:
		t = (n - 1) / 2
	}
	p := (n - t) / 2
	qq := p + t
	m := max(s+1, n)

	// k == 0: all elements are 0x8b8b8b8b.
	{
		r1 := uint32(1371501266)
		r2 := r1 + uint32(s)
		dst[p] += r1
		dst[qq] += r2
		dst[0] = r2
	}
	for k := 1; k <= s; k++ {
		kn := k % n
		kpn := (k + p) % n
		kqn := (k + qq) % n
		arg := dst[kn] ^ dst[kpn] ^ dst[(k-1)%n]
		r1 := 1664525 * (arg ^ (arg >> 27))
		r2 := r1 + uint32(kn) + q.v[k-1]
		dst[kpn] += r1
		dst[kqn] += r2
		dst[kn] = r2
	}
	for k := s + 1; k < m; k++ {
		kn := k % n
		kpn := (k + p) % n
		kqn := (k + qq) % n
		arg := dst[kn] ^ dst[kpn] ^ dst[(k-1)%n]
		r1 := 1664525 * (arg ^ (arg >> 27))
		r2 := r1 + uint32(kn)
		dst[kpn] += r1
		dst[kqn] += r2
		dst[kn] = r2
	}
	for k := m; k < m+n; k++ {
		kn := k % n
		kpn := (k + p) % n
		kqn := (k + qq) % n
		arg := dst[kn] + dst[kpn] + dst[(k-1)%n]
		r3 := 1566083941 * (arg ^ (arg >> 27))
		r4 := r3 - uint32(kn)
		dst[kpn] ^= r3
		dst[kqn] ^= r4
		dst[kn] = r4
	}
}

// ---------------------------------------------------------------------------
// std::mt19937

const (
	mt32N = 624
	mt32M = 397
)

// MT19937 is std::mt19937 (libstdc++'s 32-bit mersenne_twister_engine).
type MT19937 struct {
	x [mt32N]uint32
	p int
}

// MT19937DefaultSeed is mersenne_twister_engine::default_seed.
const MT19937DefaultSeed = 5489

// NewMT19937 creates std::mt19937(seed).
func NewMT19937(seed uint32) *MT19937 {
	g := &MT19937{}
	g.Seed(seed)
	return g
}

// NewMT19937SeedSeq creates std::mt19937(seq).
func NewMT19937SeedSeq(seq *SeedSeq) *MT19937 {
	g := &MT19937{}
	g.SeedSeq(seq)
	return g
}

// Seed: seed(result_type). The C++ seed is a uint_fast32_t (64 bits) taken modulo 2^32: pass
// uint32(seed).
func (g *MT19937) Seed(sd uint32) {
	g.x[0] = sd
	for i := 1; i < mt32N; i++ {
		x := g.x[i-1]
		x ^= x >> 30
		x *= 1812433253
		x += uint32(i)
		g.x[i] = x
	}
	g.p = mt32N
}

// SeedSeq: seed(Sseq&).
func (g *MT19937) SeedSeq(q *SeedSeq) {
	var arr [mt32N]uint32
	q.Generate(arr[:])
	zero := true
	for i := 0; i < mt32N; i++ {
		g.x[i] = arr[i]
		if zero {
			if i == 0 {
				if g.x[0]&0x80000000 != 0 {
					zero = false
				}
			} else if g.x[i] != 0 {
				zero = false
			}
		}
	}
	if zero {
		g.x[0] = 0x80000000
	}
	g.p = mt32N
}

func (g *MT19937) genRand() {
	const upper, lower = 0x80000000, 0x7fffffff
	const a = 0x9908b0df
	for k := 0; k < mt32N-mt32M; k++ {
		y := g.x[k]&upper | g.x[k+1]&lower
		g.x[k] = g.x[k+mt32M] ^ y>>1 ^ (y&1)*a
	}
	for k := mt32N - mt32M; k < mt32N-1; k++ {
		y := g.x[k]&upper | g.x[k+1]&lower
		g.x[k] = g.x[k+mt32M-mt32N] ^ y>>1 ^ (y&1)*a
	}
	y := g.x[mt32N-1]&upper | g.x[0]&lower
	g.x[mt32N-1] = g.x[mt32M-1] ^ y>>1 ^ (y&1)*a
	g.p = 0
}

// Uint32 returns operator()().
func (g *MT19937) Uint32() uint32 {
	if g.p >= mt32N {
		g.genRand()
	}
	z := g.x[g.p]
	g.p++
	z ^= z >> 11
	z ^= (z << 7) & 0x9d2c5680
	z ^= (z << 15) & 0xefc60000
	z ^= z >> 18
	return z
}

// Discard: discard(n).
func (g *MT19937) Discard(n uint64) {
	for ; n > 0; n-- {
		g.Uint32()
	}
}

// Next, Min and Max make MT19937 a URBG.
func (g *MT19937) Next() uint64 { return uint64(g.Uint32()) }
func (g *MT19937) Min() uint64  { return 0 }
func (g *MT19937) Max() uint64  { return math.MaxUint32 }

// ---------------------------------------------------------------------------
// std::mt19937_64

const (
	mt64N = 312
	mt64M = 156
)

// MT19937_64 is std::mt19937_64.
type MT19937_64 struct {
	x [mt64N]uint64
	p int
}

// NewMT19937_64 creates std::mt19937_64(seed).
func NewMT19937_64(seed uint64) *MT19937_64 {
	g := &MT19937_64{}
	g.Seed(seed)
	return g
}

// NewMT19937_64SeedSeq creates std::mt19937_64(seq).
func NewMT19937_64SeedSeq(seq *SeedSeq) *MT19937_64 {
	g := &MT19937_64{}
	g.SeedSeq(seq)
	return g
}

// Seed: seed(result_type).
func (g *MT19937_64) Seed(sd uint64) {
	g.x[0] = sd
	for i := 1; i < mt64N; i++ {
		x := g.x[i-1]
		x ^= x >> 62
		x *= 6364136223846793005
		x += uint64(i)
		g.x[i] = x
	}
	g.p = mt64N
}

// SeedSeq: seed(Sseq&); two 32-bit words per state (k = 2).
func (g *MT19937_64) SeedSeq(q *SeedSeq) {
	var arr [mt64N * 2]uint32
	q.Generate(arr[:])
	const upper = uint64(0xffffffff80000000) // (~0) << 31
	zero := true
	for i := 0; i < mt64N; i++ {
		g.x[i] = uint64(arr[2*i]) + uint64(arr[2*i+1])<<32
		if zero {
			if i == 0 {
				if g.x[0]&upper != 0 {
					zero = false
				}
			} else if g.x[i] != 0 {
				zero = false
			}
		}
	}
	if zero {
		g.x[0] = 1 << 63
	}
	g.p = mt64N
}

func (g *MT19937_64) genRand() {
	const upper = uint64(0xffffffff80000000) // (~0) << 31
	const lower = ^upper
	const a = 0xb5026f5aa96619e9
	for k := 0; k < mt64N-mt64M; k++ {
		y := g.x[k]&upper | g.x[k+1]&lower
		g.x[k] = g.x[k+mt64M] ^ y>>1 ^ (y&1)*a
	}
	for k := mt64N - mt64M; k < mt64N-1; k++ {
		y := g.x[k]&upper | g.x[k+1]&lower
		g.x[k] = g.x[k+mt64M-mt64N] ^ y>>1 ^ (y&1)*a
	}
	y := g.x[mt64N-1]&upper | g.x[0]&lower
	g.x[mt64N-1] = g.x[mt64M-1] ^ y>>1 ^ (y&1)*a
	g.p = 0
}

// Uint64 returns operator()().
func (g *MT19937_64) Uint64() uint64 {
	if g.p >= mt64N {
		g.genRand()
	}
	z := g.x[g.p]
	g.p++
	z ^= (z >> 29) & 0x5555555555555555
	z ^= (z << 17) & 0x71d67fffeda60000
	z ^= (z << 37) & 0xfff7eee000000000
	z ^= z >> 43
	return z
}

// Next, Min and Max make MT19937_64 a URBG.
func (g *MT19937_64) Next() uint64 { return g.Uint64() }
func (g *MT19937_64) Min() uint64  { return 0 }
func (g *MT19937_64) Max() uint64  { return math.MaxUint64 }

// ---------------------------------------------------------------------------
// std::uniform_int_distribution

// Integer: the integer types that uniform_int_distribution takes.
type Integer interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr
}

// UniformInt returns std::uniform_int_distribution<T>(a, b)(g): an integer in [a, b] drawn
// like libstdc++ 14 (Lemire's "nearly divisionless" reduction when the engine produces exactly
// 32 or 64 bits). a > b is undefined behaviour in C++ (assertion): here the result is that of
// the modular computation.
func UniformInt[T Integer](g URBG, a, b T) T {
	// __uctype(b) - __uctype(a): conversion to unsigned 64 bits, with sign extension for
	// signed types, as in C++.
	return T(uniformU64(g, uint64(a), uint64(b)))
}

// uniformU64 is uniform_int_distribution::operator() computed in __uctype (unsigned long):
// returns a + a draw from [0, b-a].
func uniformU64(g URBG, a, b uint64) uint64 {
	urngmin := g.Min()
	urngrange := g.Max() - urngmin
	urange := b - a
	var ret uint64
	switch {
	case urngrange > urange:
		// Reduction.
		uerange := urange + 1
		switch urngrange {
		case math.MaxUint64:
			ret = nd64(g, uerange)
		case math.MaxUint32:
			ret = uint64(nd32(g, uint32(uerange)))
		default:
			// General case (two divisions).
			scaling := urngrange / uerange
			past := uerange * scaling
			for {
				ret = g.Next() - urngmin
				if ret < past {
					break
				}
			}
			ret /= scaling
		}
	case urngrange < urange:
		// Upscaling: (urngrange + 1) * high + low.
		for {
			uerngrange := urngrange + 1
			tmp := uerngrange * uniformU64(g, 0, urange/uerngrange)
			ret = tmp + (g.Next() - urngmin)
			if !(ret > urange || ret < tmp) {
				break
			}
		}
	default:
		ret = g.Next() - urngmin
	}
	return ret + a
}

// nd32 is _S_nd<uint64_t>(g, range): Lemire's reduction for an engine of exactly 32 bits.
func nd32(g URBG, rng uint32) uint32 {
	product := g.Next() * uint64(rng)
	low := uint32(product)
	if low < rng {
		threshold := -rng % rng
		for low < threshold {
			product = g.Next() * uint64(rng)
			low = uint32(product)
		}
	}
	return uint32(product >> 32)
}

// nd64 is _S_nd<unsigned __int128>(g, range) for a 64-bit engine.
func nd64(g URBG, rng uint64) uint64 {
	hi, low := bits.Mul64(g.Next(), rng)
	if low < rng {
		threshold := -rng % rng
		for low < threshold {
			hi, low = bits.Mul64(g.Next(), rng)
		}
	}
	return hi
}

// ---------------------------------------------------------------------------
// std::shuffle

// Shuffle shuffles s like libstdc++ 14's std::shuffle(s.begin(), s.end(), g): when the
// engine's range allows it, two positions come out of a single draw (__gen_two_uniform_ints).
func Shuffle[T any](s []T, g URBG) {
	n := len(s)
	if n == 0 {
		return
	}
	urngrange := g.Max() - g.Min()
	urange := uint64(n)
	if urngrange/urange >= urange {
		i := 1
		// An even number of elements leaves an odd number of swaps: the first one is
		// done alone.
		if urange%2 == 0 {
			j := uniformU64(g, 0, 1)
			s[i], s[j] = s[j], s[i]
			i++
		}
		for i != n {
			swapRange := uint64(i) + 1
			b1 := swapRange + 1
			x := uniformU64(g, 0, swapRange*b1-1)
			p1, p2 := x/b1, x%b1
			s[i], s[p1] = s[p1], s[i]
			i++
			s[i], s[p2] = s[p2], s[i]
			i++
		}
		return
	}
	for i := 1; i < n; i++ {
		j := uniformU64(g, 0, uint64(i))
		s[i], s[j] = s[j], s[i]
	}
}

// ---------------------------------------------------------------------------
// Real distributions

// GenerateCanonical returns std::generate_canonical<double, 53>(g), which is what bernoulli,
// uniform_real and discrete_distribution read (__detail::_Adaptor).
func GenerateCanonical(g URBG) float64 {
	const b = 53
	min := g.Min()
	span := g.Max() - min
	// r = max - min + 1 and log2r = log(r) / log(2), truncated (long double in C++).
	var r float64
	var log2r uint64
	if span == math.MaxUint64 {
		r, log2r = 0x1p64, 64
	} else {
		r = float64(span + 1)
		if (span+1)&span == 0 {
			log2r = uint64(bits.Len64(span+1) - 1)
		} else {
			log2r = uint64(math.Log2(r))
		}
	}
	m := max(uint64(1), (b+log2r-1)/log2r)
	sum := 0.0
	tmp := 1.0
	for k := m; k != 0; k-- {
		sum += float64(float64(g.Next()-min) * tmp)
		tmp = float64(tmp * r)
	}
	ret := sum / tmp
	if ret >= 1 {
		ret = math.Nextafter(1, 0)
	}
	return ret
}

// Bernoulli returns std::bernoulli_distribution(p)(g).
func Bernoulli(g URBG, p float64) bool {
	return GenerateCanonical(g) < float64(p*1.0)
}

// UniformReal returns std::uniform_real_distribution<double>(a, b)(g).
func UniformReal(g URBG, a, b float64) float64 {
	return float64(GenerateCanonical(g)*(b-a)) + a
}

// DiscreteDistribution is std::discrete_distribution<int>: cumulative probabilities, the last
// one forced to 1.
type DiscreteDistribution struct {
	cp []float64
}

// NewDiscreteDistribution creates the distribution from weights (converted to double, like the
// iterators of the C++ constructor). Fewer than two weights: the distribution always returns 0.
func NewDiscreteDistribution(weights []float64) *DiscreteDistribution {
	d := &DiscreteDistribution{}
	if len(weights) < 2 {
		return d
	}
	sum := 0.0
	for _, w := range weights {
		sum += w
	}
	d.cp = make([]float64, len(weights))
	acc := 0.0
	for i, w := range weights {
		if i == 0 {
			acc = w / sum
		} else {
			acc += w / sum
		}
		d.cp[i] = acc
	}
	d.cp[len(d.cp)-1] = 1.0
	return d
}

// Sample returns operator()(g): lower_bound of the cumulative probabilities.
func (d *DiscreteDistribution) Sample(g URBG) int {
	if len(d.cp) == 0 {
		return 0
	}
	p := GenerateCanonical(g)
	return sort.Search(len(d.cp), func(i int) bool { return !(d.cp[i] < p) })
}
