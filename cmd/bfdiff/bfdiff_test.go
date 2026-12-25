package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustParse(t *testing.T, s string) *Value {
	t.Helper()
	v, err := ParseJSON([]byte(s))
	if err != nil {
		t.Fatalf("ParseJSON(%s): %v", s, err)
	}
	return v
}

func TestJSONRoundTripKeepsOrderAndNumbers(t *testing.T) {
	in := `{"b":1,"a":[1.50,"x<y>&\"z\"",true,null],"c":{"z":-0,"y":1e3},"b":2}`
	v := mustParse(t, in)
	if got := string(v.AppendJSON(nil)); got != in {
		t.Fatalf("round trip:\n got %s\nwant %s", got, in)
	}
	if v.Obj[0].Key != "b" || v.Obj[3].Key != "b" {
		t.Fatalf("order or duplicate lost: %+v", v.Obj)
	}
}

func TestPatterns(t *testing.T) {
	path := pathBuf{{key: "a3vSYuq2"}, {key: "s8TCo2MS"}, {index: 1, isIdx: true}, {key: "eip3MS5L"}}
	cases := []struct {
		pat  string
		want bool
	}{
		{"eip3MS5L", true},              // key alone: at any depth
		{"s8TCo2MS.eip3MS5L", true},     // floating pattern, index skipped
		{"s8TCo2MS[*].eip3MS5L", true},  // explicit index
		{"s8TCo2MS[1].eip3MS5L", true},  // specific index
		{"s8TCo2MS[0].eip3MS5L", false}, // other index
		{"$.s8TCo2MS.eip3MS5L", false},  // anchored at the root
		{"$.a3vSYuq2.s8TCo2MS.eip3MS5L", true},
		{"a3vSYuq2.*.eip3MS5L", true},
		{"a3vSYuq2.**", true},
		{"s8TCo2MS", false}, // the pattern must cover the whole path
		{"qA7M9EjP", false},
	}
	for _, c := range cases {
		p, err := parsePattern(c.pat)
		if err != nil {
			t.Fatalf("%s: %v", c.pat, err)
		}
		if got := matchPattern(p, path); got != c.want {
			t.Errorf("%s on %s: %v, want %v", c.pat, path, got, c.want)
		}
	}
	if _, err := parsePattern("a[k=v]"); err == nil {
		t.Error("a filter must be rejected in a pattern")
	}
}

func TestLookup(t *testing.T) {
	doc := mustParse(t, `{"IKqx1Cn9":[{"h7eY3sAK":"U1"}],"sEA41vFK":[{"S1B82FHK":"5","x":1},{"S1B82FHK":"6","x":2}]}`)
	for path, want := range map[string]string{
		"IKqx1Cn9[0].h7eY3sAK":          "U1",
		"IKqx1Cn9.h7eY3sAK":             "U1", // implicit [0] on a one-element group
		"sEA41vFK[-1].S1B82FHK":         "6",
		"sEA41vFK[S1B82FHK=6].x":        "2",
		"$.sEA41vFK[0].S1B82FHK":        "5",
		"sEA41vFK[S1B82FHK=5].S1B82FHK": "5",
	} {
		p, err := parsePath(path)
		if err != nil {
			t.Fatal(err)
		}
		v, err := lookup(doc, p)
		if err != nil || v.Text() != want {
			t.Errorf("%s: %v %v, want %s", path, v, err, want)
		}
	}
	p, _ := parsePath("sEA41vFK.S1B82FHK")
	if _, err := lookup(doc, p); err == nil {
		t.Error("a key on a two-element array must fail")
	}
}

func kinds(diffs []Diff) map[string]string {
	m := map[string]string{}
	for _, d := range diffs {
		m[d.Path] = d.Kind
	}
	return m
}

func TestCompareKinds(t *testing.T) {
	a := mustParse(t, `{"v":"1","t":"12","o":{"x":1,"y":2},"m":1,"l":[1,2,3],"same":[{"k":"v"}]}`)
	b := mustParse(t, `{"v":"2","t":12,"o":{"y":2,"x":1},"n":1,"l":[1,2],"same":[{"k":"v"}]}`)
	diffs, total := compare(a, b, 80)
	got := kinds(diffs)
	want := map[string]string{
		"v": DiffValue, "t": DiffType, "o": DiffOrder, "m": DiffOnlyA, "n": DiffOnlyB, "l": DiffLength,
	}
	if total != len(want) {
		t.Fatalf("%d differences, want %d: %+v", total, len(want), diffs)
	}
	for p, k := range want {
		if got[p] != k {
			t.Errorf("%s: %q, want %q (%+v)", p, got[p], k, diffs)
		}
	}
	if d := diffs[1]; d.A != `string "12"` || d.B != "number 12" {
		t.Errorf("type badly described: %+v", d)
	}
}

