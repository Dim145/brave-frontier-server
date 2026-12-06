package forge

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// TestClientUnitsMemo (batch AT4b): the memory of the tables read by the X9 dry-run validation
// changes no verdict. A second validation of the same bytes is served by it; a changed server
// table or client part is reread; the rows a validation replaces (the leader text of 750257)
// do not carry over to the next one; startup does not use it; it empties after its delay.
func TestClientUnitsMemo(t *testing.T) {
	f := newCUFixture(t)
	resetClientUnitsMemo()
	t.Cleanup(resetClientUnitsMemo)
	valid := cuJSON(t, cuValidFile())
	same := func(what string, b []byte) ClientUnitsVerdict {
		t.Helper()
		plain := f.src() // without the memory
		want := verdictOf(judgeClientUnits(b, plain))
		got := ValidateClientUnits(b, f.src())
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: verdict with the memo %+v, without %+v", what, got, want)
		}
		return got
	}
	counts := func() (int, int) {
		cuMemo.Lock()
		defer cuMemo.Unlock()
		return cuMemo.hits, cuMemo.misses
	}

	v := same("first validation", valid)
	if v.Error != "" || len(v.Tables) == 0 {
		t.Fatalf("valid file rejected: %+v", v)
	}
	hits, misses := counts()
	if misses == 0 {
		t.Fatal("nothing was kept")
	}
	same("second validation", valid)
	hits2, misses2 := counts()
	if misses2 != misses || hits2 <= hits {
		t.Fatalf("second validation: %d/%d reads served, before %d/%d", hits2, misses2, hits, misses)
	}

	// A file that does not replace the leader row: the kept row of the server table is the
	// game's, not the one from the previous validation.
	m := cuValidFile()
	delete(m["rows"].(map[string]cuRows), "leader_skill_mst.json")
	same("without the leader row", cuJSON(t, m))

	// A changed server table: reread (here, the rejection); restored, the previous verdict.
	spec, _ := clientTableSpecOf("unit_cgs_mst.json")
	f.write(filepath.Join(f.mst, spec.File), map[string]cuRows{spec.Wrapper: {{"pn16CNah": "10011", "a": "x"}}})
	if v := same("server table changed", valid); v.Error == "" {
		t.Fatal("unit_cgs_mst without the row of 750257: the file should have been rejected")
	}
	f.write(filepath.Join(f.mst, spec.File), map[string]cuRows{spec.Wrapper: cuServerTables()[spec.File]})
	same("server table restored", valid)

	// A changed part of the client table: reread.
	cspec := clientTableSpecs[0]
	name := mstPartFileName(1000, cspec.FileKey, 2, 2)
	f.write(filepath.Join(f.assets, "mst", name), cuEncryptPart(cuRaw(cuRows{{"pn16CNah": "750257", "x": "y"}}), cspec.aesKey))
	if v := same("client part changed", valid); v.Error == "" {
		t.Fatal("the client knows 750257: the file should have been rejected")
	}

	// The delay: the memory empties.
	f = newCUFixture(t)
	resetClientUnitsMemo()
	prev := cuMemoIdle
	cuMemoIdle = 20 * time.Millisecond
	t.Cleanup(func() { cuMemoIdle = prev })
	ValidateClientUnits(valid, f.src())
	deadline := time.Now().Add(5 * time.Second)
	for {
		cuMemo.Lock()
		empty := cuMemo.server == nil && cuMemo.client == nil
		cuMemo.Unlock()
		if empty {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the memo was not cleared")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Startup (src.memo false) does not fill it.
	resetClientUnitsMemo()
	if _, err := judgeClientUnits(valid, f.src()); err != nil {
		t.Fatal(err)
	}
	if hits, misses := counts(); hits != 0 || misses != 0 {
		t.Fatalf("the validation without the memo filled it: %d/%d", hits, misses)
	}
}
