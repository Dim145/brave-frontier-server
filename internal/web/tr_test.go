package web

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"bfserver/internal/i18n"
)

// Test domains: "t" and "t2" are the namespaces of test pages, "u" a domain package.
var (
	tdT = i18n.Domain("t")
	tdU = i18n.Domain("u")
)

func init() {
	i18n.MustRegisterJSON("fr", "t", []byte(`{
		"Web test: Delete %s?": "Web test : supprimer %s ?",
		"Web test: the unit": "Web test : l'unité",
		"Web test: %s and %s": "Web test : %[2]s puis %[1]s",
		"Web test: 1 file": "Web test : 1 fichier",
		"Web test: %d files": "Web test : %d fichiers",
		"Web test: %d of %s": "Web test : %[2]s compte %[1]d",
		"Web test: %.1f%% done": "Web test : %.1f %% fait"
	}`))
	i18n.MustRegisterJSON("fr", "t2", []byte(`{
		"Show the admin in English": "Web test : anglais (t2)"
	}`))
	i18n.MustRegisterJSON("fr", "u", []byte(`{
		"Web test: the unit": "Web test : l'unité (u)",
		"Web test: hello %s": "Web test : bonjour %s"
	}`))
	i18n.MustRegisterJSON("fr", "admin", []byte(`{
		"Web test: the file %s is published": "Web test : %s, le fichier, est publié",
		"Web test: Players": "Web test : joueurs"
	}`))
}

// trData is the data of the test pages.
type trData struct {
	Text, Markup string
	HTML         template.HTML
	Msg, MsgArg  i18n.Msg
	N            int
	Stored       string
}

func renderTr(t *testing.T, e *Engine, page, lang string, data any) string {
	t.Helper()
	w := httptest.NewRecorder()
	p := &Page{Lang: lang, Title: "Web test: Players", Data: data}
	if err := e.Render(w, httptest.NewRequest(http.MethodGet, "/", nil), 200, page, p); err != nil {
		t.Fatalf("%s %q: %v", page, lang, err)
	}
	return w.Body.String()
}

