package webpublic

// Formatting of the site's values, in the page language: dates in the server time zone,
// followed by its abbreviation (the page script adds the visitor's local time next to the
// <time data-local>), countdowns, percentages, rarities, elements. The HTML fragments rendered
// here only insert escaped values.

import (
	"html/template"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/web"
)

var (
	monthsEN      = [...]string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}
	monthsShortEN = [...]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
	monthsFR      = [...]string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"}
	monthsShortFR = [...]string{"janv.", "févr.", "mars", "avr.", "mai", "juin", "juil.", "août", "sept.", "oct.", "nov.", "déc."}
)

// nbsp is a narrow no-break space, before "%" in French.
const nbsp = " "

// dot separates two facts on a displayed line ("Ends in 2d · Mon 22"): the space before it does
// not break, so that a wrapped line never starts with the dot.
const dot = "\u00a0· "

// place returns where a mission is, in the page language ("Mistral · Adventurer's Prairie"),
// with the dot of the catalog's name (or of its translation) kept on the area's line.
func (c *pageCtx) place(mission int32, name string) string {
	return strings.ReplaceAll(c.names().Place(mission, name), " · ", dot)
}

func esc(s string) string { return template.HTMLEscapeString(s) }

func (c *pageCtx) fr() bool { return c.lang == "fr" }

// t returns a text of the i18n catalog in the page language.
func (c *pageCtx) t(key string, args ...any) string { return web.T(c.lang, key, args...) }

// num returns an integer with its thousands separators.
func (c *pageCtx) num(v any) string { return web.Number(c.lang, v) }

// count returns "1 unit" or "12 units": the singular key, otherwise the plural one.
func (c *pageCtx) count(n int, one, many string) string {
	if n == 1 {
		return c.t(one)
	}
	return c.t(many, c.num(n))
}

// mark is the marker of a value in a catalog text, while it is escaped (a character that
// HTML escaping leaves as is).
const mark = "\x01"

// rich returns a catalog text in which each value is in bold (<strong>), the rest escaped.
func (c *pageCtx) rich(key string, args ...string) template.HTML {
	marks := make([]any, len(args))
	for i := range args {
		marks[i] = mark + strconv.Itoa(i) + mark
	}
	out := esc(c.t(key, marks...))
	for i, a := range args {
		out = strings.ReplaceAll(out, mark+strconv.Itoa(i)+mark, "<strong>"+esc(a)+"</strong>")
	}
	return template.HTML(out)
}

// monthShort and monthLong return the month in the page language.
func (c *pageCtx) monthShort(m time.Month) string {
	if c.fr() {
		return monthsShortFR[m-1]
	}
	return monthsShortEN[m-1]
}

func (c *pageCtx) monthLong(m time.Month) string {
	if c.fr() {
		return monthsFR[m-1]
	}
	return monthsEN[m-1]
}

// weekday returns the abbreviated day of the week (Monday = 0).
func (c *pageCtx) weekday(t time.Time) string {
	return c.t("day." + strconv.Itoa((int(t.Weekday())+6)%7))
}

// shortDay returns "Mon 16 Nov", "lun. 16 nov." (server time zone); the year follows when it
// is not the current one.
func (c *pageCtx) shortDay(unix int64) string {
	t := web.InZone(unix)
	s := c.weekday(t) + " " + strconv.Itoa(t.Day()) + " " + c.monthShort(t.Month())
	if t.Year() != web.InZone(c.now.Unix()).Year() {
		s += " " + strconv.Itoa(t.Year())
	}
	return s
}

// whenText returns "Mon 16 Nov, 00:00 CET" (server time zone and its abbreviation at that
// instant).
func (c *pageCtx) whenText(unix int64) string {
	return c.shortDay(unix) + ", " + web.ZoneText(unix, "15:04")
}

// when returns the server date and time in a <time> (datetime in UTC); the script adds the
// local time.
func (c *pageCtx) when(unix int64) template.HTML {
	if unix <= 0 {
		return "—"
	}
	return web.LocalTime(unix, c.whenText(unix))
}

