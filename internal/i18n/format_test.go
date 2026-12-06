package i18n

import (
	"testing"
	"time"
)

func init() {
	MustRegisterJSON("fr", "test", []byte(`{
		"Test: %s sold, %s, until %s (from %s, week of %s)": "Test : %s vendus, %s, jusqu'au %s (depuis le %s, semaine du %s)"
	}`))
}

// TestFormattedArgs checks Num, Pct, Date, DateTime and DayMonth in both languages, as
// arguments of a message and through Encode and Decode (the French output is the one of
// web.Number, web.Percent, web.PlainDate and web.PlainDateTime).
func TestFormattedArgs(t *testing.T) {
	zone := time.FixedZone("CET", 3600)
	at := time.Date(2026, 11, 9, 9, 5, 0, 0, zone)
	for _, c := range []struct {
		v      Value
		en, fr string
	}{
		{Num(12500), "12,500", "12 500"},
		{Num(-1234567), "−1,234,567", "−1 234 567"},
		{Num(999), "999", "999"},
		{Pct(41.25), "41.2%", "41,2 %"},
		{Pct(0.5), "0.50%", "0,50 %"},
		{Pct(0), "0.0%", "0,0 %"},
		{DateTime(at), "9 Nov 2026, 09:05", "09/11/2026 09:05"},
		{Date(at), "9 Nov 2026", "09/11/2026"},
		{DayMonth(at), "9 Nov", "09/11"},
		{DateTime(time.Time{}), "—", "—"},
	} {
		if got := c.v.In("en"); got != c.en {
			t.Errorf("%#v in en: %q, want %q", c.v, got, c.en)
		}
		if got := c.v.In("fr"); got != c.fr {
			t.Errorf("%#v in fr: %q, want %q", c.v, got, c.fr)
		}
	}
	m := td.M("Test: %s sold, %s, until %s (from %s, week of %s)",
		Num(12500), Pct(41.25), DateTime(at), Date(at), DayMonth(at))
	wantEN := "Test: 12,500 sold, 41.2%, until 9 Nov 2026, 09:05 (from 9 Nov 2026, week of 9 Nov)"
	wantFR := "Test : 12 500 vendus, 41,2 %, jusqu'au 09/11/2026 09:05 (depuis le 09/11/2026, semaine du 09/11)"
	if got := m.In("en"); got != wantEN {
		t.Errorf("en: %q", got)
	}
	if got := m.In("fr"); got != wantFR {
		t.Errorf("fr: %q", got)
	}
	// Encode keeps the types and the wall clock of the zone, whatever the zone of the reader.
	stored := Encode(m)
	if got := Decode("fr", stored); got != wantFR {
		t.Errorf("decoded fr: %q (%s)", got, stored)
	}
	if got := Decode("en", stored); got != wantEN {
		t.Errorf("decoded en: %q (%s)", got, stored)
	}
	back, ok := DecodeMsg(stored)
	if !ok || len(back.Args) != 5 {
		t.Fatalf("DecodeMsg: %#v %v", back, ok)
	}
	if _, ok := back.Args[0].(Num); !ok {
		t.Errorf("Num decoded as %T", back.Args[0])
	}
	if _, ok := back.Args[2].(DateTime); !ok {
		t.Errorf("DateTime decoded as %T", back.Args[2])
	}
	// A zero date survives the round trip.
	if got := Decode("en", Encode(td.M("Test: %s sold, %s, until %s (from %s, week of %s)",
		Num(0), Pct(0), DateTime(time.Time{}), Date(time.Time{}), DayMonth(time.Time{})))); got != "Test: 0 sold, 0.0%, until — (from —, week of —)" {
		t.Errorf("zero values: %q", got)
	}
}
