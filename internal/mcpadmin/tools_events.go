package mcpadmin

// The tool events: the featured events of the coming weeks and the pool of the rotation, in short;
// on request one event in full, or the offers of the Bazaar, a page at a time (as gates does).

import (
	"context"
	"slices"
	"strings"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/gme"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/overlay"
)

type eventsInput struct {
	Event  int    `json:"event,omitempty" jsonschema:"place of one event in the rotation (1: the first), for its detail: its next weeks, the missions that pay its token, its Bazaar offers; absent: a list"`
	List   string `json:"list,omitempty" jsonschema:"without event, what to list: events (default) or offers (every Bazaar offer, those of the permanent Bazaar first)"`
	Token  int32  `json:"token,omitempty" jsonschema:"with list=offers, keeps the offers paid with this token (its id)"`
	Query  string `json:"query,omitempty" jsonschema:"keeps the names that hold these words, or this id: names of events or of their token; with event or list=offers, names of offers"`
	Limit  int    `json:"limit,omitempty" jsonschema:"number of lines at most (default 50, 200 at most)"`
	Offset int    `json:"offset,omitempty" jsonschema:"number of lines to skip: the next_offset of the previous answer"`
}

// Values of eventsInput.List.
const (
	listEvents = "events"
	listOffers = "offers"
)

// eventsWeeks: weeks of the short answer, this one included; weeks_check gives more.
const eventsWeeks = 4

type eventRef struct {
	Place int    `json:"place"`
	Name  string `json:"name"`
}

type eventWeek struct {
	From string `json:"from"`
	// Event: absent before the first week of the rotation.
	Event *eventRef `json:"event,omitempty"`
}

// eventLine is an event in the list.
type eventLine struct {
	eventRef
	Token     int32  `json:"token_id"`
	TokenName string `json:"token,omitempty"`
	Missions  int    `json:"missions"`
	Offers    int    `json:"offers"`
}

type rotationInfo struct {
	Path        string `json:"path"`
	FromOverlay bool   `json:"from_overlay"`
	Digest      string `json:"digest,omitempty"`
	Problem     string `json:"problem,omitempty"`
	// About: the note at the head of the file, in the detail of an event only.
	About        string `json:"about,omitempty"`
	FirstWeek    string `json:"first_week"`
	GraceSeconds int64  `json:"grace_seconds"`
}

type bazaarToken struct {
	Token  int32  `json:"token_id"`
	Name   string `json:"token,omitempty"`
	Offers int    `json:"offers"`
}

// bazaarInfo is the permanent Bazaar in the short answer.
type bazaarInfo struct {
	Path    string `json:"path"`
	Digest  string `json:"digest,omitempty"`
	Problem string `json:"problem,omitempty"`
	// Unread: records of the overlay that the server would set aside.
	Unread  []string      `json:"unread,omitempty"`
	Offers  int           `json:"offers"`
	Removed int           `json:"removed_by_the_overlay,omitempty"`
	Tokens  []bazaarToken `json:"tokens"`
}

type eventsAnswer struct {
	listPage
	Weeks         []eventWeek   `json:"weeks,omitempty"`
	Events        []eventLine   `json:"events"`
	Rotation      *rotationInfo `json:"rotation,omitempty"`
	RotationError string        `json:"rotation_error,omitempty"`
	Bazaar        *bazaarInfo   `json:"permanent_bazaar,omitempty"`
	BazaarError   string        `json:"permanent_bazaar_error,omitempty"`
}

// offerLine is an offer of the Bazaar.
type offerLine struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Price      int32  `json:"price"`
	Limit      int32  `json:"limit"`
	Token      int32  `json:"token_id"`
	RewardType int32  `json:"reward_type"`
	Target     int32  `json:"target_id"`
	Quantity   int32  `json:"quantity"`
	ExtraSkill int32  `json:"extra_skill,omitempty"`
	// Event: the place of the event that sells it; absent: the permanent Bazaar.
	Event int `json:"event,omitempty"`
	// State: replaced, added or removed by the overlay; absent: the offer of the image.
	State  string `json:"state,omitempty"`
	source string
}

// offersPage is a page of offers. Sources: where the offers that match come from, with their number.
type offersPage struct {
	listPage
	Sources map[string]int `json:"sources,omitempty"`
	Offers  []offerLine    `json:"offers"`
}

type offersAnswer struct {
	offersPage
	RotationError string `json:"rotation_error,omitempty"`
	BazaarError   string `json:"permanent_bazaar_error,omitempty"`
}

type payoutLine struct {
	Mission uint32 `json:"mission_id"`
	Name    string `json:"name,omitempty"`
	Amount  int32  `json:"amount"`
	Mode    string `json:"mode"`
}

