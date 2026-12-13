package challenges

// Extension X30: the Frontier Hunter events in turn, written as format 2 of
// server/frontier_hunter.json by the "Events in turn" form of the event page. The first event
// of the list runs from the current game week; the server switches on Monday, without a
// restart (docs/web/challenges.md).

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/webadmin"
)

// rotationView is the rotation part of the event page.
type rotationView struct {
	// InService: the rotation the server runs (empty: a single event); ThisWeek and NextWeek:
	// its events now and from next Monday.
	InService string
	Weeks     int64
	ThisWeek  int32
	NextWeek  int32
	// Form, WeeksForm: the list and the period entered or proposed; WeekChoices: 1 to 4.
	Form        string
	WeeksForm   int64
	WeekChoices []int64
}

// joinIDs writes ids as the form takes them.
func joinIDs(ids []int32) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strconv.Itoa(int(id))
	}
	return strings.Join(out, ", ")
}

// hunterRotationView fills the rotation part from the server and the file.
func hunterRotationView(table overlay.HunterEventTable) rotationView {
	v := rotationView{WeeksForm: 1}
	for w := int64(1); w <= forge.HunterWeeksMax; w++ {
		v.WeekChoices = append(v.WeekChoices, w)
	}
	if c := cache.Instance(); c != nil {
		if events, weeks, _ := c.HunterRotation(); len(events) > 0 {
			week := admincore.HunterCycleNow()
			v.InService, v.Weeks = joinIDs(events), weeks
			v.ThisWeek, v.NextWeek = c.ChallengeForWeek(week), c.ChallengeForWeek(week+1)
		}
	}
	if len(table.Rotation) > 0 {
		v.Form, v.WeeksForm = joinIDs(table.Rotation), table.Weeks
	}
	return v
}

// parseRotation reads the list of the form: ids separated by commas or spaces.
func parseRotation(text string) ([]int32, bool) {
	var ids []int32
	for _, f := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		id, ok := wholeNumber(f)
		if !ok || id <= 0 || id > 1<<31-1 {
			return nil, false
		}
		ids = append(ids, int32(id))
	}
	return ids, len(ids) > 0
}

// saveHunterRotation is the "Events in turn" form: a dry run, or the write of format 2 with the
// current game week as the first one's.
func (m *module) saveHunterRotation(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, s *overlay.Service) {
	op := r.PostFormValue("op")
	base := r.PostFormValue("base")
	form := strings.TrimSpace(r.PostFormValue("rotation"))
	weeks, ok := wholeNumber(r.PostFormValue("weeks"))
	var errs errList
	var report *overlay.Report
	render := func(status int, problem string) {
		v, _, err := m.hunterEventView(r, c)
		if err != nil {
			m.fail(w, r, c, sectionChallenges, err)
			return
		}
		v.Base, v.Errors, v.Report = base, errs, report
		v.Rotation.Form = form
		if ok {
			v.Rotation.WeeksForm = weeks
		}
		m.renderHunterEvent(w, r, c, status, v, problem)
	}
	if !ok || weeks < 1 || weeks > forge.HunterWeeksMax {
		errs.add("weeks", c.T("Weeks per event: from 1 to %d.", forge.HunterWeeksMax))
	}
	ids, read := parseRotation(form)
	if !read {
		errs.add("rotation", c.T("The events are their ids in challenge_mst, whole numbers separated by commas: the Id column of the list."))
	}
	if len(errs) > 0 {
		render(http.StatusUnprocessableEntity, "")
		return
	}
	if _, _, err := s.ReadFile(overlay.PathHunterEvent); err != nil {
		render(http.StatusConflict, c.T("The file server/frontier_hunter.json does not read: nothing can be written to it. Delete it first with \"Back to the original event\"."))
		return
	}
	form = joinIDs(ids)
	change, err := s.HunterRotationChange(ids, weeks, admincore.HunterCycleNow(), base)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	rep, err := s.Validate(r.Context(), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	report = rep
	if rep.Blocked {
		for _, f := range rep.Files {
			if f.Blocking {
				errs = append(errs, fieldErr{Field: "rotation", Msg: f.After.Error})
			}
		}
		render(http.StatusUnprocessableEntity, "")
		return
	}
	if op != "save" {
		render(http.StatusOK, "")
		return
	}
	actor := overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
	summary := i18n.Encode(tr.M("Frontier Hunter events in turn: %s, %d week(s) each", form, int(weeks)))
	results, rep, err := s.Write(r.Context(), actor, overlay.OriginAdmin, summary, []overlay.Change{change})
	if err != nil {
		if rep != nil {
			report = rep
		}
		var conflict *overlay.ConflictError
		var refused *overlay.RefusedError
		switch {
		case errors.As(err, &conflict):
			render(http.StatusConflict, hunterEventConflict(c))
		case errors.As(err, &refused):
			render(http.StatusUnprocessableEntity, dryRunRefused(c))
		default:
			m.fail(w, r, c, sectionChallenges, err)
		}
		return
	}
	code := "rotation"
	if len(results) == 0 {
		code = "unchanged"
	}
	seeOther(w, r, hunterEventPath+"?"+url.Values{"done": {code}}.Encode())
}

// upcomingHunter gives the dashboard's "Coming up" line of a rotation: the event that takes over
// on Monday, when it changes.
func upcomingHunter(_ context.Context, _ time.Time) []webadmin.Upcoming {
	c := cache.Instance()
	if c == nil {
		return nil
	}
	if events, _, _ := c.HunterRotation(); len(events) == 0 {
		return nil
	}
	week := admincore.HunterCycleNow()
	now, next := c.ChallengeForWeek(week), c.ChallengeForWeek(week+1)
	if now == next {
		return nil
	}
	return []webadmin.Upcoming{{At: admincore.HunterCycleStart(week + 1), Icon: "refresh-cw", Href: hunterEventPath,
		Text: tr.M("Frontier Hunter: event %d takes over from event %d (rotation).", int(next), int(now))}}
}
