package overlay

// Full import (batch 128, reviews 5-10 and 5-09): all or nothing, including for a file the
// import created; a "records" section modified between the preview and the application is
// not overwritten.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"bfserver/internal/db"
	"bfserver/internal/i18n"
)

// When a "records" section fails after the files are written, the files are restored to
// their previous version; a file created by the import has none: it stayed.
func TestImportFailureRemovesNewFile(t *testing.T) {
	f := newFixture(t, nil)
	f.s.RegisterRecords("panne", RecordSection{Label: Raw("Failure"),
		Export: func(context.Context, db.Database) (json.RawMessage, error) { return json.RawMessage(`[]`), nil },
		Check:  func(context.Context, db.Database, json.RawMessage) (i18n.Msg, error) { return Raw("ok"), nil },
		Apply: func(context.Context, *db.Tx, json.RawMessage) error {
			return errors.New("constraint violated (race with another write)")
		}})
	env := []byte(`{"format": "bf-web-export", "version": 1, "exported_at": "", "server_commit": "", "domain": "tout",
	  "files": {"server/tuning.json": {}}, "records": {"panne": []}}`)
	imp, err := f.s.ParseImport(env, "")
	if err != nil {
		t.Fatal(err)
	}
	changes, err := f.s.Changes(imp)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.ApplyImport(ctx, f.actor, imp, changes); err == nil {
		t.Fatal("the import should have failed (section failing)")
	}
	if text, present := f.read("server/tuning.json"); present {
		t.Fatalf("import failed, but server/tuning.json it created stayed: %q (versions: %d)", text,
			f.count("SELECT COUNT(*) AS n FROM admin_overlay_versions WHERE path = 'server/tuning.json';"))
	}
}

// A section whose digest (RecordSection.State) changes between the preview (CheckRecords)
// and the application is not written, and neither are the import's files.
func TestImportRejectsSectionChangedSincePreview(t *testing.T) {
	f := newFixture(t, nil)
	state, applied := "v1", 0
	f.s.RegisterRecords("liste", RecordSection{Label: Raw("List"),
		Export: func(context.Context, db.Database) (json.RawMessage, error) { return json.RawMessage(`[]`), nil },
		Check:  func(context.Context, db.Database, json.RawMessage) (i18n.Msg, error) { return Raw("1 replaced"), nil },
		Apply:  func(context.Context, *db.Tx, json.RawMessage) error { applied++; return nil },
		State:  func(context.Context, db.Database) (string, error) { return state, nil }})
	env := []byte(`{"format": "bf-web-export", "version": 1, "exported_at": "", "server_commit": "", "domain": "all",
	  "files": {"server/tuning.json": {}}, "records": {"liste": []}}`)
	imp, err := f.s.ParseImport(env, "")
	if err != nil {
		t.Fatal(err)
	}
	changes, err := f.s.Changes(imp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CheckRecords(ctx, imp); err != nil { // the preview
		t.Fatal(err)
	}
	state = "v2" // another account modifies the section
	_, _, err = f.s.ApplyImport(ctx, f.actor, imp, changes)
	var ie *ImportError
	if !errors.As(err, &ie) {
		t.Fatalf("apply after a change to the section: %v (refusal expected)", err)
	}
	if applied != 0 {
		t.Fatal("the section was written despite the change made since the preview")
	}
	if _, present := f.read("server/tuning.json"); present {
		t.Fatal("the import's files were written despite the refusal")
	}
	// A new preview takes the current state: the import goes through.
	if _, err := f.s.CheckRecords(ctx, imp); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.ApplyImport(ctx, f.actor, imp, changes); err != nil || applied != 1 {
		t.Fatalf("after a new preview: %v (section written %d times)", err, applied)
	}
}

// An envelope written before 2026-12-06 names its domain with the former id: still imported, in
// the renamed domain; an export by a former id is the export of the renamed domain.
func TestImportFormerDomains(t *testing.T) {
	f := newFixture(t, nil)
	for old, want := range map[string]string{"tout": DomainAll, "defis": DomainChallens, "portails": DomainSummon, "equilibrage": DomainBalance} {
		env := []byte(`{"format": "bf-web-export", "version": 1, "exported_at": "", "server_commit": "", "domain": "` + old + `",
		  "files": {"server/tuning.json": {}}, "records": {}}`)
		imp, err := f.s.ParseImport(env, "")
		if err != nil {
			t.Errorf("%s: %v", old, err)
		} else if imp.Domain != want {
			t.Errorf("%s: domain %q, want %q", old, imp.Domain, want)
		}
	}
	if _, err := f.s.ParseImport([]byte(`{"format": "bf-web-export", "version": 1, "domain": "inconnu", "files": {}, "records": {}}`), ""); err == nil {
		t.Error("an unknown domain was accepted")
	}
}