type eventDetail struct {
	eventLine
	// NextWeeks: the first days of its next weeks, this one included.
	NextWeeks []string     `json:"next_weeks"`
	Payouts   []payoutLine `json:"payouts"`
	Bazaar    offersPage   `json:"bazaar"`
	Rotation  rotationInfo `json:"rotation"`
}

// eventFiles is what the tool reads, as the next startup reads it.
type eventFiles struct {
	names     *catalog.Snapshot // nil: no names
	rot       overlay.EventRotationState
	rotErr    error
	bazaar    *overlay.Bazaar
	bazaarErr error
}

func (f *eventFiles) tokenName(id int32) string {
	if f.names == nil || !f.names.KnownToken(id) {
		return ""
	}
	return label(f.names.TokenName(id))
}

func (f *eventFiles) line(i int) eventLine {
	e := f.rot.Rotation.Pool[i]
	return eventLine{eventRef{i + 1, label(e.Name)}, e.Token, f.tokenName(e.Token), len(e.Payouts), len(e.Offers)}
}

// weeks returns the n weeks from the one of now, with the place of their event; nil if the rotation
// cannot run.
func (f *eventFiles) weeks(now time.Time, n int) []eventWeek {
	r := f.rot.Rotation
	first, err := time.ParseInLocation(time.DateOnly, r.FirstWeek, gme.LocalZone())
	if err != nil {
		return nil
	}
	list, ok := overlay.EventWeeks(r, gme.GameWeekAt(now.Unix()), n)
	if !ok {
		return nil
	}
	var out []eventWeek
	for _, w := range list {
		v := eventWeek{From: weekDate(w.Start)}
		if since := w.Week - gme.GameWeekAt(first.Unix()); w.Name != "" && since >= 0 {
			v.Event = &eventRef{int(since%int64(len(r.Pool))) + 1, label(w.Name)}
		}
		out = append(out, v)
	}
	return out
}

func (f *eventFiles) rotation(weeks []eventWeek) rotationInfo {
	r := f.rot.Rotation
	out := rotationInfo{Path: overlay.PathEventRotation, FromOverlay: f.rot.FromOverlay, Digest: f.rot.SHA, Problem: f.rot.Problem.String(),
		FirstWeek: r.FirstWeek, GraceSeconds: r.GraceSeconds}
	if weeks == nil {
		out.Problem = strings.TrimPrefix(out.Problem+"; the rotation cannot run: its first week is not a Monday, or it has no event", "; ")
	}
	return out
}

func (f *eventFiles) list(q catalog.Query, in eventsInput, now time.Time) eventsAnswer {
	out := eventsAnswer{Events: []eventLine{}}
	if f.rotErr != nil {
		out.RotationError = f.rotErr.Error()
	} else {
		var lines []eventLine
		for i := range f.rot.Rotation.Pool {
			if l := f.line(i); matches(q, uint32(l.Token), l.Name, l.TokenName) {
				lines = append(lines, l)
			}
		}
		out.Events, out.listPage = paged(lines, in.Offset, clamp(in.Limit, linesDefault, linesMax), "events")
	}
	if !q.Empty() || in.Offset > 0 { // the first answer gave the rest
		return out
	}
	if f.rotErr == nil {
		out.Weeks = f.weeks(now, eventsWeeks)
		r := f.rotation(out.Weeks)
		out.Rotation = &r
	}
	if f.bazaarErr != nil {
		out.BazaarError = f.bazaarErr.Error()
		return out
	}
	b := &bazaarInfo{Path: overlay.PathEventExchange, Digest: f.bazaar.SHA, Problem: f.bazaar.Problem.String(), Unread: f.bazaar.Unread, Tokens: []bazaarToken{}}
	for _, o := range f.bazaar.Offers {
		if o.State == overlay.OfferRemoved {
			b.Removed++
			continue
		}
		b.Offers++
		i := slices.IndexFunc(b.Tokens, func(t bazaarToken) bool { return t.Token == o.TokenID })
		if i < 0 {
			i = len(b.Tokens)
			b.Tokens = append(b.Tokens, bazaarToken{Token: o.TokenID, Name: f.tokenName(o.TokenID)})
		}
		b.Tokens[i].Offers++
	}
	out.Bazaar = b
	return out
}

func offerOf(o overlay.EventOffer, token int32, event int, state string) offerLine {
	if state == overlay.OfferImage {
		state = ""
	}
	return offerLine{o.ID, label(o.Name), o.Price, o.Limit, token, o.RewardType, o.TargetID, o.Quantity, o.ExtraSkill, event, state, o.Source}
}

// eventOffers returns the offers of the event at index i.
func (f *eventFiles) eventOffers(i int) []offerLine {
	e := f.rot.Rotation.Pool[i]
	var out []offerLine
	for _, o := range e.Offers {
		out = append(out, offerOf(o, e.Token, i+1, ""))
	}
	return out
}

