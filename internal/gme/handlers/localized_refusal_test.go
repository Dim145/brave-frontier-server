package handlers

// Multilingual batch B4 (X14): a rejection shown to the player in their client's language, when
// the column in use has the official text of exactly this English; otherwise as is.

import (
	"context"
	"testing"

	"bfserver/internal/forge"
)

func TestLocalizedRefusal(t *testing.T) {
	const quest = "You cannot join this Quest."
	forge.ResetClientTextsForTest()
	t.Cleanup(forge.ResetClientTextsForTest)
	fr := WithRequestLanguage(context.Background(), "fr")

	// No column in use: as is.
	if got := localizedRefusal(fr, quest); got != quest {
		t.Fatalf("without column: %q", got)
	}

	restore := forge.SetClientTextsMapForTest("fr", nil, map[string]string{quest: "texte d'essai fr", "Back": "mot d'essai fr"})
	t.Cleanup(restore)
	for _, c := range []struct {
		accept, msg, want string
	}{
		{"fr", quest, "texte d'essai fr"},
		{"fr-FR,fr;q=0.9", quest, "texte d'essai fr"},
		{"en", quest, quest},                                 // original client, bfdiff
		{"", quest, quest},                                   // no header
		{"es", quest, quest},                                 // a language with no column
		{"fr", "Some other refusal.", "Some other refusal."}, // unknown English
		{"fr", "Back", "Back"},                               // a single word: as is
	} {
		if got := localizedRefusal(WithRequestLanguage(context.Background(), c.accept), c.msg); got != c.want {
			t.Errorf("Accept-Language %q, %q: %q, want %q", c.accept, c.msg, got, c.want)
		}
	}
	if got := localizedRefusal(context.Background(), quest); got != quest {
		t.Errorf("outside HTTP: %q", got)
	}
}
