package web

import "testing"

func TestFrenchSpaces(t *testing.T) {
	const nb, nnb = "\u00a0", "\u202f"
	for _, tc := range []struct{ in, want string }{
		{"Statut : ouvert", "Statut" + nb + ": ouvert"},
		{"Un ; deux", "Un" + nnb + "; deux"},
		{"Vraiment ?", "Vraiment" + nnb + "?"},
		{"Merci !", "Merci" + nnb + "!"},
		{"« Avis de recherche »", "«" + nnb + "Avis de recherche" + nnb + "»"},
		// Not a breakable space next to a mark: unchanged.
		{"GQ: 12", "GQ: 12"},
		{"Voir https://example.org/a?b=c !", "Voir https://example.org/a?b=c" + nnb + "!"},
		{"Liste\t: x", "Liste\t: x"},
		{"Fin\n! x", "Fin\n! x"},
		// Already no-break: unchanged.
		{"Statut" + nb + ": ouvert ?", "Statut" + nb + ": ouvert" + nnb + "?"},
		// A code span and a link address are copied untouched.
		{"Tapez `a : b ?` puis entrée !", "Tapez `a : b ?` puis entrée" + nnb + "!"},
		{"[Le salon ?](https://example.org/x) : oui", "[Le salon" + nnb + "?](https://example.org/x)" + nb + ": oui"},
		{"[x](/p/a?b=c)", "[x](/p/a?b=c)"},
		// An unclosed backtick is a plain character.
		{"un ` seul ?", "un ` seul" + nnb + "?"},
		{"", ""},
	} {
		got := FrenchSpaces(tc.in)
		if got != tc.want {
			t.Errorf("FrenchSpaces(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if again := FrenchSpaces(got); again != got {
			t.Errorf("FrenchSpaces is not stable on %q: %q", got, again)
		}
	}
	// What the function leaves is what the catalogue test accepts.
	if mark := BreakableFrenchSpace(FrenchSpaces("« Oui ? Non ! Peut-être ; voir : ici »")); mark != "" {
		t.Errorf("breakable space left before %q", mark)
	}
}
