package web

// Template functions: texts (t, parts; tr, trs, trn, trParts, lang and decode for the admin,
// tr.go), dates (dt, ago, until), numbers (num), rarity and
// element (stars, element), resources (asset), admin paths (url), icons (icon), restricted
// Markdown (md), small utilities (dict, list, add, sub…).
//
// The dates shown are in the server time zone (TZ, gme.LocalZone), followed by the
// abbreviation of that zone at that instant ("CET", "CEST", "UTC"); machine attributes
// (<time datetime>, RFC 3339) stay in UTC.

import (
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/gme"
	"bfserver/internal/i18n"
)

// funcs returns the functions of a template set; url adds prefix, and the text functions
// (trFuncs: tr, trs, trn, trParts, lang, decode) are bound to lang, the language of the set
// (Render picks the set from Page.Lang), and to the domain d. Each module's pages get the text
// functions of their own domain (buildPages).
func (e *Engine) funcs(a *Assets, prefix, lang string, d i18n.Domain) template.FuncMap {
	fm := template.FuncMap{
		// t and parts take the language and a key of the keyed catalog (i18n/*.json): public
		// site and in-game pages.
		"t":     T,
		"parts": Parts,
		"asset": a.URL,
		// url returns an admin path ("/players", asset "admin.css") as it appears in the page,
		// prefix included when the request is served under it (prefix.go). Never for a link of the
		// public site or of the in-game pages.
		"url":  func(p string) string { return Prefixed(prefix, p) },
		"icon": e.icon,
		"md":   Markdown,
		"dt":   DateTime,
		"date": DateOnly,
		// zone returns the name of the server time zone ("Europe/Paris", "UTC"), next to a date
		// and time input field.
		"zone": gme.ZoneName,
		"iso": func(v any) string {
			if t, ok := toTime(v); ok {
				return t.UTC().Format(time.RFC3339)
			}
			return ""
		},
		"ago":   Ago,
		"until": Until,
		"num":   Number,
		"pct":   Percent,
		"stars": Stars,
		"element": func(lang, el string) template.HTML {
			return Element(lang, el)
		},
		"json": func(v any) string {
			b, err := json.MarshalIndent(v, "", "  ")
			if err != nil {
				return ""
			}
			return string(b)
		},
		"prettyJSON": PrettyJSON,
		"dict": func(kv ...any) (map[string]any, error) {
			if len(kv)%2 != 0 {
				return nil, fmt.Errorf("dict: odd number of arguments")
			}
			m := make(map[string]any, len(kv)/2)
			for i := 0; i < len(kv); i += 2 {
				k, ok := kv[i].(string)
				if !ok {
					return nil, fmt.Errorf("dict: key %v is not a string", kv[i])
				}
				m[k] = kv[i+1]
			}
			return m, nil
		},
		"list":      func(v ...any) []any { return v },
		"add":       func(a, b int) int { return a + b },
		"sub":       func(a, b int) int { return a - b },
		"lower":     strings.ToLower,
		"upper":     strings.ToUpper,
		"hasPrefix": strings.HasPrefix,
		"contains":  strings.Contains,
		"join":      strings.Join,
		"short":     Shorten,
		"active": func(current, href string) bool {
			if href == "/" {
				return current == "/"
			}
			return current == href || strings.HasPrefix(current, href+"/")
		},
		// placeArt and guideArt return the address of a menu group's scenery and of a guide's
		// portrait, "" without the game image (adminart.go).
		"placeArt":   func(place string) string { return e.opts.Art.PlaceURL(place) },
		"guideArt":   func(key, mood string) string { return e.opts.Art.GuideURL(key, mood) },
		"checksDone": checksDone, // c-checklist
		"notches":    notches,    // c-effect
		"artClass":   func() string { return e.opts.Art.Class() },
	}
	for k, v := range trFuncs(lang, d) {
		fm[k] = v
	}
	return fm
}

