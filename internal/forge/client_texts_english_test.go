package forge

// The optional "english" section of client_texts.json (2026-12-06, extension of X13): the
// English of a key that a dictionary already has, replaced in its first six values. The need:
// gumi's placeholders ("NA (Crystal of Reunion)") as the names of some Brave Bursts. Without
// the section, nothing changes (the other tests, and the log line below).

import (
	"strings"
	"testing"
)

const ctBatchEnglish = `{"format": 1, "language": "fr", "texts": {"sgtext_en": {"BACK": "Retour", "KEEP": "Garder"}},
	"added": {"sgtext_en": {"NEW_KEY": "New key"}},
	"english": {"sgtext_en": {"KEEP": "Keep it", "SHORT": "Brief", "LONG": "Long one"},
		"sgtext_BUFF_DESC": {"DESC_WEAK": "Defense goes down.,Weak"}}}`

func TestClientTextsEnglish(t *testing.T) {
	l := ctMakeLayout(t)
	st := ctBoot(t, l, ctBatchEnglish, "fr")
	if !st.Applied || st.English != 4 || st.Added != 1 || st.Texts != 2 {
		t.Fatalf("status: %+v", st)
	}
	if v := ValidateClientTexts([]byte(ctBatchEnglish), l.src("fr")); v.Error != "" {
		t.Fatalf("dry-run verdict: %q", v.Error)
	}
	dict := func(base string) string {
		t.Helper()
		pub := ClientTextsDictionaries()[base]
		b, ok := ClientTextsZip("/content/sgtext/" + pub)
		if !ok {
			t.Fatalf("dictionary %q not served", pub)
		}
		_, _, text := ctUnzip(t, b)
		return text
	}
	en := dict("sgtext_en_338.zip")
	for _, want := range []string{
		// The English in the first six values; the French of texts as seventh.
		"\nKEEP^Keep it^Keep it^Keep it^Keep it^Keep it^Keep it^Garder\n",
		// Without a French text, the English given is the seventh value too.
		"\nSHORT^Brief^Brief^Brief^Brief^Brief^Brief^Brief\n",
		// A line with more than six values keeps those after the sixth, after the seventh.
		"\nLONG^Long one^Long one^Long one^Long one^Long one^Long one^Long one^x6^x7^x8^x9^x10^x11^x12\n",
		// The other lines as before (BACK with its French), the added key at the end.
		"\nBACK^Back^th1^id1^vi1^es1^pt1^Retour\n",
		"\nHELLO^Hello %d friends<br>!^th2^id2^vi2^es2^pt2^Hello %d friends<br>!\r\n",
		"\nNEW_KEY^New key^New key^New key^New key^New key^New key^New key\n",
	} {
		if !strings.Contains(en, want) {
			t.Errorf("sgtext_en: no %q in\n%s", want, en)
		}
	}
	buff := dict("sgtext_BUFF_DESC_41.zip")
	if !strings.Contains(buff, "\r\nDESC_WEAK^Defense goes down.,Weak^Defense goes down.,Weak^Defense goes down.,Weak^"+
		"Defense goes down.,Weak^Defense goes down.,Weak^Defense goes down.,Weak^Defense goes down.,Weak\r\n") ||
		!strings.Contains(buff, "\r\nDESC_POISON^HP decreases every turn.,Poison^a^b^c^d^e^HP decreases every turn.,Poison\r\n") {
		t.Errorf("sgtext_BUFF_DESC:\n%s", buff)
	}
	// A French text of a replaced key is the translation of the English given.
	if got, ok := ClientTextForEnglish("fr", "Keep it"); !ok || got != "Garder" {
		t.Errorf("English given: %q %v", got, ok)
	}
	if _, ok := ClientTextForEnglish("fr", "Keep"); ok {
		t.Error("the replaced English still maps to the French")
	}

	// The version of a dictionary follows its content: another English, another version.
	first := ClientTextsDictionaries()["sgtext_en_338.zip"]
	ctBoot(t, l, strings.Replace(ctBatchEnglish, `"Brief"`, `"Briefer"`, 1), "fr")
	if again := ClientTextsDictionaries()["sgtext_en_338.zip"]; again == first {
		t.Errorf("same published name %q for another English", again)
	}
}

func TestClientTextsEnglishRefused(t *testing.T) {
	l := ctMakeLayout(t)
	base := `{"format": 1, "language": "fr", "texts": {"sgtext_en": {"BACK": "Retour"}}, `
	for _, c := range []struct{ name, tail, want string }{
		{"missing key", `"english": {"sgtext_en": {"NOPE": "Nope"}}}`, "does not have; a missing key goes in added"},
		{"bare line", `"english": {"sgtext_en": {"BARE": "Bare"}}}`, "no value (no ^)"},
		{"placeholders", `"english": {"sgtext_en": {"HELLO": "Hello friends!"}}}`, "the English it replaces has %d <br>"},
		{"missing dictionary", `"english": {"sgtext_zz": {"A": "a"}}}`, "english names sgtext_zz"},
		{"dictionary name", `"english": {"en": {"A": "a"}}}`, "not a dictionary name"},
		{"empty English", `"english": {"sgtext_en": {"KEEP": " "}}}`, "is empty"},
		{"line break", `"english": {"sgtext_en": {"KEEP": "a\nb"}}}`, "line break"},
		{"caret", `"english": {"sgtext_en": {"KEEP": "a^b"}}}`, "contains ^"},
		{"not text", `"english": {"sgtext_en": {"KEEP": 3}}}`, "must be the English text"},
		{"empty section", `"english": {}}`, "non-empty"},
		{"empty dictionary", `"english": {"sgtext_en": {}}}`, "non-empty"},
		{"added and english", `"added": {"sgtext_en": {"NEW": "New"}}, "english": {"sgtext_en": {"NEW": "New"}}}`, "in both added and english"},
	} {
		v := ValidateClientTexts([]byte(base+c.tail), l.src("fr"))
		if !strings.Contains(v.Error, c.want) {
			t.Errorf("%s: %q, want %q", c.name, v.Error, c.want)
		}
		// Rejected at startup too: nothing published.
		if st := ctBoot(t, l, base+c.tail, "fr"); st.Applied || !strings.Contains(st.Error, c.want) {
			t.Errorf("%s at startup: %+v", c.name, st)
		}
	}
	// A French text of a replaced key keeps the placeholders of the English given.
	bad := `{"format": 1, "language": "fr", "texts": {"sgtext_en": {"HELLO": "Bonjour amis !"}},
		"english": {"sgtext_en": {"HELLO": "Hi %d friends<br>!"}}}`
	if v := ValidateClientTexts([]byte(bad), l.src("fr")); !strings.Contains(v.Error, "placeholders") {
		t.Errorf("placeholders of a French text: %q", v.Error)
	}
	good := `{"format": 1, "language": "fr", "texts": {"sgtext_en": {"HELLO": "Salut %d amis<br> !"}},
		"english": {"sgtext_en": {"HELLO": "Hi %d friends<br>!"}}}`
	if v := ValidateClientTexts([]byte(good), l.src("fr")); v.Error != "" {
		t.Errorf("same placeholders: %q", v.Error)
	}
}
