package forge

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/cache/cachetest"
)

// ctPublished returns the number each dictionary is published under since the last startup.
func ctPublished(t *testing.T) map[string]int32 {
	t.Helper()
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	if clientTextsState.applied == nil {
		t.Fatal("no client text is applied")
	}
	out := map[string]int32{}
	for _, d := range clientTextsState.applied.dicts {
		out[d.name] = d.version
	}
	return out
}

// A changed dictionary never takes a number again (extension X13, client_texts_versions.go): the
// client holds a file of that number and would not download the new text. The test makes the
// case happen: a second text of sgtext_en whose number, drawn from the content, is the first's.
func TestClientDictVersions(t *testing.T) {
	l := ctMakeLayout(t)
	record := filepath.Join(l.balance, filepath.FromSlash(PathClientTextsVersions))
	const en, buff = "sgtext_en", "sgtext_BUFF_DESC"
	const base = 338 // sgtext_en_338.zip in the fabricated dump

	// First startup: no record, the numbers are drawn from the content, then recorded.
	if st := ctBoot(t, l, ctBatch, "fr"); !st.Applied {
		t.Fatalf("first startup: %+v", st)
	}
	first := ctPublished(t)
	if first[en] <= base || first[en] > base+kDictVersionSpan {
		t.Fatalf("first number of %s: %d, want %d to %d", en, first[en], base+1, base+kDictVersionSpan)
	}
	known, err := readDictVersions(l.balance)
	if err != nil || known[en].Version != first[en] || known[buff].Version != first[buff] || len(known[en].Sha256) != 64 {
		t.Fatalf("record after the first startup: %v, %+v", err, known)
	}

	// A text that changes sgtext_en and draws the same number.
	drawn := func(batch string) int32 {
		t.Helper()
		c, err := judgeClientTexts([]byte(batch), ClientTextsSource{MstRoot: l.mst, AssetRoots: []string{l.assets}, Languages: []string{"fr"}}, false)
		if err != nil || c.dicts[0].name != en {
			t.Fatalf("judgement without a record: %v", err)
		}
		return c.dicts[0].version
	}
	if drawn(ctBatch) != first[en] {
		t.Fatalf("without a record, %s draws %d, not the %d of the first startup", en, drawn(ctBatch), first[en])
	}
	same := ""
	for i := 0; i < 40*kDictVersionSpan && same == ""; i++ {
		if b := strings.Replace(ctBatch, `"Retour"`, `"Retour `+strconv.Itoa(i)+`"`, 1); drawn(b) == first[en] {
			same = b
		}
	}
	if same == "" {
		t.Fatal("no second text draws the number of the first")
	}

	// The dry-run verdict gives the numbers startup will publish, and writes nothing.
	before, _ := os.ReadFile(record)
	dry, err := judgeClientTexts([]byte(same), l.src("fr"), false)
	if err != nil || dry.dicts[0].version != base+kDictVersionSpan+1 {
		t.Fatalf("dry run of the second text: %v, %s", err, dry.dicts[0].file)
	}
	if after, _ := os.ReadFile(record); !bytes.Equal(before, after) {
		t.Fatal("the dry run wrote the record")
	}

	// Second startup: sgtext_en changed, so it leaves the numbers drawn from the content; the
	// other dictionary keeps its own. The verdict of the same text then agrees with startup.
	if st := ctBoot(t, l, same, "fr"); !st.Applied {
		t.Fatalf("second startup: %+v", st)
	}
	second := ctPublished(t)
	if second[en] != base+kDictVersionSpan+1 || second[buff] != first[buff] {
		t.Fatalf("second startup: %v, first %v", second, first)
	}
	table, _ := ClientTextsTable()
	if v := ValidateClientTexts([]byte(same), l.src("fr")); v.Error != "" || v.Resource != table {
		t.Fatalf("verdict after the second startup: %+v, startup published %+v", v, table)
	}

	// The same text again: the same numbers, the record untouched.
	before, _ = os.ReadFile(record)
	ctBoot(t, l, same, "fr")
	if again := ctPublished(t); again[en] != second[en] || again[buff] != second[buff] {
		t.Fatalf("same text, other numbers: %v then %v", second, again)
	}
	if after, _ := os.ReadFile(record); !bytes.Equal(before, after) {
		t.Fatal("a startup that changes nothing rewrote the record")
	}

	// Back to the first text: a new number, not the one the clients may still hold.
	ctBoot(t, l, ctBatch, "fr")
	if back := ctPublished(t); back[en] != second[en]+1 {
		t.Fatalf("back to the first text: %d, want %d", back[en], second[en]+1)
	}

	// At the end of the range, the numbers start again above those drawn from the content.
	last := `{"format": 1, "dictionaries": {"` + en + `": {"version": ` + strconv.Itoa(base+2*kDictVersionSpan) + `, "sha256": "x"}}}`
	writeFile(t, record, last)
	ctBoot(t, l, ctBatch, "fr")
	if wrapped := ctPublished(t); wrapped[en] != base+kDictVersionSpan+1 {
		t.Fatalf("after the last number of the range: %d, want %d", wrapped[en], base+kDictVersionSpan+1)
	}

	// A record that cannot be understood is left as it is: the numbers are drawn from the content.
	writeFile(t, record, "{")
	if st := ctBoot(t, l, same, "fr"); !st.Applied {
		t.Fatalf("startup on a damaged record: %+v", st)
	}
	if damaged := ctPublished(t); damaged[en] != first[en] {
		t.Fatalf("damaged record: %d, want the drawn number %d", damaged[en], first[en])
	}
	if b, _ := os.ReadFile(record); string(b) != "{" {
		t.Fatalf("the damaged record was rewritten: %q", b)
	}

	// Without a record, as on a server that gets this rule: the numbers it published before.
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	ctBoot(t, l, same, "fr")
	if fresh := ctPublished(t); fresh[en] != first[en] {
		t.Fatalf("no record: %d, want the drawn number %d", fresh[en], first[en])
	}
	if known, err := readDictVersions(l.balance); err != nil || known[en].Version != first[en] {
		t.Fatalf("record written again: %v, %+v", err, known)
	}
}

