package webadmin

import (
	"context"
	"sort"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
)

// Upcoming is a line of the dashboard's "Coming up" block (improvements study, 2026-12-12): what
// stops, starts or needs a look in the days to come. A module gives its lines through
// Module.Upcoming; the dashboard adds the gates of the next week without an image.
type Upcoming struct {
	At   int64    // when it happens (Unix seconds); 0: already the case
	Icon string   // sprite icon
	Warn bool     // needs a look; otherwise information
	Text i18n.Msg // in the domain of the module that wrote it
	Href string   // page where it is handled; "": none
}

// Bounds of the block: the days it looks ahead, the lines it shows, the time a module has.
const (
	UpcomingDays  = 14
	upcomingMax   = 10
	upcomingDelay = time.Second
)

// upcoming gathers the lines of the modules the account sees, then sorts them: the ones already
// the case first, then by date. more counts the lines past the bound.
func (s *Server) upcoming(ctx context.Context, c *Ctx, now time.Time, week *catalog.Week) (out []Upcoming, more int) {
	until := now.Add(UpcomingDays * 24 * time.Hour).Unix()
	// The image of a gate is looked up in the content: without it, every gate would lack one.
	if week != nil && s.cfg.Content != nil {
		for _, g := range week.Next {
			if g.Art == "" {
				out = append(out, Upcoming{At: week.Ends, Icon: "image", Warn: true, Href: "/gates",
					Text: tr.M("Next week's featured gate \"%s\" has no image in the content: its tile stays empty.", g.Title)})
			}
		}
	}
	for _, m := range s.cfg.Modules {
		if m.Upcoming == nil || m.Mount == nil {
			continue
		}
		perm := m.Perm
		if perm == "" {
			perm = adminauth.PermView
		}
		if !c.Account.Can(perm) {
			continue
		}
		mctx, cancel := context.WithTimeout(ctx, upcomingDelay)
		for _, u := range m.Upcoming(mctx, now) {
			if u.At <= until {
				out = append(out, u)
			}
		}
		cancel()
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	if len(out) > upcomingMax {
		out, more = out[:upcomingMax], len(out)-upcomingMax
	}
	return out, more
}
