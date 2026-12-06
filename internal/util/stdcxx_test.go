package util

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestStdcxxVectors replays testdata/stdcxx_vectors.golden, written by libstdc++ (g++ 14, the
// oracle): each line is recomputed in Go and compared.
func TestStdcxxVectors(t *testing.T) {
	f, err := os.Open("testdata/stdcxx_vectors.golden")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	counts := map[string]int{}
	for sc.Scan() {
		line := sc.Text()
		head, want, ok := strings.Cut(line, " :")
		if !ok {
			t.Fatalf("unreadable line: %.80s", line)
		}
		want = strings.TrimSpace(want)
		fields := strings.Fields(head)
		kind := fields[0]
		p := map[string]string{}
		for _, kv := range fields[1:] {
			k, v, _ := strings.Cut(kv, "=")
			p[k] = v
		}
		got := computeVector(t, kind, p)
		if got != want {
			t.Errorf("%s: Go differs from libstdc++\n  go   : %.300s\n  c++  : %.300s", head[:min(len(head), 120)], got, want)
		}
		counts[kind]++
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(counts) < 12 {
		t.Fatalf("incomplete golden: %v", counts)
	}
	t.Logf("cases checked: %v", counts)
}

func u64(t *testing.T, s string) uint64 {
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		t.Fatalf("integer %q: %v", s, err)
	}
	return v
}

func i64(t *testing.T, s string) int64 {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatalf("integer %q: %v", s, err)
	}
	return v
}

func f64(t *testing.T, s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatalf("float %q: %v", s, err)
	}
	return v
}

func u32list(t *testing.T, s string) []uint32 {
	if s == "-" {
		return nil
	}
	var out []uint32
	for _, part := range strings.Split(s, ",") {
		out = append(out, uint32(u64(t, part)))
	}
	return out
}

func intlist(t *testing.T, s string) []int {
	if s == "-" {
		return nil
	}
	var out []int
	for _, part := range strings.Split(s, ",") {
		out = append(out, int(i64(t, part)))
	}
	return out
}

