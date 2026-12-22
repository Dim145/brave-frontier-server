package webadmin

// The first steps of a new install, at the top of the home page of an owner until they are done
// (internal/diag/setup.go, MCP tool setup_check). Written from the codes and the facts, like the
// queue "To do" (todo.go).

import (
	"context"
	"slices"

	"bfserver/internal/diag"
	"bfserver/internal/i18n"
)

type setupRow struct {
	Done            bool
	What, Why, Note string
	Href, Action    string
}

type setupView struct {
	Rows        []setupRow
	Done, Total int
	Ready       bool
}

// Marks is the progress of the line that folds the steps: one mark each, the done ones first.
func (v setupView) Marks() []bool {
	m := make([]bool, v.Total)
	for i := range min(v.Done, v.Total) {
		m[i] = true
	}
	return m
}

// setupTexts are the texts of a step: when it is done, when it is not, why it matters, and the
// button.
var setupTexts = map[string]struct{ done, todo, why, action i18n.Msg }{
	"setup.password": {tr.N("The first password is no longer in use"), tr.N("Change the first password"),
		tr.N("It was written in the log of the server, where others may read it."), tr.N("Change the password")},
	"setup.owner": {tr.N("An owner has an account in their own name"), tr.N("Create an account in your own name"),
		tr.N("The log then says who did what, and one account can be withdrawn without the others."), tr.N("Create my account")},
	"setup.initial_account": {tr.N("The account of the first startup is disabled"), tr.N("Disable the account of the first startup"),
		tr.N("Everyone knows its name: it is the first one an intruder tries."), tr.N("Open the accounts")},
	"setup.two_factor": {tr.N("Every owner signs in with a second step"), tr.N("Add a second step to the owners' sign-in"),
		tr.N("With a code from the phone, a stolen password is not enough."), tr.N("Turn it on")},
	"setup.tables": {tr.N("The tables of the game are read"), tr.N("Give the server the tables of the game"),
		tr.N("They hold the units, the quests and the texts: without them the game opens on nothing."), tr.N("See the setting")},
	"setup.files": {tr.N("The files of the game are there"), tr.N("Complete the files of the game"),
		tr.N("Phones download the pictures and the sounds from this server: a missing file shows as a blank."), tr.N("See the missing files")},
	"setup.backups": {tr.N("The backups work"), tr.N("Set up the backups"),
		tr.N("Without one, a broken disk loses every player's progress."), tr.N("Open the backups")},
	"setup.address": {tr.N("The address of the server is set"), tr.N("Say at which address the server is reached"),
		tr.N("The game tells each phone where to download its files: a wrong address leaves it loading for ever."), tr.N("See the setting")},
	"setup.push": {tr.N("Notifications reach the phones"), tr.N("Repair the notifications"),
		tr.N("They are switched on, but their relay does not answer: nobody gets them."), tr.N("Open the notifications")},
}

// setupNote is what the check found, beyond the title of the step.
func setupNote(c *Ctx, st diag.SetupStep) string {
	f := st.Facts
	switch st.Code {
	case "setup.two_factor":
		if !st.Done && f.Total > 0 {
			return c.T("%d of %d owners without it.", f.Count, f.Total)
		}
	case "setup.initial_account":
		if f.Reason == "owner_first" {
			return c.T("Create your own account first: the last owner cannot be disabled.")
		}
	case "setup.files":
		if f.Count > 0 {
			return c.T("%d of %d unit pictures looked for are missing.", f.Count, f.Total)
		}
	case "setup.backups":
		switch f.Reason {
		case "backup.no_destination":
			return c.T("No destination is chosen: nothing is saved.")
		case "backup.disabled":
			return c.T("They are switched off.")
		case "backup.agent_missing", "backup.agent_silent":
			return c.T("The backup agent does not answer: start the bfbackup service.")
		case "backup.none_yet":
			return c.T("The first one has not finished yet.")
		case "backup.late", "backup.failed":
			return c.T("The last one failed or is late.")
		}
	case "setup.address":
		switch f.Reason {
		case "host":
			return c.T("BF_PUBLIC_HOST is empty: the server answers with the address each phone asked for, which fails behind a proxy.")
		case "web":
			return c.T("BF_WEB_BASE_URL is empty: the links of the public site cannot be complete.")
		case "both":
			return c.T("BF_PUBLIC_HOST and BF_WEB_BASE_URL are empty: phones and visitors get the address they asked for, which fails behind a proxy.")
		}
	}
	return ""
}

// setup returns the block of the home page; nil when there is nothing to show: everything is done
// and the block was put away (hidden), or the check has not answered yet.
func (s *Server) setup(ctx context.Context, c *Ctx, hidden bool) *setupView {
	st, known := s.firstSteps.wait(ctx, todoWait)
	if !known || len(st.Steps) == 0 || (hidden && st.Done == len(st.Steps)) {
		return nil
	}
	v := &setupView{Done: st.Done, Total: len(st.Steps), Ready: st.Done == len(st.Steps)}
	entries := s.tasks()
	for _, x := range st.Steps {
		t, ok := setupTexts[x.Code]
		if !ok {
			continue // TestSetupTexts
		}
		r := setupRow{Done: x.Done, What: c.Text(t.todo), Note: setupNote(c, x)}
		if x.Done {
			r.What = c.Text(t.done)
		} else {
			r.Why = c.Text(t.why)
			if x.Action != nil && canOpen(c, entries, x.Action.Path) {
				r.Href, r.Action = x.Action.Path, c.Text(t.action)
			}
		}
		v.Rows = append(v.Rows, r)
	}
	// What is left comes first; what is done stays below, for the record.
	slices.SortStableFunc(v.Rows, func(a, b setupRow) int {
		switch {
		case a.Done == b.Done:
			return 0
		case b.Done:
			return -1
		}
		return 1
	})
	return v
}
