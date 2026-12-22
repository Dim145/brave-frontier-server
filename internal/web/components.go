package web

// Data of the admin components that take a list (templates c-wizard, c-checklist, c-todo,
// c-timeline of components/base.html); the others take a dict. Texts are already in the
// reader's language (c.T). Shown with their arguments in /styleguide.

import (
	"fmt"
)

// States of a content (c-state).
const (
	StateDraft     = "draft"
	StateScheduled = "scheduled"
	StateLive      = "live"
	StateEnding    = "ending"
	StateEnded     = "ended"
	StateFix       = "fix"
)

// When players will see a change (c-effect, c-effect-mini, c-savebar).
const (
	EffectNow     = "now"     // at once
	EffectLogin   = "login"   // at their next login
	EffectLaunch  = "launch"  // at the next launch of the game
	EffectRestart = "restart" // after a restart of the server
)

// Severities of a "To do" row (c-todo).
const (
	SeverityUrgent = "urgent"
	SeveritySoon   = "soon"
	SeverityInfo   = "info"
)

// Step is a step of a wizard. Href "": not reachable yet.
type Step struct {
	Name, Note, Href string
	Done, Current    bool
}

// Check is a line of a checklist, ticked by the server. Href: where a missing point is settled.
type Check struct {
	Label, Note, Href string
	OK                bool
}

// Todo is a row of the "To do" list: what, why, by when, and one action.
type Todo struct {
	Severity     string // SeverityUrgent…
	Icon         string
	What, Why    string
	When         string // "before Monday 00:00"; "": no date
	Href, Action string // the page that settles it, and the verb ("Choose the image")
}

// Timeline is a few weeks side by side, one row per kind of content.
type Timeline struct {
	Caption string
	Weeks   []TimelineWeek
	Rows    []TimelineRow
}

// TimelineWeek is a column.
type TimelineWeek struct {
	Label, Note string // "21 Dec", "this week"
	Now         bool
}

// TimelineRow is a line: Cells holds one list per week; an empty one shows "nothing planned".
type TimelineRow struct {
	Label string
	Cells [][]TimelineItem
}

// TimelineItem is a content in a week. Gap: something is missing there (coral, with its mark).
type TimelineItem struct {
	Text, Note, Href string
	Src              string // picture under /content/, only if present
	Gap              bool
}

// checksDone counts the ticked lines of a checklist.
func checksDone(cs []Check) int {
	n := 0
	for _, c := range cs {
		if c.OK {
			n++
		}
	}
	return n
}

// notch is a notch of the scale "when players will see it".
type notch struct {
	Key string
	On  bool
}

// notches returns the four notches, key marked; an unknown key is an error, seen by the tests.
func notches(key string) ([]notch, error) {
	out := []notch{{Key: EffectNow}, {Key: EffectLogin}, {Key: EffectLaunch}, {Key: EffectRestart}}
	for i := range out {
		if out[i].Key == key {
			out[i].On = true
			return out, nil
		}
	}
	return nil, fmt.Errorf("unknown effect %q", key)
}
