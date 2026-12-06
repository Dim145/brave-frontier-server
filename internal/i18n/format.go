package i18n

// Arguments formatted in the language of the reader. A package without a request language
// (a domain package, a text stored with Encode) passes a number or a date to a message as one
// of these types; the message formats it when it is put in a language (Msg.In, Domain.T,
// Decode), as web.Number, web.Percent, web.PlainDateTime and web.PlainDate do (they delegate
// here). In a msgid, such an argument takes the verb %s: it is a text once formatted.
//
//	tr.M("%s units sold", i18n.Num(12500))        // "12,500 units sold", "12 500 unités vendues"
//	tr.M("until %s", i18n.DateTime(t))            // "until 9 Nov 2026, 09:00", "jusqu'au 09/11/2026 09:00"
//
// A date keeps the time zone of its time.Time (Encode keeps its offset at that instant): give
// it the zone the reader expects (the server's, gme.GameTime, web.InZone).

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// Value is an argument that has a text in each language: Msg, *Error, Num, Pct, Date,
// DateTime, DayMonth. Domain.T puts each one in the language of the text.
type Value interface {
	In(lang string) string
}

// narrowNBSP is the narrow no-break space of French numbers ("12 500", "41,2 %").
const narrowNBSP = " "

// Num is an integer written with the thousands separator of the language: "12,500" in
// English, "12 500" (narrow no-break space) in French; a negative number takes a minus sign
// ("−3").
type Num int64

// In returns the number in lang.
func (n Num) In(lang string) string {
	sep := ","
	if lang == "fr" {
		sep = narrowNBSP
	}
	v := int64(n)
	neg := v < 0
	s := strconv.FormatInt(v, 10)
	if neg {
		s = s[1:]
	}
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteString(sep)
		}
		b.WriteRune(c)
	}
	if neg {
		return "−" + b.String()
	}
	return b.String()
}

// String returns the number in English.
func (n Num) String() string { return n.In(Source) }

// Pct is a percentage (41.2 for 41.2 %), with one decimal, two below 1 %: "41.2%" in English,
// "41,2 %" in French.
type Pct float64

// In returns the percentage in lang.
func (p Pct) In(lang string) string {
	v := float64(p)
	prec := 1
	if v != 0 && math.Abs(v) < 1 {
		prec = 2
	}
	s := strconv.FormatFloat(v, 'f', prec, 64)
	if lang == "fr" {
		return strings.Replace(s, ".", ",", 1) + narrowNBSP + "%"
	}
	return s + "%"
}

// String returns the percentage in English.
func (p Pct) String() string { return p.In(Source) }

// DateTime is a date and time in a sentence, in the time zone of its time.Time, without the
// zone: "9 Nov 2026, 09:00" in English, "09/11/2026 09:00" in French; a dash for a zero time.
type DateTime time.Time

// In returns the date and time in lang.
func (d DateTime) In(lang string) string {
	return timeIn(time.Time(d), lang, "2 Jan 2006, 15:04", "02/01/2006 15:04")
}

// String returns the date and time in English.
func (d DateTime) String() string { return d.In(Source) }

// Date is a day in a sentence: "9 Nov 2026" in English, "09/11/2026" in French; a dash for a
// zero time.
type Date time.Time

// In returns the day in lang.
func (d Date) In(lang string) string { return timeIn(time.Time(d), lang, "2 Jan 2006", "02/01/2006") }

// String returns the day in English.
func (d Date) String() string { return d.In(Source) }

// DayMonth is a day of the year without the year: "23 Nov" in English, "23/11" in French; a
// dash for a zero time.
type DayMonth time.Time

// In returns the day and month in lang.
func (d DayMonth) In(lang string) string { return timeIn(time.Time(d), lang, "2 Jan", "02/01") }

// String returns the day and month in English.
func (d DayMonth) String() string { return d.In(Source) }

func timeIn(t time.Time, lang, en, fr string) string {
	if t.IsZero() {
		return "—"
	}
	if lang == "fr" {
		return t.Format(fr)
	}
	return t.Format(en)
}

// ---- Stored form (Encode, Decode) -------------------------------------------------------------

// storedTime is the stored form of a Date, a DateTime or a DayMonth: the instant and the offset
// of its zone at that instant, which is all its layouts need.
type storedTime struct {
	Kind   string `json:"k"`
	Unix   int64  `json:"u"`
	Offset int    `json:"o,omitempty"`
}

const (
	kindDate     = "date"
	kindDateTime = "datetime"
	kindDayMonth = "daymonth"
)

func encodeTime(kind string, t time.Time) storedArg {
	if t.IsZero() {
		return storedArg{T: &storedTime{Kind: kind}}
	}
	_, off := t.Zone()
	return storedArg{T: &storedTime{Kind: kind, Unix: t.Unix(), Offset: off}}
}

func (s *storedTime) value() any {
	var t time.Time
	if s.Unix != 0 || s.Offset != 0 {
		t = time.Unix(s.Unix, 0).In(time.FixedZone("", s.Offset))
	}
	switch s.Kind {
	case kindDate:
		return Date(t)
	case kindDayMonth:
		return DayMonth(t)
	}
	return DateTime(t)
}
