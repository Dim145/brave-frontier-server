package push

// Audience: who a notification would really reach now, by the filters of Notify, without
// sending anything nor counting it (docs/web/diagnostics.md, push_audience).

import "context"

// Audience is what a sending to all the registered players would give.
type Audience struct {
	Registered int `json:"registered"`
	Reach      int `json:"reach"`      // would be queued
	TurnedOff  int `json:"turned_off"` // the player turned this category off
	InGame     int `json:"in_game"`    // playing now
	Limited    int `json:"limited"`    // already got their number of notifications this hour
}

// Audience counts the registered players a notification of category c would reach now. The
// server category ignores the "in game" and "per hour" filters, as in Notify.
func (s *Service) Audience(ctx context.Context, c Category) (Audience, error) {
	c = c.Canonical()
	rows, err := List(ctx, s.db)
	if err != nil {
		return Audience{}, err
	}
	a, now := Audience{Registered: len(rows)}, s.now().Unix()
	for _, e := range rows {
		switch {
		case e.Categories&c.Bit() == 0:
			a.TurnedOff++
		case c != Server && isInGame(e.UserID):
			a.InGame++
		case c != Server && s.atHourlyLimit(e.UserID, now):
			a.Limited++
		default:
			a.Reach++
		}
	}
	return a, nil
}

// atHourlyLimit reports whether allowHourly would refuse, without counting anything.
func (s *Service) atHourlyLimit(userID string, now int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, t := range s.hourly[userID] {
		if now-t < 3600 {
			n++
		}
	}
	return n >= s.cfg.PlayerHourly
}
