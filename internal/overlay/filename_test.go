package overlay

import "testing"

// The export file name carries no character that would break out of Content-Disposition.
func TestSafeFileName(t *testing.T) {
	for in, want := range map[string]string{
		"server-gacha":         "server-gacha",
		`server-a";x=y`:        "server-a__x_y",
		"server-mst-éa b.json": "server-mst-_a_b.json",
		"server-tuning_v2.1":   "server-tuning_v2.1",
	} {
		if got := safeFileName(in); got != want {
			t.Errorf("safeFileName(%q) = %q, want %q", in, got, want)
		}
	}
}
