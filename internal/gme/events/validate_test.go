package events

// The dry-run validation of the event overrides (validate.go) and the real loading at
// startup agree, on a small hand-written set.

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// overlayDir returns an empty overlay installed in the forge for the duration of the
// test.
func overlayDir(t *testing.T) string {
	t.Helper()
	balance := t.TempDir()
	if err := os.MkdirAll(filepath.Join(balance, "server", "archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	forge.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	forge.SetBalanceRoot(balance)
	t.Cleanup(func() { forge.SetBalanceRoot("") })
	return balance
}

func putOverlay(t *testing.T, balance, name string, text *string) {
	t.Helper()
	path := filepath.Join(balance, "server", "archive", name)
	if text == nil {
		_ = os.Remove(path)
		return
	}
	if err := os.WriteFile(path, []byte(*text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func ptr(s string) *string { return &s }

func TestValidateEventFilesLikeBoot(t *testing.T) {
	useCache(t, eventCache(t))
	archiveDir := t.TempDir()
	writeArchive(t, archiveDir, "event_rotation.json", testRotation)
	writeArchive(t, archiveDir, "event_exchange.json", testExchange)
	balance := overlayDir(t)
	t.Cleanup(func() { resetRotation(); eventOffers = nil })

	renamed := strings.Replace(testRotation, `"Gods"`, `"Gods II"`, 1)
	clash := strings.Replace(testRotation, `"id": "48-4-21000"`, `"id": "61-4-21000"`, 1)
	cases := []struct {
		name               string
		rotation, exchange *string
	}{
		{"rotation taken", ptr(renamed), nil},
		{"unknown token", ptr(strings.Replace(testRotation, `"token": 48`, `"token": 77`, 1)), nil},
		{"missing key", ptr(`{"first_week": "2026-10-26", "grace_seconds": 0}`), nil},
		{"not a Monday", ptr(strings.Replace(testRotation, `"2026-10-26"`, `"2026-10-27"`, 1)), nil},
		{"unreadable", ptr(`{"first_week": "2026-10-26", "grace_seconds": 0, "pool": 3}`), nil},
		{"exchange taken", nil, ptr(`{"format":1,"file":"event_exchange.json","records":[` +
			`{"id":"61-4-21010","token_id":61,"name":"Tonic","price":3,"limit":5,"reward_type":4,"target_id":21010,"quantity":1}],` +
			`"delete":["13-4-21000"]}`)},
		{"offers rejected", nil, ptr(`{"format":1,"file":"event_exchange.json","records":[` +
			`{"id":"x1","token_id":99,"name":"A","price":3,"limit":5,"reward_type":4,"target_id":21010,"quantity":1},` +
			`{"id":"48-4-21000","token_id":61,"name":"B","price":3,"limit":5,"reward_type":4,"target_id":21010,"quantity":1},` +
			`{"id":"x3","token_id":61,"name":"C","price":3,"limit":5,"reward_type":6,"target_id":1,"quantity":1},` +
			`{"id":"x4"}],"delete":["nope"]}`)},
		{"envelope rejected", nil, ptr(`{"format":2,"file":"event_exchange.json","records":[]}`)},
		{"Bazaar in conflict: rotation dropped", ptr(clash), nil},
		{"both dropped", ptr(clash), ptr(`{"format":1,"file":"event_exchange.json","records":[` +
			`{"id":"61-4-21000","token_id":61,"name":"P","price":9,"limit":5,"reward_type":4,"target_id":21000,"quantity":1}]}`)},
		{"both taken", ptr(renamed), ptr(`{"format":1,"file":"event_exchange.json","records":[],"delete":["61-5-21010"]}`)},
	}
	for _, tc := range cases {
		putOverlay(t, balance, "event_rotation.json", tc.rotation)
		putOverlay(t, balance, "event_exchange.json", tc.exchange)
		resetRotation()
		eventOffers = nil
		bootErr := ""
		if err := LoadEventRotation(archiveDir); err != nil {
			bootErr = exceptionWhat(err)
		} else if err := LoadExchangeArchive(archiveDir); err != nil {
			bootErr = exceptionWhat(err)
		}
		in := EventFiles{ArchiveDir: archiveDir}
		if tc.rotation != nil {
			in.Rotation = []byte(*tc.rotation)
		}
		if tc.exchange != nil {
			in.Exchange = []byte(*tc.exchange)
		}
		got := ValidateEventFiles(in)
		if got.BootError != bootErr {
			t.Errorf("%s: startup %q, dry run %q", tc.name, bootErr, got.BootError)
			continue
		}
		if tc.rotation != nil {
			real, _ := forge.GetArchiveStatus("event_rotation.json")
			if !reflect.DeepEqual(real, got.Rotation) {
				t.Errorf("%s: rotation\n loaded %+v\n dry run %+v", tc.name, real, got.Rotation)
			}
		}
		if tc.exchange != nil {
			real, _ := forge.GetArchiveStatus("event_exchange.json")
			if !reflect.DeepEqual(real, got.Exchange) {
				t.Errorf("%s: exchange\n loaded %+v\n dry run %+v", tc.name, real, got.Exchange)
			}
		}
		if bootErr == "" && !reflect.DeepEqual(EventExchangeCatalog(), got.Catalog) {
			t.Errorf("%s: catalog\n served %+v\n dry run %+v", tc.name, EventExchangeCatalog(), got.Catalog)
		}
	}
	// The calendar of a written rotation.
	rows, ok := OverlayEventSchedule([]byte(testRotation), gme.GameWeekAt(firstWeekStart)-1, 4)
	if !ok || rows[0].Name != "" || rows[1].Token != 48 || rows[2].Token != 50 || rows[3].Token != 48 {
		t.Errorf("calendar: %+v %v", rows, ok)
	}
}

func TestValidateLoginCampaignLikeBoot(t *testing.T) {
	c := cache.New()
	setCacheField(t, c, "itemMst", []packets.ItemMst{{ID: 21000}})
	setCacheField(t, c, "eventTokenMst", []packets.EventTokenInfo{{TokenID: 61}})
	useCache(t, c)
	t.Cleanup(func() { gDays = nil })
	archiveDir := t.TempDir()
	writeArchive(t, archiveDir, "login_campaign.json", `[{"day":1,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":1}]}]`)
	balance := overlayDir(t)
	cases := []string{
		`[{"day":1,"rewards":[{"kind":"item","name":"Potion","id":21000,"count":2}]},{"day":2,"rewards":[{"kind":"token","name":"T","id":61,"count":5}]}]`,
		`[{"day":2,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":1}]}]`,
		`[{"day":1,"rewards":[{"kind":"item","name":"X","id":1,"count":1}]}]`,
		`[{"day":1,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":1,"note":"x"}]}]`,
		`[{"day":1,"rewards":[{"kind":"gem","name":"Gem","id":0}]}]`,
		`[]`,
		`{}`,
	}
	for i, text := range cases {
		putOverlay(t, balance, "login_campaign.json", &text)
		LoadLoginCampaignArchive(archiveDir)
		real, _ := forge.GetArchiveStatus("login_campaign.json")
		got := ValidateLoginCampaignOverlay([]byte(text))
		if real.Applied != (got == "") || real.Error != got {
			t.Errorf("case %d: loaded %v %q, dry run %q", i, real.Applied, real.Error, got)
		}
		if n, ok := LoginCampaignDayCount([]byte(text)); got == "" && (!ok || n != len(LoginCampaignDays())) {
			t.Errorf("case %d: %d days, %d served", i, n, len(LoginCampaignDays()))
		}
	}
}
