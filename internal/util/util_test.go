package util

import (
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/packets"
)

func TestStoi(t *testing.T) {
	for in, want := range map[string]int32{"12": 12, " -7x": -7, "+3": 3, "2147483647": 2147483647, "-2147483648": -2147483648, "0012": 12} {
		if got, err := Stoi(in); err != nil || got != want {
			t.Errorf("Stoi(%q) = %d, %v", in, got, err)
		}
	}
	for in, typ := range map[string]string{"": InvalidArgument, "x1": InvalidArgument, "-": InvalidArgument, "2147483648": OutOfRange, "99999999999999999999": OutOfRange} {
		_, err := Stoi(in)
		var e *Exception
		if !errors.As(err, &e) || e.Type != typ || e.What != "stoi" {
			t.Errorf("Stoi(%q): %v, want %s", in, err, typ)
		}
	}
	for in, want := range map[string]float64{"23.00": 23, "10": 10, " 1e2x": 100, "0x10": 16, "-.5": -0.5} {
		if got, err := Stod(in); err != nil || got != want {
			t.Errorf("Stod(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := Stod("."); err == nil {
		t.Error("Stod(\".\")")
	}
	if v, err := Stoul("-1"); err != nil || v != 1<<64-1 {
		t.Errorf("Stoul(-1) = %d, %v", v, err)
	}
}

func TestFromChars(t *testing.T) {
	type r struct {
		v  uint32
		n  int
		ec FromCharsError
	}
	for in, want := range map[string]r{
		"10":         {10, 2, FromCharsOK},
		"010":        {10, 3, FromCharsOK},
		"12ab":       {12, 2, FromCharsOK},
		"":           {0, 0, FromCharsInvalid},
		"+1":         {0, 0, FromCharsInvalid},
		"-1":         {0, 0, FromCharsInvalid},
		" 1":         {0, 0, FromCharsInvalid},
		"4294967295": {4294967295, 10, FromCharsOK},
		"4294967296": {0, 10, FromCharsOutOfRange},
	} {
		v, n, ec := FromCharsUint32(in)
		if (r{v, n, ec}) != want {
			t.Errorf("FromCharsUint32(%q) = %v, want %v", in, r{v, n, ec}, want)
		}
	}
	if v, n, ec := FromCharsInt32("-2147483648"); v != -2147483648 || n != 11 || ec != FromCharsOK {
		t.Errorf("FromCharsInt32 min: %d %d %d", v, n, ec)
	}
	if _, n, ec := FromCharsInt32("2147483648"); n != 10 || ec != FromCharsOutOfRange {
		t.Errorf("FromCharsInt32 overflow: %d %d", n, ec)
	}
}

func TestContainers(t *testing.T) {
	s := NewSortedSet[int32](5, 1, 3, 1)
	if !slices.Equal(s.Values(), []int32{1, 3, 5}) || s.Insert(3) || !s.Insert(2) || !s.Erase(1) || s.Erase(9) || !s.Contains(2) {
		t.Errorf("SortedSet: %v", s.Values())
	}
	var m SortedMap[int32, string]
	m.Set(3, "c")
	m.Set(1, "a")
	if !m.Emplace(2, "b") || m.Emplace(2, "x") {
		t.Error("Emplace")
	}
	m.Set(1, "A")
	var keys []int32
	var vals []string
	for k, v := range m.All() {
		keys, vals = append(keys, k), append(vals, v)
	}
	if !slices.Equal(keys, []int32{1, 2, 3}) || !slices.Equal(vals, []string{"A", "b", "c"}) {
		t.Errorf("SortedMap: %v %v", keys, vals)
	}
	if !m.Erase(2) || m.Len() != 2 || m.Contains(2) {
		t.Error("Erase")
	}
	defer func() {
		if e, ok := recover().(*Exception); !ok || e.Type != OutOfRange {
			t.Errorf("At: %v", e)
		}
	}()
	m.At(42)
}

func TestDeepCopy(t *testing.T) {
	type inner struct{ L []int }
	type outer struct {
		P *inner
		S []inner
		M map[string][]int
		A [2]*int
		V int
	}
	one := 1
	src := outer{P: &inner{L: []int{1}}, S: []inner{{L: []int{2}}}, M: map[string][]int{"k": {3}}, A: [2]*int{&one, nil}, V: 4}
	dst := DeepCopy(src)
	if !reflect.DeepEqual(src, dst) {
		t.Fatal("different copy")
	}
	dst.P.L[0], dst.S[0].L[0], dst.M["k"][0], *dst.A[0] = 9, 9, 9, 9
	if src.P.L[0] != 1 || src.S[0].L[0] != 2 || src.M["k"][0] != 3 || one != 1 {
		t.Errorf("shallow copy: %+v", src)
	}
}

func TestDecodeJSON(t *testing.T) {
	rows, err := DecodeJSONWrapped[packets.UnitRecordStats]([]byte(` {"k": [ {"hp": 1, "atk": 2}, {"def": 3} ] } trailing`), "k")
	if err != nil || len(rows) != 2 || rows[0].Hp != 1 || rows[0].Atk != 2 || rows[1].Def != 3 {
		t.Fatalf("envelope: %+v, %v", rows, err)
	}
	if rows, err := DecodeJSONWrapped[packets.UnitRecordStats]([]byte(`{}`), "k"); err != nil || len(rows) != 0 {
		t.Errorf("empty envelope: %v, %v", rows, err)
	}
	var je *JSONError
	if _, err := DecodeJSONWrapped[packets.UnitRecordStats]([]byte(`{"k": [], "x": 1}`), "k"); !errors.As(err, &je) || je.Code != "unknown_key" {
		t.Errorf("other key: %v", err)
	}
	if _, err := DecodeJSONWrapped[packets.UnitRecordStats]([]byte(`{"k": [{"hp": 1, "mp": 2}]}`), "k"); err == nil {
		t.Error("unknown key in a row: glz::opts{} rejects it")
	}
	list, err := DecodeJSONSlice[packets.UnitRecordStats]([]byte("[\n {\"rec\": 7}\n]"))
	if err != nil || len(list) != 1 || list[0].Rec != 7 {
		t.Errorf("array: %+v, %v", list, err)
	}
	if _, err := DecodeJSONSlice[packets.UnitRecordStats]([]byte(`[{"hp": 1},]`)); err == nil {
		t.Error("trailing comma")
	}
	r := NewJSONReader([]byte(`{"a\"b": "xé😀", "n": 42}`))
	var keys []string
	var str string
	var num uint32
	err = r.Object(func(k []byte) error {
		keys = append(keys, string(k))
		var err error
		if string(k) == "n" {
			num, err = r.Uint32()
		} else {
			str, err = r.String()
		}
		return err
	})
	if err != nil || !slices.Equal(keys, []string{`a\"b`, "n"}) || str != "xé😀" || num != 42 {
		t.Errorf("JSONReader: %q %q %d %v", keys, str, num, err)
	}

	path := filepath.Join(t.TempDir(), "s.json")
	if _, err := LoadJSONSlice[packets.UnitRecordStats](path); err == nil || !strings.HasPrefix(err.Error(), "Cannot read JSON file \""+path+"\", error:") {
		t.Errorf("missing file: %v", err)
	}
	_ = os.WriteFile(path, []byte(`[{"hp": "x"}]`), 0o644)
	if _, err := LoadJSONSlice[packets.UnitRecordStats](path); err == nil {
		t.Error("wrong type")
	}
}

// TestRedactJSONStrings checks the cases of logredact::RedactJsonStrings.
func TestRedactJSONStrings(t *testing.T) {
	for in, want := range map[string]string{
		`{"iN7buP1i":"tok","a":"b"}`:      `{"iN7buP1i":"<redacted>","a":"b"}`,
		`{"iN7buP1i" : "t\"k", "x":1}`:    `{"iN7buP1i" : "<redacted>", "x":1}`,
		`{"LZ2PfNm4":"","4WSu1irc":"pw"}`: `{"LZ2PfNm4":"","4WSu1irc":"<redacted>"}`,
		`{"iN7buP1i":12}`:                 `{"iN7buP1i":12}`,
		`{"a":"iN7buP1i","b":"c"}`:        `{"a":"iN7buP1i","b":"c"}`,
		`["iN7buP1i","v"]`:                `["iN7buP1i","v"]`,
		`{"iN7buP1i":"unterminated`:       `{"iN7buP1i":"unterminated`,
		`no quotes`:                       `no quotes`,
	} {
		if got := RedactJSONStrings(in, nil); got != want {
			t.Errorf("RedactJSONStrings(%s) = %s, want %s", in, got, want)
		}
	}
}

// Go extension (accounts): the Account page token does not go into dumps.
func TestRedactAccountPageTokens(t *testing.T) {
	tok := strings.Repeat("ab12", 16)
	resp := `{"IKqx1Cn9":[{"LZ2PfNm4":"","4WSu1irc":"","iyJH5k6p":"http://10.0.2.2:9960/bf/web/account?t=` + tok + `"}]}`
	want := `{"IKqx1Cn9":[{"LZ2PfNm4":"","4WSu1irc":"","iyJH5k6p":"http://10.0.2.2:9960/bf/web/account?t=<redacted>"}]}`
	if got := RedactJSONStrings(resp, nil); got != want {
		t.Errorf("dump: %s", got)
	}
	for in, want := range map[string]string{
		"a /bf/web/account?t=" + tok + "&x b /bf/web/account?t=zz": "a /bf/web/account?t=<redacted>&x b /bf/web/account?t=<redacted>",
		"/bf/web/account?t=":     "/bf/web/account?t=",
		"/bf/web/terms.htm?t=ab": "/bf/web/terms.htm?t=ab",
	} {
		if got := RedactAccountPageTokens(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	// Explicit keys mask only those keys (guestLogin dump…).
	if got := RedactJSONStrings(`{"u":"/bf/web/account?t=`+tok+`"}`, []string{"token"}); !strings.Contains(got, tok) {
		t.Errorf("explicit keys: %s", got)
	}
}

func TestDumpLog(t *testing.T) {
	var l DumpLog
	l.Str("ignored")
	path := filepath.Join(t.TempDir(), "d.log")
	l.Open(path)
	if !l.IsOpen() {
		t.Fatal("opening")
	}
	r := httptest.NewRequest("POST", "/bf/gme/action.php?x=1", nil)
	r.Header.Set("X-Test", "v")
	l.Request(r, []byte("body")).Int(-3).Uint(4).Float(1.5)
	_ = l.Close()
	data, _ := os.ReadFile(path)
	want := "request dump: /bf/gme/action.php (POST)\nCookies:\nParameters:\nkey=x,value=1\nHeaders:\nkey=x-test,value=v\nBody:\nbody-341.500000"
	if string(data) != want {
		t.Errorf("DumpLog:\n%q\nwant\n%q", data, want)
	}
}
