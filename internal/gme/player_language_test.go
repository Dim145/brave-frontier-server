package gme

// Batch B4 of the multilingual work (X14): the player's language, read, kept, and English as
// fallback.

import "testing"

func TestNormalizeLanguage(t *testing.T) {
	for in, want := range map[string]string{
		"fr": "fr", "FR": "fr", " fr ": "fr", "fr-FR": "fr", "fr_FR": "fr", "fr-FR,fr;q=0.9,en;q=0.8": "fr",
		"en": "en", "es-419": "es", "pt": "pt", "in": "id", "id": "id",
		"": "", "f": "", "fra": "", "12": "", "é": "", "*": "", "fr1": "", ";q=1": "",
	} {
		if got := NormalizeLanguage(in); got != want {
			t.Errorf("NormalizeLanguage(%q) = %q, want %q", in, got, want)
		}
	}
	// h7LYasNK first, then Accept-Language.
	for _, c := range []struct{ h7, accept, want string }{
		{"fr", "en", "fr"}, {"", "es-ES", "es"}, {"??", "pt", "pt"}, {"", "", ""}, {"en", "fr", "en"},
	} {
		if got := AnnouncedLanguage(c.h7, c.accept); got != c.want {
			t.Errorf("AnnouncedLanguage(%q, %q) = %q, want %q", c.h7, c.accept, got, c.want)
		}
	}
}

func TestPlayerLanguageKept(t *testing.T) {
	d := newTestDB(t)
	insertUser(t, d, "u-langue", "g-langue", 10)
	exec(t, d, "UPDATE user_info SET friend_id = '123456789' WHERE id = 'u-langue';")

	// Without a row: English, by the id as by the Friend ID.
	if l, err := PlayerLanguage(ctx, d, "u-langue"); err != nil || l != "en" {
		t.Fatalf("without a row: %q %v", l, err)
	}
	if l, err := PlayerLanguageByFriendID(ctx, d, "123456789"); err != nil || l != "en" {
		t.Fatalf("without a row, Friend ID: %q %v", l, err)
	}

	// Kept, then rewritten only when it changes.
	if w, err := RecordPlayerLanguage(ctx, d, "u-langue", "fr"); err != nil || !w {
		t.Fatalf("first language: %v %v", w, err)
	}
	if w, err := RecordPlayerLanguage(ctx, d, "u-langue", "fr"); err != nil || w {
		t.Fatalf("same language rewritten: %v %v", w, err)
	}
	if l, _ := PlayerLanguage(ctx, d, "u-langue"); l != "fr" {
		t.Fatalf("language kept: %q", l)
	}
	if l, _ := PlayerLanguageByFriendID(ctx, d, "123456789"); l != "fr" {
		t.Fatalf("by the Friend ID: %q", l)
	}
	if w, err := RecordPlayerLanguage(ctx, d, "u-langue", "es"); err != nil || !w {
		t.Fatalf("change: %v %v", w, err)
	}
	if l, _ := PlayerLanguage(ctx, d, "u-langue"); l != "es" {
		t.Fatalf("after change: %q", l)
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM player_languages;").At(0).Int64("n"); n != 1 {
		t.Fatalf("%d rows, one expected", n)
	}

	// Nothing written without a player or without a language; unknown or empty Friend ID:
	// English.
	if w, _ := RecordPlayerLanguage(ctx, d, "", "fr"); w {
		t.Fatal("written without a player")
	}
	if w, _ := RecordPlayerLanguage(ctx, d, "u-langue", ""); w {
		t.Fatal("written without a language")
	}
	for _, id := range []string{"", "999999999"} {
		if l, err := PlayerLanguageByFriendID(ctx, d, id); err != nil || l != "en" {
			t.Fatalf("Friend ID %q: %q %v", id, l, err)
		}
	}
	// A damaged value in the database: English.
	exec(t, d, "UPDATE player_languages SET lang = 'x' WHERE user_id = 'u-langue';")
	if l, _ := PlayerLanguage(ctx, d, "u-langue"); l != "en" {
		t.Fatalf("damaged value: %q", l)
	}
}
