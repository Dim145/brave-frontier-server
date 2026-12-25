package forge

// Extension X13 (docs/intended-deviations.md): server/client_texts.json, the French column of the
// client's dictionaries, on fabricated data: F_RESOURCE_MST in three parts, two dictionaries
// (lines with 1, 2, 6 and 13 values, CR, header, BOM, empty English, repeated key, line
// without "^").

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/cache/cachetest"
)

const (
	ctEnCSV = "sgtext_en^^^^^^\n" +
		"BACK^Back^th1^id1^vi1^es1^pt1\n" +
		"HELLO^Hello %d friends<br>!^th2^id2^vi2^es2^pt2\r\n" +
		"SHORT^Short^Corto\n" +
		"ONE^Solo\n" +
		"LONG^en^v1^v2^v3^v4^v5^x6^x7^x8^x9^x10^x11^x12\n" +
		"EMPTY^^th3^id3^vi3^es3^pt3\n" +
		"KEEP^Keep^th4^id4^vi4^es4^pt4\n" +
		"BARE\n" +
		"BACK^Back again^th5^id5^vi5^es5^pt5\n"
	ctBuffCSV = "\ufeffsgtext_BUFF_DESC^^^^^^\r\n" +
		"DESC_POISON^HP decreases every turn.,Poison^a^b^c^d^e\r\n" +
		"DESC_WEAK^Defense decreases.,Weak^a^b^c^d^e\r\n"

	ctBatch = `{"format": 1, "language": "fr", "texts": {
	"sgtext_en": {"BACK": "Retour", "HELLO": "Bonjour %d amis<br> !", "SHORT": "Court", "ONE": "Seul", "LONG": "Long", "EMPTY": "Vide"},
	"sgtext_BUFF_DESC": {"DESC_POISON": "Les PV baissent à chaque tour.,Poison"}}}`
)

// ctLayout is a fabricated mst_root, content root and overlay.
type ctLayout struct {
	mst, assets, balance string
	parts                [][]json.RawMessage
}

