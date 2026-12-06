package gme

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRaidRequest(t *testing.T) {
	r := NewRaidRequest(`{"IKqx1Cn9":[{"h7eY3sAK":"U1"}], "81B4TvEK":{"a":"12","b":7.9,"c":-3e2},` +
		` "QP4cwt7n":[{"x":"1"},5,{"x":"2"}], "z":null, "w":[1,"éé\n"]} trailing`)
	if rows := r.Rows("QP4cwt7n"); len(rows) != 2 || RaidRequestTextOf(rows[1], "x") != "2" {
		t.Errorf("Rows(list) = %d", len(rows))
	}
	if rows := r.Rows("81B4TvEK"); len(rows) != 1 {
		t.Error("Rows(single object)")
	}
	if r.Rows("z") != nil || r.Rows("absent") != nil || r.Node("absent") != nil {
		t.Error("absent or null group: nothing")
	}
	if r.Text("81B4TvEK", "a") != "12" || r.Text("81B4TvEK", "b") != "7" || r.Text("81B4TvEK", "c") != "-300" ||
		r.Text("81B4TvEK", "nope") != "" || r.Text("absent", "a") != "" {
		t.Error("Text")
	}
	if RaidRequestNumberOf(r.Node("81B4TvEK"), "a", 9) != 12 || RaidRequestNumberOf(r.Node("81B4TvEK"), "nope", 9) != 9 ||
		RaidRequestNumberOf(nil, "a", -1) != -1 {
		t.Error("NumberOf")
	}
	// raw: the object rewritten, keys sorted, numbers in glaze's format.
	if got := r.Raw("81B4TvEK"); got != `{"a":"12","b":7.9,"c":-300}` {
		t.Errorf("Raw = %s", got)
	}
	if got := r.Raw("w"); got != "[1,\"éé\\n\"]" {
		t.Errorf("Raw(w) = %s", got)
	}
	if r.Raw("absent") != "" || r.Raw("z") != "null" {
		t.Error("Raw of an absent or null group")
	}

	// Any invalid JSON leaves a null root: no group anymore.
	for _, bad := range []string{
		`{"a":[1,]}`, `{"a":01}`, `{"a":"\x"}`, `{"a":"` + "\x01" + `"}`, `{"a":1e999}`, `{"a":1e-999}`,
		`{"a":"\ud800"}`, `{"a":tru}`, `{"a" 1}`, `{"a":1,}`, ``, `   `, `{"a":-}`, `{"a":.5}`, `{"a":1.}`,
		strings.Repeat("[", 257) + strings.Repeat("]", 257),
	} {
		if r := NewRaidRequest(`{"g":{"k":"v"},"x":` + bad + `}`); r.Node("g") != nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// 256 levels pass.
	deep := `{"g":{"k":"v"},"x":` + strings.Repeat("[", 255) + strings.Repeat("]", 255) + `}`
	if NewRaidRequest(deep).Node("g") == nil {
		t.Error("256 levels rejected")
	}
	// A repeated key is read again into the existing value: two objects merge.
	dup := NewRaidRequest(`{"g":{"a":"1","b":"2"},"g":{"b":"3"},"l":[{"x":"1","y":"2"},{"z":"0"}],"l":[{"x":"9"}]}`)
	if dup.Raw("g") != `{"a":"1","b":"3"}` || dup.Raw("l") != `[{"x":"9","y":"2"}]` {
		t.Errorf("repeated keys: %s %s", dup.Raw("g"), dup.Raw("l"))
	}
	// A surrogate pair.
	if got := NewRaidRequest(`{"g":{"k":"😀"}}`).Text("g", "k"); got != "😀" {
		t.Errorf("substitutes = %q", got)
	}
}

// P1 (porting bug): an object with decreasing keys is read in O(n log n), like std::map,
// and comes out sorted. Sorted insertion key by key (O(n²)) took about 9 s for these
// 300,000 keys (1.7 s for the ~95,000 keys of a 1 MiB body).
func TestRaidRequestManyKeys(t *testing.T) {
	const n = 300_000
	var b strings.Builder
	b.WriteString(`{"g":{`)
	for i := n; i > 0; i-- {
		if i != n {
			b.WriteByte(',')
		}
		b.WriteString(`"k`)
		b.WriteString(strconv.Itoa(i))
		b.WriteString(`":0`)
	}
	b.WriteString(`,"k5":"repeated"}}`)

	start := time.Now()
	r := NewRaidRequest(b.String())
	keys := r.Node("g").Keys()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("%d keys read in %v", n, elapsed)
	}
	if len(keys) != n || !slices.IsSorted(keys) {
		t.Fatalf("%d keys, sorted: %v", len(keys), slices.IsSorted(keys))
	}
	if r.Text("g", "k5") != "repeated" {
		t.Errorf("repeated key: %q", r.Text("g", "k5"))
	}
	// The rewrite follows std::map order.
	small := NewRaidRequest(`{"g":{"c":1,"a":2,"b":{"z":0,"y":1}},"x":0}`)
	if got := small.Raw("g"); got != `{"a":2,"b":{"y":1,"z":0},"c":1}` {
		t.Errorf("Raw = %s", got)
	}
	if got := small.Node("g").Keys(); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("Keys = %v", got)
	}
}

func TestGlazeDouble(t *testing.T) {
	for _, c := range []struct {
		f    float64
		want string
	}{
		{0, "0"}, {math.Copysign(0, -1), "-0"}, {1.5, "1.5"}, {100, "100"}, {-2.5, "-2.5"},
		{1e20, "100000000000000000000"}, {1e21, "1E21"}, {1.2345e21, "1.2345E21"},
		{1e-6, "0.000001"}, {1.5e-6, "0.0000015"}, {1e-7, "1E-7"}, {5e-324, "5E-324"},
		{123456.789, "123456.789"}, {0.1, "0.1"}, {1e100, "1E100"}, {math.NaN(), "null"}, {math.Inf(1), "null"},
	} {
		if got := string(appendGlazeDouble(nil, c.f)); got != c.want {
			t.Errorf("to_chars(%v) = %s, expected %s", c.f, got, c.want)
		}
	}
	if string(appendGlazeString(nil, "ab\"c\\d\x01efghij\x02")) != "\"ab\\\"c\\\\d\x00\x00efghij\x02\"" {
		t.Errorf("string = %q", appendGlazeString(nil, "ab\"c\\d\x01efghij\x02"))
	}
	if doubleToInt64(1e300) != math.MaxInt64 || doubleToInt64(-1e300) != math.MinInt64 || doubleToInt64(-7.9) != -7 {
		t.Error("static_cast<int64_t>(double) saturated like FCVTZS")
	}
	if v, ok := strtoll10("  -42abc"); !ok || v != -42 {
		t.Error("strtoll")
	}
	if v, _ := strtoll10("99999999999999999999"); v != math.MaxInt64 {
		t.Error("strtoll bounded")
	}
	if _, ok := strtoll10("x1"); ok {
		t.Error("strtoll without a digit")
	}
}
