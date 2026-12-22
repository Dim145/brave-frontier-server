package webadmin

// /help: "How do I…" by intent, then the words of the admin and those of the game
// (docs/web/help.md). Written for someone who runs a server without knowing its code. Every
// entry has an anchor; the box finds them all, and the header of a page links to its section.

import (
	"net/http"

	"bfserver/internal/adminauth"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

// helpEntry answers one question, and leads into the journey.
type helpEntry struct {
	ID       string // anchor
	Question i18n.Msg
	Answer   i18n.Msg
	Path     string
	Link     i18n.Msg
	Perm     adminauth.Permission
}

// helpSection is a domain of "How do I…"; its ID is what TaskEntry.Help names.
type helpSection struct {
	ID, Icon string
	Title    i18n.Msg
	Entries  []helpEntry
}

var helpSections = []helpSection{
	{"start", "house", tr.N("Finding your way##help"), []helpEntry{
		{"find", tr.N("How do I find where to do something?"),
			tr.N("Press Ctrl K anywhere, or use the box at the top, and type what you want: \"give\", \"open\", \"news\", a player's name. The first results are things to do, then players, then the content of the game."),
			"/search", tr.N("Open the search"), adminauth.PermView},
		{"first-look", tr.N("What should I look at each day?"),
			tr.N("The home page. \"To do\" lists what waits for you, the most pressing first, with the button that settles it. Nothing there means that nothing found needs you."),
			"/", tr.N("Go to the home page"), adminauth.PermView},
		{"menu-view", tr.N("Where did the old menu go?"),
			tr.N("The menu is sorted by what you come to do. \"Advanced\", at its top, brings back the technical groups; the browser remembers the choice."),
			"", i18n.Msg{}, adminauth.PermView},
	}},
	{"players", "users", tr.N("Players"), []helpEntry{
		{"help-player", tr.N("How do I help a player who lost something?"),
			tr.N("Open the player's page and choose what they complain about: the server looks at the account and says what it finds, with the repair when there is one."),
			"/players", tr.N("Find the player"), adminauth.PermView},
		{"give-player", tr.N("How do I give gems or a unit to one player?"),
			tr.N("Find the player, then \"Give…\". Choose what and how many, and read the sentence back. The gift lands in the Presents box of the game."),
			"/players", tr.N("Find the player"), adminauth.PermPlayersWrite},
	}},
	{"gifts", "gift", tr.N("Gifts"), []helpEntry{
		{"gift-everyone", tr.N("How do I give something to everyone?"),
			tr.N("\"Give a gift\" takes you through it: what, to whom, when, with which words. Nothing goes out before the last step, and it can be scheduled."),
			"/gifts/new", tr.N("Give a gift"), adminauth.PermContentWrite},
		{"gift-new-players", tr.N("How do I change what new players receive?"),
			tr.N("In the starter pack. The change is for those who finish the tutorial from then on; the others keep what they had."),
			"/gifts/settings", tr.N("Open the starter pack"), adminauth.PermView},
	}},
	{"gates", "sparkles", tr.N("Summon gates"), []helpEntry{
		{"gate-new", tr.N("How do I prepare a gate?"),
			tr.N("Start from a gate that looks like yours. Choose the units and their rates, which must add up to 100%, the picture, then the week. The page checks everything before it writes."),
			"/gates/new", tr.N("Prepare a gate"), adminauth.PermContentWrite},
		{"gate-week", tr.N("How do I choose which gate is featured, and when?"),
			tr.N("The rotation holds one list of gates per week. The game changes week by itself, on Monday at midnight, server time."),
			"/rotation", tr.N("Open the rotation"), adminauth.PermView},
	}},
	{"schedule", "calendar-days", tr.N("Quests, events, challenges"), []helpEntry{
		{"open-close", tr.N("How do I open or close a dungeon?"),
			tr.N("\"Open or close something\" asks what, then until when, and shows what the players will see before anything is written. The same page explains why something is closed."),
			"/missions/open", tr.N("Open or close something"), adminauth.PermContentWrite},
		{"event-week", tr.N("How do I get the event of next week ready?"),
			tr.N("Open its week in Events: a list says what is ready, its missions, its token, its Bazaar, its picture, and what is missing."),
			"/events", tr.N("Open the events"), adminauth.PermView},
		{"event-swap", tr.N("How do I put another event this week?"),
			tr.N("Swap two weeks: each event takes the place of the other, with everything that belongs to it."),
			"/events/swap", tr.N("Swap two weeks"), adminauth.PermContentWrite},
		{"see-weeks", tr.N("How do I see what is planned?"),
			tr.N("The calendar puts everything dated side by side: gates, events, gifts, themes, scheduled changes."),
			"/calendar", tr.N("Open the calendar"), adminauth.PermView},
	}},
	{"talk", "megaphone", tr.N("Talking to the players"), []helpEntry{
		{"announce", tr.N("How do I announce something?"),
			tr.N("Write it once, choose where it shows: the news of the game, a notification on phones. You see it as the players will before it goes out."),
			"/news/announce", tr.N("Announce something"), adminauth.PermContentWrite},
		{"announce-stop", tr.N("How do I warn players before I restart the server?"),
			tr.N("Announce it, wait for a quiet hour, then restart from \"Going live\", which says how many players are in the game."),
			"/restart", tr.N("Open Going live"), adminauth.PermView},
	}},
	{"create", "pencil", tr.N("Creating"), []helpEntry{
		{"create-unit", tr.N("How do I add a unit or an item of my own?"),
			tr.N("In the workshop, starting from one that exists: its values serve as a model. It stays a draft until you publish it, and it then waits for a restart."),
			"/workshop", tr.N("Create something"), adminauth.PermContentWrite},
		{"change-theme", tr.N("How do I change the look of the game for a season?"),
			tr.N("A theme changes pictures of the game between two dates (title screen, home background, buttons); the music stays. Players get it the next time they launch the game."),
			"/themes", tr.N("Open the themes"), adminauth.PermView},
	}},
	{"economy", "gem", tr.N("Shop and economy"), []helpEntry{
		{"sell", tr.N("How do I sell something in the shop?"),
			tr.N("Create an offer: what it contains, its price in gems, its dates, how many each player can buy. The server points out a price that looks wrong."),
			"/shop/new", tr.N("Create an offer"), adminauth.PermContentWrite},
		{"refund", tr.N("How do I refund a purchase?"),
			tr.N("Find it in the purchases of the shop: \"Refund\" gives the gems back and says what the player keeps."),
			"/shop/purchases", tr.N("Open the purchases"), adminauth.PermView},
	}},
	{"changes", "power", tr.N("Going live and undoing"), []helpEntry{
		{"why-not-visible", tr.N("Why don't the players see my change?"),
			tr.N("Each save says when it will be seen: at once, at their next login, at the next launch of the game, or after a restart. Those that wait for a restart are counted at the top of every page."),
			"/restart", tr.N("See what waits"), adminauth.PermView},
		{"restart", tr.N("How do I restart the server?"),
			tr.N("From \"Going live\": it lists what will change, checks that the server will start, and says who is playing. The players in the game must sign in again."),
			"/restart", tr.N("Open Going live"), adminauth.PermView},
		{"undo", tr.N("How do I undo a change?"),
			tr.N("Every save keeps the previous version. Choose the one you want back: it becomes a new version, so nothing is lost."),
			"/overlay/versions", tr.N("See the versions"), adminauth.PermView},
	}},
	{"server", "server", tr.N("The server"), []helpEntry{
		{"is-it-well", tr.N("How do I know if the server is well?"),
			tr.N("\"Server health\" starts with one sentence. Below, each figure says what is normal and what to do when it is not."),
			"/operations", tr.N("Open Server health"), adminauth.PermView},
		{"backups", tr.N("How do I set up backups?"),
			tr.N("Choose where the copies go, how often, and what they hold. Until then, a broken disk loses every player's progress."),
			"/backups", tr.N("Open the backups"), adminauth.PermView},
		{"give-access", tr.N("How do I let someone help me?"),
			tr.N("Create an account for them rather than share yours. A viewer reads, an editor also changes the content and the players, an owner can do everything."),
			"/accounts", tr.N("Open the accounts"), adminauth.PermAccounts},
		{"who-did", tr.N("How do I know who changed something?"),
			tr.N("The log keeps every action with its author, its hour and the values before and after."),
			"/audit-log", tr.N("Open the log"), adminauth.PermAudit},
	}},
}

// helpTerm is a word of the glossary. State and Effect draw the mark the pages use.
type helpTerm struct {
	ID            string // anchor
	Term, Text    i18n.Msg
	State, Effect string
}

type helpGlossary struct {
	ID, Icon    string
	Title, Lead i18n.Msg
	Terms       []helpTerm
}

var helpWords = []helpGlossary{
	{"states", "circle-dot", tr.N("The six states"), tr.N("The same six words everywhere, on a gift, a gate, an event or a piece of news."), []helpTerm{
		{"draft", tr.N("Draft"), tr.N("Saved for you, invisible to the players."), web.StateDraft, ""},
		{"scheduled", tr.N("Scheduled"), tr.N("Ready: it starts by itself on its date."), web.StateScheduled, ""},
		{"live", tr.N("Live"), tr.N("The players have it now."), web.StateLive, ""},
		{"ending", tr.N("Ending soon"), tr.N("Still there, but its last days: prepare what comes next."), web.StateEnding, ""},
		{"ended", tr.N("Ended"), tr.N("Over. Kept so that you can read it or start again from it."), web.StateEnded, ""},
		{"to-fix", tr.N("To fix"), tr.N("Something prevents it from working for the players. The page says what."), web.StateFix, ""},
	}},
	{"effects", "timer", tr.N("When the players see a change"), tr.N("Four steps, from the soonest to the latest. Every save shows its own."), []helpTerm{
		{"effect-now", tr.N("At once"), tr.N("The next thing a player does already follows it. A battle in progress ends as it began."), "", "now"},
		{"effect-login", tr.N("At their next login"), tr.N("A player in the game keeps the old version until they come back through the title screen."), "", "login"},
		{"effect-launch", tr.N("At the next launch of the game"), tr.N("The game must be closed and opened again on the phone: pictures and sounds are read then."), "", "launch"},
		{"effect-restart", tr.N("After a server restart"), tr.N("Nobody sees it before you restart the server, and the players in the game must sign in again."), "", "restart"},
	}},
	{"words", "book-open", tr.N("The words of the admin"), tr.N("What the buttons and the messages of these pages talk about."), []helpTerm{
		{"overlay", tr.N("Overlay"), tr.N("Your changes, kept in files apart from the original data of the game. Remove a file from the overlay and the original comes back."), "", ""},
		{"going-live", tr.N("Going live"), tr.N("Restarting the server so that the changes it reads at startup reach the game."), "", ""},
		{"dry-run", tr.N("Dry run"), tr.N("The server tries the change without writing it, and tells you what would be refused. \"Check\" buttons do this."), "", ""},
		{"version", tr.N("Version"), tr.N("A copy of a file kept at each save, with who saved it and when. You can always go back to one."), "", ""},
		{"publish", tr.N("Publish"), tr.N("Take a draft to the players: at once for a piece of news, after a restart for most content of the workshop."), "", ""},
		{"campaign", tr.N("Campaign"), tr.N("A gift sent to several players, with its dates and its message."), "", ""},
		{"bundle", tr.N("Bundle"), tr.N("One file that carries settings from one server to another: export it here, import it there."), "", ""},
		{"rotation", tr.N("Rotation"), tr.N("The order in which gates or events follow each other, one week each, over and over."), "", ""},
		{"server-time", tr.N("Server time"), tr.N("Every date here is the server's. When yours differs, it shows next to it."), "", ""},
		{"mcp-key", tr.N("MCP key"), tr.N("What lets an assistant use this admin for you. Each key has its own rights and can be withdrawn."), "", ""},
	}},
	{"game-words", "swords", tr.N("The words of the game"), tr.N("Enough to follow what a player tells you."), []helpTerm{
		{"gate", tr.N("Gate"), tr.N("Where a player summons a unit at random, against gems or honor points."), "", ""},
		{"pool", tr.N("Pool"), tr.N("The units a gate can give, each with its chance."), "", ""},
		{"rate-up", tr.N("Rate up"), tr.N("A unit of the pool that comes out more often than the others, usually the one on the picture."), "", ""},
		{"tile", tr.N("Tile"), tr.N("The picture of a gate on the summon screen. A gate without its picture shows an empty frame."), "", ""},
		{"gems", tr.N("Gems"), tr.N("The rare currency: summons, energy, shop."), "", ""},
		{"honor", tr.N("Honor points"), tr.N("Earned with friends and helpers; they pay for the simplest gate."), "", ""},
		{"zel", tr.N("Zel"), tr.N("The common currency: strengthening units, crafting."), "", ""},
		{"karma", tr.N("Karma"), tr.N("What improves the village and makes items and spheres."), "", ""},
		{"energy", tr.N("Energy"), tr.N("What a quest costs. It comes back with time."), "", ""},
		{"sphere", tr.N("Sphere"), tr.N("A piece of equipment that a unit wears."), "", ""},
		{"brave-burst", tr.N("Brave Burst"), tr.N("The special attack of a unit, once its gauge is full. Stronger forms exist: SBB, UBB."), "", ""},
		{"vortex", tr.N("Vortex"), tr.N("The part of the map with the dungeons of the day, the events and the special quests."), "", ""},
		{"token", tr.N("Token"), tr.N("What an event's missions pay. The players trade it in the Bazaar."), "", ""},
		{"bazaar", tr.N("Bazaar"), tr.N("The shop of an event, paid with its token. It closes with the event."), "", ""},
		{"raid", tr.N("Raid"), tr.N("A battle several players fight together, in the same room, against bosses."), "", ""},
		{"guild-raid", tr.N("Guild raid"), tr.N("Two guilds facing each other during a season."), "", ""},
		{"frontier-hunter", tr.N("Frontier Hunter"), tr.N("A challenge played for points, with a ranking and rewards by season."), "", ""},
		{"frontier-gate", tr.N("Frontier Gate"), tr.N("A series of floors to climb with the same team, whose health is not restored."), "", ""},
		{"colosseum", tr.N("Colosseum"), tr.N("Battles against the teams of other players, with a ranking."), "", ""},
		{"friend-id", tr.N("Friend ID"), tr.N("The number a player gives to be found. The surest way to look someone up here."), "", ""},
	}},
}

// helpFound lists the help for the search by task.
func helpFound() []Found {
	var out []Found
	for _, sec := range helpSections {
		for _, e := range sec.Entries {
			f := Found{Kind: FoundHelp, Title: e.Question, Text: e.Answer, Icon: "book-open", Path: "/help#" + e.ID, perm: e.Perm}
			f.index(i18n.Msg{})
			out = append(out, f)
		}
	}
	for _, g := range helpWords {
		for _, t := range g.Terms {
			f := Found{Kind: FoundHelp, Title: t.Term, Text: t.Text, Icon: "book-open", Path: "/help#" + t.ID, perm: adminauth.PermView}
			f.index(i18n.Msg{})
			out = append(out, f)
		}
	}
	return out
}

// HelpAt makes the header of a page link to another anchor of /help than the section of its menu
// entry; "": no link.
func HelpAt(p *web.Page, anchor string) {
	if sh, ok := p.Shell.(*web.AdminShell); ok {
		sh.Help = anchor
	}
}

type helpView struct {
	Sections []helpSection
	Words    []helpGlossary
}

func (s *Server) help(w http.ResponseWriter, r *http.Request, c *Ctx) {
	v := helpView{Words: helpWords}
	for _, sec := range helpSections {
		kept := sec
		kept.Entries = nil
		for _, e := range sec.Entries {
			if !c.Account.Can(e.Perm) {
				continue
			}
			if e.Path != "" && !s.Routed("GET", e.Path) {
				e.Path = "" // a feature this server does not have
			}
			kept.Entries = append(kept.Entries, e)
		}
		if len(kept.Entries) > 0 {
			v.Sections = append(v.Sections, kept)
		}
	}
	p := s.page(r, c, c.T("Help"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Help")})
	p.Lead = c.T("How to do things here, and what the words mean.")
	HelpAt(p, "")
	p.Data = v
	s.render(w, r, http.StatusOK, "help", p)
}
