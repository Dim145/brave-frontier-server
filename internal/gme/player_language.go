package gme

// Go extension (multilingual, batch B4; docs/intended-deviations.md X14): the game language of each
// player, kept on the server side.
//
// The client announces it at each Initialize: h7LYasNK (InitializeRequest::createBody, the
// game's target language) and the Accept-Language header of every game request
// (GameScene::accessPhp). The original client always sends "en"; the client patched with
// --language sends the chosen language (the phone's at first launch, then the one from the
// options). The server keeps it in player_languages (one row per player, written only when
// it changes); the in-game pages follow it (internal/webgame). Without a row, or for a
// language without texts: English.

import (
	"context"
	"strings"
	"time"

	"bfserver/internal/db"
)

// DefaultLanguage is the fallback language, that of the original game.
const DefaultLanguage = "en"

// NormalizeLanguage returns the two-letter language code of a client value ("fr", "fr-FR",
// "fr_FR", "FR", or an Accept-Language header "fr-FR,fr;q=0.9,en;q=0.8": its first
// language); "in", the old Java code for Indonesian, becomes "id"; "" for an empty value or
// one that does not have this form.
func NormalizeLanguage(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, ",;"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if i := strings.IndexAny(s, "-_"); i >= 0 {
		s = s[:i]
	}
	if len(s) != 2 {
		return ""
	}
	s = strings.ToLower(s)
	if s[0] < 'a' || s[0] > 'z' || s[1] < 'a' || s[1] > 'z' {
		return ""
	}
	if s == "in" {
		return "id"
	}
	return s
}

// AnnouncedLanguage returns the language an Initialize request announces: h7LYasNK,
// otherwise the Accept-Language header; "" if neither gives one.
func AnnouncedLanguage(currentLanguage, acceptLanguage string) string {
	if l := NormalizeLanguage(currentLanguage); l != "" {
		return l
	}
	return NormalizeLanguage(acceptLanguage)
}

// RecordPlayerLanguage keeps the language lang (already normalized) of the player userID;
// the row is written only if it changes. Returns true if it was written.
func RecordPlayerLanguage(ctx context.Context, database db.Database, userID, lang string) (bool, error) {
	if userID == "" || lang == "" {
		return false, nil
	}
	res, err := database.Exec(ctx, "SELECT lang FROM player_languages WHERE user_id = $1;", userID)
	if err != nil {
		return false, err
	}
	if !res.Empty() && res.At(0).String("lang") == lang {
		return false, nil
	}
	if _, err := database.Exec(ctx,
		"INSERT INTO player_languages(user_id, lang, updated_at) VALUES($1, $2, $3)"+
			" ON CONFLICT(user_id) DO UPDATE SET lang = excluded.lang, updated_at = excluded.updated_at;",
		userID, lang, time.Now().Unix()); err != nil {
		return false, err
	}
	return true, nil
}

// PlayerLanguage returns the kept language of the player userID; DefaultLanguage without a
// row.
func PlayerLanguage(ctx context.Context, database db.Database, userID string) (string, error) {
	res, err := database.Exec(ctx, "SELECT lang FROM player_languages WHERE user_id = $1;", userID)
	if err != nil || res.Empty() {
		return DefaultLanguage, err
	}
	if l := NormalizeLanguage(res.At(0).String("lang")); l != "" {
		return l, nil
	}
	return DefaultLanguage, nil
}

// PlayerLanguageByFriendID returns the kept language of the player whose public Friend ID
// is friendID (the in-game pages receive it as a parameter); DefaultLanguage without a
// player or without a row. The Friend ID is public: it only chooses a display language.
func PlayerLanguageByFriendID(ctx context.Context, database db.Database, friendID string) (string, error) {
	if friendID == "" {
		return DefaultLanguage, nil
	}
	res, err := database.Exec(ctx,
		"SELECT l.lang FROM user_info u JOIN player_languages l ON l.user_id = u.id WHERE u.friend_id = $1;", friendID)
	if err != nil || res.Empty() {
		return DefaultLanguage, err
	}
	if l := NormalizeLanguage(res.At(0).String("lang")); l != "" {
		return l, nil
	}
	return DefaultLanguage, nil
}
