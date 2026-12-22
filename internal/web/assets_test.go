package web

import (
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func TestStripCSSComments(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"own line", "a{}\n/* note */\nb{}\n", "a{}\nb{}\n"},
		{"between blank lines", "a{}\n\n/* section */\n\nb{}\n", "a{}\n\nb{}\n"},
		{"starting the sheet, blank after", "/* head */\n\na{}\n", "a{}\n"},
		{"indented, several lines", "a{\n  /* one\n     two */\n  color:red;\n}\n", "a{\n  color:red;\n}\n"},
		{"after a declaration", "a{color:red;   /* why */\n}\n", "a{color:red;\n}\n"},
		{"inside a line", "a{color:/* x */red}", "a{color:red}"},
		{"between two name tokens", "a{margin:1px/**/2px}", "a{margin:1px 2px}"},
		{"before punctuation", "a/**/.b{}", "a.b{}"},
		{"double-quoted string", `a::after{content:"/* kept */"}`, `a::after{content:"/* kept */"}`},
		{"single-quoted string", `a::after{content:'/* kept */'}`, `a::after{content:'/* kept */'}`},
		{"escaped quote", `a::after{content:"\"/* kept */"}/* gone */`, `a::after{content:"\"/* kept */"}`},
		{"unquoted url", "a{background:url(x/*y*/z.png)}", "a{background:url(x/*y*/z.png)}"},
		{"quoted url", `a{background:url( "x/*y*/z.png" )}`, `a{background:url( "x/*y*/z.png" )}`},
		{"url-like name", "a{--myurl(x)/* c */:1}", "a{--myurl(x):1}"},
		{"licence notice kept", "/*! Licence: MIT */\na{}\n", "/*! Licence: MIT */\na{}\n"},
		{"first line", "/* head */\na{}", "a{}"},
		{"last line, no newline", "a{}\n/* tail */", "a{}\n"},
		{"slash alone", "a{grid-area:1/2/3/4}", "a{grid-area:1/2/3/4}"},
	} {
		got, err := stripCSSComments([]byte(c.in))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if string(got) != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	// An unterminated comment would make the browser drop the rest of the sheet: refused, with
	// its line, rather than removed in silence.
	_, err := stripCSSComments([]byte("a{}\nb{}\n/* open\nc{}\n"))
	if err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Errorf("unterminated comment: error %v, want one naming line 3", err)
	}
	// ... and the bundle that holds it is not built.
	fsys := fstest.MapFS{}
	for _, parts := range cssBundles {
		for _, p := range parts {
			fsys[p] = &fstest.MapFile{Data: []byte("a{}\n")}
		}
	}
	fsys["css/public.css"] = &fstest.MapFile{Data: []byte("a{}\n/* open\n")}
	if _, err := buildAssets(fsys, nil, nil, false); err == nil || !strings.Contains(err.Error(), "css/public.css") {
		t.Errorf("bundle with an unterminated comment: error %v, want one naming the sheet", err)
	}
}

// cssOutsideStrings returns the sheet with the content of its strings and unquoted url(…)
// blanked out.
func cssOutsideStrings(css string) string {
	var b strings.Builder
	for i := 0; i < len(css); i++ {
		c := css[i]
		switch {
		case c == '"' || c == '\'':
			b.WriteByte(c)
			for i++; i < len(css) && css[i] != c && css[i] != '\n'; i++ {
				if css[i] == '\\' {
					i++
				}
			}
			b.WriteByte(c)
		case i+5 <= len(css) && strings.EqualFold(css[i:i+4], "url(") && !strings.ContainsAny(css[i+4:i+5], `"'`):
			end := strings.IndexByte(css[i:], ')')
			if end < 0 {
				end = len(css) - i - 1
			}
			b.WriteString("url()")
			i += end
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// The bundles as served carry no comment, in the embedded mode and when the sheets are re-read
// from the disk (BF_WEB_DEV_DIR), which builds them with the same function.
func TestCSSBundlesWithoutComments(t *testing.T) {
	embedded := newEngine(t).Assets()
	disk, err := buildAssets(os.DirFS("static"), nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for mode, a := range map[string]*Assets{"embedded": embedded, "disk": disk} {
		for _, name := range []string{"admin.css", "workshop.css", "public.css", "game.css"} {
			css := string(a.files[a.URL(name)].body)
			if i := strings.Index(cssOutsideStrings(css), "/*"); i >= 0 {
				t.Errorf("%s %s: comment left at byte %d: %.60q", mode, name, i, css[i:])
			}
			if strings.Contains(css, "\n\n\n") {
				t.Errorf("%s %s: blank lines left by the removed comments", mode, name)
			}
		}
	}
}
