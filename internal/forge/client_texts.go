package forge

// Go extension (X13, docs/intended-deviations.md; batch B3 of the multilingual work,
// docs/accounts-client.md § 8): <balance_root>/server/client_texts.json, the French column of
// the client's dictionaries.
//
// The Global client reads its texts from dictionaries (sgtext_<nom>_<version>.zip, 103 files
// listed by its F_RESOURCE_MST table): one line per key,
// KEY^English^Thai^Indonesian^Vietnamese^Spanish^Portuguese. The --language patched client
// (scripts/language/language.s) reads French from a seventh value. This file carries the official
// French texts, key by key (batch B2: data/game/couches/langue-fr-*). At startup, the server
// derives from it:
//   - the seven-value dictionaries, all of them: the seventh is the file's French for the
//     key, otherwise the line's English; each under a new name (version derived from the
//     content), served under /content/sgtext/ (internal/server);
//   - a new version of F_RESOURCE_MST that names these files, announced by Initialize
//     (gme/boot.MstVersions) and served under /mst/.
// An unpatched client always reads the first value, English. languageCheck.php
// (internal/server, X12) offers French only if this file is accepted, and the file is
// accepted only if BF_LANGUAGES offers French: the column and the offer go together. The
// file is validated as a whole: one rejected text rejects the file, and nothing of it is
// published. Without a file, nothing is read: the previous path.
//
// Since 2026-12-24 the same texts are also read from one file per dictionary, under
// <balance_root>/server/client_texts/ (client_texts_files.go): both layouts are judged together
// and give the same dictionaries.

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"bfserver/internal/storage"
)

const (
	// PathClientTexts is the file, relative to the balance root.
	PathClientTexts = "server/client_texts.json"

	// MaxClientTextsBytes is what is read of the file, and kMaxClientTexts what it may hold (4 MiB
	// and 50,000 texts until 2026-12-24): the French translation of the whole content of the game is
	// 100,048 texts in 11.4 MiB. The overlay imports the file, and keeps it in its history, up to
	// the same size (internal/overlay: MaxFileSize).
	MaxClientTextsBytes = 32 << 20
	kMaxClientTexts     = 200000
	kMaxClientTextBytes = 4096
	// kMaxClientAdded, kMaxServerTexts: the optional sections of batch 104 ("added": keys added
	// to a dictionary; "server": texts of our server). 1,000 added keys until 2026-12-24, a margin
	// taken for the three keys of batch 104: nothing in the client or in the server depends on it,
	// an added key is one more line of its dictionary (104,151 lines in the 103 of the game).
	kMaxClientAdded = 20000
	kMaxServerTexts = 5000
	// kMaxClientEnglish: the optional "english" section (2026-12-06): keys whose English is
	// replaced.
	kMaxClientEnglish = 1000

	// colResourcePath is the path of a file in a row of F_RESOURCE_MST.
	colResourcePath = "ZwstRU92"
)

// clientResourceSpec is F_RESOURCE_MST, the list of the client's files, including its
// dictionaries. Keys found in libgame.so; the AES key is replaced through BF_CLIENT_MST_KEYS
// like that of the unit tables.
var clientResourceSpec = clientTableSpec{"", "", nil, "F_RESOURCE_MST", "hdt2N6mr", "z5dp9GX8"}

// clientTextColumns maps the languages whose column this file carries to the position of
// that column among the values of a line (0: English). French only: the seventh value, which
// the --language patched client reads (lock 3, batch B3).
var clientTextColumns = map[string]int{"fr": 6}

// clientTextPlaceholders matches the placeholders of a text (printf directives, tags, a
// literal "\n", {0}). Those of a text of the file must be those of its key's English, in the
// same order: this is the rule of the batch B2 tool (scripts/), not to be changed on its own.
// A "%" followed by a space is not a directive: "50 % de l'ATT" passes.
var clientTextPlaceholders = regexp.MustCompile(`%%|%(?:[0-9]+\$)?[-+#0]*[0-9]*(?:\.[0-9]+)?(?:hh|h|ll|l|z)?[diouxXfFeEgGcsp@]|<[^<>\n]{1,80}>|\\n|\{[0-9]+\}`)

var (
	// sgtextPath matches a dictionary in F_RESOURCE_MST: /sgtext/sgtext_<nom>_<version>.zip.
	sgtextPath = regexp.MustCompile(`^/sgtext/(sgtext_[A-Za-z0-9_]+)_([0-9]+)\.zip$`)
	sgtextName = regexp.MustCompile(`^sgtext_[A-Za-z0-9_]+$`)
	// addedKeyForm matches an added key ("added" section, batch 104): letters, digits, "_".
	addedKeyForm = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	// serverTextValues matches the values set by the code in a server text ({x},
	// {itoa(level)}…); same values, in the same order, in English and in the language.
	serverTextValues = regexp.MustCompile(`\{[^{}\n]*\}`)
)

// ClientTextsSource is what the reader consults, all through internal/storage.
type ClientTextsSource struct {
	// MstRoot holds the server's tables (mst_root), including version_info_mst.json.
	MstRoot string
	// AssetRoots are the content roots; F_RESOURCE_MST is <racine>/mst/Ver<N>_hdt2N6mr_<i>.dat,
	// a dictionary <racine>/content/sgtext/<nom>.zip.
	AssetRoots []string
	// BalanceRoot is the overlay ("": none); a content/F_RESOURCE_MST/manifest.json in it gets
	// the file rejected.
	BalanceRoot string
	// Languages is BF_LANGUAGES; the file is accepted only if its language is in it.
	Languages []string
}

// ClientTextsStatus is what startup did with the client texts: server/client_texts.json and the
// files of server/client_texts/.
type ClientTextsStatus struct {
	Present   bool
	Applied   bool
	Sha256    string // of client_texts.json ("": absent)
	Error     string // why nothing is applied
	Language  string
	Texts     int             // texts taken, all files together
	Touched   int             // dictionaries that receive at least one text
	Published int             // published dictionaries (all those of F_RESOURCE_MST)
	Lines     int             // lines that receive a text of the file
	Resource  ClientTableInfo // published F_RESOURCE_MST
	BuildMs   int64           // duration of the build at startup
	Added     int             // keys added to the dictionaries ("added" section, batch 104)
	Server    int             // server texts ("server" section, batch 104)
	English   int             // lines whose English is replaced ("english" section, 2026-12-06)
	// Files is what startup did with each file, by its overlay path.
	Files map[string]ClientTextsFileStatus
}

// ClientTextsVerdict is the dry-run verdict.
type ClientTextsVerdict struct {
	Error     string
	Language  string
	Texts     int
	Touched   int
	Published int
	Lines     int
	Resource  ClientTableInfo
}

