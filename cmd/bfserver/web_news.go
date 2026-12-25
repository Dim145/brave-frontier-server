package main

// "News" module of the web admin (batch W9, docs/web/news.md): game announcements
// (news/posts.json, hot-reloaded), page and stylesheet, double preview (in-game page and data:
// page of NoticeInfo), game links (url_mst) and Links (banner_info_mst) by MST override, page
// texts (web_content). It writes through the overlay of batch W3 (overlayService, set by the
// factory of web_overlay.go: read when the routes are mounted, once all factories have run).

import (
	"html/template"
	"net/http"

	"bfserver/internal/announce"
	"bfserver/internal/forge"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/overlay"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/news"
	"bfserver/internal/webgame"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		cfg := d.Cfg
		mc := news.Config{Engine: d.Engine, DB: d.DB, Log: d.Log, BaseURL: cfg.WebBaseURL, Diag: newDiagnostics(d),
			ServiceFunc: func() *overlay.Service {
				if s := overlayService.Load(); s != nil {
					return s
				}
				return overlay.New(overlay.Config{Root: forge.BalanceRoot(), MstRoot: resolveDir(cfg.BaseDir, cfg.MstRoot),
					ArchiveRoot: resolveDir(cfg.BaseDir, cfg.ArchiveRoot), DB: d.DB, Log: d.Log, Sessions: d.Sessions,
					Commit: forge.ServerCommit()})
			}}
		if d.Game != nil {
			mc.Game = newsGameRenderer(d.Game)
		}
		if d.Content != nil {
			mc.HasContent = d.Content.Has
		}
		if d.Ctx != nil {
			// The notifications planned with an announcement.
			go announce.New(announce.Config{DB: d.DB, Overlay: overlayService.Load, Log: d.Log}).Run(d.Ctx)
		}
		return news.Module(mc)
	})
}

// newsGameRenderer is the preview of the game's announcements page: the same code as the
// served page (webgame, gamePosts), with the draft's announcements (shared rendering test:
// web_news_test.go).
func newsGameRenderer(game *webgame.Pages) news.GameRenderer {
	return func(w http.ResponseWriter, r *http.Request, lang string, page gmeboot.NewsPage, posts []gmeboot.NewsPost) {
		game.RenderNews(w, r, lang, func(_ uint64, lang string) (string, string, []webgame.Post) { return gamePosts(page, posts, lang) })
	}
}

// newsArticleBody returns the body of an announcement written by the admin, for the in-game
// page (gamePosts): its <article> fragment recognised exactly, the body in restricted Markdown
// rendered safe; false for hand-written HTML (shown as is).
func newsArticleBody(p gmeboot.NewsPost) (template.HTML, bool) {
	return news.ArticleBody(p.Title, p.Start, p.Body, p.HTML)
}