// toTime reads a date in Unix seconds (int, int32, int64, uint32) or a time.Time, in the
// server time zone; false for zero.
func toTime(v any) (time.Time, bool) {
	var u int64
	switch x := v.(type) {
	case time.Time:
		if x.IsZero() {
			return time.Time{}, false
		}
		return x.In(gme.LocalZone()), true
	case int64:
		u = x
	case int:
		u = int64(x)
	case int32:
		u = int64(x)
	case uint32:
		u = int64(x)
	case uint64:
		u = int64(x)
	default:
		return time.Time{}, false
	}
	if u <= 0 {
		return time.Time{}, false
	}
	return InZone(u), true
}

// InZone returns the Unix instant in the server time zone (TZ, UTC by default).
func InZone(unix int64) time.Time { return time.Unix(unix, 0).In(gme.LocalZone()) }

// ZoneText formats the Unix instant in the server time zone (Go layout), followed by the
// abbreviation of the zone at that instant: "09/11/2026 09:00 CET".
func ZoneText(unix int64, layout string) string {
	abbr, _ := gme.ZoneAbbrev(unix)
	return InZone(unix).Format(layout) + " " + abbr
}

// localAttrs returns the attributes of a <time> to which the page script adds the browser
// time: data-local, and data-offset (offset of the server time zone at that instant, in
// seconds east of UTC) when it is not zero.
func localAttrs(unix int64) string {
	if _, off := gme.ZoneAbbrev(unix); off != 0 {
		return ` data-local data-offset="` + strconv.Itoa(off) + `"`
	}
	return ` data-local`
}

// LocalTime wraps a date text in a <time> (datetime in UTC) that the page script completes
// with the browser time.
func LocalTime(unix int64, text string) template.HTML {
	return template.HTML(`<time datetime="` + time.Unix(unix, 0).UTC().Format(time.RFC3339) + `"` + localAttrs(unix) + `>` +
		template.HTMLEscapeString(text) + `</time>`)
}

// months are the short month names of DateOnly ("Jan"; French "janv." in the catalog).
var months = []i18n.Msg{tr.N("Jan"), tr.N("Feb"), tr.N("Mar"), tr.N("Apr"), tr.N("May"), tr.N("Jun"), tr.N("Jul"),
	tr.N("Aug"), tr.N("Sep"), tr.N("Oct"), tr.N("Nov"), tr.N("Dec")}

// DateTime renders a date in the server time zone, followed by its abbreviation, in a <time>
// (the page script adds the browser time). "09/11/2026 09:00 CET" in French,
// "9 Nov 2026, 09:00 CET" in English; a dash for a zero date.
func DateTime(lang string, v any) template.HTML {
	t, ok := toTime(v)
	if !ok {
		return "—"
	}
	layout := "2 Jan 2006, 15:04"
	if lang == "fr" {
		layout = "02/01/2006 15:04"
	}
	return LocalTime(t.Unix(), ZoneText(t.Unix(), layout))
}

// PlainDateTime returns a date and time in the server time zone, as text without markup nor
// zone, for a date inside a sentence built in Go: "09/11/2026 09:00" in French, "9 Nov 2026,
// 09:00" in English; a dash for a zero date.
func PlainDateTime(lang string, v any) string {
	t, ok := toTime(v)
	if !ok {
		return "—"
	}
	return i18n.DateTime(t).In(lang)
}

// PlainDate returns the day only, in the server time zone, as text: "09/11/2026" in French,
// "9 Nov 2026" in English; a dash for a zero date.
func PlainDate(lang string, v any) string {
	t, ok := toTime(v)
	if !ok {
		return "—"
	}
	return i18n.Date(t).In(lang)
}

// DateOnly returns the day only, in the server time zone ("9 Nov 2026", "9 nov. 2026").
func DateOnly(lang string, v any) string {
	t, ok := toTime(v)
	if !ok {
		return "—"
	}
	return strconv.Itoa(t.Day()) + " " + months[t.Month()-1].In(lang) + " " + strconv.Itoa(t.Year())
}

// spanUnits are the units of span, each a text with its number ("%dd": "3d", French "3 j").
var spanUnits = []struct {
	d    time.Duration
	text string
}{{24 * time.Hour, "%dd"}, {time.Hour, "%dh"}, {time.Minute, "%dm"}, {time.Second, "%ds"}}

