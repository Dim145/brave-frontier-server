package webgame

// Editable texts of the pages (table web_content, batch W9): the text of the page (title and
// restricted Markdown), the server name, the disclaimer of the footer and the links. The
// source is Config.Texts; without it, or for a key without a text, a fallback text in
// English. The parameters of the request never enter these texts.

import (
	"context"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// pageText is the text of a page (Body in restricted Markdown, rendered by the template).
type pageText struct {
	Title string
	Body  string
}

// siteText is what every page shows in the footer, and the links.
type siteText struct {
	Name       string
	Disclaimer string
	SourceURL  string // source code of the server (AGPL § 13); "": no link
	DiscordURL string
}

// fallback holds the fallback texts (key -> title, body).
var fallback = map[string][2]string{
	"site.name":         {"", "Brave Frontier private server"},
	"footer.disclaimer": {"", "Unofficial fan server, not affiliated with gumi or Alim."},
	"page.terms": {"Terms of Use", "This is a free, non-commercial fan server.\n\n- Play fair: no cheats, no exploits, no harassment.\n" +
		"- An account that breaks these rules may be reset or removed.\n- The service comes with no warranty and may stop at any time."},
	"page.credits": {"Credits", "Brave Frontier © gumi Inc. and © Alim Co., Ltd. Game art and texts belong to their owners.\n\n" +
		"Server: decompfrontier, joppe2001 and bf-private-server, and this project."},
	"page.contact": {"Contact", "Reach the team of this server. Give your Friend ID: it helps us find your account."},
	"page.friend":  {"Invite a friend", "Share your Friend ID. Your friend adds you from Social › Add Friend."},
	"page.slots":   {"Brave Slots", "Line up the symbols of a row to win the prize shown for it. Prizes go to your gift box."},
}

// text returns the text in service of a key in the language lang, otherwise in English
// (batch B4: a text written in a single language stays visible), otherwise the fallback.
func (p *Pages) text(ctx context.Context, key, lang string) pageText {
	if p.cfg.Texts != nil {
		if title, body, ok := p.cfg.Texts(ctx, key, lang); ok {
			return pageText{Title: strings.TrimSpace(title), Body: body}
		}
		if lang != "en" {
			if title, body, ok := p.cfg.Texts(ctx, key, "en"); ok {
				return pageText{Title: strings.TrimSpace(title), Body: body}
			}
		}
	}
	f := fallback[key]
	return pageText{Title: f[0], Body: f[1]}
}

// site returns the footer and the links.
func (p *Pages) site(ctx context.Context, lang string) siteText {
	line := func(key string) string { return strings.TrimSpace(p.text(ctx, key, lang).Body) }
	return siteText{Name: line("site.name"), Disclaimer: line("footer.disclaimer"),
		SourceURL: httpURL(line("site.source_url")), DiscordURL: httpURL(line("site.discord_url"))}
}

// httpURL returns the address if it is absolute in http(s), "" otherwise.
func httpURL(s string) string {
	if len(s) > 512 {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return s
}

// clean returns a parameter shown as text: valid UTF-8, without control or formatting
// characters, spaces collapsed, at most limit characters. It is still escaped by the
// template: this cleaning only serves readability.
func clean(s string, limit int) string {
	if len(s) > 4*limit+64 {
		s = s[:4*limit+64]
	}
	s = strings.ToValidUTF8(s, "")
	var b strings.Builder
	space, n := false, 0
	for _, r := range s {
		if unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError {
			continue
		}
		if n >= limit {
			break
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// contactView is what the client sent, shown back to the player for support.
type contactView struct {
	Name   string // handle_name
	Device string // model
}

// contactFrom returns the values of Contact Us (contact_id, model, handle_name, player_id,
// friendId, os). player_id is the Friend ID; the Support of the title screen does not send
// friendId.
func contactFrom(q url.Values, v *view) *contactView {
	if v.FriendID == "" {
		v.FriendID = friendID(q.Get("player_id"))
	}
	c := &contactView{Name: clean(q.Get("handle_name"), 40), Device: clean(q.Get("model"), 60)}
	if v.FriendID == "" && c.Name == "" && c.Device == "" {
		return nil
	}
	return c
}
