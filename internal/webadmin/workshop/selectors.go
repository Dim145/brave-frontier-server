package workshop

// The workshop's content in the selectors of its forms (docs/web/workshop.md
// § "Selectors"): what the Search module receives (search.Config.WorkshopEntries) to mix
// into the game's content the workshop's areas, dungeons, missions, units, items, tokens,
// tickets, quests, bosses and raid maps not yet in service.

import (
	"context"
	"net/url"
	"strconv"
	"time"

	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/search"
	core "bfserver/internal/workshop"
)

// searchKinds maps each selector kind that has one to its workshop kind.
var searchKinds = map[string]string{"zones": "zone", "dungeons": "dungeon", "missions": "mission", "units": "unit",
	"items": "item", "tokens": "token", "tickets": "ticket", "raid_quests": "raid_quest", "raid_bosses": "raid_boss",
	"raid_maps": "raid_map"}

// SearchEntries returns the workshop content that a selector of a workshop form offers for
// selector kind kind ("zones"…), except the open content except: all its content of the
// equivalent kind; the Search module drops those the game already serves. svc: the workshop
// (nil, or disabled: none); started: the server startup (content published since is only in
// service at the next one); names: the name of a game place (workshop kind, id; nil: none).
func SearchEntries(svc func() *core.Service, started time.Time,
	names func(kind, id string) string) func(context.Context, string, int64) ([]search.WorkshopEntry, error) {
	return func(ctx context.Context, kind string, except int64) ([]search.WorkshopEntry, error) {
		ak, ok := searchKinds[kind]
		if !ok || svc == nil {
			return nil, nil
		}
		s := svc()
		if s == nil || !s.Enabled() {
			return nil, nil
		}
		entries, err := s.PickEntries(ctx, ak, except, names)
		if err != nil {
			return nil, err
		}
		out := make([]search.WorkshopEntry, 0, len(entries))
		// The detail of an entry is put in the default language of the admin: the Search module does
		// not pass the language of the request (search.Config.WorkshopEntries).
		for _, e := range entries {
			href := "/workshop/" + strconv.FormatInt(e.DraftID, 10)
			a := search.WorkshopEntry{ID: e.Ident, Name: e.Name, State: pickState(e, started), Published: e.State != core.StatePending,
				Detail: e.Detail.In(webadmin.DefaultLang), Href: href, Type: e.Type, Element: e.Element, Rarity: e.Rarity}
			if e.IconSlot != "" {
				a.Thumb = href + "/file/" + url.PathEscape(e.IconSlot)
			} else {
				a.GameThumb = e.Icon
			}
			out = append(out, a)
		}
		return out, nil
	}
}

// pickState returns what the selector says about a workshop content item that is not in
// service.
func pickState(e core.PickEntry, started time.Time) string {
	// Put in the default language of the admin, like the detail (see SearchEntries).
	modified := e.State == core.StateModified
	switch {
	case e.State == core.StatePending:
		return tr.T(webadmin.DefaultLang, "waiting for \"Publish\"")
	case e.PublishedAt >= started.Unix() && modified:
		return tr.T(webadmin.DefaultLang, "published then modified, in service at the next startup")
	case e.PublishedAt >= started.Unix():
		return tr.T(webadmin.DefaultLang, "published, in service at the next startup")
	case modified:
		return tr.T(webadmin.DefaultLang, "published then modified")
	}
	return tr.T(webadmin.DefaultLang, "published")
}

// ImageNote is what the image picker of the Search module says under a workshop file
// (search.AtelierImage.Note): published, or uploaded and waiting for "Publish". Like
// SearchEntries, it is put in the default language of the admin: the Search module does not
// pass the language of the request.
func ImageNote(published bool) string {
	if published {
		return tr.T(webadmin.DefaultLang, "published by the workshop")
	}
	return tr.T(webadmin.DefaultLang, "uploaded, waiting for \"Publish\"")
}
