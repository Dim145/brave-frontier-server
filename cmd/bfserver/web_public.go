package main

// Public site (batch W12, docs/web/public-site.md): what internal/webpublic reads from the
// server. The in-memory catalogue (batch W2) gives the gates, the units, the week and the
// calendar; the visible announcements come from the game (news/posts.json, hot-reloaded); the
// editable texts of web_content (batch W9) are read in one go; the unit images come from the
// content (BF_ASSETS_DIRS). The bounties (internal/bounty) are read from the database in one
// go, and the automatic section of their page lists what the server knows of its own gaps
// (publicGaps). Read only: nothing here changes a game response.

import (
	"context"
	"html"
	"html/template"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/bounty"
	"bfserver/internal/catalog"
	"bfserver/internal/content"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/web"
	"bfserver/internal/webadmin/news"
	"bfserver/internal/webpublic"
)

// publicSiteConfig returns the configuration of the public site.
func publicSiteConfig(eng *web.Engine, cs *content.Store, info *webInfo, cfg settings, log *slog.Logger) webpublic.Config {
	texts := news.NewTexts(info.db, nil)
	c := webpublic.Config{Engine: eng, Lang: cfg.Web.Lang, Log: log, TrustedProxies: cfg.Web.TrustedProxies, BaseURL: cfg.WebBaseURL,
		Catalog: catalog.Current, DefaultText: news.DefaultText, News: publicNews, PowerFile: cfg.Web.PowerFile,
		PowerSource: cfg.Web.PowerSource, PowerSourceURL: cfg.Web.PowerSourceURL,
		Status: func(ctx context.Context) webpublic.Status {
			daily, weekly := nextResets(time.Now().Unix())
			return webpublic.Status{Players: countPlayers(ctx, info.db), Sessions: info.sessionCount(),
				StartedAt: info.startedAt.Unix(), NextDaily: daily, NextWeekly: weekly,
				Active24h: activePlayers24h(ctx, info.db)} // batch W2 (web_catalog.go)
		},
		Texts: func(ctx context.Context) ([]webpublic.StoredText, error) {
			rows, err := texts.Stored(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]webpublic.StoredText, 0, len(rows))
			for _, r := range rows {
				out = append(out, webpublic.StoredText{Key: r.Key, Lang: r.Lang, Title: r.Title, Body: r.Body})
			}
			return out, nil
		}}
	if cs != nil {
		c.Images = cs
	}
	c.Bounties = bounty.NewStore(info.db, nil).List
	c.Gaps = func() webpublic.Gaps { return publicGaps(catalog.Current(), cs, catalog.ServerMissionLive().Archived) }
	return c
}

// publicGaps returns what the server itself knows of its gaps, for the automatic section of
// the public site's bounties. Everything comes from the server's memory: the record of
// requested and missing files (content.Store.Misses) and the files served by a stand-in
// (content.Store.StandIns, extension X42), the mission catalogue and archive, the index of
// content file names built at startup. No read of the database or the disk.
//   - a mission without battle: a mission_mst row that neither the archive nor a hand-made
//     battle serves (archived);
//   - a unit with a missing image: a named unit without thumbnail, without artwork or without
//     battle sprite (its sprite sheet, in one piece or in two pages, and its composition).
func publicGaps(snap *catalog.Snapshot, cs *content.Store, archived func(id int32) bool) webpublic.Gaps {
	var g webpublic.Gaps
	if cs != nil {
		g.Misses, g.ArtKnown = cs.Misses(), true
		// Extension X42: a file served by a stand-in is still wanted.
		for _, si := range cs.StandIns() {
			g.StandIns = append(g.StandIns, webpublic.GapStandIn{Path: si.Path, Kind: si.Kind})
		}
	}
	if snap == nil {
		return g
	}
	if archived != nil {
		for _, m := range snap.Missions() {
			g.Missions++
			if !archived(m.ID) {
				g.NoBattle = append(g.NoBattle, webpublic.GapMission{ID: m.ID, Name: m.Name})
			}
		}
	}
	for _, u := range snap.Units() {
		if catalog.PlaceholderName(u.Name) {
			continue // a unit without a name is not shown by the site
		}
		g.Units++
		if cs == nil {
			continue
		}
		id := strconv.Itoa(int(u.ID))
		gu := webpublic.GapUnit{ID: u.ID, Name: u.Name,
			Thumb: !cs.HasName("unit_ills_thum_" + id + ".png"),
			Full:  !cs.HasName("unit_ills_full_" + id + ".png"),
			Sprite: !cs.HasName("unit_cgg_"+id+".csv") ||
				!(cs.HasName("unit_anime_"+id+".png") || cs.HasName("unit_anime_"+id+"_L.png"))}
		if gu.Thumb || gu.Full || gu.Sprite {
			g.NoArt = append(g.NoArt, gu)
		}
	}
	return g
}

// publicNews returns the announcements visible on the public site, in game order, with their
// French version when it is whole.
func publicNews(now time.Time) []webpublic.Post {
	_, posts := gmeboot.NewsBoard(uint64(max(now.Unix(), 0)))
	out := make([]webpublic.Post, 0, len(posts))
	for _, p := range posts {
		post := webpublic.Post{ID: p.ID, Title: p.Title, Start: gmeboot.ParseNewsTime(p.Start), Body: publicNewsBody(p)}
		if p.French() {
			fr := p.In("fr")
			post.TitleFR, post.BodyFR = fr.Title, publicNewsBody(fr)
		}
		out = append(out, post)
	}
	return out
}

var newsTagRe = regexp.MustCompile(`<[^>]*>`)

// publicNewsBody returns the body of an announcement on the public site. The article written by
// the admin (batch W9) gives its restricted Markdown, rendered safe. For any other
// announcement, the site takes no HTML: the announcement's text, escaped, or failing that the
// text of its HTML with the tags removed.
func publicNewsBody(p gmeboot.NewsPost) template.HTML {
	if b, ok := newsArticleBody(p); ok {
		return b
	}
	text := strings.ReplaceAll(p.Body, "\r", "")
	if strings.TrimSpace(text) == "" {
		text = html.UnescapeString(newsTagRe.ReplaceAllString(p.HTML, " "))
		text = strings.Join(strings.Fields(text), " ")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return template.HTML("<p>" + strings.ReplaceAll(template.HTMLEscapeString(text), "\n", "<br>") + "</p>")
}