func rulesFrom(t *testing.T, js string) []*Rule {
	t.Helper()
	path := filepath.Join(t.TempDir(), "r.json")
	if err := os.WriteFile(path, []byte(js), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := loadRules(path)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestNormalize(t *testing.T) {
	rules := rulesFrom(t, `{"rules":[
		{"path":"h7eY3sAK","mode":"alias","as":"user","global":true},
		{"path":"edy7fq3L","mode":"alias","as":"unit"},
		{"path":"rnd","mode":"ignore"},
		{"path":"date","mode":"time","tolerance":60},
		{"path":"gone","mode":"drop"},
		{"path":"set","mode":"unordered"},
		{"path":"txt","mode":"replace","pattern":"\\d+","with":"N"},
		{"path":"late","mode":"ignore","after":["GachaAction"]}
	]}`)
	a := mustParse(t, `{"h7eY3sAK":"AAAAAAAA","u":[{"edy7fq3L":"1003"},{"edy7fq3L":"1004"}],"ref":"Set,AAAAAAAA,9",
		"rnd":"5","date":"2026-11-07 16:00:00","gone":1,"set":[3,1,2],"txt":"a12","late":1}`)
	b := mustParse(t, `{"h7eY3sAK":"BBBBBBBB","u":[{"edy7fq3L":"2000"},{"edy7fq3L":"2001"}],"ref":"Set,BBBBBBBB,9",
		"rnd":"9","date":"2026-11-07 16:00:30","set":[2,3,1],"txt":"a7","late":2}`)
	played := map[string]bool{}
	newNormalizer(rules, []string{"x"}, played, newAliasTable()).Normalize(a)
	newNormalizer(rules, []string{"x"}, played, newAliasTable()).Normalize(b)
	diffs, total := compare(a, b, 80)
	if total != 1 || diffs[0].Path != "late" {
		t.Fatalf("only \"late\" must differ (after rule inactive): %+v", diffs)
	}
	if s := string(a.AppendJSON(nil)); !strings.Contains(s, `"ref":"Set,<user#1>,9"`) || !strings.Contains(s, `"edy7fq3L":"<unit#2>"`) {
		t.Errorf("aliases wrongly applied: %s", s)
	}

	// A different type is still reported under "ignore", and the after rule applies after
	// GachaAction.
	a2, b2 := mustParse(t, `{"rnd":"5","late":1}`), mustParse(t, `{"rnd":5,"late":2}`)
	played["gachaaction"] = true
	newNormalizer(rules, nil, played, newAliasTable()).Normalize(a2)
	newNormalizer(rules, nil, played, newAliasTable()).Normalize(b2)
	if diffs, _ := compare(a2, b2, 80); len(diffs) != 1 || diffs[0].Kind != DiffType {
		t.Fatalf("want a single type difference: %+v", diffs)
	}
}

func TestExpand(t *testing.T) {
	v := &vars{values: map[string]*Value{"id": NewString("U1"), "n": mustParse(t, "42")}, defaults: map[string]string{"d": "7"}}
	tpl := mustParse(t, `{"a":"{{id}}","b":"Set,{{ id }},{{n}}","c":"{{json:n}}","d":"{{d}}"}`)
	out, err := v.expand(tpl)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out.AppendJSON(nil)); got != `{"a":"U1","b":"Set,U1,42","c":42,"d":"7"}` {
		t.Fatalf("templates: %s", got)
	}
	if len(v.missing) != 1 || v.missing[0] != "d" {
		t.Errorf("default value not reported: %v", v.missing)
	}
	if _, err := v.expand(mustParse(t, `{"a":"{{absent}}"}`)); err == nil {
		t.Error("an unknown variable must fail")
	}
}

func TestExtract(t *testing.T) {
	corpus := strings.Join([]string{
		`{"seq":1,"method":"GET","path":"/accounts/guest/login/?dn=X&altvid=aaaaaaaa-1111&identifiers=%7B%22android_id%22%3A%22abcdef0123456789%22%7D","kind":"other","response":{"status":"successful","token":"TOKEN0123456789","game_user_id":"GUMI0001"}}`,
		`{"seq":2,"method":"POST","path":"/bf/gme/action.php","kind":"game","req_id":"cTZ3W2JG","req_class":"GetUserInfoRequest","request":{"F4q6i9xe":{"aV6cLn3v":"11","Hhgi79M1":"cTZ3W2JG"},"a3vSYuq2":{"IKqx1Cn9":[{"iN7buP2h":"GUMI0001","iN7buP1i":"TOKEN0123456789"}]}},"response":{"F4q6i9xe":{},"a3vSYuq2":{"IKqx1Cn9":[{"h7eY3sAK":"USER0001"}],"4ceMWH6k":[{"edy7fq3L":"1000"},{"edy7fq3L":"1001"}]}}}`,
		`{"seq":3,"method":"POST","path":"/bf/gme/action.php","kind":"game","req_id":"m2Ve9PkJ","req_class":"DeckEditRequest","request":{"F4q6i9xe":{"aV6cLn3v":"12","Hhgi79M1":"m2Ve9PkJ"},"a3vSYuq2":{"IKqx1Cn9":[{"h7eY3sAK":"USER0001"}],"dX7S2Lc1":[{"edy7fq3L":"1001"},{"edy7fq3L":"0"}]}},"response":{}}`,
		`{"seq":4,"method":"GET","path":"/content/a.png","kind":"asset"}`,
	}, "\n")
	file := filepath.Join(t.TempDir(), "c.jsonl")
	if err := os.WriteFile(file, []byte(corpus), 0o644); err != nil {
		t.Fatal(err)
	}
	x := &extractor{idKeys: map[string]string{"edy7fq3L": "unit"}, exact: map[string]string{}, substr: map[string]string{},
		first: map[string]map[string]seen{}, varOf: map[string]string{}, skipped: map[string]int{},
		sc: &Scenario{Vars: map[string]string{}}}
	if err := x.readCorpus(file); err != nil {
		t.Fatal(err)
	}
	sc := x.sc
	if len(sc.Steps) != 3 || sc.Steps[0].Kind != StepLogin {
		t.Fatalf("steps: %+v", sc.Steps)
	}
	if got := string(sc.Steps[1].Body); got != `{"IKqx1Cn9":[{"iN7buP2h":"{{gumi_user_id}}","iN7buP1i":"{{token}}"}]}` {
		t.Errorf("identity not replaced: %s", got)
	}
	if got := string(sc.Steps[2].Body); got != `{"IKqx1Cn9":[{"h7eY3sAK":"{{user_id}}"}],"dX7S2Lc1":[{"edy7fq3L":"{{unit_1001}}"},{"edy7fq3L":"0"}]}` {
		t.Errorf("ids not replaced: %s", got)
	}
	caps := sc.Steps[1].Capture
	if caps["user_id"] != "IKqx1Cn9[0].h7eY3sAK" || caps["unit_1001"] != "4ceMWH6k[1].edy7fq3L" {
		t.Errorf("captures: %v", caps)
	}
	if sc.Vars["unit_1001"] != "1001" || sc.Steps[2].Seq != "12" {
		t.Errorf("vars %v, seq %q", sc.Vars, sc.Steps[2].Seq)
	}
}

// Intended deviation E61: the Go server ends its game answers with a zero byte, the C++ server
// does not. bfdiff drops one zero byte, at the end of a game answer only, whatever the step kind.
func TestGameAnswerFinalZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.URL.Query().Get("answer"))
	}))
	defer srv.Close()
	s := newSide("B", srv.URL, 5*time.Second, nil)
	for _, c := range []struct{ path, answer, want string }{
		{gamePath, "{}%00", "{}"},
		{gamePath, "{}", "{}"},
		{gamePath, "{}%00%00", "{}\x00"},
		{gamePath, "%00{}", "\x00{}"},
		{gamePath, "", ""},
		{"/bf/gme/action/getServerTime.php", "{}%00", "{}\x00"},
	} {
		_, got, err := s.do(t.Context(), http.MethodPost, srv.URL+c.path+"?answer="+c.answer, nil, http.Header{})
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("%s answering %q: read %q, want %q", c.path, c.answer, got, c.want)
		}
	}
}