func ctZip(t *testing.T, entry, csv string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, err := zw.Create(entry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(wrap64([]byte(csv))); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func ctMakeLayout(t *testing.T) ctLayout {
	t.Helper()
	dir := t.TempDir()
	l := ctLayout{mst: filepath.Join(dir, "mst"), assets: filepath.Join(dir, "game_content"), balance: filepath.Join(dir, "balance")}
	writeFile(t, filepath.Join(l.mst, "version_info_mst.json"),
		`{"W": [{"moWQ30GH": "F_RESOURCE_MST", "e3QNsuZ8": "Resource Table", "d2RFtP8T": "3275", "H6k1LIxC": "3", "5kbnkTp0": "7"},`+
			` {"moWQ30GH": "F_UNIT_MST", "e3QNsuZ8": "", "d2RFtP8T": "1084", "H6k1LIxC": "1", "5kbnkTp0": "1"}]}`)
	// A part without a dictionary (served from the dump), a path written with "\/" (the
	// dump's style) and another without, a path that looks like one without being one.
	l.parts = [][]json.RawMessage{
		{json.RawMessage(`{"ZwstRU92":"\/Randall\/Randall.jpg"}`), json.RawMessage(`{"ZwstRU92":"\/unit\/a.png"}`)},
		{json.RawMessage(`{"ZwstRU92":"\/sgtext\/sgtext_en_338.zip"}`), json.RawMessage(`{"ZwstRU92":"\/sound\/x.ogg"}`)},
		{json.RawMessage(`{"ZwstRU92":"/sgtext/sgtext_BUFF_DESC_41.zip"}`), json.RawMessage(`{"ZwstRU92":"\/sgtext\/sgtext_en_338.csv"}`),
			json.RawMessage(`{"ZwstRU92":"\/x\/y.png"}`)},
	}
	for i, rows := range l.parts {
		writeFile(t, filepath.Join(l.assets, "mst", "Ver3275_hdt2N6mr_"+strconv.Itoa(i+1)+".dat"), string(EncodeClientPart(rows, "z5dp9GX8")))
	}
	writeFile(t, filepath.Join(l.assets, "content", "sgtext", "sgtext_en_338.zip"), string(ctZip(t, "sgtext_en_338.csv", ctEnCSV)))
	writeFile(t, filepath.Join(l.assets, "content", "sgtext", "sgtext_BUFF_DESC_41.zip"), string(ctZip(t, "sgtext_BUFF_DESC_41.csv", ctBuffCSV)))
	return l
}

func (l ctLayout) src(langs ...string) ClientTextsSource {
	return ClientTextsSource{MstRoot: l.mst, AssetRoots: []string{l.assets}, BalanceRoot: l.balance, Languages: langs}
}

// ctBoot runs startup on this overlay (lot "": no file).
func ctBoot(t *testing.T, l ctLayout, batch string, langs ...string) ClientTextsStatus {
	t.Helper()
	resetForge(t, l.balance)
	SetClientAssetRoots([]string{l.assets})
	SetClientLanguages(langs)
	ResetClientTextsForTest()
	t.Cleanup(func() {
		SetClientAssetRoots(nil)
		SetClientLanguages(nil)
		ResetClientTextsForTest()
	})
	p := filepath.Join(l.balance, "server", "client_texts.json")
	_ = os.Remove(p)
	if batch != "" {
		writeFile(t, p, batch)
	}
	LoadClientTextsAtBoot(l.mst)
	return GetClientTextsStatus()
}

// ctUnzip returns the single entry of a published dictionary, and its decoded text.
func ctUnzip(t *testing.T, b []byte) (name string, packed, text string) {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil || len(zr.File) != 1 {
		t.Fatalf("zip: %v, %d entries", err, len(zr.File))
	}
	f := zr.File[0]
	if f.Method != zip.Deflate || f.Flags&0x8 != 0 {
		t.Errorf("%s: method %d, flags %#x (want deflate, sizes in the local header)", f.Name, f.Method, f.Flags)
	}
	rc, err := f.Open()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(rc)
	rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	plain, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(raw), "\n", ""))
	if err != nil {
		t.Fatal(err)
	}
	return f.Name, string(raw), string(plain)
}

func TestClientTextsAbsent(t *testing.T) {
	l := ctMakeLayout(t)
	logs := &cachetest.Logs{}
	// Without a balance root: nothing is read.
	resetForge(t, "")
	SetLogger(logs.Logger())
	t.Cleanup(func() { SetLogger(quietLog) })
	ResetClientTextsForTest()
	LoadClientTextsAtBoot(l.mst)
	if st := GetClientTextsStatus(); st.Present || ClientTextsServed("fr") {
		t.Fatalf("no root: %+v", st)
	}
	// Root without a file: nothing either, nothing logged.
	st := ctBoot(t, l, "", "fr")
	SetLogger(logs.Logger())
	LoadClientTextsAtBoot(l.mst)
	if st.Present || GetClientTextsStatus().Present || ClientTextsServed("fr") || len(logs.Messages()) != 0 {
		t.Fatalf("no file: %+v, %q", st, logs.Messages())
	}
	if _, ok := ClientTextsTable(); ok {
		t.Fatal("without a file: F_RESOURCE_MST announced")
	}
	if _, _, ok := ClientTextsPart("Ver3275_hdt2N6mr_1.dat"); ok {
		t.Fatal("without a file: a part answers")
	}
	if _, ok := ClientTextsZip("/content/sgtext/sgtext_en_338.zip"); ok {
		t.Fatal("without a file: a dictionary answers")
	}
	if ClientTextsDictionaries() != nil {
		t.Fatal("without a file: dictionaries published")
	}
}

