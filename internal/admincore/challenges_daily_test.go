package admincore

import "testing"

// The names of the daily challenges carry the client's line breaks ("3 Flawless Victories<br>in
// Arena"): the admin shows them on one line, never with a "<br>" as is.
func TestOneLine(t *testing.T) {
	for in, want := range map[string]string{
		"3 Flawless Victories<br>in Arena":                "3 Flawless Victories in Arena",
		"Win in the Arena 3 times with all your<br>Units": "Win in the Arena 3 times with all your Units",
		"a<BR/>b<br />c":                                     "a b c",
		"Clear 20 Quests.":                                   "Clear 20 Quests.",
		" two  spaces<br> and\na line ":                      "two spaces and a line",
		"<color=255:255:0>kept</color><br>as the client has": "<color=255:255:0>kept</color> as the client has",
	} {
		if got := oneLine(in); got != want {
			t.Errorf("oneLine(%q) = %q, want %q", in, got, want)
		}
	}
}