// Startup says in the log what it did with the record: the line an operator looks for before
// bringing a new batch, the count of dictionaries that changed, nothing when nothing moved, and
// a warning on a record it cannot read.
func TestClientDictVersionsLog(t *testing.T) {
	l := ctMakeLayout(t)
	record := filepath.Join(l.balance, filepath.FromSlash(PathClientTextsVersions))
	boot := func(batch string) (about []string) {
		t.Helper()
		ctBoot(t, l, "", "fr") // the layout and the switches, no text yet
		writeFile(t, filepath.Join(l.balance, "server", "client_texts.json"), batch)
		logs := &cachetest.Logs{}
		SetLogger(logs.Logger())
		defer SetLogger(quietLog)
		ResetClientTextsForTest()
		LoadClientTextsAtBoot(l.mst)
		for _, m := range logs.Messages() {
			if strings.Contains(m, PathClientTextsVersions) {
				about = append(about, m)
			}
		}
		return about
	}
	changed := strings.Replace(ctBatch, `"Retour"`, `"Retour !"`, 1)
	if changed == ctBatch {
		t.Fatal("the batch of the test has no \"Retour\" to change")
	}
	for _, c := range []struct {
		name, batch, want string
		before            func()
	}{
		{name: "first startup", batch: ctBatch, want: " recorded in " + PathClientTextsVersions},
		{name: "nothing changed", batch: ctBatch},
		{name: "one dictionary changed", batch: changed, want: "1 dictionary changed since the last startup"},
		{name: "damaged record", batch: changed, want: "could not be read", before: func() { writeFile(t, record, "{") }},
	} {
		if c.before != nil {
			c.before()
		}
		got := boot(c.batch)
		switch {
		case c.want == "" && len(got) != 0:
			t.Fatalf("%s: startup wrote about the record: %q", c.name, got)
		case c.want != "" && (len(got) != 1 || !strings.Contains(got[0], c.want)):
			t.Fatalf("%s: log about the record %q, want one line with %q", c.name, got, c.want)
		}
	}
}