func TestClientTextsTaken(t *testing.T) {
	l := ctMakeLayout(t)
	st := ctBoot(t, l, ctBatch, "es", "fr")
	if !st.Applied || st.Error != "" || st.Language != "fr" || st.Texts != 7 || st.Touched != 2 || st.Published != 2 || st.Lines != 8 {
		t.Fatalf("status: %+v", st)
	}
	if !ClientTextsServed("fr") || ClientTextsServed("de") {
		t.Fatal("language served")
	}

	// F_RESOURCE_MST: new version, three parts, the first (without a dictionary) served from
	// the dump, the other two re-encrypted, the paths renamed in their own style.
	table, ok := ClientTextsTable()
	if !ok || table.ID != "F_RESOURCE_MST" || table.Version < 1000000 || table.Version > 9999999 || table.Base != 3275 ||
		table.FileCount != 3 || table.RecordNum != 7 || table.FileKey != "hdt2N6mr" || table != st.Resource {
		t.Fatalf("table: %+v", table)
	}
	dicts := ClientTextsDictionaries()
	enFile, buffFile := dicts["sgtext_en_338.zip"], dicts["sgtext_BUFF_DESC_41.zip"]
	if len(dicts) != 2 || !strings.HasPrefix(enFile, "sgtext_en_") || !strings.HasPrefix(buffFile, "sgtext_BUFF_DESC_") {
		t.Fatalf("dictionaries: %v", dicts)
	}
	// The published version stays close to the dump's (1 to kDictVersionSpan more): the
	// client builds the list of all older versions to delete before downloading
	// (DictionaryFileUpdateCheck); a version in the order of a million got it killed.
	for file, base := range map[string]int{enFile: 338, buffFile: 41} {
		v, err := strconv.Atoi(strings.TrimSuffix(file[strings.LastIndexByte(file, '_')+1:], ".zip"))
		if err != nil || v <= base || v > base+kDictVersionSpan {
			t.Fatalf("%s: version outside ]%d, %d]", file, base, base+kDictVersionSpan)
		}
	}
	for i := int32(1); i <= 3; i++ {
		data, file, ok := ClientTextsPart(table.PartName(i))
		if !ok {
			t.Fatalf("part %d missing", i)
		}
		if i == 1 {
			if data != nil || file != filepath.Join(l.assets, "mst", "Ver3275_hdt2N6mr_1.dat") {
				t.Fatalf("part 1: %q %q", data, file)
			}
			continue
		}
		rows, err := DecodeClientPart(data, "z5dp9GX8")
		if err != nil || file != "" || len(rows) != len(l.parts[i-1]) {
			t.Fatalf("part %d: %v, %d row(s)", i, err, len(rows))
		}
		for j, raw := range rows {
			want := string(l.parts[i-1][j])
			switch {
			case i == 2 && j == 0:
				want = `{"ZwstRU92":"\/sgtext\/` + enFile + `"}`
			case i == 3 && j == 0:
				want = `{"ZwstRU92":"/sgtext/` + buffFile + `"}`
			}
			if string(raw) != want {
				t.Errorf("part %d, row %d: %s, want %s", i, j, raw, want)
			}
		}
	}
	if _, _, ok := ClientTextsPart("Ver3275_hdt2N6mr_1.dat"); ok {
		t.Fatal("the old part answers")
	}

	// The dictionaries: one <nom publié>.csv entry, Base64 in lines of 64, seven values.
	want := map[string]string{
		enFile: "sgtext_en^^^^^^^\n" +
			"BACK^Back^th1^id1^vi1^es1^pt1^Retour\n" +
			"HELLO^Hello %d friends<br>!^th2^id2^vi2^es2^pt2^Bonjour %d amis<br> !\r\n" +
			"SHORT^Short^Corto^Short^Corto^Short^Corto^Court\n" +
			"ONE^Solo^Solo^Solo^Solo^Solo^Solo^Seul\n" +
			"LONG^en^v1^v2^v3^v4^v5^Long^x6^x7^x8^x9^x10^x11^x12\n" +
			"EMPTY^^th3^id3^vi3^es3^pt3^Vide\n" +
			"KEEP^Keep^th4^id4^vi4^es4^pt4^Keep\n" +
			"BARE\n" +
			"BACK^Back again^th5^id5^vi5^es5^pt5^Retour\n",
		buffFile: "\ufeffsgtext_BUFF_DESC^^^^^^^\r\n" +
			"DESC_POISON^HP decreases every turn.,Poison^a^b^c^d^e^Les PV baissent à chaque tour.,Poison\r\n" +
			"DESC_WEAK^Defense decreases.,Weak^a^b^c^d^e^Defense decreases.,Weak\r\n",
	}
	for file, csv := range want {
		for _, p := range []string{"/content/sgtext/" + file, "/sgtext/" + file, "content/sgtext/" + file} {
			b, ok := ClientTextsZip(p)
			if !ok {
				t.Fatalf("%s: missing", p)
			}
			name, packed, text := ctUnzip(t, b)
			if name != strings.TrimSuffix(file, ".zip")+".csv" || text != csv {
				t.Errorf("%s: entry %q, text\n%q\nwant\n%q", p, name, text, csv)
			}
			lines := strings.Split(strings.TrimSuffix(packed, "\n"), "\n")
			for k, line := range lines {
				if len(line) != 64 && k != len(lines)-1 || len(line) > 64 || !strings.HasSuffix(packed, "\n") {
					t.Fatalf("%s: Base64 badly wrapped (line %d: %d characters)", p, k, len(line))
				}
			}
		}
	}
	for _, p := range []string{"/content/sgtext/sgtext_en_338.zip", "/content/other/" + enFile, "/" + enFile, "/content/sgtext/"} {
		if _, ok := ClientTextsZip(p); ok {
			t.Errorf("%s answers", p)
		}
	}

	// The dry-run verdict matches startup; stable versions; a changed text changes the
	// version of its dictionary and that of F_RESOURCE_MST, not that of the other dictionary.
	v := ValidateClientTexts([]byte(ctBatch), l.src("es", "fr"))
	if v.Error != "" || v.Texts != 7 || v.Touched != 2 || v.Published != 2 || v.Lines != 8 || v.Resource != table {
		t.Fatalf("verdict: %+v", v)
	}
	again, err := judgeClientTexts([]byte(ctBatch), l.src("fr"), true)
	if err != nil || again.resource.Version != table.Version || again.dicts[0].file != enFile || !bytes.Equal(again.dicts[0].zip, mustZip(t, enFile)) {
		t.Fatalf("second validation: %v", err)
	}
	changed, err := judgeClientTexts([]byte(strings.Replace(ctBatch, `"Retour"`, `"Retour !"`, 1)), l.src("fr"), false)
	if err != nil || changed.resource.Version == table.Version || changed.dicts[0].file == enFile || changed.dicts[1].file != buffFile {
		t.Fatalf("changed text: %v; %s %s", err, changed.dicts[0].file, changed.dicts[1].file)
	}
}

