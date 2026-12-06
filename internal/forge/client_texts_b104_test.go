package forge

// Batch 104 of the multilingual work: the two optional sections of client_texts.json,
// "added" (keys that a dictionary lacks, extension of X13: the three energy keys) and
// "server" (the texts of our server, X14); without them, nothing changes (the other tests).

import (
	"strings"
	"testing"
)

const ctBatch104 = `{"format": 1, "language": "fr", "texts": {
	"sgtext_en": {"BACK": "Retour", "ENERGY_FULL": "Énergie déjà pleine.", "ENERGY_USE": "Utiliser <param=gem_use_count> gemme(s)."}},
	"added": {"sgtext_en": {"ENERGY_FULL": "Energy is already full.", "ENERGY_USE": "Use <param=gem_use_count> Gem(s).", "ENERGY_NONE": "No Gems."}},
	"server": {"Invalid claim": "Demande de récompense invalide", "Login Bonus Day {itoa(row.Day)}": "Bonus de connexion, jour {itoa(row.Day)}",
		"Unable to handle request: \"{id}\", Error: \"{texte}\"": "Impossible de traiter la requête « {id} », erreur : « {texte} »",
		"Invalid gacha request": "Requête d'invocation invalide", "{gateName} reward": "Récompense : {gateName}",
		"Grand Quest reward": "Récompense de Grande quête", "Gems": "Gemmes"}}`

func TestClientTextsAddedAndServer(t *testing.T) {
	l := ctMakeLayout(t)
	st := ctBoot(t, l, ctBatch104, "fr")
	if !st.Applied || st.Added != 3 || st.Server != 7 || st.Texts != 3 {
		t.Fatalf("status: %+v", st)
	}
	if v := ValidateClientTexts([]byte(ctBatch104), l.src("fr")); v.Error != "" {
		t.Fatalf("dry-run verdict: %q", v.Error)
	}

	// The published dictionary: the dump's lines unchanged, then the added keys, sorted, the
	// English in the first six values, the French (or the English) as seventh.
	pub := ClientTextsDictionaries()["sgtext_en_338.zip"]
	b, ok := ClientTextsZip("/content/sgtext/" + pub)
	if !ok {
		t.Fatalf("dictionary %q not served", pub)
	}
	_, _, text := ctUnzip(t, b)
	line := func(key, en, fr string) string { return key + strings.Repeat("^"+en, 6) + "^" + fr }
	wantEnd := "BACK^Back again^th5^id5^vi5^es5^pt5^Retour\n" +
		line("ENERGY_FULL", "Energy is already full.", "Énergie déjà pleine.") + "\n" +
		line("ENERGY_NONE", "No Gems.", "No Gems.") + "\n" +
		line("ENERGY_USE", "Use <param=gem_use_count> Gem(s).", "Utiliser <param=gem_use_count> gemme(s).") + "\n"
	if !strings.HasSuffix(text, wantEnd) || !strings.HasPrefix(text, "sgtext_en^^^^^^^\nBACK^Back^th1^id1^vi1^es1^pt1^Retour\n") {
		t.Fatalf("published dictionary:\n%s", text)
	}
	if got, ok := ClientTextForEnglish("fr", "Energy is already full."); !ok || got != "Énergie déjà pleine." {
		t.Errorf("English of an added key: %q %v", got, ok)
	}

	// The server texts: exact, then patterns from the most specific to the least specific.
	for en, want := range map[string]string{
		"Invalid claim":      "Demande de récompense invalide",
		"Login Bonus Day 4":  "Bonus de connexion, jour 4",
		"Grand Quest reward": "Récompense de Grande quête", // exact, not "{gateName} reward"
		"Vortex reward":      "Récompense : Vortex",
		"Gems":               "Gemmes",
		`Unable to handle request: "Xy12", Error: "Invalid gacha request"`: "Impossible de traiter la requête « Xy12 », erreur : « Requête d'invocation invalide »",
		`Unable to handle request: "Xy12", Error: "Something new"`:         "Impossible de traiter la requête « Xy12 », erreur : « Something new »",
	} {
		if got, ok := ServerTextFor("fr", en); !ok || got != want {
			t.Errorf("server %q: %q %v, want %q", en, got, ok, want)
		}
	}
	for _, en := range []string{"", "Nothing here", "Login Bonus Day", " reward"} {
		if got, ok := ServerTextFor("fr", en); ok {
			t.Errorf("server %q: %q", en, got)
		}
	}
	if _, ok := ServerTextFor("en", "Invalid claim"); ok {
		t.Error("another language")
	}

	// Without a file: nothing.
	ctBoot(t, l, "", "fr")
	if _, ok := ServerTextFor("fr", "Invalid claim"); ok {
		t.Error("server text without a file")
	}
}

func TestClientTextsAddedAndServerRefused(t *testing.T) {
	l := ctMakeLayout(t)
	base := `{"format": 1, "language": "fr", "texts": {"sgtext_en": {"BACK": "Retour"}}, `
	for _, c := range []struct{ name, tail, want string }{
		{"key already there", `"added": {"sgtext_en": {"KEEP": "Keep"}}}`, "already has"},
		{"missing dictionary", `"added": {"sgtext_zz": {"A": "a"}}}`, "added names sgtext_zz"},
		{"key shape", `"added": {"sgtext_en": {"A-B": "a"}}}`, "letters, digits and _"},
		{"empty English", `"added": {"sgtext_en": {"NEW": " "}}}`, "is empty"},
		{"empty section", `"added": {}}`, "non-empty"},
		{"server values", `"server": {"Day {n}": "Jour"}}`, "values"},
		{"server placeholders", `"server": {"A<br>B": "A B"}}`, "placeholders"},
		{"empty server text", `"server": {"A": ""}}`, "is empty"},
		{"unknown key", `"other": 1}`, "Unknown top-level key"},
	} {
		v := ValidateClientTexts([]byte(base+c.tail), l.src("fr"))
		if !strings.Contains(v.Error, c.want) {
			t.Errorf("%s: %q, want %q", c.name, v.Error, c.want)
		}
	}
	// The French of an added key keeps the placeholders of its English.
	bad := `{"format": 1, "language": "fr", "texts": {"sgtext_en": {"NEW": "Sans gabarit"}}, "added": {"sgtext_en": {"NEW": "With <br> tag"}}}`
	if v := ValidateClientTexts([]byte(bad), l.src("fr")); !strings.Contains(v.Error, "placeholders") {
		t.Errorf("placeholders of an added key: %q", v.Error)
	}
}
