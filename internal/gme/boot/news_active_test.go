package boot

// Active content in news (batch 128, review 5-01): the dry-run validation rejects what the
// data: page of NoticeInfo would execute, and keeps what the News module writes.

import (
	"strings"
	"testing"
)

// newsJSON returns a posts.json with one announcement, with the given css and html (already
// escaped for JSON).
func newsJSON(css, html string) []byte {
	return []byte(`{"page":{"title":"News","css":"` + css + `","empty":"None"},"posts":[` +
		`{"id":1,"title":"A","body":"b","html":"` + html + `","start":"2026-11-01 08:00:00","end":"","priority":0,"published":""}]}`)
}

func TestValidateNewsPostsRejectsActiveContent(t *testing.T) {
	refused := map[string][2]string{
		"closed stylesheet":                     {`body{}</style><script>location='https://x.invalid'</script><style>`, ""},
		"closed stylesheet, upper case":         {`body{}</STYLE ><p>`, ""},
		"script":                                {"", `<article><script>document.title='x'</script></article>`},
		"script in upper case":                  {"", `<SCRIPT src=//x.invalid/a.js></SCRIPT>`},
		"meta refresh":                          {"", `<meta http-equiv=refresh content='0;url=https://x.invalid'>`},
		"base":                                  {"", `<base href='https://x.invalid/'>`},
		"iframe":                                {"", `<iframe src='https://x.invalid'></iframe>`},
		"object":                                {"", `<object data='x.swf'></object>`},
		"embed":                                 {"", `<embed src='x.swf'>`},
		"form":                                  {"", `<form action='https://x.invalid'><input name=p></form>`},
		"link":                                  {"", `<link rel=stylesheet href='https://x.invalid/a.css'>`},
		"svg":                                   {"", `<svg><style><img src=x onerror=alert(1)></style></svg>`},
		"on attribute":                          {"", `<img src=x onerror=alert(1)>`},
		"on attribute, upper case":              {"", `<p/ONMOUSEOVER='alert(1)'>x</p>`},
		"on attribute without value":            {"", `<details open ontoggle>x</details>`},
		"lien javascript":                       {"", `<a href='javascript:alert(1)'>x</a>`},
		"javascript link, entities":             {"", `<a href='&#106;ava&#x09;script&colon;alert(1)'>x</a>`},
		"javascript link, white space":          {"", `<a href=' JaVaScRiPt:alert(1)'>x</a>`},
		"lien vbscript":                         {"", `<a href=vbscript:msgbox>x</a>`},
		"unfinished tag":                        {"", `<p>x</p><img src=x `},
		"chevron final":                         {"", `<p>x</p><`},
		"start of a tag":                        {"", `<p>x</p><scr`},
		"open comment":                          {"", `<p>x</p><!-- a`},
		"open stylesheet":                       {"", `<style>p{color:red}`},
		"open quote":                            {"", `<a title='x>y`},
		"comment closed early":                  {"", `<!--><img src=x onerror=alert(1)>-->`},
		"end of stylesheet inside an attribute": {"", `<style><a title='</style><img src=x onerror=alert(1)>'></style>`},
	}
	for name, c := range refused {
		v := ValidateNewsPosts(newsJSON(c[0], c[1]))
		if !strings.HasPrefix(v.Error, "unsafe: ") {
			t.Errorf("%s: accepted (%+v)", name, v)
		}
	}
}

func TestValidateNewsPostsKeepsOrdinaryHTML(t *testing.T) {
	kept := map[string][2]string{
		"empty":                {"", ""},
		"stylesheet":           {`body{background:#0b1020;color:#eee} a{color:#7cf} .date{opacity:.7}`, ""},
		"ArticleHTML":          {"", `<article><h2>Maintenance</h2><p class=\"date\">2026-11-01</p><p>The <strong>server</strong> online = yes; <a href=\"https://example.com/?q=javascript:x\" rel=\"noopener noreferrer\">link</a></p><ul><li>a &lt;script&gt;</li></ul></article>`},
		"handmade":             {"", `<div class='box' style='color:red'><img src='https://example.com/a.png' alt='a > b'><br><a href='/bf/web/contact'>Contact</a> a < b</div><!-- note --><style>.box{margin:0}</style><textarea>&lt;/textarea</textarea>`},
		"comment":              {"", `<p>x</p><!---->`},
		"tag inside a comment": {"", `<!-- <script>x</script> -->`},
	}
	for name, c := range kept {
		if v := ValidateNewsPosts(newsJSON(c[0], c[1])); v.Error != "" || v.Kept != 1 {
			t.Errorf("%s: rejected (%+v)", name, v)
		}
	}
}
