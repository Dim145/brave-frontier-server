package admin

import (
	"strings"
	"testing"

	"bfserver/internal/audit"
	"bfserver/internal/i18n"
	"bfserver/internal/playeraccount"
)

// Batch W2: every write of the JSON API leaves its line in admin_audit_log (actor "token":
// token fingerprint, X-Admin-Actor header, address), in the same transaction; a rejection
// does too. Never a password.
func TestAPIWritesAudited(t *testing.T) {
	e := newEnv(t)
	// records returns the lines of an exact action, most recent first.
	records := func(action string) []audit.Record {
		t.Helper()
		recs, err := audit.List(ctx, e.d, audit.Filter{Action: action, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		var out []audit.Record
		for _, r := range recs {
			if r.Action == action {
				out = append(out, r)
			}
		}
		return out
	}

	if code, _ := e.do("POST", "/admin/players/P1/currency", `{"gems":{"delta":50},"reason":"outage"}`); code != 200 {
		t.Fatalf("currencies: %d", code)
	}
	recs := records("players.currencies.update")
	if len(recs) != 1 {
		t.Fatalf("%d audit lines", len(recs))
	}
	r := recs[0]
	if r.ActorKind != audit.ActorToken || r.ActorName != "sam" || r.IP != "10.1.2.3" || len(r.ActorID) != 8 ||
		r.TargetKind != "player" || r.TargetID != "P1" ||
		r.Result != audit.ResultOK || !strings.Contains(r.BeforeJSON, `"gems":100`) || !strings.Contains(r.AfterJSON, `"gems":150`) ||
		!strings.Contains(r.AfterJSON, `"reason":"outage"`) || !strings.Contains(i18n.Decode("en", r.Summary), "gems 100 → 150") {
		t.Errorf("line: %+v", r)
	}

	// Rejections: out of bounds, unknown player; nothing else has changed.
	e.do("POST", "/admin/players/P1/currency", `{"gems":{"set":10000}}`)
	e.do("POST", "/admin/players/NOPE/currency", `{"gems":{"delta":1}}`)
	recs = records("players.currencies.update")
	if len(recs) != 3 || recs[0].Result != audit.ResultRefused || recs[0].TargetID != "NOPE" || i18n.Decode("en", recs[0].Error) != "unknown player" ||
		recs[1].Result != audit.ResultRefused || !strings.Contains(i18n.Decode("en", recs[1].Error), "value between 0 and 9999") {
		t.Errorf("rejection: %+v", recs)
	}
	if get(t, e, "P1", "gems") != 150 {
		t.Error("a rejection modified the database")
	}

	// Gifts: sending and removal, then the rejection of a gift already removed.
	code, body := e.do("POST", "/admin/players/P2/gifts", `{"type":"gems","count":5}`)
	if code != 201 {
		t.Fatalf("gift: %d %v", code, body)
	}
	pid := itoa(int64(body["present_id"].(float64)))
	e.do("DELETE", "/admin/players/P2/gifts/"+pid, "")
	e.do("DELETE", "/admin/players/P2/gifts/"+pid, "")
	if recs := records("players.gift.send"); len(recs) != 1 || recs[0].Result != audit.ResultOK || !strings.Contains(recs[0].AfterJSON, `"present_id":`+pid) {
		t.Errorf("gift: %+v", recs)
	}
	if recs := records("players.gift.withdraw"); len(recs) != 2 || recs[1].Result != audit.ResultOK || recs[0].Result != audit.ResultRefused ||
		!strings.Contains(recs[1].BeforeJSON, `"quantity":5`) {
		t.Errorf("removals: %+v", recs)
	}

	// Username account: generated password, never in the log.
	hash, _ := playeraccount.HashPassword("password1", 1000)
	if err := playeraccount.Create(ctx, e.d, "P1", "Hero", "hero", hash, 1000); err != nil {
		t.Fatal(err)
	}
	code, body = e.do("POST", "/admin/players/P1/account/password", `{"generate":true}`)
	if code != 200 {
		t.Fatalf("password: %d %v", code, body)
	}
	generated := body["password"].(string)
	all, err := audit.List(ctx, e.d, audit.Filter{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range all {
		line := rec.Summary + rec.BeforeJSON + rec.AfterJSON + rec.Error
		if strings.Contains(line, generated) || strings.Contains(line, testToken) {
			t.Fatalf("secret in the audit log: %+v", rec)
		}
	}
	if recs := records("players.account.password.reset"); len(recs) != 1 ||
		!strings.Contains(recs[0].AfterJSON, `"username":"Hero"`) {
		t.Errorf("account: %+v", recs)
	}
	// All lines of this test come from the token API.
	for _, rec := range all {
		if rec.ActorKind != audit.ActorToken || rec.ActorID != recs[0].ActorID {
			t.Errorf("actor: %+v", rec)
		}
	}
}

// Without the audit table, a write fails entirely: the change and its trace go
// together.
func TestAPIWriteNeedsAudit(t *testing.T) {
	e := newEnv(t)
	must(t, e.d, "DROP TABLE admin_audit_log;")
	if code, _ := e.do("POST", "/admin/players/P1/currency", `{"gems":{"delta":50}}`); code != 500 {
		t.Errorf("without audit: %d", code)
	}
	if get(t, e, "P1", "gems") != 100 {
		t.Error("change written without its audit line")
	}
}
