package forge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache/cachetest"
)

func TestParseComebackGift(t *testing.T) {
	p := ParseComebackGift([]byte(`{"format": 1, "enabled": true, "gifts": [{"type": "gems", "count": 3}]}`))
	if p.Gift == nil {
		t.Fatalf("short file refused: %s", p.Error)
	}
	if g := *p.Gift; !g.Enabled || g.AbsentDays != ComebackDefaultDays || g.Text != ComebackDefaultText ||
		len(g.Gifts) != 1 || g.Gifts[0] != (ComebackGiftLine{Type: "gems", Count: 3}) {
		t.Errorf("defaults: %+v", g)
	}
	full := ComebackGift{Enabled: true, AbsentDays: 30, Text: "Welcome back!", Gifts: []ComebackGiftLine{
		{Type: "unit", ID: "60143", Count: 1}, {Type: "zel", Count: 50000}, {Type: "summon_ticket", Count: 2}}}
	back := ParseComebackGift(full.Marshal())
	if back.Gift == nil {
		t.Fatalf("written file refused: %s\n%s", back.Error, full.Marshal())
	}
	if g := back.Gift; g.AbsentDays != 30 || g.Text != "Welcome back!" || len(g.Gifts) != 3 || g.Gifts[0] != full.Gifts[0] ||
		g.Gifts[1] != full.Gifts[1] || g.Gifts[2] != full.Gifts[2] {
		t.Errorf("round trip: %+v", g)
	}
	if !strings.HasPrefix(string(full.Marshal()), "{\n  \"format\": 1,\n  \"enabled\": true,\n  \"absent_days\": 30,") {
		t.Errorf("written file:\n%s", full.Marshal())
	}
	if !strings.Contains(string((ComebackGift{}).Marshal()), `"gifts": []`) {
		t.Errorf("no gift written as null:\n%s", (ComebackGift{}).Marshal())
	}
	gifts := `, "gifts": [{"type": "gems", "count": 1}]`
	for _, c := range []struct{ text, why string }{
		{`[]`, "single JSON object"},
		{`{"format": 1, "enabled": true` + gifts + `} {}`, "single JSON object"},
		{`{"format": 2, "enabled": true` + gifts + `}`, "format must be 1"},
		{`{"format": 1` + gifts + `}`, "enabled is missing"},
		{`{"format": 1, "enabled": "yes"` + gifts + `}`, "enabled must be true or false"},
		{`{"format": 1, "enabled": true}`, "gifts is missing"},
		{`{"format": 1, "enabled": true, "gifts": []}`, "gifts holds 0 gift(s)"},
		{`{"format": 1, "enabled": true, "gifts": {}}`, "gifts must be a list"},
		{`{"format": 1, "enabled": true, "absent_days": 1` + gifts + `}`, "absent_days must be a whole number from 2 to 365"},
		{`{"format": 1, "enabled": true, "absent_days": 366` + gifts + `}`, "absent_days must be"},
		{`{"format": 1, "enabled": true, "text": ""` + gifts + `}`, "text: from 1 to 200 characters"},
		{`{"format": 1, "enabled": true, "text": "a\nb"` + gifts + `}`, "no control character"},
		{`{"format": 1, "enabled": true, "text": "` + strings.Repeat("é", 201) + `"` + gifts + `}`, "from 1 to 200"},
		{`{"format": 1, "enabled": true, "colour": 1` + gifts + `}`, `unknown field "colour"`},
		{`{"format": 1, "enabled": true, "enabled": false` + gifts + `}`, "enabled is given twice"},
		{`{"format": 1, "enabled": true, "gifts": [{"type": "cake"}]}`, `gifts[0]: unknown type "cake"`},
		{`{"format": 1, "enabled": true, "gifts": [{"count": 1}]}`, "gifts[0]: type is missing"},
		{`{"format": 1, "enabled": true, "gifts": [{"type": "unit"}]}`, "the type unit needs an id made of digits"},
		{`{"format": 1, "enabled": true, "gifts": [{"type": "unit", "id": "6a"}]}`, "needs an id made of digits"},
		{`{"format": 1, "enabled": true, "gifts": [{"type": "unit", "id": 60143}]}`, "id must be a text"},
		{`{"format": 1, "enabled": true, "gifts": [{"type": "gems", "id": "1"}]}`, "the type gems has no id"},
		{`{"format": 1, "enabled": true, "gifts": [{"type": "gems", "count": 10000}]}`, "count must be a whole number from 1 to 9999 for gems"},
		{`{"format": 1, "enabled": true, "gifts": [{"type": "gems", "count": 0}]}`, "count must be"},
		{`{"format": 1, "enabled": true, "gifts": [{"type": "gems", "extra": 1}]}`, `gifts[0]: unknown field "extra"`},
		{`{"format": 1, "enabled": true, "gifts": [` + strings.Repeat(`{"type": "gems"},`, 12) + `{"type": "gems"}]}`, "gifts holds 13 gift(s)"},
		{`{"format": 1, "enabled": true, "text": "` + strings.Repeat("x", 17000) + `"}`, "larger than 16 KiB"},
	} {
		p := ParseComebackGift([]byte(c.text))
		if p.Gift != nil || !strings.Contains(p.Error, c.why) {
			t.Errorf("%.60s: %+v, want %q", c.text, p, c.why)
		}
	}
}

func TestComebackGiftReload(t *testing.T) {
	root := t.TempDir()
	prev := BalanceRoot()
	SetBalanceRoot(root)
	logs := &cachetest.Logs{}
	SetLogger(logs.Logger())
	t.Cleanup(func() {
		SetBalanceRoot(prev)
		SetLogger(quietLog)
		comebackState.Lock()
		comebackState.file, comebackState.gift, comebackState.status = liveFile{}, nil, ComebackGiftStatus{}
		comebackState.Unlock()
	})
	path := filepath.Join(root, "server", "comeback_gift.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now()
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		stamp = stamp.Add(time.Second)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := GetComebackGift(); ok || GetComebackGiftStatus().Present {
		t.Fatal("no file: a gift")
	}
	write(`{"format": 1, "enabled": false, "gifts": [{"type": "gems", "count": 5}]}`)
	if _, ok := GetComebackGift(); ok || !GetComebackGiftStatus().Applied {
		t.Fatalf("disabled: %+v", GetComebackGiftStatus())
	}
	write(`{"format": 1, "enabled": true, "absent_days": 10, "gifts": [{"type": "gems", "count": 5}]}`)
	g, ok := GetComebackGift()
	if !ok || g.AbsentDays != 10 {
		t.Fatalf("enabled: %+v %v", g, ok)
	}
	write(`{"format": 1, "enabled": true, "absent_days": 0, "gifts": []}`)
	st := GetComebackGiftStatus()
	if g, ok := GetComebackGift(); !ok || g.AbsentDays != 10 || !st.Kept || st.Applied || !strings.Contains(st.Error, "absent_days") {
		t.Fatalf("rejected file: %+v %v %+v", g, ok, st)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, ok := GetComebackGift(); ok || GetComebackGiftStatus().Present {
		t.Fatal("removed file: a gift")
	}
	for _, want := range []string{"comeback_gift.json taken: enabled false, absent_days 14, 1 gift(s)",
		"comeback_gift.json taken: enabled true, absent_days 10", "comeback_gift.json REJECTED: absent_days must be",
		"The settings taken before stay in force.", "comeback_gift.json removed: no comeback gift"} {
		if all := strings.Join(logs.Messages(), "\n"); !strings.Contains(all, want) {
			t.Errorf("log without %q:\n%s", want, all)
		}
	}
}
