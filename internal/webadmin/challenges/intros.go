package challenges

// The sentence under the title of each page (web.Page.Lead) and what Seria says there. A page
// that sets its own lead keeps it.

import "bfserver/internal/i18n"

var intros = map[string]struct{ lead, line i18n.Msg }{
	"raids": {tr.N("Who is in a raid now, and the rooms nobody comes back to. Raids have no calendar: players open their rooms when they like."),
		tr.N("A room left alone never closes by itself. You can close it here.")},
	"room": {tr.N("The room, its members and what keeps it open."), i18n.Msg{}},
	"raids-content": {tr.N("The enemies met on the way, the strength of the bosses and what their parts drop. The quests themselves belong to the game and cannot be added here."),
		tr.N("Your changes reach the raids within two seconds, without a restart.")},
	"frontier-gate": {tr.N("Always open. Each floor and each score pays once per player, as soon as it is reached."),
		tr.N("The floors and the rewards are written in the game on the phones as well: nobody can change them from here. To please your climbers, send a gift.")},
	"frontier-hunter": {tr.N("One hunt per week, from Monday at midnight to the next Monday, server time. The best hunters claim their rewards the week after."),
		tr.N("You choose the event and what each place wins. The rest goes on by itself.")},
	"hunter-event": {tr.N("Every event of the table, one alone or several in turn. To choose one simply, take the guided way."),
		tr.N("This is the detailed page. If you only want to change the event, let me guide you.")},
	"colosseum": {tr.N("One season per month, from the 1st at midnight, server time. The server closes it, pays its gems and opens the next one by itself."),
		tr.N("Nothing to set here: 50 gems for the first, 30 down to the third, 20 down to the tenth, 10 after that.")},
	"arena": {tr.N("Players earn points battle after battle, without a season. What you can set is who they meet when nobody fits."),
		tr.N("Few players? Good bots make the Arena worth a visit.")},
	"tasks": {tr.N("Three tasks a day, the same for everyone, and the challenges of the day. They change at midnight, server time."),
		tr.N("The date decides: there is nothing to set here. To reward your players otherwise, schedule a gift.")},
	"raids-quest": {tr.N("Who the players meet on the way, how strong the boss is, and what its parts drop."),
		tr.N("Choose what to change. A quest you never touched runs with the battles of the server.")},
	"raids-group": {tr.N("One group of enemies met on the way to the boss."), i18n.Msg{}},
	"raids-boss":  {tr.N("The strength of this boss, the same for the whole room."), i18n.Msg{}},
	"raids-drops": {tr.N("What the parts of this boss leave behind, and how often."), i18n.Msg{}},
	"missing-files": {tr.N("The files the phones asked for and the server does not have. A page of the admin with an empty picture often finds its reason here."),
		i18n.Msg{}},
	"player": {tr.N("Where this player stands in each mode, and what you can repair for them."), i18n.Msg{}},
}
