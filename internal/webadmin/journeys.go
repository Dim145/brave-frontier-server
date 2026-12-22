package webadmin

// What the search by task can find (finder.go): the journeys, each something to do, and what the
// pages of the menu add to their entry (a line, synonyms, the MCP tool, their section of /help).
// The synonyms are a text like another: the English ones here, the French ones in the catalog.
// Both are searched whatever the language of the page.

import (
	"bfserver/internal/adminauth"
	"bfserver/internal/i18n"
)

// Journey is something to do, as one would say it.
type Journey struct {
	Path        string
	Title, Text i18n.Msg
	Words       i18n.Msg // synonyms, separated by spaces
	Icon, Art   string   // Art: a file of the game, relative to content/; Icon when it is missing
	Perm        adminauth.Permission
	Tool        string // the MCP tool that does the same; "": none
}

// journeys are in the order in which they are suggested. One whose page is not served by this
// server is left out.
var journeys = []Journey{
	{"/gifts/new", tr.N("Give a gift"), tr.N("To one player, a group or everyone"),
		tr.N("give gift gifts offer send present presents reward compensation campaign gems zel karma unit item everyone##words"),
		"gift", "common/gift_thum.png", adminauth.PermContentWrite, "campaign_save"},
	{"/players", tr.N("Give to a player…"), tr.N("Find the player, then \"Give…\" on their page"),
		tr.N("give gift offer send gems zel karma unit item one account##words"),
		"gem", "common/unit_thum.png", adminauth.PermPlayersWrite, "player_gift_send"},
	{"/players?for=help", tr.N("Help a player"), tr.N("Find an account and see what went wrong"),
		tr.N("help problem lost missing complaint support refund stuck error diagnose energy password##words"),
		"users", "common/unit_thum.png", adminauth.PermView, "player_diagnose"},
	{"/missions/open", tr.N("Open or close something"), tr.N("A dungeon, a gate, a mission: until when, and for whom"),
		tr.N("open close hide show unlock lock dungeon mission gate vortex area schedule window hours##words"),
		"lock-open", "dungeon_key/metal_king_key.png", adminauth.PermContentWrite, "opening_explain"},
	{"/gates/new", tr.N("Prepare a gate"), tr.N("Units, rates, picture, week"),
		tr.N("prepare create new gate summon summons banner gacha rates pool featured rate up##words"),
		"sparkles", "shop_buy_coin/ticket_thum.png", adminauth.PermContentWrite, "gate_check"},
	{"/events", tr.N("Schedule an event"), tr.N("Its missions, its token, its Bazaar"),
		tr.N("event plan schedule week token bazaar rotation prepare##words"),
		"party-popper", "home/home_exchange_bazaar_icon1.png", adminauth.PermContentWrite, "event_folder"},
	{"/news/announce", tr.N("Announce something"), tr.N("News in the game, a notification on phones"),
		tr.N("announce announcement news message tell write publish maintenance push notification notify phone##words"),
		"megaphone", "home/home_new_btn_info1.png", adminauth.PermContentWrite, "announcement_save"},
	{"/workshop", tr.N("Create a unit or an item"), tr.N("Step by step, in the workshop"),
		tr.N("create new unit item sphere mission dungeon raid recipe content skill##words"),
		"pencil", "common/material_thum.png", adminauth.PermContentWrite, "workshop_save"},
	{"/themes/dress", tr.N("Change the theme"), tr.N("Christmas, New Year, summer: the look of the game"),
		tr.N("theme season christmas halloween summer background look##words"),
		"palette", "", adminauth.PermContentWrite, "theme_save"},
	{"/restart", tr.N("Put the changes in the game"), tr.N("What waits for a restart, and the restart itself"),
		tr.N("restart reboot live apply deploy relaunch server pending waiting changes maintenance##words"),
		"power", "", adminauth.PermView, "server_restart"},
	{"/events/swap", tr.N("Swap the events of two weeks"), tr.N("Each takes the other's place, with its missions"),
		tr.N("event swap exchange move week order rotation##words"),
		"arrow-up-down", "", adminauth.PermContentWrite, "event_swap_weeks"},
	{"/shop/new", tr.N("Sell something in the shop"), tr.N("What it contains, its price, its dates"),
		tr.N("sell shop offer sale price pack gems buy store product##words"),
		"gem", "", adminauth.PermContentWrite, "shop_offer_save"},
	{"/bounties/new", tr.N("Write a bounty"), tr.N("A challenge among players, shown on its page"),
		tr.N("bounty challenge contest reward##words"),
		"scroll-text", "", adminauth.PermContentWrite, "bounty_write"},
	{"/notifications", tr.N("Send a notification to phones"), tr.N("To the players who installed the notification app"),
		tr.N("push notification notify phone alert send message##words"),
		"smartphone", "", adminauth.PermContentWrite, "push_send"},
	{"/guild-raids/season/new", tr.N("Schedule a guild raid season"), tr.N("Its dates and its opponents"),
		tr.N("guild raid season schedule boss opponent##words"),
		"castle", "", adminauth.PermContentWrite, "guild_raids_season_schedule"},
	{"/challenges/frontier-hunter/plan", tr.N("Choose the next Frontier Hunter"), tr.N("Which event, from which Monday, with what rewards"),
		tr.N("frontier hunter hunt event week ranking boss next challenge##words"),
		"crown", "common/orb2_frohun.png", adminauth.PermContentWrite, "hunter_review"},
	{"/backups", tr.N("Check the backups"), tr.N("The last good one, the next one, how to restore"),
		tr.N("backup save copy restore recover database disaster##words"),
		"history", "", adminauth.PermView, "backups_check"},
	{"/overlay/versions", tr.N("Go back to an earlier version"), tr.N("Every save is kept: compare, then restore one"),
		tr.N("undo revert rollback restore version previous history mistake cancel##words"),
		"rotate-ccw", "", adminauth.PermView, "overlay_rollback"},
	{"/operations", tr.N("See if the server is well"), tr.N("One sentence, then the figures and what to do"),
		tr.N("health slow down error errors metrics monitoring status problem broken lag##words"),
		"activity", "", adminauth.PermView, "server_health"},
	{"/accounts/new", tr.N("Give someone access to the admin"), tr.N("An account of their own, with only the rights they need"),
		tr.N("account admin administrator add invite access rights role helper moderator##words"),
		"user-plus", "", adminauth.PermAccounts, ""},
	{"/password", tr.N("Change my password"), tr.N("The one of your admin account"),
		tr.N("password change secret sign login##words"),
		"key-round", "", adminauth.PermView, ""},
	{"/two-factor", tr.N("Protect my account with a second step"), tr.N("A code from your phone, asked when you sign in"),
		tr.N("two factor 2fa totp code phone security authenticator##words"),
		"shield-check", "", adminauth.PermView, ""},
}