// clientDict is a published dictionary.
type clientDict struct {
	name    string // sgtext_<nom>
	base    string // name in the dump: sgtext_<nom>_<version>.zip
	file    string // published name: sgtext_<nom>_<neuve>.zip
	version int32
	zip     []byte // nil for the dry-run verdict
	lines   int    // lines that receive a text of the file
}

// resourcePart is a part of the published F_RESOURCE_MST: re-encrypted (data) or the dump's
// one (file), served under its new name.
type resourcePart struct {
	data []byte
	file string
}

// clientTexts is an accepted file.
type clientTexts struct {
	language string
	texts    int
	touched  int
	lines    int
	dicts    []clientDict
	// versions numbers the dictionaries of this build (client_texts_versions.go); nil: dictVersion.
	versions *dictVersions
	byFile   map[string]int // published name -> index in dicts
	resource ClientTableInfo
	parts    []resourcePart
	// flat: the texts of the file, client key -> text, across all dictionaries (batch B4: the
	// public site shows them, ClientTextsFor).
	flat map[string]string
	// byEnglish: the English of a key of the file (first value of its line) -> its text; an
	// English that two keys translate differently is not in it (batch B4:
	// ClientTextForEnglish, the server's rejections).
	byEnglish map[string]string
	// added: keys added to the dictionaries (batch 104).
	added int
	// origin: the files taken, for the log ("server/client_texts.json", "server/client_texts/").
	origin string
	// english: lines whose English is replaced ("english" section, 2026-12-06).
	english int
	// server, serverPatterns: the texts of our server ("server" section, batch 104): exact
	// English -> text; and the English texts with values ({x}), tried from the most specific to
	// the least specific (ServerTextFor).
	server         map[string]string
	serverPatterns []serverPattern
}

// serverPattern is a server text whose English carries values set by the code.
type serverPattern struct {
	re      *regexp.Regexp // the English, each value turned into (.+?)
	parts   []string       // the language's text split around its values
	literal int            // fixed characters of the English (most specific first)
	english string
}

var clientTextsState struct {
	sync.Mutex
	status  ClientTextsStatus
	applied *clientTexts
}

// clientLanguages is BF_LANGUAGES, set by cmd/bfserver before startup.
var clientLanguages struct {
	sync.Mutex
	list []string
}

// SetClientLanguages sets the languages that languageCheck.php offers (BF_LANGUAGES), before
// startup: client_texts.json is accepted only if its language is among them.
func SetClientLanguages(langs []string) {
	clientLanguages.Lock()
	defer clientLanguages.Unlock()
	clientLanguages.list = slices.Clone(langs)
}

// ClientLanguages returns the languages that were set.
func ClientLanguages() []string {
	clientLanguages.Lock()
	defer clientLanguages.Unlock()
	return slices.Clone(clientLanguages.list)
}

// ClientMstRoot returns mst_root as the table loading gave it ("" before).
func ClientMstRoot() string {
	clientKnown.Lock()
	defer clientKnown.Unlock()
	return clientKnown.mstRoot
}

// GetClientTextsStatus returns the report of client_texts.json at the last startup.
func GetClientTextsStatus() ClientTextsStatus {
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	return clientTextsState.status
}

// ResetClientTextsForTest forgets the accepted file (tests).
func ResetClientTextsForTest() {
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	clientTextsState.status, clientTextsState.applied = ClientTextsStatus{}, nil
}

// SetClientTextsForTest acts as if a file of this language were accepted, with no
// dictionary or served part (tests of languageCheck.php and of MstVersions): resource is the
// announced table (empty ID: none); restore brings back the previous state.
func SetClientTextsForTest(language string, resource ClientTableInfo) (restore func()) {
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	status, applied := clientTextsState.status, clientTextsState.applied
	clientTextsState.status = ClientTextsStatus{Present: true, Applied: true, Language: language, Resource: resource}
	clientTextsState.applied = &clientTexts{language: language, byFile: map[string]int{}, resource: resource}
	return func() {
		clientTextsState.Lock()
		defer clientTextsState.Unlock()
		clientTextsState.status, clientTextsState.applied = status, applied
	}
}

// ---- reading the file ----

// clientTextsFile is a file read: client_texts.json (every dictionary), or a file of
// server/client_texts/ (one dictionary, or the server's texts).
type clientTextsFile struct {
	path     string // overlay path
	own      string // the dictionary of a file of server/client_texts/ ("": client_texts.json, server.json)
	language string
	texts    map[string]map[string]string
	count    int
	// added: optional "added" section (batch 104): dictionary -> missing key -> English.
	added map[string]map[string]string
	// english: optional "english" section (2026-12-06): dictionary -> existing key -> the
	// English that replaces its own.
	english map[string]map[string]string
	// server: optional "server" section (batch 104): English -> text in the language.
	server map[string]string
}

// at names a section in a message: "texts.sgtext_en" in client_texts.json, "texts" in the
// dictionary's own file.
func (f *clientTextsFile) at(section, name string) string {
	if f.own != "" {
		return section
	}
	return section + "." + name
}

// has reports whether the file says something of this dictionary.
func (f *clientTextsFile) has(name string) bool {
	return len(f.texts[name]) > 0 || len(f.added[name]) > 0 || len(f.english[name]) > 0
}

// problems returns what gathers the refusals of the file: the first one for client_texts.json,
// the first five for the file of a dictionary, which one corrects by hand.
func (f *clientTextsFile) problems() *ctProblems {
	if f.own != "" {
		return &ctProblems{max: 5}
	}
	return &ctProblems{max: 1}
}

// ctProblems gathers the refusals of a file.
type ctProblems struct {
	max  int
	list []string
	more int // beyond max
}

// add records a refusal; true: only the first one is wanted, stop there.
func (p *ctProblems) add(msg string) (stop bool) {
	if len(p.list) < p.max {
		p.list = append(p.list, msg)
	} else {
		p.more++
	}
	return p.max == 1
}

func (p *ctProblems) err() error {
	if len(p.list) == 0 {
		return nil
	}
	msg := strings.Join(p.list, " ")
	if p.more > 0 {
		msg += " And " + ctPlural(p.more, "more problem", "more problems") + " in this file."
	}
	return refuse(msg)
}

