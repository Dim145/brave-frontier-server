package webadmin

import (
	"net/http/httptest"
	"testing"
)

// TestLegacyFilterValues: a bookmarked filter with a former French value answers with the
// address of its English value, for one release: the raid room states of /challenges/raids
// (renamed in R4b). A current value gets no redirect.
func TestLegacyFilterValues(t *testing.T) {
	for _, c := range []struct{ from, to string }{
		{"/challenges/raids?state=salon", "/challenges/raids?state=lobby"},
		{"/challenges/raids?state=course", "/challenges/raids?state=run"},
		{"/challenges/raids?state=resultat", "/challenges/raids?state=result"},
		{"/challenges/raids?state=abandonnee", "/challenges/raids?state=abandoned"},
		{"/challenges/raids?state=fermee", "/challenges/raids?state=closed"},
		{"/challenges/raids?state=run", ""},
	} {
		if got := LegacyTarget(httptest.NewRequest("GET", c.from, nil)); got != c.to {
			t.Errorf("%s: redirect %q, want %q", c.from, got, c.to)
		}
	}
}
