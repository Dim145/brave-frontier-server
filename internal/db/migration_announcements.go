package db

// Announcements of the web admin (22122026_Announcements, internal/announce,
// docs/web/news.md): one row per announcement made by the journey "Announce something".
//   - state: draft, publishing (being written), published;
//   - post_id: the announcement of news/posts.json it became (0: none);
//   - news, push: where it goes (the news of the game and of the site; the phones);
//   - image: path under content/, shown by the admin only; link: added at the end of the text;
//   - start_at: 0 for "at once"; end_at: 0 for no end; Unix seconds;
//   - push_state: "" (none), scheduled, sending, sent, failed, cancelled; push_at: when it
//     goes out; push_report: the counts of push.Report, JSON; push_error: why it failed.
//
// AUTOINCREMENT: an id is never given twice, a link to a deleted draft leads nowhere.

func createAnnouncements(p *migrationClient) {
	p.execSqlSync(
		"CREATE TABLE IF NOT EXISTS admin_announcements(" +
			"id INTEGER PRIMARY KEY AUTOINCREMENT," +
			"state TEXT NOT NULL DEFAULT 'draft'," +
			"post_id INTEGER NOT NULL DEFAULT 0," +
			"title TEXT NOT NULL DEFAULT ''," +
			"body TEXT NOT NULL DEFAULT ''," +
			"image TEXT NOT NULL DEFAULT ''," +
			"link TEXT NOT NULL DEFAULT ''," +
			"news INTEGER NOT NULL DEFAULT 1," +
			"push INTEGER NOT NULL DEFAULT 0," +
			"push_title TEXT NOT NULL DEFAULT ''," +
			"push_text TEXT NOT NULL DEFAULT ''," +
			"push_category TEXT NOT NULL DEFAULT 'event'," +
			"start_at INTEGER NOT NULL DEFAULT 0," +
			"end_at INTEGER NOT NULL DEFAULT 0," +
			"push_state TEXT NOT NULL DEFAULT ''," +
			"push_at INTEGER NOT NULL DEFAULT 0," +
			"push_report TEXT NOT NULL DEFAULT '{}'," +
			"push_error TEXT NOT NULL DEFAULT ''," +
			"created_at INTEGER NOT NULL DEFAULT 0," +
			"updated_at INTEGER NOT NULL DEFAULT 0," +
			"published_at INTEGER NOT NULL DEFAULT 0," +
			"author TEXT NOT NULL DEFAULT '');",
	)
	p.execSqlSync("CREATE INDEX IF NOT EXISTS admin_announcements_push ON admin_announcements(push_state, push_at);")
}