// clientTextProblem returns what prevents a text from fitting into a client line, apart
// from its placeholders ("": nothing). The line is split on "^" and on line endings.
func clientTextProblem(text string) string {
	switch {
	case strings.TrimSpace(text) == "":
		return "is empty"
	case len(text) > kMaxClientTextBytes:
		return "is " + strconv.Itoa(len(text)) + " bytes long; at most " + strconv.Itoa(kMaxClientTextBytes) + " are taken"
	case strings.ContainsRune(text, '^'):
		return "contains ^, the column separator of the client's dictionaries"
	case strings.ContainsAny(text, "\r\n"):
		return "contains a line break, which would cut the client's line"
	case strings.ContainsRune(text, 0):
		return "contains a NUL character"
	case !utf8.ValidString(text) || strings.ContainsRune(text, utf8.RuneError):
		return "is not valid UTF-8 (or holds U+FFFD, the mark of invalid UTF-8 or of a lone surrogate)"
	}
	return ""
}

// clientTextTokens returns the placeholders of a text, in order.
func clientTextTokens(text string) []string {
	return clientTextPlaceholders.FindAllString(text, -1)
}

func tokensText(t []string) string {
	if len(t) == 0 {
		return "none"
	}
	return strings.Join(t, " ")
}

// ctTopLevel reads the JSON object of a file.
func ctTopLevel(b []byte, form string) (map[string]json.RawMessage, error) {
	if !utf8.Valid(b) {
		return nil, refuse("The file is not UTF-8 text.")
	}
	var top map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&top); err != nil || top == nil {
		return nil, refuse("The file is not a JSON object: " + form + ".")
	}
	if dec.More() {
		return nil, refuse("The file has text after its JSON object.")
	}
	return top, nil
}

// readLanguage reads the "language" key.
func (f *clientTextsFile) readLanguage(raw json.RawMessage) error {
	if err := json.Unmarshal(raw, &f.language); err != nil || f.language == "" {
		return refuse("language must be a language code written as text (\"fr\").")
	}
	if _, ok := clientTextColumns[f.language]; !ok {
		return refuse("language \"" + f.language + "\" has no column in the client: only \"fr\" (French, the seventh value of each line, read by the client patched with --language) is published.")
	}
	return nil
}

// parseClientTextsForm checks the form of client_texts.json and each text on its own, without
// reading anything else, its totals included.
func parseClientTextsForm(b []byte) (*clientTextsFile, error) {
	f, err := readClientTextsForm(b)
	if err != nil {
		return nil, err
	}
	if msg := f.totals().over(); msg != "" {
		return nil, refuse(msg)
	}
	return f, nil
}

