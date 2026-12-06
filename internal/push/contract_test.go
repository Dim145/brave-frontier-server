package push

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
)

// TestPayloadContract1Golden: for an endpoint of contract 1, every payload is, byte for byte
// before encryption, the one the code before contract 2 sent (testdata/payload-v1.golden,
// written by that code from the same cases).
func TestPayloadContract1Golden(t *testing.T) {
	raw, err := os.ReadFile("testdata/payload-v1.golden")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		f := strings.SplitN(line, "\t", 3)
		want[f[0]+"\t"+f[1]] = f[2]
	}
	n := 0
	for _, c := range payloadCases() {
		for _, lang := range []string{"en", "fr"} {
			got := string(payload(Contract1, c.n.Category, c.n.text(lang), c.n.Tag))
			if w, ok := want[c.name+"\t"+lang]; !ok || got != w {
				t.Errorf("%s (%s):\n got  %s\n want %s", c.name, lang, got, w)
			}
			n++
		}
	}
	if n != len(want) {
		t.Errorf("%d cases, %d golden lines", n, len(want))
	}
}

// TestPayloadContract2: "v":2, the English category and tag words; the texts are those of
// contract 1.
func TestPayloadContract2(t *testing.T) {
	cases := map[string][2]string{ // case: category, tag
		"gift": {"gift", "gift"}, "campaign": {"gift", "campaign-42"}, "friend-request": {"friend", "friend-request"},
		"friend-accepted": {"friend", "friend-accepted"}, "raid-capture-ours": {"raid", "raid-12"},
		"raid-boss": {"raid", "raid-14"}, "raid-battle": {"raid", "raid-round"}, "raid-rewards": {"raid", "raid-rewards"},
		"week": {"event", "week-118"}, "server": {"server", "server"}, "restart": {"server", "server"},
		"admin-1": {"event", "admin"}, "admin-2": {"gift", "admin"}, "admin-3": {"friend", "admin"}, "admin-4": {"server", "admin"},
	}
	seen := 0
	for _, c := range payloadCases() {
		w, ok := cases[c.name]
		if !ok {
			continue
		}
		seen++
		var m1, m2 map[string]any
		_ = json.Unmarshal(payload(Contract1, c.n.Category, c.n.text("fr"), c.n.Tag), &m1)
		if err := json.Unmarshal(payload(Contract2, c.n.Category, c.n.text("fr"), c.n.Tag), &m2); err != nil {
			t.Fatal(err)
		}
		if m2["v"] != float64(2) || m2["c"] != w[0] || m2["g"] != w[1] || m2["t"] != m1["t"] || m2["b"] != m1["b"] || len(m2) != 5 {
			t.Errorf("%s: %v", c.name, m2)
		}
	}
	if seen != len(cases) {
		t.Errorf("%d cases seen of %d", seen, len(cases))
	}
}

// TestCategoryWords: a contract 1 word is its category everywhere (bit, TTL, input of the admin
// and of MCP); the Go names are English.
func TestCategoryWords(t *testing.T) {
	for old, c := range map[string]Category{"raid": Raid, "evenement": Event, "cadeau": Gift, "ami": Friend, "serveur": Server} {
		if got, ok := ParseCategory(old); !ok || got != c || Category(old).Bit() != c.Bit() || Category(old).TTL() != c.TTL() {
			t.Errorf("%s: %v %v", old, got, ok)
		}
		if got, ok := ParseCategory(string(c)); !ok || got != c {
			t.Errorf("%s: %v %v", c, got, ok)
		}
		if wireCategory(Contract1, c) != old || wireCategory(Contract2, c) != string(c) {
			t.Errorf("%s: wire %q %q", c, wireCategory(Contract1, c), wireCategory(Contract2, c))
		}
	}
	if _, ok := ParseCategory("other"); ok {
		t.Error("unknown category accepted")
	}
	for _, c := range Categories {
		if strings.ContainsAny(string(c), "éè") || c.Canonical() != c {
			t.Errorf("Go name %q", c)
		}
	}
	// A tag that only looks like a numbered one stays as it is.
	for tag, want := range map[string]string{"week-x": "week-x", "campaign-": "campaign-", "week-3": "semaine-3", "admin": "admin", "raid-9": "raid-9"} {
		if got := wireTag(Contract1, tag); got != want {
			t.Errorf("tag %s: %s", tag, got)
		}
	}
}

// TestRegisterContracts: "up1" and "up2" registrations, unregistration in both, and an endpoint
// moving from up1 to up2 and back (its row follows; the rest is kept).
func TestRegisterContracts(t *testing.T) {
	ctx := context.Background()
	d := testDB(t)
	public, _ := url.Parse("https://ntfy.example.org")
	_, _, p, a := testKeys(t)
	tok := func(v string) string { return v + "|https://ntfy.example.org/upDevice00001|" + p + "|" + a + "|31" }
	contract := func() int {
		t.Helper()
		ep, err := Get(ctx, d, "u1")
		if err != nil || ep == nil {
			t.Fatalf("row: %v %v", ep, err)
		}
		return ep.Contract
	}
	for i, step := range []struct {
		v    string
		want int
	}{{"up1", 1}, {"up2", 2}, {"up1", 1}, {"up2", 2}} {
		out, err := Register(ctx, d, "u1", tok(step.v), public, int64(10+i))
		if err != nil || out != Registered || contract() != step.want {
			t.Fatalf("step %d (%s): %v %v, contract %d", i, step.v, out, err, contract())
		}
		if out, _ := Register(ctx, d, "u1", tok(step.v), public, int64(20+i)); out != Unchanged {
			t.Fatalf("step %d: same string not unchanged", i)
		}
	}
	for _, v := range []string{"up1|-", "up2|-"} {
		if _, err := Register(ctx, d, "u1", tok("up2"), public, 30); err != nil {
			t.Fatal(err)
		}
		if out, err := Register(ctx, d, "u1", v, public, 31); err != nil || out != Unregistered {
			t.Fatalf("%s: %v %v", v, out, err)
		}
	}
	for _, bad := range []string{"up3|-", "up0|" + tok("x")[2:], strings.Replace(tok("up2"), "up2", "UP2", 1)} {
		if _, err := ParseToken(bad, public); err == nil {
			t.Errorf("accepted: %.20s", bad)
		}
	}
}