// The numbering of one dictionary, case by case.
func TestClientDictVersionsAssign(t *testing.T) {
	const base = 100
	a, b := []byte("first text"), []byte("second text")
	if got := (*dictVersions)(nil).assign("d", base, a); got != dictVersion(base, a) {
		t.Fatalf("nil record: %d", got)
	}
	v := newDictVersions(map[string]dictVersionRecord{})
	n := v.assign("d", base, a)
	if n != dictVersion(base, a) || v.moved != 0 {
		t.Fatalf("never recorded: %d, moved %d", n, v.moved)
	}
	// A second row under the same name does not touch what the first one recorded.
	if got := v.assign("d", base, b); got != dictVersion(base, b) || v.next["d"].Version != n {
		t.Fatalf("second row of one name: %d, recorded %+v", got, v.next["d"])
	}
	for _, c := range []struct {
		name string
		was  int32
		same bool // the recorded content is the published one
		want int32
	}{
		{"same content", base + 7, true, base + 7},
		{"same content, in the range above", base + 1500, true, base + 1500},
		{"changed content, number drawn from the content", base + 7, false, base + 1001},
		{"changed content, already above", base + 1001, false, base + 1002},
		{"changed content, last of the range", base + 2000, false, base + 1001},
		{"same content, number of the dump", base, true, base + 1001},
		{"same content, number out of the range", base + 2001, true, base + 1001},
	} {
		v := newDictVersions(map[string]dictVersionRecord{})
		rec := dictVersionRecord{Version: c.was, Sha256: "other"}
		if c.same {
			probe := newDictVersions(map[string]dictVersionRecord{})
			probe.assign("d", base, a)
			rec.Sha256 = probe.next["d"].Sha256
		}
		v.known["d"] = rec
		if got := v.assign("d", base, a); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// With the overlay in a bucket, the record is written to the bucket and read back from it.
func TestClientDictVersionsInS3(t *testing.T) {
	l := ctMakeLayout(t) // the dump stays on the disk
	fake, e, balance := useS3Balance(t)
	SetClientAssetRoots([]string{l.assets})
	SetClientLanguages([]string{"fr"})
	ResetClientTextsForTest()
	t.Cleanup(func() {
		SetClientAssetRoots(nil)
		SetClientLanguages(nil)
		ResetClientTextsForTest()
	})
	const key = "balance/" + PathClientTextsVersions
	boot := func(batch string) map[string]int32 {
		t.Helper()
		fake.Put("balance/"+PathClientTexts, []byte(batch))
		e.RefreshLive(context.Background())
		ResetClientTextsForTest()
		LoadClientTextsAtBoot(l.mst)
		return ctPublished(t)
	}

	first := boot(ctBatch)
	if first["sgtext_en"] <= 338 || first["sgtext_en"] > 338+kDictVersionSpan {
		t.Fatalf("first number: %d", first["sgtext_en"])
	}
	written, ok := fake.Get(key)
	if !ok || !bytes.Contains(written, []byte(`"version": `+strconv.Itoa(int(first["sgtext_en"])))) {
		t.Fatalf("record in the bucket after the first startup: %v, %s", ok, written)
	}

	// Another server on the same bucket (a new index, as after a restart): the changed
	// dictionary leaves the numbers drawn from the content.
	e.RefreshAll(context.Background())
	second := boot(strings.Replace(ctBatch, `"Retour"`, `"Retour !"`, 1))
	if second["sgtext_en"] != 338+kDictVersionSpan+1 || second["sgtext_BUFF_DESC"] != first["sgtext_BUFF_DESC"] {
		t.Fatalf("second startup: %v, first %v", second, first)
	}
	if written, _ := fake.Get(key); !bytes.Contains(written, []byte(`"version": `+strconv.Itoa(338+kDictVersionSpan+1))) {
		t.Fatalf("record in the bucket after the second startup: %s", written)
	}
	known, err := readDictVersions(balance)
	if err != nil || known["sgtext_en"].Version != second["sgtext_en"] {
		t.Fatalf("record read back: %v, %+v", err, known)
	}
}