func mustZip(t *testing.T, file string) []byte {
	t.Helper()
	b, ok := ClientTextsZip("/content/sgtext/" + file)
	if !ok {
		t.Fatalf("%s missing", file)
	}
	return b
}

// TestClientTextsCaps (extension X13, caps of 2026-12-24): a file of more than 50,000 texts is
// taken at startup, a file at each cap passes the form check, and one byte or one text more is
// refused.
func TestClientTextsCaps(t *testing.T) {
	const n = 60000 // over the cap of before
	texts := func(n int) string {
		var b strings.Builder
		b.WriteString(`{"format": 1, "language": "fr", "texts": {"sgtext_en": {`)
		for i := range n {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(`"K` + strconv.Itoa(i) + `":"t` + strconv.Itoa(i) + `"`)
		}
		b.WriteString(`}}}`)
		return b.String()
	}
	l := ctMakeLayout(t)
	var csv strings.Builder
	for i := range n {
		k := strconv.Itoa(i)
		csv.WriteString("K" + k + "^e" + k + "^a^b^c^d^e\r\n")
	}
	writeFile(t, filepath.Join(l.assets, "content", "sgtext", "sgtext_en_338.zip"), string(ctZip(t, "sgtext_en_338.csv", csv.String())))
	if st := ctBoot(t, l, texts(n), "fr"); !st.Applied || st.Error != "" || st.Texts != n || st.Lines != n {
		t.Fatalf("%d texts: %+v", n, st)
	}
	if got := ClientTextsFor("fr")["K59999"]; got != "t59999" {
		t.Errorf("last text: %q", got)
	}
	if got, ok := ClientTextForEnglish("fr", "e59999"); !ok || got != "t59999" {
		t.Errorf("by its English: %q %v", got, ok)
	}

	full := []byte(texts(kMaxClientTexts))
	if f, err := parseClientTextsForm(full); err != nil || f.count != kMaxClientTexts {
		t.Fatalf("file at the cap of texts: %v", err)
	}
	small := []byte(texts(1))
	padded := append(bytes.Repeat([]byte(" "), MaxClientTextsBytes-len(small)), small...)
	if _, err := parseClientTextsForm(padded); err != nil {
		t.Fatalf("file of exactly %d bytes: %v", len(padded), err)
	}
	for _, c := range []struct {
		name string
		b    []byte
		want string
	}{
		{"one byte too many", append(padded, ' '), "client_texts.json is 33554433 bytes; at most 32 MiB is read."},
		{"one text too many", []byte(texts(kMaxClientTexts + 1)), "texts holds 200001 texts; at most 200000 are taken."},
	} {
		_, err := parseClientTextsForm(c.b)
		var r *overlayRefusal
		if !errors.As(err, &r) || r.msg != c.want {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestClientTextsRefused(t *testing.T) {
	batch := func(texts string) string {
		return `{"format": 1, "language": "fr", "texts": ` + texts + `}`
	}
	many := make([]string, 0, kMaxClientTexts+1)
	for i := 0; i <= kMaxClientTexts; i++ {
		many = append(many, `"K`+strconv.Itoa(i)+`": "x"`)
	}
	cases := []struct {
		name   string
		file   string
		langs  []string
		layout func(l ctLayout)
		want   string
	}{
		{name: "not an object", file: `[1]`, want: "is not a JSON object"},
		{name: "text after the object", file: batch(`{}`) + ` x`, want: "text after its JSON object"},
		{name: "unknown key", file: `{"format": 1, "language": "fr", "texts": {}, "units": []}`, want: `Unknown top-level key "units"`},
		{name: "format", file: `{"format": 2, "language": "fr", "texts": {}}`, want: "format must be 1"},
		{name: "language without a column", file: `{"format": 1, "language": "de", "texts": {}}`, want: `language "de" has no column`},
		{name: "missing language", file: `{"format": 1, "texts": {}}`, want: "language must be a language code"},
		{name: "texts not an object", file: batch(`[]`), want: "texts must be an object"},
		{name: "empty texts", file: batch(`{}`), want: "texts has no text"},
		{name: "misnamed dictionary", file: batch(`{"en": {"BACK": "x"}}`), want: "is not a dictionary name"},
		{name: "dictionary with its version", file: batch(`{"sgtext_en_338.zip": {"BACK": "x"}}`), want: "is not a dictionary name"},
		{name: "empty dictionary", file: batch(`{"sgtext_en": {}}`), want: "texts.sgtext_en has no text"},
		{name: "unknown dictionary", file: batch(`{"sgtext_nope": {"A": "x"}}`), want: "F_RESOURCE_MST does not list"},
		{name: "key missing from the dictionary", file: batch(`{"sgtext_en": {"NOPE": "x"}}`), want: "does not have"},
		{name: "row without a value", file: batch(`{"sgtext_en": {"BARE": "x"}}`), want: "has no value on its line"},
		{name: "text that is not a text", file: batch(`{"sgtext_en": {"BACK": 1}}`), want: "must be a text"},
		{name: "empty text", file: batch(`{"sgtext_en": {"BACK": ""}}`), want: "is empty"},
		{name: "blank text", file: batch(`{"sgtext_en": {"BACK": "   "}}`), want: "is empty"},
		{name: "separator", file: batch(`{"sgtext_en": {"BACK": "a^b"}}`), want: "contains ^"},
		{name: "CR", file: batch(`{"sgtext_en": {"BACK": "a\rb"}}`), want: "line break"},
		{name: "LF", file: batch(`{"sgtext_en": {"BACK": "a\nb"}}`), want: "line break"},
		{name: "NUL", file: batch(`{"sgtext_en": {"BACK": "a\u0000b"}}`), want: "NUL"},
		{name: "invalid UTF-8", file: batch(`{"sgtext_en": {"BACK": "a` + "\xff" + `b"}}`), want: "not UTF-8 text"},
		{name: "lone surrogate", file: batch(`{"sgtext_en": {"BACK": "a\ud800b"}}`), want: "not valid UTF-8"},
		{name: "too long", file: batch(`{"sgtext_en": {"BACK": "` + strings.Repeat("a", kMaxClientTextBytes+1) + `"}}`), want: "bytes long"},
		{name: "one %d too many", file: batch(`{"sgtext_en": {"BACK": "Retour %d"}}`), want: "has the placeholders %d, but the English has none"},
		{name: "a missing <br>", file: batch(`{"sgtext_en": {"HELLO": "Bonjour %d amis !"}}`), want: "has the placeholders %d, but the English has %d <br>"},
		{name: "placeholders in another order", file: batch(`{"sgtext_en": {"HELLO": "<br>Bonjour %d amis"}}`), want: "has the placeholders <br> %d"},
		{name: "too big", file: batch(`{"sgtext_en": {"BACK": "` + strings.Repeat("a", MaxClientTextsBytes) + `"}}`), want: "at most 32 MiB"},
		{name: "too many texts", file: batch(`{"sgtext_en": {` + strings.Join(many, ",") + `}}`), want: "at most 200000"},
		{name: "fr not listed", file: ctBatch, langs: []string{"es", "pt"}, want: "BF_LANGUAGES does not offer fr"},
		{name: "no language", file: ctBatch, langs: []string{}, want: "BF_LANGUAGES does not offer fr"},
		{name: "F_RESOURCE_MST published by hand (overlay)", file: ctBatch, layout: func(l ctLayout) {
			writeFile(t, filepath.Join(l.balance, "content", "F_RESOURCE_MST", "manifest.json"), `{}`)
		}, want: "publishes F_RESOURCE_MST by hand"},
		{name: "F_RESOURCE_MST published by hand (content)", file: ctBatch, layout: func(l ctLayout) {
			writeFile(t, filepath.Join(l.assets, "content", "F_RESOURCE_MST", "manifest.json"), `{}`)
		}, want: "publishes F_RESOURCE_MST by hand"},
		{name: "without a version row", file: ctBatch, layout: func(l ctLayout) {
			writeFile(t, filepath.Join(l.mst, "version_info_mst.json"), `{"W": [{"moWQ30GH": "F_UNIT_MST", "d2RFtP8T": "1", "H6k1LIxC": "1"}]}`)
		}, want: "has no F_RESOURCE_MST row"},
		{name: "missing part", file: ctBatch, layout: func(l ctLayout) {
			_ = os.Remove(filepath.Join(l.assets, "mst", "Ver3275_hdt2N6mr_2.dat"))
		}, want: "mst/Ver3275_hdt2N6mr_2.dat is not in the game content"},
		{name: "unreadable part", file: ctBatch, layout: func(l ctLayout) {
			writeFile(t, filepath.Join(l.assets, "mst", "Ver3275_hdt2N6mr_3.dat"), "not Base64")
		}, want: "could not be decoded"},
		{name: "missing dictionary", file: ctBatch, layout: func(l ctLayout) {
			_ = os.Remove(filepath.Join(l.assets, "content", "sgtext", "sgtext_BUFF_DESC_41.zip"))
		}, want: "content/sgtext/sgtext_BUFF_DESC_41.zip is not in the game content"},
		{name: "malformed dictionary", file: ctBatch, layout: func(l ctLayout) {
			writeFile(t, filepath.Join(l.assets, "content", "sgtext", "sgtext_en_338.zip"), string(ctZip(t, "autre.csv", ctEnCSV)))
		}, want: "is not a zip of one file sgtext_en_338.csv"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := ctMakeLayout(t)
			if c.layout != nil {
				c.layout(l)
			}
			langs := c.langs
			if langs == nil {
				langs = []string{"es", "fr"}
			}
			// Dry run, then at startup: same rejection, nothing published.
			v := ValidateClientTexts([]byte(c.file), l.src(langs...))
			if v.Error == "" || !strings.Contains(v.Error, c.want) {
				t.Fatalf("dry run: %q, want %q", v.Error, c.want)
			}
			st := ctBoot(t, l, c.file, langs...)
			if !st.Present || st.Applied || st.Error != v.Error {
				t.Fatalf("startup: %+v; dry run: %q", st, v.Error)
			}
			if ClientTextsServed("fr") || ClientTextsDictionaries() != nil {
				t.Fatal("a rejected file publishes something")
			}
			if _, ok := ClientTextsTable(); ok {
				t.Fatal("a rejected file announces F_RESOURCE_MST")
			}
		})
	}
}

// TestClientTextsKeys (extension X13) checks that BF_CLIENT_MST_KEYS accepts F_RESOURCE_MST;
// the replaced key is used to read and re-encrypt the table.
func TestClientTextsKeys(t *testing.T) {
	keys, err := ParseClientTableKeys("F_RESOURCE_MST=n3wK3y")
	if err != nil || keys["F_RESOURCE_MST"] != "n3wK3y" {
		t.Fatalf("%v %v", keys, err)
	}
	l := ctMakeLayout(t)
	SetClientTableKeys(keys)
	t.Cleanup(func() { SetClientTableKeys(nil) })
	if v := ValidateClientTexts([]byte(ctBatch), l.src("fr")); !strings.Contains(v.Error, "could not be decoded") {
		t.Fatalf("table encrypted with the old key: %q", v.Error)
	}
	for i, rows := range l.parts {
		writeFile(t, filepath.Join(l.assets, "mst", "Ver3275_hdt2N6mr_"+strconv.Itoa(i+1)+".dat"), string(EncodeClientPart(rows, "n3wK3y")))
	}
	st := ctBoot(t, l, ctBatch, "fr")
	if !st.Applied {
		t.Fatalf("with the new key: %+v", st)
	}
	data, _, _ := ClientTextsPart(st.Resource.PartName(2))
	if _, err := DecodeClientPart(data, "n3wK3y"); err != nil {
		t.Fatalf("published part: %v", err)
	}
	if _, err := DecodeClientPart(data, "z5dp9GX8"); err == nil {
		t.Fatal("published part readable with the old key")
	}
}

// TestClientTextsColumn checks the seventh value, line by line (withColumn).
func TestClientTextsColumn(t *testing.T) {
	for _, c := range []struct {
		vals []string
		want string
	}{
		{[]string{"en"}, "en^en^en^en^en^en^FR"},
		{[]string{"en", "th"}, "en^th^en^th^en^th^FR"},
		{[]string{"en", "th", "id"}, "en^th^id^en^th^id^FR"},
		{[]string{"en", "th", "id", "vi", "es", "pt"}, "en^th^id^vi^es^pt^FR"},
		{[]string{"en", "th", "id", "vi", "es", "pt", "x"}, "en^th^id^vi^es^pt^FR^x"},
		{[]string{"", "", "", "", "", ""}, "^^^^^^FR"},
	} {
		if got := strings.Join(withColumn(c.vals, 6, "FR"), "^"); got != c.want {
			t.Errorf("%q: %q, want %q", c.vals, got, c.want)
		}
	}
	for _, c := range []struct {
		text string
		want string
	}{
		{"50 % de l'ATT, 1,5x", "none"},
		{"%d PV %s<br><color=#ff0000>{0}</color>\\n%%", "%d %s <br> <color=#ff0000> {0} </color> \\n %%"},
		{"%1$s et %2$d, %5.2f %lld %@", "%1$s %2$d %5.2f %lld %@"},
		{"100%de", "%d"},
	} {
		if got := tokensText(clientTextTokens(c.text)); got != c.want {
			t.Errorf("placeholders of %q: %q, want %q", c.text, got, c.want)
		}
	}
}