func unhex(t *testing.T, s string) string {
	if s == "-" {
		return ""
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// cHexFloat writes a double like glibc's printf("%a").
func cHexFloat(f float64) string {
	if f == 0 {
		if math.Signbit(f) {
			return "-0x0p+0"
		}
		return "0x0p+0"
	}
	sign := ""
	if f < 0 {
		sign = "-"
		f = -f
	}
	frac, exp := math.Frexp(f) // f = frac * 2^exp, frac in [0.5, 1)
	mant := uint64(frac*(1<<53)) & (1<<52 - 1)
	exp--
	digits := strings.TrimRight(fmt.Sprintf("%013x", mant), "0")
	if digits != "" {
		digits = "." + digits
	}
	return fmt.Sprintf("%s0x1%sp%+d", sign, digits, exp)
}

func engine(t *testing.T, name, seed string) URBG {
	switch name {
	case "mt32":
		return NewMT19937(uint32(u64(t, seed)))
	case "mt64":
		return NewMT19937_64(u64(t, seed))
	}
	t.Fatalf("engine %q", name)
	return nil
}

func join[T any](v []T, f func(T) string) string {
	parts := make([]string, len(v))
	for i, x := range v {
		parts[i] = f(x)
	}
	return strings.Join(parts, " ")
}

func computeVector(t *testing.T, kind string, p map[string]string) string {
	n := 0
	if s, ok := p["n"]; ok {
		n = int(i64(t, s))
	}
	var out []string
	switch kind {
	case "mt32":
		g := NewMT19937(uint32(u64(t, p["seed"])))
		g.Discard(u64(t, p["skip"]))
		for i := 0; i < n; i++ {
			out = append(out, strconv.FormatUint(uint64(g.Uint32()), 10))
		}
	case "mt32seq":
		g := NewMT19937SeedSeq(NewSeedSeq(u32list(t, p["seq"])...))
		for i := 0; i < n; i++ {
			out = append(out, strconv.FormatUint(uint64(g.Uint32()), 10))
		}
	case "mt64":
		g := NewMT19937_64(u64(t, p["seed"]))
		for i := 0; i < n; i++ {
			out = append(out, strconv.FormatUint(g.Uint64(), 10))
		}
	case "mt64seq":
		g := NewMT19937_64SeedSeq(NewSeedSeq(u32list(t, p["seq"])...))
		for i := 0; i < n; i++ {
			out = append(out, strconv.FormatUint(g.Uint64(), 10))
		}
	case "seedseq":
		dst := make([]uint32, n)
		NewSeedSeq(u32list(t, p["seq"])...).Generate(dst)
		for _, v := range dst {
			out = append(out, strconv.FormatUint(uint64(v), 10))
		}
	case "hash":
		return strconv.FormatUint(HashString(unhex(t, p["str"])), 10)
	case "uniform":
		g := engine(t, p["eng"], p["seed"])
		for i := 0; i < n; i++ {
			switch p["type"] {
			case "u64":
				out = append(out, strconv.FormatUint(UniformInt(g, u64(t, p["a"]), u64(t, p["b"])), 10))
			case "u32":
				out = append(out, strconv.FormatUint(uint64(UniformInt(g, uint32(u64(t, p["a"])), uint32(u64(t, p["b"])))), 10))
			case "i32":
				out = append(out, strconv.FormatInt(int64(UniformInt(g, int32(i64(t, p["a"])), int32(i64(t, p["b"])))), 10))
			case "i64":
				out = append(out, strconv.FormatInt(UniformInt(g, i64(t, p["a"]), i64(t, p["b"])), 10))
			default:
				t.Fatalf("type %q", p["type"])
			}
		}
	case "shuffle", "shufflesum":
		g := engine(t, p["eng"], p["seed"])
		v := make([]uint64, u64(t, p["n"]))
		for i := range v {
			v[i] = uint64(i)
		}
		Shuffle(v, g)
		if kind == "shuffle" {
			if len(v) == 0 {
				return "-"
			}
			parts := make([]string, len(v))
			for i, x := range v {
				parts[i] = strconv.FormatUint(x, 10)
			}
			return strings.Join(parts, ",")
		}
		var sum uint64
		for i, x := range v {
			sum += uint64(i+1) * x * 2654435761
		}
		return strconv.FormatUint(sum, 10)
	case "canonical":
		g := engine(t, p["eng"], p["seed"])
		for i := 0; i < n; i++ {
			out = append(out, cHexFloat(GenerateCanonical(g)))
		}
	case "bernoulli":
		g := engine(t, p["eng"], p["seed"])
		prob := f64(t, p["p"])
		for i := 0; i < n; i++ {
			if Bernoulli(g, prob) {
				out = append(out, "1")
			} else {
				out = append(out, "0")
			}
		}
	case "ureal":
		g := engine(t, p["eng"], p["seed"])
		a, b := f64(t, p["a"]), f64(t, p["b"])
		for i := 0; i < n; i++ {
			out = append(out, cHexFloat(UniformReal(g, a, b)))
		}
	case "discrete":
		g := engine(t, p["eng"], p["seed"])
		var w []float64
		if p["w"] != "-" {
			for _, s := range strings.Split(p["w"], ",") {
				w = append(w, f64(t, s))
			}
		}
		d := NewDiscreteDistribution(w)
		for i := 0; i < n; i++ {
			out = append(out, strconv.Itoa(d.Sample(g)))
		}
	case "hashpick":
		seq := NewSeedSeq(uint32(HashString(unhex(t, p["user"]))), uint32(HashString(unhex(t, p["day"]))))
		g := NewMT19937SeedSeq(seq)
		size := u64(t, p["size"])
		for i := 0; i < n; i++ {
			out = append(out, strconv.FormatUint(UniformInt(g, 0, size-1), 10))
		}
	case "sort", "heapsort":
		keys := intlist(t, p["keys"])
		type pair struct{ k, i int }
		v := make([]pair, len(keys))
		for i, k := range keys {
			v[i] = pair{k, i}
		}
		less := func(a, b pair) bool { return a.k < b.k }
		if kind == "sort" {
			Sort(v, less)
		} else {
			partialSortAll(v, 0, len(v), less)
		}
		if len(v) == 0 {
			return "-"
		}
		return strings.ReplaceAll(join(v, func(x pair) string { return strconv.Itoa(x.i) }), " ", ",")
	default:
		t.Fatalf("unknown case %q", kind)
	}
	return strings.Join(out, " ")
}

func TestCHexFloat(t *testing.T) {
	for f, want := range map[float64]string{1: "0x1p+0", 0.5: "0x1p-1", 1.5: "0x1.8p+0", 7.25: "0x1.dp+2", 0.1: "0x1.999999999999ap-4"} {
		if got := cHexFloat(f); got != want {
			t.Errorf("cHexFloat(%v) = %s, want %s", f, got, want)
		}
	}
}

// TestRandomUIntRange checks that RandomUInt(min > max) throws std::invalid_argument.
func TestRandomUIntRange(t *testing.T) {
	defer func() {
		e, ok := recover().(*Exception)
		if !ok || e.Type != InvalidArgument || e.What != "Invalid RandomUInt range" {
			t.Fatalf("expected panic std::invalid_argument, got %#v", e)
		}
	}()
	RandomUInt(2, 1)
}

// TestSeedRandomEngine checks that, once reseeded, the process engine draws like
// std::mt19937(seed_seq{…}) and RandomId stays within the alphabet.
func TestSeedRandomEngine(t *testing.T) {
	SeedRandomEngine(1, 2, 3, 4)
	want := NewMT19937SeedSeq(NewSeedSeq(1, 2, 3, 4))
	for i := 0; i < 5; i++ {
		if got, w := RandomUInt(1, 100), UniformInt(want, uint32(1), uint32(100)); got != w {
			t.Fatalf("draw %d: %d, want %d", i, got, w)
		}
	}
	id := RandomID()
	if len(id) != 8 || strings.Trim(id, KRandomAlphanum) != "" {
		t.Fatalf("RandomID = %q", id)
	}
}