// day returns the day alone (server time zone), in a <time> (datetime in UTC).
func (c *pageCtx) day(unix int64) template.HTML {
	if unix <= 0 {
		return "—"
	}
	t := time.Unix(unix, 0).UTC()
	return template.HTML(`<time datetime="` + t.Format(time.RFC3339) + `">` + esc(c.shortDay(unix)) + `</time>`)
}

// weekRange returns "9 – 16 November 2026", "30 November – 7 December 2026"; in French
// "9 au 16 novembre 2026" (days of the server time zone).
func (c *pageCtx) weekRange(starts, ends int64) string {
	a, b := web.InZone(starts), web.InZone(ends)
	sep := " – "
	if c.fr() {
		sep = " au "
	}
	left := strconv.Itoa(a.Day())
	if a.Month() != b.Month() || a.Year() != b.Year() {
		left += " " + c.monthLong(a.Month())
	}
	if a.Year() != b.Year() {
		left += " " + strconv.Itoa(a.Year())
	}
	return left + sep + strconv.Itoa(b.Day()) + " " + c.monthLong(b.Month()) + " " + strconv.Itoa(b.Year())
}

// weekRangeShort returns a game week in a short form that does not break inside a date
// ("7 – 13 Dec 2026", "28 Dec 2026 – 4 Jan 2027"): each date is held by no-break spaces.
func (c *pageCtx) weekRangeShort(starts, ends int64) string {
	a, b := web.InZone(starts), web.InZone(ends)
	const nb = "\u00a0"
	left := strconv.Itoa(a.Day())
	if a.Month() != b.Month() || a.Year() != b.Year() {
		left += nb + c.monthShort(a.Month())
	}
	if a.Year() != b.Year() {
		left += nb + strconv.Itoa(a.Year())
	}
	return left + " – " + strconv.Itoa(b.Day()) + nb + c.monthShort(b.Month()) + nb + strconv.Itoa(b.Year())
}

// span3 returns the remaining time, three units at most ("4d 20h 49m", "4 j 20 h 49 min"), as
// the page script then keeps it up to date.
func span3(lang string, d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int64(d / time.Second)
	days := total / 86400
	hours := (total % 86400) / 3600
	mins := (total % 3600) / 60
	units := [3]string{"d", "h", "m"}
	if lang == "fr" {
		units = [3]string{" j", " h", " min"}
	}
	var parts []string
	if days > 0 {
		parts = append(parts, strconv.FormatInt(days, 10)+units[0])
	}
	if days > 0 || hours > 0 {
		parts = append(parts, strconv.FormatInt(hours, 10)+units[1])
	}
	parts = append(parts, strconv.FormatInt(mins, 10)+units[2])
	return strings.Join(parts, " ")
}

// countdown returns the time remaining until unix, kept up to date by the script.
func (c *pageCtx) countdown(unix int64) template.HTML {
	if unix <= 0 {
		return "—"
	}
	iso := time.Unix(unix, 0).UTC().Format(time.RFC3339)
	return template.HTML(`<time class="countdown" datetime="` + iso + `" data-countdown="` + iso + `">` +
		esc(span3(c.lang, time.Unix(unix, 0).Sub(c.now))) + `</time>`)
}

// percent returns a percentage with prec decimals (more for a value that would be written as
// zero): "44.4%", "44,4 %".
func percent(lang string, v float64, prec int) string {
	s := strconv.FormatFloat(v, 'f', prec, 64)
	for p := prec + 1; v > 0 && p <= 6 && strings.Trim(s, "0.") == ""; p++ {
		s = strconv.FormatFloat(v, 'f', p, 64)
	}
	if lang == "fr" {
		return strings.Replace(s, ".", ",", 1) + nbsp + "%"
	}
	return s + "%"
}

// pct2 returns the chance of a unit (two decimals).
func (c *pageCtx) pct2(v float64) string { return percent(c.lang, v, 2) }

// rarityClass returns the tint of a rarity (text, light of a door, border of a card).
func rarityClass(r int32) string {
	switch {
	case r >= 8:
		return "omni"
	case r == 7:
		return "7"
	case r == 6:
		return "6"
	case r >= 4:
		return "gold"
	}
	return "silver"
}

