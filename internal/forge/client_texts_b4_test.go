package forge

// Batch B4 of the multilingual work: the texts of the column in use, by key (public site)
// and by exact English (server rejections), taken from the file accepted at startup;
// nothing without a file.

import "testing"

func TestClientTextsLookups(t *testing.T) {
	l := ctMakeLayout(t)

	// Without a file: nothing.
	ctBoot(t, l, "", "fr")
	if ClientTextsFor("fr") != nil {
		t.Fatal("texts without a file")
	}
	if _, ok := ClientTextForEnglish("fr", "Back"); ok {
		t.Fatal("English without a file")
	}

	st := ctBoot(t, l, ctBatch, "es", "fr")
	if !st.Applied {
		t.Fatalf("status: %+v", st)
	}
	// By key: all the dictionaries of the file; another language: nothing.
	byKey := ClientTextsFor("fr")
	if byKey["BACK"] != "Retour" || byKey["DESC_POISON"] != "Les PV baissent à chaque tour.,Poison" || len(byKey) != 7 {
		t.Fatalf("by key: %v", byKey)
	}
	if ClientTextsFor("es") != nil || ClientTextsFor("") != nil {
		t.Fatal("a language without a column has texts")
	}
	// By exact English: that of the key's first line in the client's dictionary.
	for en, want := range map[string]string{
		"Back": "Retour", "Hello %d friends<br>!": "Bonjour %d amis<br> !", "HP decreases every turn.,Poison": "Les PV baissent à chaque tour.,Poison",
	} {
		if got, ok := ClientTextForEnglish("fr", en); !ok || got != want {
			t.Errorf("English %q: %q %v", en, got, ok)
		}
	}
	// A second line of the same key, an empty English, an unknown English, another language:
	// nothing.
	for _, en := range []string{"Back again", "", "Keep", "Nothing"} {
		if got, ok := ClientTextForEnglish("fr", en); ok {
			t.Errorf("English %q: %q", en, got)
		}
	}
	if _, ok := ClientTextForEnglish("es", "Back"); ok {
		t.Error("a language without a column")
	}
}
