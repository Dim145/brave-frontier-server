package overlayui

// The expert editor announces 16 MiB (batch 128, review 5-11): its form was sent as
// application/x-www-form-urlencoded, where the browser sends the text in CRLF and encodes
// quotes, colons, commas and braces (×1.58 on client_units.json): 413 from about 10.7 MiB.
// In multipart/form-data, the text is sent as is.

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"bfserver/internal/overlay"
)

func TestEditorSendsMultipart(t *testing.T) {
	e := newEnv(t, false, map[string]string{"server/tuning.json": `{"fusion_sp_chance_pct": 30}`})
	b := e.owner()
	from := "/overlay/edit/server/tuning.json"
	page := b.get(from)
	if !strings.Contains(page.body, `action="/overlay/edit" enctype="multipart/form-data"`) {
		t.Fatal("the editor form is not sent as multipart/form-data: its urlencoded body exceeds the limit well before 16 MiB")
	}
	// 12 MiB of JSON in CRLF, as a textarea sends them.
	line := `  "abcdefghijklmnopqrstuvwxyz:{},",` + "\r\n"
	content := "[\r\n" + strings.Repeat(line, (12<<20)/len(line)) + "  \"z\"\r\n]\r\n"
	fields := map[string]string{"op": "check", "path": "server/tuning.json", "base": baseRe.FindStringSubmatch(page.body)[1],
		"content": content}
	if n := len(url.Values{"content": {content}}.Encode()); n <= overlay.MaxImport+1<<20 {
		t.Fatalf("setup: the same urlencoded text (%d bytes) should exceed 17 MiB", n)
	}
	r := b.upload(from, "/overlay/edit", "", nil, fields)
	if r.code == http.StatusRequestEntityTooLarge || r.code >= 500 {
		t.Fatalf("12 MiB of JSON sent as multipart: %d", r.code)
	}
	// Over 16 MiB: refused for this file, whatever server/client_texts.json may weigh.
	fields["content"] = "{" + strings.Repeat(" ", overlay.MaxImport) + "}"
	if r := b.upload(from, "/overlay/edit", "", nil, fields); r.code != http.StatusRequestEntityTooLarge ||
		!strings.Contains(r.body, "The content exceeds 16 MiB") {
		t.Fatalf("over 16 MiB: %d", r.code)
	}
}