// shareClass returns the tint of a share of the segmented gauge: each rarity has its own, two
// neighbours are never confused.
func shareClass(r int32) string {
	switch {
	case r >= 8:
		return "omni"
	case r == 7:
		return "7"
	case r == 6:
		return "6"
	case r == 5:
		return "gold"
	case r == 4:
		return "gold2"
	case r == 3:
		return "silver"
	}
	return "silver2"
}

// within returns a one-value catalog text, escaped, where the value is a safe HTML fragment (a
// date in its <time>).
func (c *pageCtx) within(key string, value template.HTML) template.HTML {
	return template.HTML(strings.Replace(esc(c.t(key, mark)), mark, string(value), 1))
}

// rarity returns the rarity as text: "7★" (read "7 stars"), "Omni" for rank 8, "?" for a unit
// missing from unit_mst.
func (c *pageCtx) rarity(r int32) template.HTML {
	switch {
	case r >= 8:
		return `<span class="rarity rarity-omni">Omni</span>`
	case r <= 0:
		return template.HTML(`<span class="rarity rarity-silver"><span aria-hidden="true">?</span><span class="visually-hidden">` +
			esc(c.t("gate.unknown")) + `</span></span>`)
	}
	return template.HTML(`<span class="rarity rarity-`+rarityClass(r)+`">`) + c.starsText(r) + `</span>`
}

// starsText returns "7★" for the eye and "7 stars" for assistive technology, without colour.
func (c *pageCtx) starsText(r int32) template.HTML {
	n := strconv.Itoa(int(r))
	return template.HTML(`<span aria-hidden="true">` + n + `★</span><span class="sr-inline">` + esc(c.t("rarity.stars", n)) + `</span>`)
}

// starsRow returns the row of stars of a unit page (seven iridescent stars for an Omni).
func (c *pageCtx) starsRow(r int32) template.HTML { return c.starsRowOf(r, false) }

// starsRowOf returns the row of stars; each: every star in its own element, so that the game's
// star image can stand in for each glyph (the unit hero, html.art-star).
func (c *pageCtx) starsRowOf(r int32, each bool) template.HTML {
	if r <= 0 {
		return ""
	}
	n, label := int(r), c.t("rarity.stars", strconv.Itoa(int(r)))
	if r >= 8 {
		n, label = 7, "Omni, "+c.t("rarity.stars", "7")
	}
	star := "★"
	if each {
		star = "<i>★</i>"
	}
	return template.HTML(`<span class="stars-row stars-row-` + rarityClass(r) + `" role="img" aria-label="` + esc(label) + `">` +
		strings.Repeat(star, n) + `</span>`)
}

// elements are the six elements of the game, in the order of its screens.
var elements = []string{"fire", "water", "earth", "thunder", "light", "dark"}

func validElement(el string) bool {
	for _, e := range elements {
		if e == el {
			return true
		}
	}
	return false
}

// elLabel returns the mark of an element followed by its name (never the colour alone).
func (c *pageCtx) elLabel(el string) template.HTML {
	if !validElement(el) {
		return ""
	}
	return template.HTML(`<span class="el-label"><span class="el-mark el-` + el + `" aria-hidden="true"></span>` +
		esc(c.t("el."+el)) + `</span>`)
}

// elClass returns the tint class of an element ("none" without an element).
func elClass(el string) string {
	if validElement(el) {
		return el
	}
	return "none"
}

// plainText returns the text of a safe HTML fragment (tags removed, entities rendered), for a
// summary.
func plainText(h template.HTML) string {
	var b strings.Builder
	in := false
	for _, r := range string(h) {
		switch {
		case r == '<':
			in = true
			b.WriteByte(' ')
		case r == '>':
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	s := b.String()
	for _, e := range [][2]string{{"&lt;", "<"}, {"&gt;", ">"}, {"&#34;", `"`}, {"&quot;", `"`}, {"&#39;", "'"}, {"&amp;", "&"}} {
		s = strings.ReplaceAll(s, e[0], e[1])
	}
	return strings.Join(strings.Fields(s), " ")
}

// excerpt returns the start of a text, cut at a word, n characters at most.
func excerpt(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := n
	for i := n; i > n-30 && i > 0; i-- {
		if r[i] == ' ' {
			cut = i
			break
		}
	}
	return strings.TrimRight(string(r[:cut]), " ,;:.") + "…"
}
