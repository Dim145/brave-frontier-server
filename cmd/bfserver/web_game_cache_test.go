package main

import (
	"context"
	"testing"
	"time"
)

// The texts of the in-game pages are kept 30 s: an anonymous loop on a page does not make
// one SQL query per text and per request. The admin preview always rereads.
func TestGameTextsCached(t *testing.T) {
	reads := 0
	body := "un"
	read := func(context.Context, string, string) (string, string, bool) {
		reads++
		return "Titre", body, true
	}
	now := time.Unix(1_800_000_000, 0)
	texts := cachedTexts(read, gameTextsTTL, func() time.Time { return now })
	for i := 0; i < 100; i++ {
		if _, got, ok := texts(context.Background(), "page.terms", "en"); !ok || got != "un" {
			t.Fatalf("text: %q %v", got, ok)
		}
	}
	if reads != 1 {
		t.Fatalf("%d reads for 100 pages, want 1", reads)
	}
	body = "two"
	if _, got, _ := texts(context.Background(), "page.terms", "en"); got != "un" {
		t.Fatalf("text read again before 30 s: %q", got)
	}
	if _, got, _ := texts(freshTexts(context.Background()), "page.terms", "en"); got != "two" {
		t.Fatalf("admin preview: %q, want the text in the database", got)
	}
	now = now.Add(gameTextsTTL + time.Second)
	if _, got, _ := texts(context.Background(), "page.terms", "en"); got != "two" {
		t.Fatalf("after 30 s: %q", got)
	}
}
