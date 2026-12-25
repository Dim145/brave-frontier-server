package gifts

// Campaign templates: pre-filled gifts, text and target, which you review and adjust in the
// journey (journey.go). Nothing goes out from a template without going through its last step.

import (
	"bfserver/internal/admincore"
	"bfserver/internal/i18n"
)

// model is a campaign template. Its name, summary and title are messages: a campaign created
// from it gets its title in English and in French, like its text.
type model struct {
	ID      string
	Name    i18n.Msg
	Icon    string
	Art     string   // its picture (content/); "": the icon
	Card    i18n.Msg // its card in the journey: a word or two, and a line
	Short   i18n.Msg
	Summary i18n.Msg // what the template pre-fills, in one sentence
	Title   i18n.Msg
	Text    string // Presents box text, in English
	TextFR  string // the same, for a game in French
	Rewards []admincore.CampaignReward
	Target  admincore.CampaignTarget
}

// models are the templates, in the order of the page.
var models = []model{
	{ID: "christmas", Name: tr.N("Christmas gift"), Icon: "gift", Art: "common/gift_thum.png", Card: tr.N("Christmas"), Short: tr.N("For everyone"),
		Summary: tr.N("For Christmas: 5 gems, 2 summon tickets and 100,000 zel to all players."),
		Title:   tr.N("Christmas gift"),
		Text:    "Merry Christmas to all summoners!",
		TextFR:  "Joyeux Noël à tous les invocateurs !",
		Rewards: []admincore.CampaignReward{{Type: "gems", Count: 5}, {Type: "summon_ticket", Count: 2}, {Type: "zel", Count: 100000}},
		Target:  admincore.CampaignTarget{All: true}},
	{ID: "outage", Name: tr.N("Outage compensation"), Icon: "rotate-ccw", Card: tr.N("Apology"), Short: tr.N("After an outage"),
		Summary: tr.N("After an outage or a maintenance: 3 gems, 50,000 zel and 10,000 karma to the players active in the last 30 days."),
		Title:   tr.N("Outage compensation"),
		Text:    "Sorry for the downtime! Thank you for your patience.",
		TextFR:  "Désolés pour la coupure ! Merci de votre patience.",
		Rewards: []admincore.CampaignReward{{Type: "gems", Count: 3}, {Type: "zel", Count: 50000}, {Type: "karma", Count: 10000}},
		Target:  admincore.CampaignTarget{ActiveDays: 30}},
	{ID: "welcome", Name: tr.N("Welcome gift"), Icon: "user-plus", Card: tr.N("Welcome"), Short: tr.N("New players"),
		Summary: tr.N("To welcome newcomers: 5 gems, 1 summon ticket and 50,000 zel to the players registered in the last 7 days."),
		Title:   tr.N("Welcome gift"),
		Text:    "Welcome, Summoner! A little something to get you started.",
		TextFR:  "Bienvenue, invocateur ! Un petit quelque chose pour bien commencer.",
		Rewards: []admincore.CampaignReward{{Type: "gems", Count: 5}, {Type: "summon_ticket", Count: 1}, {Type: "zel", Count: 50000}},
		Target:  admincore.CampaignTarget{NewDays: weekDays}},
	{ID: "weekend", Name: tr.N("Weekend gift"), Icon: "party-popper", Card: tr.N("Weekend"), Short: tr.N("A small treat"),
		Summary: tr.N("For the weekend: 1 gem, 50,000 zel and 50,000 karma to the players active in the last 7 days."),
		Title:   tr.N("Weekend gift"),
		Text:    "Have a great weekend, Summoners!",
		TextFR:  "Bon week-end à tous les invocateurs !",
		Rewards: []admincore.CampaignReward{{Type: "gems", Count: 1}, {Type: "zel", Count: 50000}, {Type: "karma", Count: 50000}},
		Target:  admincore.CampaignTarget{ActiveDays: weekDays}},
	{ID: "event", Name: tr.N("Event gift"), Icon: "sparkles", Card: tr.N("Event"), Short: tr.N("To celebrate one"),
		Summary: tr.N("To celebrate an event: 1 gem, 1 summon ticket and 100,000 zel to all players."),
		Title:   tr.N("Event gift"),
		Text:    "Happy event! A gift from the team, enjoy.",
		TextFR:  "Bon événement ! Un cadeau de l'équipe, profitez-en.",
		Rewards: []admincore.CampaignReward{{Type: "gems", Count: 1}, {Type: "summon_ticket", Count: 1}, {Type: "zel", Count: 100000}},
		Target:  admincore.CampaignTarget{All: true}},
}

// formerModelIDs are the ids of the templates before December 2026, still accepted (MCP
// campaign_from_template, former admin links).
var formerModelIDs = map[string]string{"panne": "outage", "evenement": "event"}

// CurrentModelID returns the id of a template, a former id translated.
func CurrentModelID(id string) string {
	if cur, ok := formerModelIDs[id]; ok {
		return cur
	}
	return id
}

func findModel(id string) (model, bool) {
	if id, ok := formerModelIDs[id]; ok {
		return findModel(id)
	}
	for _, m := range models {
		if m.ID == id {
			return m, true
		}
	}
	return model{}, false
}

// input is the input the template pre-fills.
func (m model) input() admincore.CampaignInput {
	return admincore.CampaignInput{Title: m.Title.In(i18n.Source), Description: m.Text, TitleFR: m.Title.In("fr"), DescriptionFR: m.TextFR,
		Rewards: append([]admincore.CampaignReward(nil), m.Rewards...), Target: m.Target}
}

// Model is a campaign template, as seen by the MCP server (batch 131b): the same templates
// as the page "Give a gift", their texts in English.
type Model struct {
	ID      string
	Name    string
	Summary string
	Input   admincore.CampaignInput
}

// Models returns the campaign templates, in the page's order.
func Models() []Model {
	out := make([]Model, 0, len(models))
	for _, m := range models {
		out = append(out, Model{ID: m.ID, Name: m.Name.String(), Summary: m.Summary.String(), Input: m.input()})
	}
	return out
}
