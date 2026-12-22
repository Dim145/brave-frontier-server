package challenges

import (
	"os"
	"regexp"
	"testing"
)

// Every figure and every problem of internal/diag/health.go, and every verdict on the backups, has
// its texts.
func TestHealthTexts(t *testing.T) {
	src, err := os.ReadFile("../../diag/health.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`Figure\{Code: "([a-z_.]+)"`).FindAllStringSubmatch(string(src), -1) {
		if _, ok := figureTexts[m[1]]; !ok {
			t.Errorf("figure %s has no text", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`Finding\{Code: "([a-z_.]+)"`).FindAllStringSubmatch(string(src), -1) {
		if _, ok := problemTexts[m[1]]; !ok {
			t.Errorf("problem %s has no text", m[1])
		}
	}
	if src, err = os.ReadFile("../../diag/backups.go"); err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`"(backup\.[a-z_]+)"`).FindAllStringSubmatch(string(src), -1) {
		if _, ok := problemTexts[m[1]]; !ok && m[1] != "backup.ok" && m[1] != "backup.unknown" {
			t.Errorf("verdict %s has no text", m[1])
		}
	}
}
