package packets_test

import (
	"encoding/json"
	"testing"
	"time"

	"bfserver/internal/packets"
)

// TestEnvelopeError checks the error envelope as GmeController writes it (enumerations
// without glz::meta written as integers, optional body omitted).
func TestEnvelopeError(t *testing.T) {
	env := packets.GmeAction{
		Header: packets.GmeHeader{ID: "NiYWKdzs", ClientID: "---"},
		Error: &packets.GmeError{
			Flag:    packets.GmeErrorFlagsIsInError,
			Cmd:     packets.GmeErrorCommandClose,
			Message: "Unable to handle request",
		},
	}
	want := `{"F4q6i9xe":{"Hhgi79M1":"NiYWKdzs","aV6cLn3v":"---"},"b5PH6mZa":{"3e9aGpus":1,"iPD12YCr":4,"ZC0msu2L":"Unable to handle request","zcJeTx18":""}}`
	if got := string(packets.Marshal(&env)); got != want {
		t.Fatalf("got %s", got)
	}
	var back packets.GmeAction
	if err := packets.UnmarshalStrict([]byte(want), &back); err != nil {
		t.Fatal(err)
	}
	if back.Body != nil || back.Error == nil || back.Error.Cmd != packets.GmeErrorCommandClose {
		t.Fatalf("read back %+v", back)
	}
}

func TestOptionalAndHelpers(t *testing.T) {
	// UserTeamInfo: zel and karma (u64::str) written without quotes.
	team := packets.UserTeamInfo{UserID: "AoB4IUwO", Level: 12, Zel: 1500}
	out := packets.Marshal(&team)
	var generic map[string]any
	if err := json.Unmarshal(out, &generic); err != nil {
		t.Fatal(err)
	}
	if generic["D9wXQI2V"] != "12" || generic["Najhr8m6"] != 1500.0 {
		t.Fatalf("level=%v zel=%v", generic["D9wXQI2V"], generic["Najhr8m6"])
	}

	d := packets.DatetimeOf(time.Date(2024, 2, 29, 12, 34, 56, 789e6, time.UTC))
	if b, _ := d.MarshalJSON(); string(b) != `"2024-02-29 12:34:56"` {
		t.Fatalf("Datetime %s", b)
	}
	if d.Time().Nanosecond() != 789e6 {
		t.Fatalf("milliseconds lost: %v", d.Time())
	}
	if p := packets.Ptr(packets.I32Str(5)); *p != 5 {
		t.Fatal("Ptr")
	}
}

func TestRegistry(t *testing.T) {
	names := packets.TypeNames()
	if len(names) != 668 {
		t.Fatalf("%d types", len(names))
	}
	if _, ok := packets.New("HomeInfoResp"); !ok {
		t.Fatal("HomeInfoResp absent")
	}
	if _, ok := packets.New("Inconnu"); ok {
		t.Fatal("unknown type found")
	}
}

// TestEncodingJSON checks that MarshalJSON goes through the same encoder (encoding/json
// only adds the escaping of <, > and &).
func TestEncodingJSON(t *testing.T) {
	h := packets.GmeHeader{ID: "a", ClientID: "b"}
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != string(packets.Marshal(&h)) {
		t.Fatalf("encoding/json %s", b)
	}
	var back packets.GmeHeader
	if err := json.Unmarshal(b, &back); err != nil || back != h {
		t.Fatalf("read back %+v, %v", back, err)
	}
}
