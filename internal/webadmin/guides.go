package webadmin

// Guides: a character of the game per domain, in the header band, who says one useful line. A
// page can give its own (Guide), or do without (NoGuide: a serious error, a confirmation of
// deletion). A guide never stands before an action and there is one per screen.

import (
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

// guideNames are the characters (keys of internal/web/adminart.go), named as in the game.
var guideNames = map[string]string{"lin": "Lin", "karl": "Karl", "tilith": "Tilith", "elise": "Elise", "noel": "Noel", "seria": "Seria"}

// guides are the guides by domain: the character and the line said when the page gives none.
var guides = map[string]struct {
	who  string
	line i18n.Msg
}{
	"home":       {"lin", tr.N("Press Ctrl K and say what you want to do, for example \"news\" or \"gates\".")},
	"players":    {"lin", tr.N("Look a player up with a name, an id or a Friend ID. Every change you make is kept in the log.")},
	"talk":       {"lin", tr.N("Read your text in the preview before you publish it: players see it word for word.")},
	"server":     {"noel", tr.N("What you save is kept with its previous version: you can always go back.")},
	"missions":   {"karl", tr.N("Times are the server's. Yours shows next to it.")},
	"gates":      {"tilith", tr.N("The rates of a gate must add up to one hundred percent. Check before you write: nothing changes until you do.")},
	"events":     {"tilith", tr.N("An event changes on Monday at midnight, server time. Prepare the next one before.")},
	"gifts":      {"elise", tr.N("Nothing goes out before the last step. You can read everything again.")},
	"economy":    {"elise", tr.N("A change of price is for the next purchases. The past ones do not change.")},
	"create":     {"noel", tr.N("Start from something close to your idea: its values serve as a model.")},
	"challenges": {"seria", tr.N("Prepare the rewards before the season changes.")},
}

// guideOf returns the guide of a domain, nil if unknown.
func guideOf(c *Ctx, domain string) *web.Guide {
	g, ok := guides[domain]
	if !ok {
		return nil
	}
	return &web.Guide{Key: g.who, Name: guideNames[g.who], Line: c.Text(g.line)}
}

// Guide makes the page's guide say line instead of the line of its domain, with an expression
// (web.MoodNeutral, web.MoodHappy after a success, web.MoodWorried before a point to check).
// line is already in the reader's language (c.T). Without a guide on the page, nothing.
func Guide(p *web.Page, line, mood string) {
	if sh, ok := p.Shell.(*web.AdminShell); ok && sh.Guide != nil {
		sh.Guide.Line, sh.Guide.Mood = line, mood
	}
}

// NoGuide removes the guide: a serious error, a confirmation of deletion.
func NoGuide(p *web.Page) {
	if sh, ok := p.Shell.(*web.AdminShell); ok {
		sh.Guide = nil
	}
}
