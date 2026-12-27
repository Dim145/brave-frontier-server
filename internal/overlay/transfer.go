package overlay

// Import and export of the overlay (plan § 4.13): a common JSON envelope,
//
//	{"format": "bf-web-export", "version": 1, "exported_at": "…Z", "server_commit": "…",
//	 "domain": "gates", "files": {"server/archive/gacha.json": {…}}, "records": {…}}
//
// where each file is in the forge format, as it is; or a single file, without an envelope,
// whose path is deduced from its content (or chosen). The import is validated as a dry run on
// the complete proposed state, shown file by file, then applied all or nothing (Write). The
// "records" sections (page texts, gift campaigns) are registered by the batches in charge of
// them (RegisterRecords).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
)

// Envelope format.
const (
	ExportFormat  = "bf-web-export"
	ExportVersion = 1
	// MaxImport: the size of an import, server/client_texts.json aside.
	MaxImport = 16 << 20
	// MaxUpload: the size of an import that carries server/client_texts.json, whose cap is higher
	// (extension X13).
	MaxUpload = forge.MaxClientTextsBytes
)

// MaxFileSize is the largest content the admin writes at path and keeps in its history.
func MaxFileSize(path string) int {
	if path == PathClientTexts {
		return forge.MaxClientTextsBytes
	}
	return MaxImport
}

// Envelope is the export envelope.
type Envelope struct {
	Format       string                     `json:"format"`
	Version      int                        `json:"version"`
	ExportedAt   string                     `json:"exported_at"`
	ServerCommit string                     `json:"server_commit"`
	Domain       string                     `json:"domain"`
	Files        map[string]json.RawMessage `json:"files"`
	Records      map[string]json.RawMessage `json:"records"`
}

// RecordSection is a "records" section of the envelope (batches W9, W10: page texts,
// templates and gift campaigns), written to the database.
type RecordSection struct {
	// Label: the name shown, a text of the module that registers the section.
	Label i18n.Msg
	// Export: the section as JSON (a list).
	Export func(ctx context.Context, d db.Database) (json.RawMessage, error)
	// Check: checks the imported section without writing anything; returns a summary, put in
	// the reader's language by whoever shows it.
	Check func(ctx context.Context, d db.Database, raw json.RawMessage) (i18n.Msg, error)
	// Apply: writes the section in the import transaction.
	Apply func(ctx context.Context, tx *db.Tx, raw json.RawMessage) error
	// State: optional, the hash of what the section would rewrite in the database. CheckRecords
	// keeps it in the import; if it has changed at apply time, the import is rejected (batch
	// 128, review 5-09: a modification made between the preview and the apply is not overwritten).
	State func(ctx context.Context, d db.Database) (string, error)
}

// RegisterRecords declares a "records" section of the complete import and export.
func (s *Service) RegisterRecords(name string, r RecordSection) {
	s.sectionsMu.Lock()
	defer s.sectionsMu.Unlock()
	s.sections[name] = r
}

func (s *Service) section(name string) (RecordSection, bool) {
	s.sectionsMu.RLock()
	defer s.sectionsMu.RUnlock()
	r, ok := s.sections[name]
	return r, ok
}

