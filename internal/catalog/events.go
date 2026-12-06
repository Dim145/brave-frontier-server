package catalog

import "strconv"

// Payout is a mission that pays the token of a featured event.
type Payout struct {
	Mission     int32
	MissionName string
	Amount      int32
	Mode        string // each, daily or run
}

// Event is an event of the rotation pool (event_rotation.json).
type Event struct {
	Index     int // its place in the pool (the order is the calendar)
	Name      string
	Token     int32
	TokenName string
	Payouts   []Payout
	Offers    int // offers of its Bazaar
}

// EventRotation is the rotation of the featured events.
type EventRotation struct {
	FirstWeek    string
	GraceSeconds int64
	FromForge    bool // the forge override is in service
}

func (s *Snapshot) buildEvents(src Sources) {
	s.tokens = map[int32]string{}
	for _, t := range src.Tokens {
		if _, seen := s.tokens[int32(t.TokenID)]; !seen {
			s.tokens[int32(t.TokenID)] = t.Name
		}
	}
	s.eventInfo = EventRotation{FirstWeek: src.Events.FirstWeek, GraceSeconds: src.Events.GraceSeconds,
		FromForge: src.Events.FromForge}
	for i, e := range src.Events.Events {
		ev := Event{Index: i, Name: e.Name, Token: e.Token, TokenName: s.TokenName(e.Token), Offers: e.Offers}
		for _, p := range e.Payouts {
			ev.Payouts = append(ev.Payouts, Payout{Mission: int32(p.Mission), MissionName: s.MissionName(int32(p.Mission)),
				Amount: p.Amount, Mode: p.Mode})
		}
		s.events = append(s.events, ev)
	}
}

// Events returns the pool of the event rotation, in calendar order.
func (s *Snapshot) Events() []Event { return s.events }

// EventRotation returns the event rotation (FirstWeek empty without a rotation).
func (s *Snapshot) EventRotation() EventRotation { return s.eventInfo }

// TokenName returns the name of an event token, "#<id>" if it is unknown.
func (s *Snapshot) TokenName(id int32) string {
	if n, ok := s.tokens[id]; ok && n != "" {
		return n
	}
	return "#" + strconv.Itoa(int(id))
}
