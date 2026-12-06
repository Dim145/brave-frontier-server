package web

// Cost of the Markdown rendering (batch 128, review 5-06): a text made of "[" without "]" made
// parseLink rescan the whole rest of the line for each "[" (64 KiB: 2 s per render).

import (
	"strings"
	"testing"
	"time"
)

// fastest returns the shortest of three measurements of the rendering of src.
func fastest(src string) time.Duration {
	best := time.Duration(1<<63 - 1)
	for range 3 {
		start := time.Now()
		_ = Markdown(src)
		if d := time.Since(start); d < best {
			best = d
		}
	}
	return best
}

func TestMarkdownBracketsLinear(t *testing.T) {
	big := fastest(strings.Repeat("[", maxMarkdown))
	small := fastest(strings.Repeat("[", maxMarkdown/4))
	ratio := float64(big) / float64(small+1)
	t.Logf("64 KiB of \"[\": %v; 16 KiB: %v (ratio %.1f for 4 times more text)", big, small, ratio)
	// Linear: a ratio close to 4; quadratic: 16.
	if ratio > 10 || big > time.Second {
		t.Fatalf("Markdown rendering of 64 KiB: %v, ratio %.1f to the text 4 times shorter (want linear)", big, ratio)
	}
}

func TestMarkdownLinkBounded(t *testing.T) {
	short := "[" + strings.Repeat("a", 200) + "](/x)"
	if got := string(Markdown(short)); !strings.Contains(got, `<a href="/x">`) {
		t.Fatalf("short link: %s", got)
	}
	long := "[" + strings.Repeat("a", 2*maxLinkText) + "](/x)"
	if got := string(Markdown(long)); strings.Contains(got, "<a ") {
		t.Fatalf("a link text of %d bytes stays a link: the search for \"]\" is not bounded", 2*maxLinkText)
	}
}