// TestTemplateLanguage checks the text functions: bound to the language of the template set
// (Render picks it from Page.Lang) and to the domain of the namespace; tr writes a catalog text
// as the template did (apostrophe as is in a text node) and escapes its arguments as {{.X}};
// a string that is not a msgid is plain data.
func TestTemplateLanguage(t *testing.T) {
	e := newEngine(t)
	pages := map[string]string{
		"apos":    `{{tr "Web test: the unit"}}|<a title="{{tr "Web test: the unit"}}">`,
		"args":    `{{tr "Web test: Delete %s?" .Data.Text}}|{{.Data.Text}}`,
		"html":    `{{tr "Web test: Delete %s?" .Data.HTML}}`,
		"data":    `{{tr .Data.Markup}}|{{tr "Web test: not a msgid <b>##x"}}`,
		"msgarg":  `{{tr "Web test: Delete %s?" .Data.Msg}}`,
		"msg":     `{{tr .Data.Msg}}|{{tr .Data.MsgArg}}|{{trs .Data.MsgArg}}`,
		"order":   `{{tr "Web test: %s and %s" "a<" "b"}}`,
		"trs":     `{{trs "Web test: the unit"}}|{{template "c-pill" (dict "kind" "ok" "text" (trs "Web test: the unit"))}}`,
		"trn":     `{{trn 1 "Web test: 1 file" "Web test: %d files" 1}}|{{trn .Data.N "Web test: 1 file" "Web test: %d files" .Data.N}}|{{trn 0 "Web test: 1 file" "Web test: %d files" 0}}`,
		"parts":   `{{range trParts "Web test: %d of %s" 7 "<a>"}}{{if .Value}}[{{.Text}}]{{else}}{{.Text}}{{end}}{{end}}|{{range trParts "Web test: %.1f%% done" 41.25}}{{if .Value}}[{{.Text}}]{{else}}{{.Text}}{{end}}{{end}}|{{range trParts "Web test: the file %s is published" "<a.json>"}}{{if .Value}}<code>{{.Text}}</code>{{else}}{{.Text}}{{end}}{{end}}`,
		"keyed":   `{{range parts lang "Web test: the file %s is published" "b.json"}}{{if .Value}}[{{.Text}}]{{else}}{{.Text}}{{end}}{{end}}|{{num lang 12345}}|{{t lang "home.week.title"}}`,
		"core":    `{{lang}}|{{tr .Title}}|{{tr "Web test: the file %s is published" "x"}}`,
		"decode":  `{{decode .Data.Stored}}|{{decode "Player deleted."}}`,
		"layout":  `{{template "admin-lang" .}}`,
		"unknown": `{{tr "Web test: the unit"}}`,
	}
	fsT := fstest.MapFS{}
	for name, text := range pages {
		fsT[name+".html"] = &fstest.MapFile{Data: []byte(text)}
	}
	if err := e.AddPages("t", fsT, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.AddPages("t2", fstest.MapFS{"layout.html": {Data: []byte(pages["layout"])}, "unknown.html": {Data: []byte(pages["unknown"])}}, ""); err != nil {
		t.Fatal(err)
	}
	data := trData{
		Text:   `<b>&'+"`,
		Markup: `<script>x</script>'`,
		HTML:   template.HTML(`<em>x</em>`),
		Msg:    tdU.N("Web test: the unit"),
		MsgArg: tdU.M("Web test: hello %s", "<x>"),
		N:      3,
		Stored: i18n.Encode(tdU.M("Web test: hello %s", "Bob")),
	}
	esc := `&lt;b&gt;&amp;&#39;&#43;&#34;`
	cases := []struct{ page, lang, want string }{
		{"t/apos", "fr", `Web test : l'unité|<a title="Web test : l&#39;unité">`},
		{"t/apos", "en", `Web test: the unit|<a title="Web test: the unit">`},
		{"t/args", "fr", `Web test : supprimer ` + esc + ` ?|` + esc},
		{"t/args", "en", `Web test: Delete ` + esc + `?|` + esc},
		{"t/html", "fr", `Web test : supprimer <em>x</em> ?`},
		{"t/data", "fr", `&lt;script&gt;x&lt;/script&gt;&#39;|Web test: not a msgid &lt;b&gt;##x`},
		{"t/data", "en", `&lt;script&gt;x&lt;/script&gt;&#39;|Web test: not a msgid &lt;b&gt;##x`},
		{"t/msgarg", "fr", `Web test : supprimer Web test : l'unité (u) ?`},
		{"t/msgarg", "en", `Web test: Delete Web test: the unit?`},
		{"t/msg", "fr", `Web test : l'unité (u)|Web test : bonjour &lt;x&gt;|Web test : bonjour &lt;x&gt;`},
		{"t/order", "fr", `Web test : b puis a&lt;`},
		{"t/order", "en", `Web test: a&lt; and b`},
		{"t/trs", "fr", `Web test : l&#39;unité|<span class="pill pill-ok">Web test : l&#39;unité</span>`},
		{"t/trn", "fr", `Web test : 1 fichier|Web test : 3 fichiers|Web test : 0 fichiers`},
		{"t/trn", "en", `Web test: 1 file|Web test: 3 files|Web test: 0 files`},
		{"t/parts", "fr", `Web test : [&lt;a&gt;] compte [7]|Web test : [41.2] % fait|Web test : <code>&lt;a.json&gt;</code>, le fichier, est publié`},
		{"t/parts", "en", `Web test: [7] of [&lt;a&gt;]|Web test: [41.2]% done|Web test: the file <code>&lt;a.json&gt;</code> is published`},
		{"t/keyed", "fr", `Web test : [b.json], le fichier, est publié|` + Number("fr", 12345) + "|" + template.HTMLEscapeString(T("fr", "home.week.title"))},
		{"t/keyed", "en", `Web test: the file [b.json] is published|12,345|` + template.HTMLEscapeString(T("en", "home.week.title"))},
		{"t/core", "fr", `fr|Web test : joueurs|Web test : x, le fichier, est publié`},
		{"t/core", "en", `en|Web test: Players|Web test: the file x is published`},
		{"t/core", "", `en|Web test: Players|Web test: the file x is published`},
		{"t/core", "de", `en|Web test: Players|Web test: the file x is published`},
		{"t/decode", "fr", `Web test : bonjour Bob|Player deleted.`},
		{"t/decode", "en", `Web test: hello Bob|Player deleted.`},
		// The layouts run with the functions of the module's set: t2 has its own text.
		{"t/layout", "fr", `title="Afficher l&#39;administration en anglais"`},
		{"t2/layout", "fr", `title="Web test : anglais (t2)"`},
		// t2 does not see the catalog of t: the msgid is data there.
		{"t2/unknown", "fr", `Web test: the unit`},
	}
	for _, c := range cases {
		got := renderTr(t, e, c.page, c.lang, data)
		if strings.HasSuffix(c.page, "layout") {
			if !strings.Contains(got, c.want) {
				t.Errorf("%s %q:\n got %s\nwant it to contain %s", c.page, c.lang, got, c.want)
			}
			continue
		}
		if got != c.want {
			t.Errorf("%s %q:\n got %s\nwant %s", c.page, c.lang, got, c.want)
		}
	}
	if p := (&Page{Lang: "fr"}); p.Tr("Web test: Players") != "Web test : joueurs" {
		t.Fatal("Page.Tr")
	}
}

// TestTrErrors checks that tr refuses what is neither a msgid nor an i18n.Msg, and arguments
// added to an i18n.Msg.
func TestTrErrors(t *testing.T) {
	fm := trFuncs("fr", tdT)
	tr := fm["tr"].(func(any, ...any) (any, error))
	if _, err := tr(42); err == nil {
		t.Fatal("tr of an int accepted")
	}
	if _, err := tr(tdU.N("Web test: the unit"), "x"); err == nil {
		t.Fatal("arguments after an i18n.Msg accepted")
	}
	if v, err := tr((*i18n.Msg)(nil)); err != nil || v != "" {
		t.Fatalf("nil *Msg: %v %v", v, err)
	}
	if v, err := tr(tdU.Errorf("Web test: hello %s", "<x>")); err != nil || v != template.HTML("Web test : bonjour &lt;x&gt;") {
		t.Fatalf("*Error: %v %v", v, err)
	}
	trn := fm["trn"].(func(any, string, string, ...any) (any, error))
	if _, err := trn("3", "Web test: 1 file", "Web test: %d files", 3); err == nil {
		t.Fatal("trn with a text count accepted")
	}
}

// TestPlainDates checks PlainDateTime and PlainDate: the layouts of each language, no zone.
func TestPlainDates(t *testing.T) {
	at := time.Date(2026, 11, 9, 9, 5, 0, 0, InZone(0).Location())
	if got := PlainDateTime("fr", at); got != "09/11/2026 09:05" {
		t.Errorf("fr: %q", got)
	}
	if got := PlainDateTime("en", at.Unix()); got != "9 Nov 2026, 09:05" {
		t.Errorf("en: %q", got)
	}
	if got := PlainDate("fr", at); got != "09/11/2026" {
		t.Errorf("date fr: %q", got)
	}
	if got := PlainDate("en", at); got != "9 Nov 2026" {
		t.Errorf("date en: %q", got)
	}
	if PlainDateTime("fr", int64(0)) != "—" || PlainDate("en", time.Time{}) != "—" {
		t.Error("zero date")
	}
}