// span returns a readable duration, two units at most ("3d 4h", "3 j 4 h").
func span(lang string, d time.Duration) string {
	if d < 0 {
		d = -d
	}
	var parts []string
	for _, u := range spanUnits {
		if d >= u.d || (len(parts) == 0 && u.d == time.Second) {
			n := int64(d / u.d)
			d -= time.Duration(n) * u.d
			parts = append(parts, spanUnit(lang, u.text, n))
			if len(parts) == 2 {
				break
			}
		} else if len(parts) > 0 {
			break
		}
	}
	return strings.Join(parts, " ")
}

// spanUnit returns a number with its unit (the msgids of spanUnits, literal for the
// completeness test of the catalogs).
func spanUnit(lang, text string, n int64) string {
	switch text {
	case "%dd":
		return tr.T(lang, "%dd", n)
	case "%dh":
		return tr.T(lang, "%dh", n)
	case "%dm":
		return tr.T(lang, "%dm", n)
	}
	return tr.T(lang, "%ds", n)
}

// Ago returns "3m ago" or "il y a 3 min"; "just now" under 10 seconds.
func Ago(lang string, v any) string {
	t, ok := toTime(v)
	if !ok {
		return "—"
	}
	d := time.Since(t)
	if d < 10*time.Second {
		return tr.T(lang, "just now")
	}
	return tr.T(lang, "%s ago", span(lang, d))
}

// Until returns "in 2d 4h" or "dans 2 j 4 h".
func Until(lang string, v any) string {
	t, ok := toTime(v)
	if !ok {
		return "—"
	}
	return tr.T(lang, "in %s", span(lang, time.Until(t)))
}

// Number formats an integer with its thousands separators (narrow no-break space in French,
// comma in English): i18n.Num.
func Number(lang string, v any) string {
	var n int64
	switch x := v.(type) {
	case int:
		n = int64(x)
	case int32:
		n = int64(x)
	case int64:
		n = x
	case uint32:
		n = int64(x)
	case uint64:
		if x > math.MaxInt64 {
			return strconv.FormatUint(x, 10)
		}
		n = int64(x)
	default:
		return fmt.Sprint(v)
	}
	return i18n.Num(n).In(lang)
}

// Percent formats a percentage with one or two decimals ("41,2 %", "41.2%"): i18n.Pct.
func Percent(lang string, v float64) string { return i18n.Pct(v).In(lang) }

// Stars renders the rarity as stars, with its text for screen readers.
func Stars(n int) template.HTML {
	if n <= 0 {
		return ""
	}
	class := "stars stars-silver"
	switch {
	case n == 6:
		class = "stars stars-6"
	case n >= 7:
		class = "stars stars-7"
	case n >= 4:
		class = "stars stars-gold"
	}
	// role="img": aria-label is only allowed on an element that has a role (axe,
	// aria-prohibited-attr; found in batch W2).
	return template.HTML(`<span class="` + class + `" role="img" aria-label="` + strconv.Itoa(n) + ` ★"><span aria-hidden="true">` +
		strings.Repeat("★", min(n, 8)) + `</span></span>`)
}

// elements lists the six elements of the game (order of the sprite sheet
// common/attribute_mark.png).
var elements = []struct {
	key  string
	name i18n.Msg
}{
	{"fire", tr.N("Fire")}, {"water", tr.N("Water")}, {"earth", tr.N("Earth")},
	{"thunder", tr.N("Thunder")}, {"light", tr.N("Light")}, {"dark", tr.N("Dark")},
}

// Element renders the badge of an element, mark and name (never the color alone).
func Element(lang, el string) template.HTML {
	for _, e := range elements {
		if e.key == strings.ToLower(el) {
			return template.HTML(`<span class="element element-` + e.key + `"><span class="element-mark" aria-hidden="true"></span>` +
				template.HTMLEscapeString(e.name.In(lang)) + `</span>`)
		}
	}
	return template.HTML(template.HTMLEscapeString(el))
}

// PrettyJSON returns an indented JSON text (as is if it does not parse).
func PrettyJSON(s string) string {
	if s == "" {
		return ""
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return s
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return s
	}
	return string(b)
}

// Shorten cuts the text to n characters, with "…".
func Shorten(n int, s string) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