// pageOffers returns a page of the offers that q keeps.
func pageOffers(all []offerLine, q catalog.Query, in eventsInput) offersPage {
	all = slices.DeleteFunc(all, func(o offerLine) bool { return !matches(q, uint32(o.Target), o.Name, o.ID) })
	out := offersPage{Sources: map[string]int{}}
	for _, o := range all {
		if o.source != "" {
			out.Sources[o.source]++
		}
	}
	out.Offers, out.listPage = paged(all, in.Offset, clamp(in.Limit, linesDefault, linesMax), "offers")
	return out
}

func (f *eventFiles) listOffers(q catalog.Query, in eventsInput) offersAnswer {
	var out offersAnswer
	var all []offerLine
	if f.bazaarErr != nil {
		out.BazaarError = f.bazaarErr.Error()
	} else {
		for _, o := range f.bazaar.Offers {
			all = append(all, offerOf(o.EventOffer, o.TokenID, 0, o.State))
		}
	}
	if f.rotErr != nil {
		out.RotationError = f.rotErr.Error()
	} else {
		for i := range f.rot.Rotation.Pool {
			all = append(all, f.eventOffers(i)...)
		}
	}
	if in.Token != 0 {
		all = slices.DeleteFunc(all, func(o offerLine) bool { return o.Token != in.Token })
	}
	out.offersPage = pageOffers(all, q, in)
	return out
}

func (f *eventFiles) detail(q catalog.Query, in eventsInput, now time.Time) eventDetail {
	i := in.Event - 1
	weeks := f.weeks(now, gatesAhead)
	out := eventDetail{eventLine: f.line(i), NextWeeks: []string{}, Payouts: []payoutLine{}, Rotation: f.rotation(weeks)}
	out.Rotation.About = f.rot.Rotation.About
	for _, w := range weeks {
		if w.Event != nil && w.Event.Place == in.Event && len(out.NextWeeks) < eventsWeeks {
			out.NextWeeks = append(out.NextWeeks, w.From)
		}
	}
	for _, p := range f.rot.Rotation.Pool[i].Payouts {
		l := payoutLine{Mission: p.Mission, Amount: p.Amount, Mode: p.Mode}
		if f.names != nil {
			if name := f.names.MissionName(int32(p.Mission)); !strings.HasPrefix(name, "#") {
				l.Name = label(name)
			}
		}
		out.Payouts = append(out.Payouts, l)
	}
	out.Bazaar = pageOffers(f.eventOffers(i), q, in)
	return out
}

func (h *Handler) eventsTool() tool {
	return add(h, spec{Name: "events", Title: "Events and Bazaar", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
		Desc: "The featured events and the Bazaar, in short: weeks, the event of this week and of the next three; events, the pool of the rotation in its order, with the token each pays, " +
			"its number of missions and of Bazaar offers; permanent_bazaar, the offers on sale all year round, counted by token. " +
			"For more, call it again: event gives one event in full, with its next weeks, the missions that pay its token and its offers; list=offers every offer, with token or query to keep some. " +
			"mode of a mission: each (every clear pays), daily (the first clear of the day) or run (the first clear of the week). An offer without event belongs to the permanent Bazaar; " +
			"state appears only when the overlay replaced, added or removed it. Read as the next startup of the server will read it. " +
			"event_folder says whether the event of a week is ready. To change them: overlay_write on their files."},
		func(_ context.Context, c *call, in eventsInput) (any, error) {
			s, err := h.overlay()
			if err != nil {
				return nil, err
			}
			switch {
			case in.Event < 0:
				return nil, refusal{"place of an event expected, from 1"}
			case in.Event > 0 && in.List != "":
				return nil, refusal{"give either event (one event) or list, not both"}
			case !slices.Contains([]string{"", listEvents, listOffers}, in.List):
				return nil, refusal{"unknown list \"" + in.List + "\": events or offers"}
			case in.Token != 0 && in.List != listOffers:
				return nil, refusal{"token goes with list=offers"}
			}
			f := &eventFiles{}
			if h.cfg.Catalog != nil {
				f.names = h.cfg.Catalog()
			}
			f.rot, f.rotErr = s.EventRotation()
			q := catalog.ParseQuery(in.Query)
			if in.Event > 0 {
				c.target = itoa(int64(in.Event))
				if f.rotErr != nil {
					return nil, refusal{f.rotErr.Error()}
				}
				if n := len(f.rot.Rotation.Pool); in.Event > n {
					return nil, refusal{sprintf("no event %d: the rotation has %d (call events without event for the list)", in.Event, n)}
				}
				return f.detail(q, in, h.now()), nil
			}
			f.bazaar, f.bazaarErr = s.Bazaar()
			if in.List == listOffers {
				return f.listOffers(q, in), nil
			}
			return f.list(q, in, h.now()), nil
		})
}
