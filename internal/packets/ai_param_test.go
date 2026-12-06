package packets

import (
	"strings"
	"testing"
)

// TestAiParamToday checks that a file of today (bare number) is read and rewritten
// byte for byte, with the same errors as a u32::int.
func TestAiParamToday(t *testing.T) {
	for _, text := range []string{
		`{"type":"hp_pr_under","parameter":50}`,
		`{"type":"non","parameter":0}`,
		`{"type":"act","parameter":4294967295}`,
	} {
		var c SelfCondition
		if err := UnmarshalStrict([]byte(text), &c); err != nil {
			t.Fatalf("%s : %v", text, err)
		}
		if got := string(Marshal(&c)); got != text {
			t.Errorf("rewritten %s, expected %s", got, text)
		}
	}
	for _, text := range []string{
		`{"type":"act","parameter":-1}`,
		`{"type":"act","parameter":4294967296}`,
		`{"type":"act","parameter":1.5}`,
		`{"type":"act","parameter":true}`,
	} {
		var c SelfCondition
		errA := UnmarshalStrict([]byte(text), &c)
		var n TvU32IntLike
		errB := UnmarshalStrict([]byte(strings.Replace(text, `"type":"act",`, "", 1)), &n)
		if errA == nil || errB == nil {
			t.Errorf("%s: AiParam %v, U32Int %v: both must reject", text, errA, errB)
		}
	}
}

// TvU32IntLike is a single u32::int member, to compare the rejections.
type TvU32IntLike struct{ Parameter U32Int }

func (v *TvU32IntLike) appendJSON(b []byte) []byte { return v.Parameter.appendJSON(b) }
func (v *TvU32IntLike) decodeJSON(d *decoder) {
	if !d.objectStart() {
		return
	}
	for first := true; ; {
		key, ok := d.nextKey(&first)
		if !ok {
			return
		}
		if string(key) == "parameter" {
			v.Parameter.decodeJSON(d)
		} else {
			d.unknownKey()
		}
		d.endMember()
	}
}

// TestAiParamSeveral checks that the conditions with several parameters from the client
// table ("turn_act:2,4", "damage_under:1,0,300000") are read as text and rewritten as
// they are; a text that is not a sequence of numbers is rejected.
func TestAiParamSeveral(t *testing.T) {
	for _, text := range []string{
		`{"type":"turn_act","parameter":"2,4"}`,
		`{"type":"damage_under","parameter":"1,0,300000"}`,
	} {
		var c SelfCondition
		if err := UnmarshalStrict([]byte(text), &c); err != nil {
			t.Fatalf("%s : %v", text, err)
		}
		if got := string(Marshal(&c)); got != text {
			t.Errorf("rewritten %s, expected %s", got, text)
		}
	}
	var c SelfCondition
	if err := UnmarshalStrict([]byte(`{"type":"act","parameter":"7"}`), &c); err != nil || c.Parameter.String() != "7" ||
		string(Marshal(&c)) != `{"type":"act","parameter":7}` {
		t.Errorf("\"7\" as text: %v, %q", err, Marshal(&c))
	}
	for _, bad := range []string{"", ",", "1,", ",1", "1,,2", "a", "1:2", "1@2", "1#2", "-1", "1 2"} {
		var c SelfCondition
		if err := UnmarshalStrict([]byte(`{"type":"act","parameter":"`+bad+`"}`), &c); err == nil {
			t.Errorf("parameter %q accepted", bad)
		}
	}
	if got := (SelfCondition{Type: "non"}).Parameter.String(); got != "0" {
		t.Errorf("empty parameter: %q, expected 0", got)
	}
}
