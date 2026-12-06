package handlers

// Multilingual batch 104 (X14): our server's texts (rejections, errors, gift messages, daily
// tasks) in the request's language, from the batch's "server" section; in English, with no
// file or no translation: as they are.

import (
	"context"
	"testing"

	"bfserver/internal/forge"
	"bfserver/internal/packets"
)

func TestLocalizedServerTexts(t *testing.T) {
	forge.ResetClientTextsForTest()
	t.Cleanup(forge.ResetClientTextsForTest)
	fr := WithRequestLanguage(context.Background(), "fr-FR,fr;q=0.9")
	en := WithRequestLanguage(context.Background(), "en")

	// No file: as is.
	if got := LocalizedText(fr, "Invalid claim"); got != "Invalid claim" {
		t.Fatalf("without a file: %q", got)
	}

	restore := forge.SetServerTextsForTest("fr", map[string]string{
		"Invalid claim":                            "Demande de récompense invalide",
		"Login Bonus Day {itoa(row.Day)}":          "Bonus de connexion, jour {itoa(row.Day)}",
		"Quest Explorer":                           "Explorateur de quêtes",
		"Complete {n} Missions in {zone} & {zone}": "Terminer {n} missions dans {zone} et {zone}",
		"Gems":                        "Gemmes",
		"You have no Raid Orbs left.": "Vous n'avez plus d'orbes de raid.",
	})
	t.Cleanup(restore)
	for _, c := range []struct {
		ctx       context.Context
		msg, want string
	}{
		{fr, "Invalid claim", "Demande de récompense invalide"},
		{fr, "Login Bonus Day 4", "Bonus de connexion, jour 4"},
		{fr, "Unknown text", "Unknown text"},
		{en, "Invalid claim", "Invalid claim"}, // original client, bfdiff
		{context.Background(), "Invalid claim", "Invalid claim"},
		{WithRequestLanguage(context.Background(), "es"), "Invalid claim", "Invalid claim"},
	} {
		if got := LocalizedText(c.ctx, c.msg); got != c.want {
			t.Errorf("%q: %q, want %q", c.msg, got, c.want)
		}
	}
	// A rejection: the official text first (none here), then the server's.
	if got := localizedRefusal(fr, "You have no Raid Orbs left."); got != "Vous n'avez plus d'orbes de raid." {
		t.Errorf("rejection: %q", got)
	}
	if got := localizedRefusal(en, "You have no Raid Orbs left."); got != "You have no Raid Orbs left." {
		t.Errorf("rejection in English: %q", got)
	}

	// Daily tasks: names and sentences; batches: the name only (an item's description is
	// content).
	tasks := []packets.DailyTaskMst{{Title: "Quest Explorer", Desc: "Complete 3 Missions in Mistral & Lizeria"}}
	prizes := []packets.DailyTaskPrizeMst{{Title: "Gems", Desc: "Gems"}}
	LocalizeDailyTaskTables(en, tasks, prizes)
	if tasks[0].Title != "Quest Explorer" || prizes[0].Title != "Gems" {
		t.Fatalf("in English: %+v %+v", tasks, prizes)
	}
	LocalizeDailyTaskTables(fr, tasks, prizes)
	if tasks[0].Title != "Explorateur de quêtes" || tasks[0].Desc != "Terminer 3 missions dans Mistral et Lizeria" ||
		prizes[0].Title != "Gemmes" || prizes[0].Desc != "Gems" {
		t.Errorf("in French: %+v %+v", tasks, prizes)
	}
}
