package forge

// The port of jsoncpp 1.9.6: error messages of the strict reader (taken by
// hand from json_reader.cpp), quirks of the default reader and compact
// writing.

import (
	"math"
	"testing"
)

func TestJSONStrictErrors(t *testing.T) {
	cases := []struct{ in, want string }{
		{`{"a":}`, "* Line 1, Column 6\n  Syntax error: value, object or array expected."},
		{`{"a":1} x`, "* Line 1, Column 9\n  Extra non-whitespace after JSON value."},
		{`"abc"`, "* Line 1, Column 1\n  A valid JSON document must be either an array or an object value."},
		{`{"a":1,"a":2}`, "* Line 1, Column 8\n  Duplicate key: 'a'"},
		{"{\n  \"a\": tru\n}", "* Line 2, Column 8\n  Syntax error: value, object or array expected."},
		{`[1,]`, "* Line 1, Column 4\n  Syntax error: value, object or array expected."},
		{`{"a" 1}`, "* Line 1, Column 6\n  Missing ':' after object member name"},
		{`{"a":1 "b":2}`, "* Line 1, Column 8\n  Missing ',' or '}' in object declaration"},
		{`{"a":"\q"}`, "* Line 1, Column 6\n  Bad escape sequence in string\nSee Line 1, Column 9 for detail."},
		{`{"a":1}// c`, "* Line 1, Column 8\n  Extra non-whitespace after JSON value."},
		{``, "* Line 1, Column 1\n  Syntax error: value, object or array expected.\n" +
			"* Line 1, Column 1\n  A valid JSON document must be either an array or an object value."},
	}
	for _, c := range cases {
		_, errs, ok, rerr := jsonParse([]byte(c.in), jsonStrictFeatures)
		if ok || rerr != nil {
			t.Errorf("%q: accepted (rerr %v)", c.in, rerr)
			continue
		}
		if got := trimJSONErrors(errs); got != c.want {
			t.Errorf("%q :\n got %q\nwant %q", c.in, got, c.want)
		}
	}
	// Identical to the C++: a trailing comma after an empty key passes in strictMode,
	// and so does a comment after an object value.
	for _, in := range []string{`{"":1,}`, `{"a":1 /* c */ }`} {
		if _, errs, ok, _ := jsonParse([]byte(in), jsonStrictFeatures); !ok {
			t.Errorf("%q rejected: %s", in, errs)
		}
	}
}

func TestJSONDefaultReaderAndWriter(t *testing.T) {
	root, errs, ok, _ := jsonParse([]byte("\xEF\xBB\xBF// note\n{\"b\":[1,-2,18446744073709551615,1.5,1e999,-,+1,"+
		"9223372036854775807,-9223372036854775808,9223372036854775808,],\"a\":\"x\\\"y\\\\z\\n\\u0001\\u00e9\\ud83d\\ude00\\udc00\","+
		"\"c\":true,\"aa\":[],\"a\":null,}"), jsonDefaultFeatures)
	if !ok {
		t.Fatalf("read: %s", errs)
	}
	want := "{\"a\":null,\"aa\":[],\"b\":[1,-2,18446744073709551615,1.5,1e+9999,0,1.0,9223372036854775807," +
		"-9223372036854775808,9223372036854775808],\"c\":true}"
	if got := compactJSON(root); got != want {
		t.Errorf("write:\n got %s\nwant %s", got, want)
	}
	s, _, _, _ := jsonParse([]byte(`["x\"y\\z\n\u0001é😀\udc00/"]`), jsonDefaultFeatures)
	if got, want := s.at(0).s, "x\"y\\z\n\x01é😀\xed\xb0\x80/"; got != want {
		t.Errorf("string %q, want %q", got, want)
	}
	if got, want := compactJSON(s), "[\"x\\\"y\\\\z\\n\\u0001é😀\xed\xb0\x80/\"]"; got != want {
		t.Errorf("rewrite %q, want %q", got, want)
	}

	reals := map[float64]string{100: "100.0", 0.1: "0.10000000000000001", 12.5: "12.5", math.Copysign(0, -1): "-0.0",
		1e20: "1e+20", 1e16: "10000000000000000.0", 0.0001: "0.0001", math.Inf(-1): "-1e+9999", math.NaN(): "null"}
	for f, want := range reals {
		if got := jsonRealString(f); got != want {
			t.Errorf("float %v: %q, want %q", f, got, want)
		}
	}
	// Predicates: an integral real is an Int; "1.0" counts as format 1.
	v, _, _, _ := jsonParse([]byte(`[1.0, 2.5, 4294967296, -1]`), jsonDefaultFeatures)
	if !v.at(0).isInt() || v.at(0).asInt() != 1 || v.at(1).isInt() || v.at(2).isInt() || !v.at(2).isInt64() ||
		v.at(3).isUInt64() || !v.at(3).isIntegral() {
		t.Error("predicates isInt/isInt64/isUInt64/isIntegral")
	}
	if valueText(v.at(0)) != "1" || valueText(v.at(1)) != "2.5" || valueText(jsonStr("18060")) != "18060" {
		t.Error("valueText")
	}
	if n, ok := wholeNumber(jsonStr("-42")); !ok || n != -42 {
		t.Error("wholeNumber texte")
	}
	if _, ok := wholeNumber(jsonStr("+42")); ok {
		t.Error("wholeNumber: from_chars rejects '+'")
	}
}

func TestJSONStackLimit(t *testing.T) {
	deep := make([]byte, 0, 2100)
	for i := 0; i < 1001; i++ {
		deep = append(deep, '[')
	}
	_, _, _, rerr := jsonParse(deep, jsonStrictFeatures)
	if rerr == nil || rerr.Error() != "Exceeded stackLimit in readValue()." {
		t.Fatalf("stackLimit: %v", rerr)
	}
}