// pageNote is what a page adds to its menu entry.
type pageNote struct {
	Text, Words i18n.Msg
	Tool        string
	Help        string // anchor of /help
}

// pageNotes complete the entries whose module says nothing (TaskEntry.Text, Words, Tool, Help
// win), by path.
var pageNotes = map[string]pageNote{
	"/":                  {tr.N("What waits for you, what is in the game, the next weeks"), tr.N("home dashboard start todo##words"), "todo", "start"},
	"/search":            {tr.N("Units, items, missions, gates and players, by name or number"), tr.N("find lookup id##words"), "admin_search", "start"},
	"/help":              {tr.N("How to do things here, and what the words mean"), tr.N("help guide glossary meaning documentation##words"), "admin_search", "start"},
	"/players":           {tr.N("Their page: gems, units, gifts, sign-in, what went wrong"), tr.N("player account search ban delete rename##words"), "players_search", "players"},
	"/gifts":             {tr.N("Gifts sent, scheduled or in preparation"), tr.N("campaign gift history##words"), "campaigns_list", "gifts"},
	"/calendar":          {tr.N("Everything dated, week by week"), tr.N("planning agenda dates week schedule##words"), "calendar", "schedule"},
	"/gates":             {tr.N("Every summon gate, its units and its rates"), tr.N("gacha summon banner tile rotation ticket##words"), "gates", "gates"},
	"/missions":          {tr.N("Quests, their battles and their hours"), tr.N("quest dungeon area vortex battle wave##words"), "missions_rules", "schedule"},
	"/rotation":          {Help: "gates"},
	"/missions/open":     {Help: "schedule"},
	"/events":            {tr.N("The event of each week and its Bazaar"), tr.N("bazaar token rotation week##words"), "events", "schedule"},
	"/login-calendar":    {tr.N("The gift of each day a player signs in"), tr.N("login daily stamp bonus reward##words"), "login_calendar", "schedule"},
	"/challenges":        {tr.N("Raid, Frontier Hunter, Frontier Gate, Colosseum, Arena"), tr.N("raid hunter arena colosseum daily tasks season##words"), "challenges_state", "schedule"},
	"/guild-raids":       {tr.N("The seasons and who faces whom"), tr.N("guild raid season##words"), "guild_raids_state", "schedule"},
	"/overlay/scheduled": {tr.N("Changes that will apply by themselves on a date"), tr.N("scheduled later date automatic##words"), "overlay_list", "changes"},
	"/news":              {tr.N("What was announced, and the drafts"), tr.N("news announcement message##words"), "announcements", "talk"},
	"/notifications":     {tr.N("Who can be reached on their phone, and what was sent"), tr.N("push ntfy phone##words"), "push_state", "talk"},
	"/pages":             {tr.N("The pages opened in the game: rules, terms, help"), tr.N("text terms rules webview page##words"), "texts_list", "talk"},
	"/links":             {tr.N("Discord, site, support: the addresses shown to players"), tr.N("link discord address url##words"), "texts_list", "talk"},
	"/game-pages":        {tr.N("The pages of the game as a phone shows them"), tr.N("preview phone webview page##words"), "", "talk"},
	"/bounties":          {tr.N("The challenges you set, and who won them"), tr.N("bounty challenge##words"), "bounties_list", "talk"},
	"/public-site":       {tr.N("What visitors see, and its settings"), tr.N("website site public visitors cache##words"), "public_site_state", "talk"},
	"/workshop":          {tr.N("Your units, items, missions: drafts and published"), tr.N("create content draft publish##words"), "workshop_list", "create"},
	"/themes":            {tr.N("The look of the game, by season"), tr.N("theme season background##words"), "themes_list", "create"},
	"/imagegen":          {tr.N("Pictures drawn by a model for the workshop"), tr.N("image picture art artwork generate model##words"), "", "create"},
	"/shop":              {tr.N("What the players can buy, with gems or honor"), tr.N("shop store offer price sale##words"), "shop_offers", "economy"},
	"/gifts/settings":    {tr.N("What a new player receives, and a few constants of the game"), tr.N("starter pack beginner new fusion capture rate settings##words"), "gifts_settings", "economy"},
	"/restart":           {tr.N("What waits for a restart, and the restart itself"), tr.N("restart live##words"), "going_live", "changes"},
	"/overlay":           {tr.N("The files this server changes over the original data"), tr.N("overlay file json files##words"), "overlay_list", "changes"},
	"/import":            {tr.N("Bring in the settings of another server"), tr.N("import bundle zip copy another##words"), "overlay_import", "changes"},
	"/export":            {tr.N("Take the settings of this server away in a file"), tr.N("export bundle zip download copy##words"), "overlay_export", "changes"},
	"/backups":           {tr.N("Copies of the players' data"), tr.N("backup restore##words"), "backups_check", "server"},
	"/operations":        {tr.N("One sentence, then the figures and what to do"), tr.N("metrics health##words"), "server_health", "server"},
	"/system":            {tr.N("The settings read when the server starts, never changed here"), tr.N("configuration settings variables environment BF##words"), "server_state", "server"},
	"/styleguide":        {tr.N("The building blocks of these pages, for a developer"), tr.N("gallery components style##words"), "", "server"},
	"/audit-log":         {tr.N("Who did what, and when"), tr.N("log audit trace who history actions##words"), "", "server"},
	"/accounts":          {tr.N("Who can use this admin, and their rights"), tr.N("account administrator role rights##words"), "", "server"},
	"/sessions":          {tr.N("Where these accounts are signed in"), tr.N("session signed device logout##words"), "", "server"},
	"/mcp-keys":          {tr.N("Let an assistant work here, within the limits you set"), tr.N("key token assistant api claude mcp##words"), "", "server"},
}

// note completes an entry with what pageNotes says of its path.
func (e TaskEntry) note() TaskEntry {
	n := pageNotes[e.Path]
	if e.Text.IsZero() {
		e.Text = n.Text
	}
	if e.Words.IsZero() {
		e.Words = n.Words
	}
	if e.Tool == "" {
		e.Tool = n.Tool
	}
	if e.Help == "" {
		e.Help = n.Help
	}
	return e
}