// readClientTextsForm is parseClientTextsForm without the totals, which are counted over
// everything read (judgeClientTextsFiles).
func readClientTextsForm(b []byte) (*clientTextsFile, error) {
	if len(b) > MaxClientTextsBytes {
		return nil, refuse("client_texts.json is " + strconv.Itoa(len(b)) + " bytes; at most " + strconv.Itoa(MaxClientTextsBytes>>20) + " MiB is read.")
	}
	top, err := ctTopLevel(b, "{\"format\": 1, \"language\": \"fr\", \"texts\": {\"sgtext_<name>\": {\"<key>\": \"<text>\"}}}")
	if err != nil {
		return nil, err
	}
	for name := range top {
		if name != "format" && name != "language" && name != "texts" && name != "added" && name != "server" && name != "english" {
			return nil, refuse("Unknown top-level key \"" + name + "\"; a client_texts.json has format, language and texts " +
				"(and, optionally, added, english and server).")
		}
	}
	if string(bytes.TrimSpace(top["format"])) != "1" {
		return nil, refuse("format must be 1.")
	}
	f := &clientTextsFile{path: PathClientTexts, texts: map[string]map[string]string{}}
	if err := f.readLanguage(top["language"]); err != nil {
		return nil, err
	}
	var dicts map[string]json.RawMessage
	if err := json.Unmarshal(top["texts"], &dicts); err != nil || dicts == nil {
		return nil, refuse("texts must be an object: {\"sgtext_<name>\": {\"<key>\": \"<text>\"}}.")
	}
	for _, name := range sortedKeys(dicts) {
		if !sgtextName.MatchString(name) {
			return nil, refuse("texts names \"" + name + "\", which is not a dictionary name (sgtext_<name>, without _<version>.zip).")
		}
		if err := f.readTexts(name, dicts[name]); err != nil {
			return nil, err
		}
	}
	if f.count == 0 {
		return nil, refuse("texts has no text; there is nothing to publish.")
	}
	if raw, ok := top["added"]; ok {
		if err := parseClientAdded(raw, f); err != nil {
			return nil, err
		}
	}
	if raw, ok := top["english"]; ok {
		if err := parseClientEnglish(raw, f); err != nil {
			return nil, err
		}
	}
	if raw, ok := top["server"]; ok {
		if err := parseServerTexts(raw, f); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// readTexts reads the texts of a dictionary.
func (f *clientTextsFile) readTexts(name string, raw json.RawMessage) error {
	at := f.at("texts", name)
	var texts map[string]json.RawMessage
	if err := json.Unmarshal(raw, &texts); err != nil || texts == nil {
		return refuse(at + " must be an object of texts: {\"<key>\": \"<text>\"}.")
	}
	if len(texts) == 0 {
		return refuse(at + " has no text.")
	}
	bad := f.problems()
	out := make(map[string]string, len(texts))
	for _, key := range sortedKeys(texts) {
		var text string
		why := ""
		if err := json.Unmarshal(texts[key], &text); err != nil {
			why = at + "." + key + " must be a text (a JSON string)."
		} else if key == "" || strings.ContainsAny(key, "^\r\n") {
			why = at + " has a key \"" + key + "\" that no line of a dictionary can have."
		} else if p := clientTextProblem(text); p != "" {
			why = "The text of " + key + " in " + name + " " + p + "."
		}
		if why != "" {
			if bad.add(why) {
				return bad.err()
			}
			continue
		}
		out[key] = text
		f.count++
	}
	f.texts[name] = out
	return bad.err()
}

// parseClientEnglish reads the optional "english" section (2026-12-06, extension of X13):
// keys that a dictionary already has, with the English that replaces theirs in the first six
// values (every client reads it), and as the language's value unless texts gives one. The
// need: a few lines of the game's dictionaries hold a placeholder of gumi instead of a text
// ("NA (Crystal of Reunion)" as the name of a Brave Burst). The rest of the validation (listed
// dictionary, key present, same placeholders as the English it replaces) is done with the
// dictionaries.
func parseClientEnglish(raw json.RawMessage, f *clientTextsFile) error {
	var dicts map[string]json.RawMessage
	if err := json.Unmarshal(raw, &dicts); err != nil || dicts == nil || len(dicts) == 0 {
		return refuse("english must be a non-empty object: {\"sgtext_<name>\": {\"<existing key>\": \"<English text>\"}}.")
	}
	for _, name := range sortedKeys(dicts) {
		if !sgtextName.MatchString(name) {
			return refuse("english names \"" + name + "\", which is not a dictionary name (sgtext_<name>, without _<version>.zip).")
		}
		if err := f.readEnglish(name, dicts[name]); err != nil {
			return err
		}
	}
	return nil
}

// readEnglish reads the replaced English of a dictionary, after its added keys.
func (f *clientTextsFile) readEnglish(name string, raw json.RawMessage) error {
	at := f.at("english", name)
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil || keys == nil || len(keys) == 0 {
		return refuse(at + " must be a non-empty object: {\"<existing key>\": \"<English text>\"}.")
	}
	bad := f.problems()
	out := make(map[string]string, len(keys))
	for _, key := range sortedKeys(keys) {
		var en string
		why := ""
		if err := json.Unmarshal(keys[key], &en); err != nil {
			why = at + "." + key + " must be the English text (a JSON string)."
		} else if key == "" || strings.ContainsAny(key, "^\r\n") {
			why = at + " has a key \"" + key + "\" that no line of a dictionary can have."
		} else if _, added := f.added[name][key]; added {
			why = "Key " + key + " of " + name + " is in both added and english; a key is either missing (added) or there (english)."
		} else if p := clientTextProblem(en); p != "" {
			why = "The English given for " + key + " in " + name + " " + p + "."
		}
		if why != "" {
			if bad.add(why) {
				return bad.err()
			}
			continue
		}
		out[key] = en
	}
	if f.english == nil {
		f.english = map[string]map[string]string{}
	}
	f.english[name] = out
	return bad.err()
}

// englishValues returns the values of a line whose English is replaced by en: en in the first
// six values (the languages of the dump: English, Thai, Indonesian, Vietnamese, Spanish,
// Portuguese), then the line's values after the sixth, unchanged.
func englishValues(vals []string, en string) []string {
	out := []string{en, en, en, en, en, en}
	if len(vals) > len(out) {
		out = append(out, vals[len(out):]...)
	}
	return out
}

// parseClientAdded reads the optional "added" section (batch 104, extension of X13): keys
// that a dictionary lacks, with their English, published as new lines (the English for all
// clients, the language's text as seventh value if it is in texts). The rest of the
// validation (listed dictionary, key really missing, placeholders) is done with the
// dictionaries.
func parseClientAdded(raw json.RawMessage, f *clientTextsFile) error {
	var dicts map[string]json.RawMessage
	if err := json.Unmarshal(raw, &dicts); err != nil || dicts == nil || len(dicts) == 0 {
		return refuse("added must be a non-empty object: {\"sgtext_<name>\": {\"<new key>\": \"<English text>\"}}.")
	}
	for _, name := range sortedKeys(dicts) {
		if !sgtextName.MatchString(name) {
			return refuse("added names \"" + name + "\", which is not a dictionary name (sgtext_<name>, without _<version>.zip).")
		}
		if err := f.readAdded(name, dicts[name]); err != nil {
			return err
		}
	}
	return nil
}

// readAdded reads the added keys of a dictionary.
func (f *clientTextsFile) readAdded(name string, raw json.RawMessage) error {
	at := f.at("added", name)
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil || keys == nil || len(keys) == 0 {
		return refuse(at + " must be a non-empty object: {\"<new key>\": \"<English text>\"}.")
	}
	bad := f.problems()
	out := make(map[string]string, len(keys))
	for _, key := range sortedKeys(keys) {
		var en string
		why := ""
		if err := json.Unmarshal(keys[key], &en); err != nil {
			why = at + "." + key + " must be the English text (a JSON string)."
		} else if !addedKeyForm.MatchString(key) {
			why = at + " has a key \"" + key + "\"; an added key is made of letters, digits and _."
		} else if p := clientTextProblem(en); p != "" {
			why = "The English of added key " + key + " in " + name + " " + p + "."
		}
		if why != "" {
			if bad.add(why) {
				return bad.err()
			}
			continue
		}
		out[key] = en
	}
	if f.added == nil {
		f.added = map[string]map[string]string{}
	}
	f.added[name] = out
	return bad.err()
}

// parseServerTexts reads the optional "server" section (batch 104, X14): the texts that our
// server shows the player (rejections, errors, gift messages, daily tasks), exact English ->
// text in the language. Same placeholders and same values ({x}), in the same order.
func parseServerTexts(raw json.RawMessage, f *clientTextsFile) error {
	var texts map[string]json.RawMessage
	if err := json.Unmarshal(raw, &texts); err != nil || texts == nil || len(texts) == 0 {
		return refuse("server must be a non-empty object: {\"<English text of the server>\": \"<text>\"}.")
	}
	f.server = make(map[string]string, len(texts))
	for _, en := range sortedKeys(texts) {
		var text string
		if err := json.Unmarshal(texts[en], &text); err != nil {
			return refuse("server.\"" + en + "\" must be a text (a JSON string).")
		}
		if why := clientTextProblem(en); why != "" {
			return refuse("The English \"" + en + "\" of server " + why + ".")
		}
		if why := clientTextProblem(text); why != "" {
			return refuse("The text of server \"" + en + "\" " + why + ".")
		}
		if got, want := clientTextTokens(text), clientTextTokens(en); !slices.Equal(got, want) {
			return refuse("The text of server \"" + en + "\" has the placeholders " + tokensText(got) + ", but the English has " +
				tokensText(want) + " (same placeholders, in the same order, are required).")
		}
		if got, want := serverTextValues.FindAllString(text, -1), serverTextValues.FindAllString(en, -1); !slices.Equal(got, want) {
			return refuse("The text of server \"" + en + "\" has the values " + tokensText(got) + ", but the English has " +
				tokensText(want) + " (same values, in the same order, are required).")
		}
		f.server[en] = text
	}
	return nil
}

// buildServerTexts returns the exact texts and the patterns with values of a "server" section.
func buildServerTexts(server map[string]string) (map[string]string, []serverPattern) {
	exact := make(map[string]string, len(server))
	var patterns []serverPattern
	for _, en := range sortedKeys(server) {
		text := server[en]
		exact[en] = text
		locs := serverTextValues.FindAllStringIndex(en, -1)
		if len(locs) == 0 {
			continue
		}
		var re strings.Builder
		re.WriteString(`(?s)^`)
		prev, literal := 0, 0
		for _, l := range locs {
			re.WriteString(regexp.QuoteMeta(en[prev:l[0]]))
			re.WriteString(`(.+?)`)
			literal += l[0] - prev
			prev = l[1]
		}
		re.WriteString(regexp.QuoteMeta(en[prev:]))
		re.WriteString(`$`)
		literal += len(en) - prev
		compiled, err := regexp.Compile(re.String())
		if err != nil || literal == 0 {
			continue // a text made only of values would match everything
		}
		patterns = append(patterns, serverPattern{re: compiled, parts: serverTextValues.Split(text, -1), literal: literal,
			english: en})
	}
	slices.SortStableFunc(patterns, func(a, b serverPattern) int {
		if a.literal != b.literal {
			return b.literal - a.literal
		}
		return strings.Compare(a.english, b.english)
	})
	return exact, patterns
}

// ---- F_RESOURCE_MST and the client's dictionaries ----

// sgtextRow is a row of F_RESOURCE_MST that designates a dictionary.
type sgtextRow struct {
	part, row int
	name      string // sgtext_<nom>
	base      string // sgtext_<nom>_<version>.zip
	path      string // /sgtext/sgtext_<nom>_<version>.zip
}

// ctResourceTable returns the F_RESOURCE_MST in use on the client (the dump): its parts,
// their rows, its version.
func ctResourceTable(src ClientTextsSource) (files []string, parts [][]json.RawMessage, version int32, err error) {
	for _, root := range append([]string{src.BalanceRoot}, src.AssetRoots...) {
		if root != "" && isRegularFile(filepath.Join(root, "content", clientResourceSpec.ID, "manifest.json")) {
			return nil, nil, 0, refuse("content/" + clientResourceSpec.ID + "/manifest.json already publishes " + clientResourceSpec.ID +
				" by hand; client_texts.json builds on the game's own table only. Remove one of the two.")
		}
	}
	versions, err := cuBaseVersions(ClientUnitsSource{MstRoot: src.MstRoot})
	if err != nil {
		return nil, nil, 0, err
	}
	vc, ok := versions[clientResourceSpec.ID]
	if !ok {
		return nil, nil, 0, refuse("version_info_mst.json has no " + clientResourceSpec.ID + " row, so the client's list of dictionaries cannot be found.")
	}
	version = vc[0]
	for i := int32(1); i <= vc[1]; i++ {
		name := mstPartFileName(version, clientResourceSpec.FileKey, i, vc[1])
		p := ""
		for _, root := range src.AssetRoots {
			if c := filepath.Join(root, "mst", name); isRegularFile(c) {
				p = c
				break
			}
		}
		if p == "" {
			return nil, nil, 0, refuse("The client's " + clientResourceSpec.ID + " part mst/" + name + " is not in the game content.")
		}
		blob, err := storage.ReadFile(p)
		if err != nil {
			return nil, nil, 0, refuse("The client's " + clientResourceSpec.ID + " part mst/" + name + " could not be read: " + errnoText(err) + ".")
		}
		rows, err := cuDecryptPart(blob, clientResourceSpec.key())
		if err != nil {
			return nil, nil, 0, refuse("The client's " + clientResourceSpec.ID + " part mst/" + name + " could not be decoded: " + err.Error() + ".")
		}
		files = append(files, p)
		parts = append(parts, rows)
	}
	return files, parts, version, nil
}

// readClientDict returns the text of a dictionary of the dump (zip of one <nom>.csv entry,
// in Base64).
func readClientDict(src ClientTextsSource, r sgtextRow) (text string, entry *zip.FileHeader, err error) {
	rel := filepath.FromSlash(strings.TrimPrefix(r.path, "/"))
	p := ""
	for _, root := range src.AssetRoots {
		if c := filepath.Join(root, "content", rel); isRegularFile(c) {
			p = c
			break
		}
	}
	if p == "" {
		return "", nil, refuse("The client's dictionary content" + r.path + " is not in the game content.")
	}
	b, err := storage.ReadFile(p)
	if err != nil {
		return "", nil, refuse("The client's dictionary content" + r.path + " could not be read: " + errnoText(err) + ".")
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	want := strings.TrimSuffix(r.base, ".zip") + ".csv"
	if err != nil || len(zr.File) != 1 || zr.File[0].Name != want {
		return "", nil, refuse("The client's dictionary content" + r.path + " is not a zip of one file " + want + ".")
	}
	rc, err := zr.File[0].Open()
	if err != nil {
		return "", nil, refuse("The client's dictionary content" + r.path + " could not be unzipped: " + err.Error() + ".")
	}
	defer rc.Close()
	packed, err := io.ReadAll(rc)
	if err != nil {
		return "", nil, refuse("The client's dictionary content" + r.path + " could not be unzipped: " + err.Error() + ".")
	}
	plain, err := base64.StdEncoding.DecodeString(strings.NewReplacer("\n", "", "\r", "").Replace(string(packed)))
	if err != nil || !utf8.Valid(plain) {
		return "", nil, refuse("The client's dictionary content" + r.path + " is not Base64 of UTF-8 text.")
	}
	h := zr.File[0].FileHeader
	return string(plain), &h, nil
}

// splitDictLine returns key, values and final CR of a line; ok is false for a line without "^".
func splitDictLine(line string) (key string, vals []string, cr bool, ok bool) {
	if strings.HasSuffix(line, "\r") {
		line, cr = line[:len(line)-1], true
	}
	if !strings.Contains(line, "^") {
		return line, nil, cr, false
	}
	fields := strings.Split(line, "^")
	return fields[0], fields[1:], cr, true
}

// withColumn returns the values of a line with the language's column (position col, from 0)
// set. A line with fewer than col values is first filled with what each language reads
// there today: the client wraps around to the start of the line when a "^" is missing
// (TextManager::loadCsv), so value k is v[k mod n]. A line with more keeps its extra values
// after the column.
func withColumn(vals []string, col int, text string) []string {
	n := len(vals)
	out := make([]string, 0, max(n, col)+1)
	for k := 0; k < col; k++ {
		out = append(out, vals[k%n])
	}
	out = append(out, text)
	if n > col {
		out = append(out, vals[col:]...)
	}
	return out
}

// kDictVersionSpan is the maximum gap between the version of a dump dictionary and its
// published version (1 to kDictVersionSpan).
const kDictVersionSpan = 1000

// dictVersion returns the published version of a dictionary, derived from the content but
// CLOSE to the dump's: the original version plus 1 to kDictVersionSpan. Before downloading a
// dictionary it does not have, the client builds the list of the files of its older versions
// to delete: two names (.zip and .csv) for each number, from the version minus 1 down to 0
// (TextDictionary_SG::DictionaryFileUpdateCheck, loop at 0x1ed3ce0 of libgame.so arm64). With
// a version in the order of a million (the X9 rule for tables), this list, for the 103
// dictionaries, exceeded memory: seen on the emulator on 2026-11-13, the game killed by the
// system at 2.8 GiB right after F_RESOURCE_MST, before the first dictionary. Here the list
// grows by at most 2,000 names per dictionary. The same content keeps its number; changed
// content gets another, except once in a thousand: this rule alone numbers only a dictionary
// never recorded, and client_texts_versions.go keeps a changed one from taking its number again.
func dictVersion(base int32, content []byte) int32 {
	sum := sha256.Sum256(content)
	return base + 1 + int32(binary.BigEndian.Uint32(sum[:4])%kDictVersionSpan)
}

// wrap64 returns Base64 in 64-character lines, each ending with "\n" (the dump's form).
func wrap64(b []byte) []byte {
	enc := base64.StdEncoding.EncodeToString(b)
	var out bytes.Buffer
	out.Grow(len(enc) + len(enc)/64 + 1)
	for len(enc) > 64 {
		out.WriteString(enc[:64])
		out.WriteByte('\n')
		enc = enc[64:]
	}
	if enc != "" {
		out.WriteString(enc)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

// zipOne builds a single-entry zip, compressed (deflate), sizes in the local header, with
// the date of the dump's entry (reproducible).
func zipOne(name string, content []byte, like *zip.FileHeader) ([]byte, error) {
	var packed bytes.Buffer
	fw, err := flate.NewWriter(&packed, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(content); err != nil {
		return nil, err
	}
	if err := fw.Close(); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	h := &zip.FileHeader{
		Name:               name,
		Method:             zip.Deflate,
		CRC32:              crc32.ChecksumIEEE(content),
		CompressedSize64:   uint64(packed.Len()),
		UncompressedSize64: uint64(len(content)),
	}
	if like != nil {
		// The MS-DOS date of the dump's entry (legacy fields: Modified would add an extended
		// date field that the dump does not have), its creator and its attributes.
		//lint:ignore SA1019 on purpose, see above: the entry must keep the dump's MS-DOS date as it is
		h.ModifiedTime, h.ModifiedDate = like.ModifiedTime, like.ModifiedDate
		h.CreatorVersion, h.ExternalAttrs = like.CreatorVersion, like.ExternalAttrs
	}
	w, err := zw.CreateRaw(h)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(packed.Bytes()); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// ctGame is what the client texts are judged against: the F_RESOURCE_MST of the game, and its
// rows that designate a dictionary.
type ctGame struct {
	files   []string
	parts   [][]json.RawMessage
	version int32
	rows    []sgtextRow
	byName  map[string][]int // dictionary -> its rows
}

// readCtGame reads the client's F_RESOURCE_MST.
func readCtGame(src ClientTextsSource) (*ctGame, error) {
	g := &ctGame{byName: map[string][]int{}}
	var err error
	if g.files, g.parts, g.version, err = ctResourceTable(src); err != nil {
		return nil, err
	}
	for i, part := range g.parts {
		for j, raw := range part {
			if !bytes.Contains(raw, []byte("sgtext")) {
				continue
			}
			var r map[string]json.RawMessage
			var p string
			if json.Unmarshal(raw, &r) != nil || json.Unmarshal(r[colResourcePath], &p) != nil {
				continue
			}
			m := sgtextPath.FindStringSubmatch(p)
			if m == nil {
				continue
			}
			g.byName[m[1]] = append(g.byName[m[1]], len(g.rows))
			g.rows = append(g.rows, sgtextRow{part: i, row: j, name: m[1], base: path.Base(p), path: p})
		}
	}
	if len(g.rows) == 0 {
		return nil, refuse("The client's " + clientResourceSpec.ID + " names no dictionary (/sgtext/sgtext_<name>_<version>.zip).")
	}
	return g, nil
}

// listed checks that F_RESOURCE_MST lists each dictionary the file names.
func (f *clientTextsFile) listed(g *ctGame) error {
	if f.own != "" {
		if _, ok := g.byName[f.own]; !ok {
			return refuse("The client's " + clientResourceSpec.ID + " does not list a dictionary " + f.own + ".")
		}
		return nil
	}
	for _, s := range []struct {
		section string
		dicts   map[string]map[string]string
	}{{"texts", f.texts}, {"added", f.added}, {"english", f.english}} {
		for _, name := range sortedKeys(s.dicts) {
			if _, ok := g.byName[name]; !ok {
				return refuse(s.section + " names " + name + ", which the client's " + clientResourceSpec.ID + " does not list.")
			}
		}
	}
	return nil
}

// checkDict checks what the file says of a dictionary against its lines: each key of texts is
// there or added, an added key is missing, a replaced English is there, the placeholders are
// those of the English. It returns the English of each key of texts.
func (f *clientTextsFile) checkDict(r sgtextRow, lines []string) (map[string]string, error) {
	batch, adds, repl := f.texts[r.name], f.added[r.name], f.english[r.name]
	bad := f.problems()
	english := map[string]string{}
	bare := map[string]bool{}
	replacing := map[string]bool{}
	for _, line := range lines {
		key, vals, _, ok := splitDictLine(line)
		if _, add := adds[key]; add {
			if bad.add(f.at("added", r.name) + " names key " + key + ", which the client's dictionary " + r.base +
				" already has; only a key the dictionary lacks is added (give its text in texts instead).") {
				return nil, bad.err()
			}
		}
		if en, has := repl[key]; has {
			// The English given keeps the placeholders of the English it replaces: the
			// client fills them the same way.
			if !ok {
				if bad.add(f.at("english", r.name) + " names key " + key + ", whose line in " + r.base +
					" has no value (no ^): there is no English to replace.") {
					return nil, bad.err()
				}
			} else if got, want := clientTextTokens(en), clientTextTokens(vals[0]); !replacing[key] && !slices.Equal(got, want) {
				if bad.add("The English given for " + key + " in " + r.name + " has the placeholders " + tokensText(got) +
					", but the English it replaces has " + tokensText(want) + " (same placeholders, in the same order, are required).") {
					return nil, bad.err()
				}
			}
			replacing[key] = true
		}
		if _, want := batch[key]; !want {
			continue
		}
		if !ok {
			bare[key] = true
			continue
		}
		if _, seen := english[key]; !seen {
			english[key] = vals[0]
		}
	}
	for _, key := range sortedKeys(repl) {
		if !replacing[key] {
			if bad.add(f.at("english", r.name) + " names key " + key + ", which the client's dictionary " + r.base +
				" does not have; a missing key goes in added.") {
				return nil, bad.err()
			}
		}
	}
	for key, en := range adds {
		english[key] = en
	}
	for key, en := range repl {
		english[key] = en
	}
	for _, key := range sortedKeys(batch) {
		why := ""
		if en, ok := english[key]; !ok {
			if bare[key] {
				why = "Key " + key + " of " + r.name + " has no value on its line (no ^): it cannot take a " + f.language + " text."
			} else {
				why = f.at("texts", r.name) + " names key " + key + ", which the client's dictionary " + r.base + " does not have."
			}
		} else if got, want := clientTextTokens(batch[key]), clientTextTokens(en); !slices.Equal(got, want) {
			why = "The text of " + key + " in " + r.name + " has the placeholders " + tokensText(got) +
				", but the English has " + tokensText(want) + " (same placeholders, in the same order, are required)."
		}
		if why != "" && bad.add(why) {
			return nil, bad.err()
		}
	}
	return english, bad.err()
}

// buildClientDict builds the seven-value dictionary of a row, from what f says of it (nil:
// nothing), and rewrites its row of F_RESOURCE_MST. build false: the version is computed, the zip
// is not built.
func (out *clientTexts) buildClientDict(g *ctGame, r sgtextRow, f *clientTextsFile, text string, lines []string, entry *zip.FileHeader,
	build bool) (row json.RawMessage, err error) {
	var batch, adds, repl map[string]string
	if f != nil {
		batch, adds, repl = f.texts[r.name], f.added[r.name], f.english[r.name]
	}
	col := clientTextColumns[out.language]
	var csv strings.Builder
	csv.Grow(len(text) + len(text)/5)
	placed := 0
	lastCR := false
	for k, line := range lines {
		if k > 0 {
			csv.WriteByte('\n')
		}
		key, vals, cr, ok := splitDictLine(line)
		if !ok {
			csv.WriteString(line)
			continue
		}
		lastCR = cr
		value := vals[0]
		if en, has := repl[key]; has {
			// The English replaced ("english" section): in the first six values, and as
			// the language's value unless the file gives one.
			vals, value = englishValues(vals, en), en
			out.english++
		}
		if t, has := batch[key]; has {
			value = t
			placed++
		}
		csv.WriteString(key)
		for _, v := range withColumn(vals, col, value) {
			csv.WriteByte('^')
			csv.WriteString(v)
		}
		if cr {
			csv.WriteByte('\r')
		}
	}
	// The added keys, as new lines at the end: the English in the first six values (every
	// client reads English), the language's text in its column (otherwise the English), the
	// line ending of the dump's lines.
	for _, key := range sortedKeys(adds) {
		en, value := adds[key], adds[key]
		if t, has := batch[key]; has {
			value = t
			placed++
		}
		csv.WriteByte('\n')
		csv.WriteString(key)
		for _, v := range withColumn([]string{en}, col, value) {
			csv.WriteByte('^')
			csv.WriteString(v)
		}
		if lastCR {
			csv.WriteByte('\r')
		}
		out.added++
	}
	if strings.HasSuffix(text, "\n") {
		csv.WriteByte('\n')
	}
	content := []byte(csv.String())
	dictBase, err := strconv.Atoi(sgtextPath.FindStringSubmatch(r.path)[2])
	if err != nil || dictBase < 0 || dictBase > 1<<30 {
		return nil, refuse("The client's " + clientResourceSpec.ID + " line of " + r.base + " has no usable version.")
	}
	d := clientDict{name: r.name, base: r.base, version: out.versions.assign(r.name, int32(dictBase), content), lines: placed}
	d.file = r.name + "_" + strconv.Itoa(int(d.version)) + ".zip"
	if build {
		if d.zip, err = zipOne(strings.TrimSuffix(d.file, ".zip")+".csv", wrap64(content), entry); err != nil {
			return nil, errors.New("zip of " + d.file + ": " + err.Error())
		}
	}
	if _, dup := out.byFile[d.file]; dup {
		return nil, refuse("Two lines of the client's " + clientResourceSpec.ID + " name " + r.name + " with the same content; it cannot be published twice.")
	}
	out.byFile[d.file] = len(out.dicts)
	out.dicts = append(out.dicts, d)
	out.lines += placed
	// The F_RESOURCE_MST row: the name replaced in its bytes (the dump's writing style
	// stays its own), then read again.
	raw := g.parts[r.part][r.row]
	if bytes.Count(raw, []byte(r.base)) != 1 {
		return nil, refuse("The client's " + clientResourceSpec.ID + " line of " + r.base + " cannot be rewritten.")
	}
	neu := bytes.Replace(raw, []byte(r.base), []byte(d.file), 1)
	var back map[string]string
	if json.Unmarshal(neu, &back) != nil || back[colResourcePath] != "/sgtext/"+d.file {
		return nil, refuse("The client's " + clientResourceSpec.ID + " line of " + r.base + " cannot be rewritten.")
	}
	return json.RawMessage(neu), nil
}

// publish computes F_RESOURCE_MST: its version derived from its new rows, the changed parts
// re-encrypted.
func (out *clientTexts) publish(g *ctGame, newRows [][]json.RawMessage, changed map[int]bool) {
	sum := sha256.New()
	total := 0
	for _, part := range newRows {
		for _, raw := range part {
			sum.Write(raw)
			sum.Write([]byte{0})
			total++
		}
	}
	v := int32(1000000 + binary.BigEndian.Uint32(sum.Sum(nil)[:4])%9000000)
	out.resource = ClientTableInfo{ID: clientResourceSpec.ID, Version: v, Base: g.version, FileCount: int32(len(g.parts)),
		RecordNum: int32(total), Replaced: len(g.rows), FileKey: clientResourceSpec.FileKey}
	for i := range g.parts {
		p := resourcePart{file: g.files[i]}
		if changed[i] {
			p = resourcePart{data: cuEncryptPart(newRows[i], clientResourceSpec.key())}
		}
		out.parts = append(out.parts, p)
	}
}

// judgeClientTexts validates client_texts.json alone against F_RESOURCE_MST and the client's
// dictionaries. build false (dry-run verdict): the versions are computed, the zips are not
// built.
func judgeClientTexts(b []byte, src ClientTextsSource, build bool) (*clientTexts, error) {
	j := judgeClientTextsFiles(map[string][]byte{PathClientTexts: b}, src, build)
	if j.applied == nil {
		return nil, refuse(j.reason())
	}
	return j.applied, nil
}

// ValidateClientTexts returns the verdict client_texts.json alone would get at startup on these
// bytes, without recording anything or building any zip.
func ValidateClientTexts(b []byte, src ClientTextsSource) ClientTextsVerdict {
	return ValidateClientTextsFiles(map[string][]byte{PathClientTexts: b}, src).ClientTextsVerdict
}

// ---- startup ----

func ctPlural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// flattenClientTexts returns the texts of a file, key -> text; a key in two dictionaries
// keeps the text of the first by name order (the MST_* keys are in only one).
func flattenClientTexts(texts map[string]map[string]string) map[string]string {
	n := 0
	for _, t := range texts {
		n += len(t)
	}
	out := make(map[string]string, n)
	for _, name := range sortedKeys(texts) {
		for key, text := range texts[name] {
			if _, seen := out[key]; !seen {
				out[key] = text
			}
		}
	}
	return out
}

// ClientTextsFor returns the texts of the column in use for this language, client key
// (MST_UNIT_<id>_NAME…) -> text; nil without an accepted file for this language (everything
// stays in English). Batch B4: the public site shows the game data in the chosen language.
// The map is shared: read only.
func ClientTextsFor(language string) map[string]string {
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	a := clientTextsState.applied
	if a == nil || a.language != language {
		return nil
	}
	return a.flat
}

// ClientTextForEnglish returns the text of the column in use for this language whose
// English (the first value of its line in the client's dictionary) is exactly english;
// false without an accepted file for this language, without such an English, or if two keys
// with the same English have two different texts. Batch B4 (X14): a server rejection whose
// official text the client has in the player's language.
func ClientTextForEnglish(language, english string) (string, bool) {
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	a := clientTextsState.applied
	if a == nil || a.language != language || english == "" {
		return "", false
	}
	t, ok := a.byEnglish[english]
	return t, ok
}

// ServerTextFor returns the text of a message of our server in this language ("server"
// section of the accepted file, batch 104: X14): the exact English, otherwise the first
// pattern with values ({x}) that describes it, from the most specific to the least specific,
// the values carried over in order (a value that is itself a known sentence, with at least
// one space, is translated too). False without an accepted file for this language, without a
// "server" section or without a text for this English.
func ServerTextFor(language, english string) (string, bool) {
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	a := clientTextsState.applied
	if a == nil || a.language != language || english == "" || len(a.server) == 0 {
		return "", false
	}
	if t, ok := a.server[english]; ok {
		return t, true
	}
	for _, p := range a.serverPatterns {
		m := p.re.FindStringSubmatch(english)
		if m == nil || len(m)-1 != len(p.parts)-1 {
			continue
		}
		var b strings.Builder
		for i, part := range p.parts {
			b.WriteString(part)
			if i+1 < len(p.parts) {
				v := m[i+1]
				if t, ok := a.server[v]; ok && strings.Contains(v, " ") {
					v = t
				}
				b.WriteString(v)
			}
		}
		return b.String(), true
	}
	return "", false
}

// SetServerTextsForTest acts as if a file of this language, with these server texts
// (English -> text), were accepted (handler tests); restore brings back the previous state.
func SetServerTextsForTest(language string, server map[string]string) (restore func()) {
	exact, patterns := buildServerTexts(server)
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	status, applied := clientTextsState.status, clientTextsState.applied
	clientTextsState.status = ClientTextsStatus{Present: true, Applied: true, Language: language, Server: len(server)}
	clientTextsState.applied = &clientTexts{language: language, byFile: map[string]int{}, server: exact,
		serverPatterns: patterns}
	return func() {
		clientTextsState.Lock()
		defer clientTextsState.Unlock()
		clientTextsState.status, clientTextsState.applied = status, applied
	}
}

// SetClientTextsMapForTest acts as if a file of this language, with these texts, were
// accepted (tests of the catalogue, of the public site and of rejections); byEnglish:
// English -> text (ClientTextForEnglish), nil: none. restore brings back the previous state.
func SetClientTextsMapForTest(language string, texts map[string]string, byEnglish ...map[string]string) (restore func()) {
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	status, applied := clientTextsState.status, clientTextsState.applied
	clientTextsState.status = ClientTextsStatus{Present: true, Applied: true, Language: language, Texts: len(texts)}
	clientTextsState.applied = &clientTexts{language: language, byFile: map[string]int{}, flat: texts}
	if len(byEnglish) > 0 {
		clientTextsState.applied.byEnglish = byEnglish[0]
	}
	return func() {
		clientTextsState.Lock()
		defer clientTextsState.Unlock()
		clientTextsState.status, clientTextsState.applied = status, applied
	}
}

// ClientTextsServed reports whether the column of this language is published (file
// accepted). languageCheck.php offers the language only under this condition (X12).
func ClientTextsServed(language string) bool {
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	return clientTextsState.applied != nil && clientTextsState.applied.language == language
}

// ClientTextsTable returns the published F_RESOURCE_MST (gme/boot.MstVersions); false
// without an accepted file.
func ClientTextsTable() (ClientTableInfo, bool) {
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	if clientTextsState.applied == nil || clientTextsState.applied.resource.ID == "" {
		return ClientTableInfo{}, false
	}
	return clientTextsState.applied.resource, true
}

// ClientTextsPart returns a part of the published F_RESOURCE_MST, by its name
// (Ver<N>_hdt2N6mr[_i].dat): data for a re-encrypted part, file for a dump part served as
// is. False: this name is not a published part.
func ClientTextsPart(name string) (data []byte, file string, ok bool) {
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	a := clientTextsState.applied
	if a == nil || name == "" {
		return nil, "", false
	}
	for i, p := range a.parts {
		if mstPartFileName(a.resource.Version, a.resource.FileKey, int32(i+1), a.resource.FileCount) == name {
			return p.data, p.file, true
		}
	}
	return nil, "", false
}

// ClientTextsZip returns a published dictionary, from the requested path, which ends with
// /sgtext/<nom publié> (the client requests /content/sgtext/<nom>). False otherwise.
func ClientTextsZip(requestPath string) ([]byte, bool) {
	clean := path.Clean("/" + requestPath)
	if path.Base(path.Dir(clean)) != "sgtext" {
		return nil, false
	}
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	a := clientTextsState.applied
	if a == nil {
		return nil, false
	}
	i, ok := a.byFile[path.Base(clean)]
	if !ok || a.dicts[i].zip == nil {
		return nil, false
	}
	return a.dicts[i].zip, true
}

// EncodeClientPart builds a client table part made of these rows, in the dump's format
// (Base64, AES-128-ECB, PKCS#7), for tests and tools (the inverse of DecodeClientPart).
func EncodeClientPart(rows []json.RawMessage, aesKey string) []byte {
	return cuEncryptPart(rows, aesKey)
}

// ClientTextsDictionaries returns the published dictionaries, dump name -> published name
// (tests, admin). nil without an accepted file.
func ClientTextsDictionaries() map[string]string {
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	a := clientTextsState.applied
	if a == nil {
		return nil
	}
	out := make(map[string]string, len(a.dicts))
	for _, d := range a.dicts {
		out[d.base] = d.file
	}
	return out
}