func (s *Service) sectionNames() []string {
	s.sectionsMu.RLock()
	defer s.sectionsMu.RUnlock()
	out := make([]string, 0, len(s.sections))
	for name := range s.sections {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Selection is what an export contains.
type Selection struct {
	Path   string // a file
	Domain string // a domain
	All    bool   // everything: the overlay and the "records" sections
}

// Export returns the envelope of the chosen files (indented), and its dated file name.
func (s *Service) Export(ctx context.Context, actor Actor, sel Selection) ([]byte, string, error) {
	if !s.Enabled() {
		return nil, "", ErrDisabled
	}
	env := Envelope{Format: ExportFormat, Version: ExportVersion, ExportedAt: s.now().UTC().Format(time.RFC3339),
		ServerCommit: s.cfg.Commit, Files: map[string]json.RawMessage{}, Records: map[string]json.RawMessage{}}
	paths, err := s.files()
	if err != nil {
		return nil, "", err
	}
	name := "overlay"
	switch {
	case sel.Path != "":
		p, err := CleanPath(sel.Path)
		if err != nil {
			return nil, "", err
		}
		paths = []string{p}
		name = safeFileName(strings.TrimSuffix(strings.ReplaceAll(p, "/", "-"), ".json"))
	case sel.Domain != "":
		sel.Domain = CanonDomain(sel.Domain)
		if DomainLabel(sel.Domain).IsZero() {
			return nil, "", &i18n.Error{Msg: tr.M("unknown domain: %q", sel.Domain), Err: ErrNothingToExport}
		}
		env.Domain = sel.Domain
		name = "overlay-" + sel.Domain
	case sel.All:
		env.Domain = DomainAll
		name = "overlay-complete"
	}
	var exported []string
	for _, p := range paths {
		spec, _ := Lookup(p)
		if sel.Domain != "" && spec.Domain != sel.Domain {
			continue
		}
		if spec.Kind.ID == KindManifest || (sel.Path == "" && spec.Unread != "") {
			continue
		}
		data, present, err := s.readFile(p)
		if err != nil {
			return nil, "", err
		}
		if !present {
			if sel.Path != "" {
				return nil, "", &i18n.Error{Msg: tr.M("%s: no file", p), Err: ErrNothingToExport}
			}
			continue
		}
		if !json.Valid(data) {
			// A file that is not JSON goes as text (the import will return it as it is).
			quoted, _ := json.Marshal(string(data))
			data = quoted
		}
		env.Files[p] = json.RawMessage(data)
		exported = append(exported, p)
	}
	if sel.All {
		for _, n := range s.sectionNames() {
			r, _ := s.section(n)
			raw, err := r.Export(ctx, s.cfg.DB)
			if err != nil {
				return nil, "", fmt.Errorf("section %s: %w", n, err)
			}
			env.Records[n] = raw
		}
	}
	out, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, "", err
	}
	out = append(out, '\n')
	filename := name + "-" + s.now().UTC().Format("20060102-150405") + ".json"
	_, _ = audit.Write(ctx, s.cfg.DB, actor.entry(audit.Entry{Action: "overlay.export", TargetKind: "overlay",
		TargetID: firstNonEmpty(sel.Path, sel.Domain, DomainAll), Summary: i18n.Encode(tr.M("export of %d file(s)", len(exported))),
		After: map[string]any{"files": exported, "bytes": len(out)}}))
	return out, filename, nil
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// ImportFile is a file of an import.
type ImportFile struct {
	Path    string
	Content []byte
	// Deduced: the path was deduced from the content (single file without an envelope).
	Deduced bool
}

// Import is an import read, not yet applied.
type Import struct {
	Envelope   bool
	Domain     string
	ExportedAt string
	Commit     string
	Files      []ImportFile
	Records    map[string]json.RawMessage
	// states: the hash of the sections that have one (RecordSection.State), taken by
	// CheckRecords at preview time.
	states map[string]string
}

// ErrNothingToExport: the export names a file that does not exist or an unknown domain
// (errors.Is).
var ErrNothingToExport = errors.New("nothing to export")

// ImportError is an unreadable import (strict JSON, envelope, paths). Its text is in the
// reader's language through i18n.Localize.
type ImportError struct{ Msg i18n.Msg }

func (e *ImportError) Error() string { return e.Msg.String() }

// Unwrap returns the text as an *i18n.Error, for i18n.Localize.
func (e *ImportError) Unwrap() error { return &i18n.Error{Msg: e.Msg} }

func importErr(m i18n.Msg) error { return &ImportError{Msg: m} }

// ParseImport reads an import: an envelope, or a single file (path given by path, otherwise
// deduced from the content). Strict JSON, 16 MiB at most; 32 with
// server/client_texts.json (MaxUpload), the rest of an envelope staying within 16.
func (s *Service) ParseImport(data []byte, path string) (*Import, error) {
	if len(data) > MaxUpload {
		return nil, importErr(tr.M("The import is %d bytes; %d MiB at most.", len(data), MaxUpload>>20))
	}
	if !utf8.Valid(data) {
		return nil, importErr(tr.N("The import is not UTF-8 text."))
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	var probe any
	if err := strictDecode(data, &probe); err != nil {
		return nil, importErr(tr.M("Invalid JSON: %v.", err))
	}
	if obj, ok := probe.(map[string]any); ok {
		if f, ok := obj["format"].(string); ok && f == ExportFormat {
			return s.parseEnvelope(data)
		}
	}
	imp := &Import{}
	if path == "" {
		var ok bool
		if path, ok = deducePath(probe); !ok {
			return nil, importErr(tr.N("The path of this file cannot be deduced from its content: choose it."))
		}
		imp.Files = []ImportFile{{Path: path, Content: canonical(data), Deduced: true}}
	} else {
		p, err := CleanPath(path)
		if err != nil {
			return nil, importErr(tr.M("Invalid path: %q.", path))
		}
		imp.Files = []ImportFile{{Path: p, Content: canonical(data)}}
	}
	if limit := MaxFileSize(imp.Files[0].Path); len(data) > limit {
		return nil, importErr(tr.M("The import is %d bytes; %d MiB at most.", len(data), limit>>20))
	}
	if err := checkImportPaths(imp.Files); err != nil {
		return nil, err
	}
	return imp, nil
}

func (s *Service) parseEnvelope(data []byte) (*Import, error) {
	var env Envelope
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		return nil, importErr(tr.M("Invalid envelope: %v.", err))
	}
	if env.Version != ExportVersion {
		return nil, importErr(tr.M("Unknown envelope version %d (1 expected).", env.Version))
	}
	env.Domain = CanonDomain(env.Domain) // an envelope written before 2026-12-06
	if env.Domain != "" && env.Domain != DomainAll && DomainLabel(env.Domain).IsZero() {
		return nil, importErr(tr.M("Unknown domain: %q.", env.Domain))
	}
	imp := &Import{Envelope: true, Domain: env.Domain, ExportedAt: env.ExportedAt, Commit: env.ServerCommit,
		Records: env.Records}
	paths := make([]string, 0, len(env.Files))
	for p := range env.Files {
		paths = append(paths, p)
	}
	if rest := len(data) - len(env.Files[PathClientTexts]); rest > MaxImport {
		return nil, importErr(tr.M("The import is %d bytes without server/client_texts.json; %d MiB at most.", rest, MaxImport>>20))
	}
	sort.Strings(paths)
	for _, p := range paths {
		clean, err := CleanPath(p)
		if err != nil {
			return nil, importErr(tr.M("Invalid path in the envelope: %q.", p))
		}
		raw := env.Files[p]
		var text string
		content := canonical(raw)
		if json.Unmarshal(raw, &text) == nil {
			content = []byte(text) // a file exported as text
		}
		imp.Files = append(imp.Files, ImportFile{Path: clean, Content: content})
	}
	for name := range env.Records {
		if _, ok := s.section(name); !ok {
			return nil, importErr(tr.M("Unknown \"records\" section: %q (no module handles it).", name))
		}
	}
	if len(imp.Files) == 0 && len(imp.Records) == 0 {
		return nil, importErr(tr.N("The envelope holds no file."))
	}
	if err := checkImportPaths(imp.Files); err != nil {
		return nil, err
	}
	return imp, nil
}

// checkImportPaths checks that each imported file is a file the admin writes.
func checkImportPaths(files []ImportFile) error {
	for _, f := range files {
		spec, ok := Lookup(f.Path)
		if !ok || !spec.Writable {
			return importErr(tr.M("%s is not an overlay file the admin writes.", f.Path))
		}
	}
	return nil
}

// strictDecode decodes a single JSON value, with no text after it.
func strictDecode(data []byte, out *any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if _, err := dec.Token(); err == nil {
		return tr.Errorf("text after the value")
	}
	return nil
}

// canonical returns the JSON indented by two spaces (stable form of an imported file).
func canonical(raw []byte) []byte {
	var out bytes.Buffer
	if err := json.Indent(&out, bytes.TrimSpace(raw), "", "  "); err != nil {
		return raw
	}
	out.WriteByte('\n')
	return out.Bytes()
}

// deducePath returns the path of a single file, based on its content.
func deducePath(v any) (string, bool) {
	switch t := v.(type) {
	case []any:
		// login_campaign.json: a list of days.
		if len(t) > 0 {
			if obj, ok := t[0].(map[string]any); ok && has(obj, "day", "rewards") {
				return "server/archive/login_campaign.json", true
			}
		}
		return "", false
	case map[string]any:
		if table, ok := t["table"].(string); ok && has(t, "format") {
			return "server/mst/" + table, true
		}
		if file, ok := t["file"].(string); ok && has(t, "format", "records") {
			return "server/archive/" + file, true
		}
		switch {
		case has(t, "page", "posts"):
			return "news/posts.json", true
		case has(t, "format") && (has(t, "squads") || has(t, "unlocks") || has(t, "schedules")):
			return "server/rules.json", true
		case has(t, "format", "gems", "zel", "karma"):
			return "server/starter.json", true
		case has(t, "format") && (has(t, "days") || has(t, "always_open") || has(t, "weekend_opens_all")):
			// The Vortex days (extension X6); `{"format": 1}` alone says nothing.
			return PathVortex, true
		case has(t, "format", "enabled") && len(t) == 2+countKeys(t, "bot_share_pct", "level_pct", "stats_pct",
			"rarity_min", "rarity_max", "style", "elements", "names"):
			// The generated Arena bots (extension X27): these fields alone.
			return PathArenaBots, true
		case has(t, "format", "enabled", "gifts") && len(t) == 3+countKeys(t, "absent_days", "text"):
			// The comeback gift (extension X29): these fields alone.
			return PathComebackGift, true
		case has(t, "format", "event") && len(t) == 2:
			// The Frontier Hunter event in service (extension X7): these two fields alone.
			return PathHunterEvent, true
		case has(t, "format", "rotation", "first_week") && len(t) == 3+countKeys(t, "weeks"):
			// The Frontier Hunter events in turn (extension X30): these fields alone.
			return PathHunterEvent, true
		case clientUnitsShape(t):
			// The units published to the client (extension X9): before capture.json, which also has
			// "units".
			return PathClientUnits, true
		case clientRaidsShape(t):
			// The raid quests, bosses and maps published to the client (extension X21): before the
			// original raids (X8), which also have "quests" (a list of objects).
			return PathClientRaids, true
		case clientPlacesShape(t):
			// The dungeons and missions published to the client (extension X20): before
			// capture.json, which also has "missions" (an object).
			return PathClientPlaces, true
		case has(t, "format", "language", "texts") && len(t) == 3+countKeys(t, "added", "server", "english"):
			// The client texts per language (extension X13): these three fields alone, plus the
			// optional sections of batch 104 ("added", "server") and of 2026-12-06 ("english").
			return PathClientTexts, true
		case has(t, "format", "language", "dictionary") && len(t) == 3+countKeys(t, "texts", "added", "english"):
			// The client texts of a dictionary (X13, one file per dictionary): it names its file.
			name, _ := t["dictionary"].(string)
			p := ClientTextsDir + "/" + name + ".json"
			return p, p != forge.ClientTextsServerFile && IsClientTextsDict(p)
		case has(t, "format", "language", "server") && len(t) == 3:
			// The server's own texts, in the same folder.
			return forge.ClientTextsServerFile, true
		case has(t, "format", "language", "group", "scripts") && len(t) == 4:
			// The quest dialogues of a group in a language (extension X41): it names its file.
			language, _ := t["language"].(string)
			group, _ := t["group"].(string)
			p := ClientScriptsDir + "/" + language + "/" + group + ".json"
			return p, IsClientScripts(p)
		case has(t, "format") && (has(t, "quests") || has(t, "drops")):
			// The original raids (extension X8).
			return PathRaids, true
		case has(t, "first_week", "slot_tiles", "pool"):
			return "server/archive/summon_rotation.json", true
		case has(t, "first_week", "grace_seconds", "pool"):
			return "server/archive/event_rotation.json", true
		case has(t, "chance_by_line_rarity"):
			return "server/archive/boss_drops.json", true
		case has(t, "units") || has(t, "missions") && !has(t, "id"):
			return "server/capture.json", true
		case has(t, mstTables["unit_mst.json"].Wrapper):
			return "server/unit_mst.json", true
		case has(t, "id", "energy_cost", "stages"):
			if id, ok := t["id"].(json.Number); ok {
				return "server/missions/" + id.String() + ".json", true
			}
		}
		for _, k := range []string{"fusion_sp_chance_pct", "dup_evo_enabled", "capture_floor_pct", "boss_drop_merit_pct"} {
			if has(t, k) {
				return "server/tuning.json", true
			}
		}
	}
	return "", false
}

func has(obj map[string]any, keys ...string) bool {
	for _, k := range keys {
		if _, ok := obj[k]; !ok {
			return false
		}
	}
	return true
}

// countKeys returns how many of these keys the object has.
func countKeys(obj map[string]any, keys ...string) int {
	n := 0
	for _, k := range keys {
		if _, ok := obj[k]; ok {
			n++
		}
	}
	return n
}

// Changes returns the changes of an import, prepared on the current state (hashes). A file
// whose JSON is the same as the current one (up to formatting) keeps its bytes: it is not
// rewritten (a file read at startup does not wait for nothing).
func (s *Service) Changes(imp *Import) ([]Change, error) {
	var out []Change
	for _, f := range imp.Files {
		cur, present, err := s.readFile(f.Path)
		if err != nil {
			return nil, err
		}
		c := Change{Path: f.Path, Content: f.Content}
		if present {
			c.BaseSHA = sha(cur)
			var a, b any
			if decode(cur, &a) == nil && decode(f.Content, &b) == nil && jsonEqual(a, b) {
				c.Content = cur
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// CheckRecords checks the "records" sections of an import without writing anything. It also
// keeps in imp the hash of the sections that have one (RecordSection.State): this is the
// preview, which ApplyImport compares with the database of the moment. The summaries are
// keyed by section name.
func (s *Service) CheckRecords(ctx context.Context, imp *Import) (map[string]i18n.Msg, error) {
	out, states, err := s.checkRecords(ctx, imp)
	if err != nil {
		return nil, err
	}
	imp.states = states
	return out, nil
}

func (s *Service) checkRecords(ctx context.Context, imp *Import) (sums map[string]i18n.Msg, states map[string]string, err error) {
	sums, states = map[string]i18n.Msg{}, map[string]string{}
	for name, raw := range imp.Records {
		r, ok := s.section(name)
		if !ok {
			return nil, nil, importErr(tr.M("Unknown \"records\" section: %q.", name))
		}
		sum, err := r.Check(ctx, s.cfg.DB, raw)
		if err != nil {
			return nil, nil, importErr(tr.M("Section %s: %v", name, err))
		}
		sums[name] = sum
		if r.State != nil {
			st, err := r.State(ctx, s.cfg.DB)
			if err != nil {
				return nil, nil, err
			}
			states[name] = st
		}
	}
	return sums, states, nil
}

// stale returns a section whose hash has changed since the preview, read in d (the database,
// or the import transaction); nil if none.
func (s *Service) stale(ctx context.Context, d db.Database, imp *Import) error {
	for name, want := range imp.states {
		r, ok := s.section(name)
		if !ok || r.State == nil {
			continue
		}
		got, err := r.State(ctx, d)
		if err != nil {
			return err
		}
		if got != want {
			return importErr(tr.M("%s: the database has changed since the preview (a change made in the meantime); nothing was imported.", r.Label))
		}
	}
	return nil
}

// ApplyImport applies a prepared import (changes, with the hashes of the preview), files and
// "records" sections, all or nothing. A section that has changed since the preview
// (CheckRecords) is a rejection.
func (s *Service) ApplyImport(ctx context.Context, actor Actor, imp *Import, changes []Change) ([]WriteResult, *Report, error) {
	if _, _, err := s.checkRecords(ctx, imp); err != nil {
		return nil, nil, err
	}
	if err := s.stale(ctx, s.cfg.DB, imp); err != nil {
		return nil, nil, err
	}
	summary := i18n.Encode(tr.M("import of %d file(s)", len(changes)))
	if imp.Domain != "" {
		summary = i18n.Encode(tr.M("import of %d file(s) (domain %s)", len(changes), imp.Domain))
	}
	var results []WriteResult
	var rep *Report
	if len(changes) > 0 {
		var err error
		results, rep, err = s.Write(ctx, actor, OriginImport, summary, changes)
		if err != nil {
			return nil, rep, err
		}
	}
	if len(imp.Records) == 0 {
		return results, rep, nil
	}
	err := db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		if err := s.stale(ctx, tx, imp); err != nil {
			return err
		}
		for name, raw := range imp.Records {
			r, _ := s.section(name)
			if err := r.Apply(ctx, tx, raw); err != nil {
				return fmt.Errorf("section %s: %w", name, err)
			}
			if _, err := audit.Write(ctx, tx, actor.entry(audit.Entry{Action: "overlay.import", TargetKind: "records",
				TargetID: name, Summary: i18n.Encode(tr.M("import of the section %s", name))})); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		// The files are written: revert them, to stay all or nothing. A file the import created
		// has no previous version: it is deleted (batch 128, review 5-10).
		for _, r := range results {
			v, verr := s.previousVersion(ctx, r.Path, r.Version)
			if verr != nil {
				continue
			}
			c := Change{Path: r.Path, Delete: true}
			if v != nil {
				var cerr error
				if c, cerr = v.Change(r.SHA); cerr != nil {
					continue
				}
			} else if r.SHA == "" {
				continue
			}
			c.AnyBase = true
			_, _, _ = s.Write(ctx, actor, OriginRollback, i18n.Encode(tr.N("import cancelled")), []Change{c})
		}
		return nil, rep, err
	}
	return results, rep, nil
}

// previousVersion returns the version of path that precedes the version id.
func (s *Service) previousVersion(ctx context.Context, path string, id int64) (*Version, error) {
	p1, p2 := pathNames(path)
	res, err := s.cfg.DB.Exec(ctx,
		"SELECT id FROM admin_overlay_versions WHERE (path = $1 OR path = $2) AND id < $3 ORDER BY id DESC LIMIT 1;", p1, p2, id)
	if err != nil || res.Empty() {
		return nil, err
	}
	return s.Version(ctx, res.At(0).Int64("id"))
}

// safeFileName returns an export file name without any character that would break out of the
// Content-Disposition header (quote, semicolon, space…): letters, digits, dot, hyphen and
// underscore; the rest becomes "_".
func safeFileName(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		}
		return '_'
	}, name)
}

// clientPlacesShape checks the shape of server/client_places.json (extension X20): format, and
// dungeons, missions, lands or recipes (batch AT4b) as lists, nothing else.
func clientPlacesShape(t map[string]any) bool {
	if !has(t, "format") || !(has(t, "dungeons") || has(t, "missions") || has(t, "lands") || has(t, "recipes")) {
		return false
	}
	for name, v := range t {
		switch name {
		case "format":
		case "dungeons", "missions", "lands", "recipes":
			if _, list := v.([]any); !list {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// clientRaidsShape checks the shape of server/client_raids.json (extension X21): format, and
// nothing other than quests, bosses, maps (lists of ids as text) and elemental_locks (list).
// raids.json (X8) has "quests" as a list of objects.
func clientRaidsShape(t map[string]any) bool {
	if !has(t, "format") || !(has(t, "quests") || has(t, "bosses") || has(t, "maps") || has(t, "elemental_locks")) {
		return false
	}
	for name, v := range t {
		switch name {
		case "format":
		case "quests", "bosses", "maps":
			list, ok := v.([]any)
			if !ok {
				return false
			}
			for _, id := range list {
				if _, text := id.(string); !text {
					return false
				}
			}
		case "elemental_locks":
			if _, list := v.([]any); !list {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// clientUnitsShape checks the shape of server/client_units.json (extensions X9 and X10):
// format, units as a list, and nothing other than rows and archive. capture.json has "units"
// as an object.
func clientUnitsShape(t map[string]any) bool {
	if !has(t, "format", "units") {
		return false
	}
	if _, list := t["units"].([]any); !list {
		return false
	}
	for name := range t {
		// items: the items published to the client (2026-11-14).
		if name != "format" && name != "units" && name != "rows" && name != "archive" && name != "items" {
			return false
		}
	}
	return true
}
