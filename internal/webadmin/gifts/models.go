package gifts

// Campaign templates: pre-filled gifts, text and target, which you review and adjust in
// the form before saving the draft. Nothing goes out from a template without going
// through the draft and its preview.

import (
	"bfserver/internal/admincore"
	"bfserver/internal/i18n"
)

// model is a campaign template. Its name, summary and title are messages: a campaign created
// from it gets its title in the language of the admin who creates it.
type model struct {
	ID      string
	Name    i18n.Msg
	Icon    string
	Summary i18n.Msg // what the template pre-fills, in one sentence
	Title   i18n.Msg
	Text    string // Presents box text (the game is in English)
	Rewards []admincore.CampaignReward
	Target  admincore.CampaignTarget
}

// models: outage compensation, event gift.
var models = []model{
	{ID: "outage", Name: tr.N("Outage compensation"), Icon: "shield-alert",
		Summary: tr.N("After an outage or a maintenance: 3 gems, 50,000 zel and 10,000 karma to the players active in the last 30 days."),
		Title:   tr.N("Outage compensation"),
		Text:    "Sorry for the downtime! Thank you for your patience.",
		Rewards: []admincore.CampaignReward{{Type: "gems", Count: 3}, {Type: "zel", Count: 50000}, {Type: "karma", Count: 10000}},
		Target:  admincore.CampaignTarget{ActiveDays: 30}},
	{ID: "event", Name: tr.N("Event gift"), Icon: "party-popper",
		Summary: tr.N("To celebrate an event: 1 gem, 1 summon ticket and 100,000 zel to all players."),
		Title:   tr.N("Event gift"),
		Text:    "Happy event! A gift from the team, enjoy.",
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

// input is the input the template pre-fills, its title in lang.
func (m model) input(lang string) admincore.CampaignInput {
	return admincore.CampaignInput{Title: m.Title.In(lang), Description: m.Text,
		Rewards: append([]admincore.CampaignReward(nil), m.Rewards...), Target: m.Target}
}

// Model is a campaign template, as seen by the MCP server (batch 131b): the same templates
// as the "New campaign" page, their texts in English.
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
		out = append(out, Model{ID: m.ID, Name: m.Name.String(), Summary: m.Summary.String(), Input: m.input("en")})
	}
	return out
}
