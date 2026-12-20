package imagegen

// The settings of the image generation (table imagegen_settings, one row): the provider key, a
// secret written by the owner and never shown back; the local servers (JSON, batch IG5: their
// tokens are secrets too); the models (JSON); the default model; the monthly cap; the
// background removal model (batches IG3 and IG6). Saved with a revision check, like the backup
// settings.

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bfserver/internal/db"
)

// Model is a model of the settings: a provider's endpoint of a known family, with its price.
type Model struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Provider    string `json:"provider"`
	Family      string `json:"family"`
	Endpoint    string `json:"endpoint"`
	PriceMicros int64  `json:"price_micros"`
	Enabled     bool   `json:"enabled"`
	// Server is the id of the local server of a local family's model ("": fal).
	Server string `json:"server,omitempty"`
}

// Settings are the stored settings.
type Settings struct {
	FalKey string
	// Servers are the local image servers (batch IG5).
	Servers      []Server
	Models       []Model
	DefaultModel string
	// CutoutModel is the background removal model ("": none, the removal is off).
	CutoutModel      string
	MonthlyCapMicros int64
	Revision         int64
	UpdatedAt        int64
	UpdatedBy        int64
	// ModelsDefault: no model list was ever saved, Models are the code's defaults.
	ModelsDefault bool
}

// Limits of the settings.
const (
	MaxModels       = 12
	MaxPriceMicros  = 100 * Micro
	MaxCapMicros    = 10_000 * Micro
	DefaultCap      = 20 * Micro
	maxLabelRunes   = 60
	minKeyLen       = 8
	maxKeyLen       = 512
	defaultProvider = "fal"
)

// Secrets are the secret columns: their value never goes to the log, nor to a page. The
// tokens of the servers (column servers) are secrets too: Value("servers") replaces each by
// whether it is set.
var Secrets = []string{"fal_key"}

// DefaultCutoutModel is the id of the default background removal model.
const DefaultCutoutModel = "cutout"

// DefaultModels returns a model per known family, enabled, at the family's endpoint and price
// (the background removal's id: DefaultCutoutModel).
func DefaultModels() []Model {
	var out []Model
	for _, f := range falFamilies {
		id := f.ID
		if f.Op == OpCutout {
			id = DefaultCutoutModel
		}
		out = append(out, Model{ID: id, Label: f.Label, Provider: f.Provider, Family: f.ID, Endpoint: f.Endpoint,
			PriceMicros: f.Price, Enabled: true})
	}
	return out
}

// Defaults returns the settings of a server that never saved any.
func Defaults() Settings {
	return Settings{Models: DefaultModels(), DefaultModel: falFamilies[0].ID, CutoutModel: DefaultCutoutModel,
		MonthlyCapMicros: DefaultCap, ModelsDefault: true}
}

// familyOp returns the operation of a model's family (OpGenerate for an unknown family).
func familyOp(m Model) string {
	if f, ok := knownFamily(m.Family); ok && f.Op != "" {
		return f.Op
	}
	return OpGenerate
}

// IsCutout reports whether m is a background removal model.
func (m Model) IsCutout() bool { return familyOp(m) == OpCutout }

// Model returns the model of this id.
func (s Settings) Model(id string) (Model, bool) {
	for _, m := range s.Models {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

// Default returns the default model when it is an enabled generation model, otherwise the first
// one.
func (s Settings) Default() (Model, bool) {
	if m, ok := s.Model(s.DefaultModel); ok && m.Enabled && !m.IsCutout() {
		return m, true
	}
	for _, m := range s.Models {
		if m.Enabled && !m.IsCutout() {
			return m, true
		}
	}
	return Model{}, false
}

// Enabled returns the enabled generation models (the form's choice), in the order of the
// settings.
func (s Settings) Enabled() []Model {
	var out []Model
	for _, m := range s.Models {
		if m.Enabled && !m.IsCutout() {
			out = append(out, m)
		}
	}
	return out
}

// Cutouts returns the background removal models, enabled or not, in the order of the settings.
func (s Settings) Cutouts() []Model {
	var out []Model
	for _, m := range s.Models {
		if m.IsCutout() {
			out = append(out, m)
		}
	}
	return out
}

// Cutout returns the background removal model when it is set and enabled.
func (s Settings) Cutout() (Model, bool) {
	if m, ok := s.Model(s.CutoutModel); ok && m.Enabled && m.IsCutout() {
		return m, true
	}
	return Model{}, false
}

// Server returns the local server of this id.
func (s Settings) Server(id string) (Server, bool) {
	for _, sv := range s.Servers {
		if sv.ID == id {
			return sv, true
		}
	}
	return Server{}, false
}

// serverAudit is a server as the audit log records it: its token only by whether it is set
// (bearer_set: the log would mask a key named after a token, audit.IsSensitiveKey).
type serverAudit struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	Kind           string `json:"kind"`
	URL            string `json:"url"`
	TimeoutMinutes int    `json:"timeout_minutes"`
	Enabled        bool   `json:"enabled"`
	BearerSet      bool   `json:"bearer_set"`
}

// Value returns the value of a column, for the audit log (a secret: whether it is set).
func (s Settings) Value(column string) any {
	switch column {
	case "fal_key":
		return s.FalKey != ""
	case "servers":
		out := make([]serverAudit, 0, len(s.Servers))
		for _, sv := range s.Servers {
			out = append(out, serverAudit{ID: sv.ID, Label: sv.Label, Kind: sv.Kind, URL: sv.URL,
				TimeoutMinutes: sv.TimeoutMinutes, Enabled: sv.Enabled, BearerSet: sv.Token != ""})
		}
		return out
	case "models":
		return s.Models
	case "default_model":
		return s.DefaultModel
	case "cutout_model":
		return s.CutoutModel
	case "monthly_cap_micros":
		return s.MonthlyCapMicros
	}
	return nil
}

// Store reads and writes the image generation tables.
type Store struct {
	db  *db.DB
	now func() time.Time
}

// NewStore returns the store of d; now nil: time.Now.
func NewStore(d *db.DB, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{db: d, now: now}
}

// Now returns the time of the store.
func (s *Store) Now() time.Time { return s.now() }

// Settings returns the settings (the defaults if the row is missing).
func (s *Store) Settings(ctx context.Context) (Settings, error) {
	res, err := s.db.Exec(ctx, "SELECT fal_key, servers, models, default_model, cutout_model, monthly_cap_micros, revision,"+
		" updated_at, updated_by FROM imagegen_settings WHERE id = 1;")
	if err != nil {
		return Settings{}, err
	}
	if res.Empty() {
		return Defaults(), nil
	}
	r := res.At(0)
	out := Settings{FalKey: r.String("fal_key"), DefaultModel: r.String("default_model"),
		CutoutModel: r.String("cutout_model"), MonthlyCapMicros: r.Int64("monthly_cap_micros"), Revision: r.Int64("revision"),
		UpdatedAt: r.Int64("updated_at"), UpdatedBy: r.Int64("updated_by")}
	if raw := r.String("servers"); raw != "" && raw != "null" {
		if err := json.Unmarshal([]byte(raw), &out.Servers); err != nil {
			return Settings{}, err
		}
	}
	raw := r.String("models")
	if raw == "" {
		out.Models, out.ModelsDefault = DefaultModels(), true
	} else if err := json.Unmarshal([]byte(raw), &out.Models); err != nil {
		return Settings{}, err
	}
	if out.DefaultModel == "" {
		out.DefaultModel = Defaults().DefaultModel
	}
	return out, nil
}

// ModelInput is a row of the models table of the form, as typed.
type ModelInput struct {
	ID, Label, Family, Endpoint, Price string
	// Server: the id of its local server ("": fal.ai).
	Server          string
	Enabled, Remove bool
	// New: the blank row of the form (its id is typed; an empty row is ignored).
	New bool
}

// ServerInput is a row of the local servers table of the form, as typed. The token is
// write-only: empty keeps the stored one (of an existing row), ClearToken removes it.
type ServerInput struct {
	ID, Label, Kind, URL, Token, Timeout string
	ClearToken, Enabled, Remove          bool
	// New: the blank row of the form (its id is typed; an empty row is ignored).
	New bool
}

// Update is a submitted settings form. The key is write-only: empty keeps the stored one,
// ClearFalKey removes it.
type Update struct {
	FalKey      string
	ClearFalKey bool
	// Servers: the local servers (batch IG5).
	Servers      []ServerInput
	Models       []ModelInput
	DefaultModel string
	// CutoutModel: the background removal model ("": none).
	CutoutModel string
	MonthlyCap  string
}

// UpdateFrom returns the form of the stored settings (without the key nor the tokens).
func UpdateFrom(s Settings) Update {
	u := Update{DefaultModel: s.DefaultModel, CutoutModel: s.CutoutModel, MonthlyCap: FormatUSD(s.MonthlyCapMicros, "")}
	u.MonthlyCap = strings.TrimPrefix(u.MonthlyCap, "$")
	for _, sv := range s.Servers {
		u.Servers = append(u.Servers, ServerInput{ID: sv.ID, Label: sv.Label, Kind: sv.Kind, URL: sv.URL,
			Timeout: strconv.Itoa(sv.TimeoutMinutes), Enabled: sv.Enabled})
	}
	for _, m := range s.Models {
		u.Models = append(u.Models, ModelInput{ID: m.ID, Label: m.Label, Family: m.Family, Endpoint: m.Endpoint,
			Price: strings.TrimPrefix(FormatUSD(m.PriceMicros, ""), "$"), Server: m.Server, Enabled: m.Enabled})
	}
	return u
}

// SaveResult is a save: the settings before and after, and the columns that changed.
type SaveResult struct {
	Before, After Settings
	Changed       []string
}

var modelIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// knownFamily returns the family of this id among the providers' families (a ComfyUI family
// as written in the code: its references come from its workflow, Service.Family).
func knownFamily(id string) (Family, bool) {
	for _, list := range [][]Family{falFamilies, comfyFamilies, openAIFamilies} {
		for _, f := range list {
			if f.ID == id {
				return f, true
			}
		}
	}
	return Family{}, false
}

// validKey reports whether a key is 8 to 512 printable characters without spaces.
func validKey(k string) bool {
	if len(k) < minKeyLen || len(k) > maxKeyLen || !utf8.ValidString(k) {
		return false
	}
	for _, r := range k {
		if r <= ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

// mergeServers returns the local servers of the form (the stored tokens kept), or adds the
// rejected fields to ve.
func mergeServers(cur Settings, in []ServerInput, ve *ValidationError) []Server {
	var out []Server
	seen := map[string]bool{}
	for i, row := range in {
		if row.New && strings.TrimSpace(row.ID+row.Label+row.URL+row.Token) == "" {
			continue
		}
		if row.Remove {
			continue
		}
		field := func(name string) string { return "server_" + name + "_" + itoa(i) }
		sv := Server{ID: strings.TrimSpace(row.ID), Label: strings.TrimSpace(row.Label), Kind: row.Kind, Enabled: row.Enabled}
		switch {
		case !serverIDRe.MatchString(sv.ID):
			ve.add(field("id"), tr.N("The id is 1 to 40 lower-case letters, digits and hyphens."))
		case seen[sv.ID]:
			ve.add(field("id"), tr.N("Another server has this id."))
		}
		seen[sv.ID] = true
		if n := utf8.RuneCountInString(sv.Label); n < 1 || n > maxLabelRunes {
			ve.add(field("label"), tr.N("The label is 1 to 60 characters."))
		}
		if !slices.Contains(ServerKinds, sv.Kind) {
			ve.add(field("kind"), tr.N("Choose a kind of server of the list."))
		}
		if u, ok := NormalizeServerURL(sv.Kind, row.URL); ok {
			sv.URL = u
		} else {
			ve.add(field("url"), tr.N("The address is http:// or https://, a host and maybe a port and a path, such as http://comfyui.lan:8188; no user, query or fragment."))
		}
		switch t := strings.TrimSpace(row.Timeout); {
		case t == "":
			sv.TimeoutMinutes = DefaultServerTimeout
		default:
			n, err := strconv.Atoi(t)
			if err != nil || n < 1 || n > MaxServerTimeout {
				ve.add(field("timeout"), tr.M("The time limit is a number of minutes from 1 to %d.", MaxServerTimeout))
			}
			sv.TimeoutMinutes = n
		}
		prev, had := cur.Server(sv.ID)
		switch tok := strings.TrimSpace(row.Token); {
		case tok != "":
			if validToken(tok) {
				sv.Token = tok
			} else {
				ve.add(field("token"), tr.N("The token is 1 to 512 printable characters, without spaces."))
			}
		case row.ClearToken:
		case had && !row.New && prev.Token != "" && sv.URL != "" && origin(sv.URL) != origin(prev.URL):
			// The token never follows the server to another scheme, host or port unasked.
			ve.add(field("token"), tr.N("The address changed: type the token again, or tick Remove the stored token."))
		case had && !row.New:
			sv.Token = prev.Token
		}
		out = append(out, sv)
	}
	if len(out) > MaxServers {
		ve.add("servers", tr.M("At most %d local servers.", MaxServers))
	}
	return out
}

// origin returns the scheme, host and port of a normalized address.
func origin(addr string) string {
	u, err := url.Parse(addr)
	if err != nil {
		return addr
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

// checkEndpoint checks the endpoint of model m of family fam (field: its form field): a fal
// endpoint id, the name of a model an OpenAI-compatible server serves, or a stored ComfyUI
// workflow that does what the family does.
func checkEndpoint(m Model, fam Family, workflows map[string]Workflow, field string, ve *ValidationError) {
	switch fam.Provider {
	case KindOpenAI:
		if !validServedModel(m.Endpoint) {
			ve.add(field, tr.N("The endpoint of an OpenAI-compatible model is the name of the model its server serves, such as Qwen/Qwen-Image-Edit-2511 (no spaces)."))
		}
	case KindComfyUI:
		w, ok := workflows[m.Endpoint]
		switch {
		case !ok:
			ve.add(field, tr.N("The endpoint of a ComfyUI model is the id of a stored workflow (ComfyUI workflows page)."))
		case w.Op != fam.Op && fam.Op == OpCutout:
			ve.add(field, tr.N("This workflow draws images: a background removal model needs a background removal workflow."))
		case w.Op != fam.Op:
			ve.add(field, tr.N("This workflow removes a background: a generation model needs a generation workflow."))
		}
	default:
		if !ValidEndpoint(m.Endpoint) {
			ve.add(field, tr.N("The endpoint is a model id of the provider, such as fal-ai/nano-banana-pro/edit."))
		}
	}
}

// merge returns the settings cur changed by the form in, or the rejected fields; workflows are
// the stored ComfyUI workflows, by id.
func merge(cur Settings, in Update, workflows map[string]Workflow) (Settings, error) {
	ve := &ValidationError{}
	next := cur
	next.Models = nil
	switch key := strings.TrimSpace(in.FalKey); {
	case key != "":
		if validKey(key) {
			next.FalKey = key
		} else {
			ve.add("fal_key", tr.N("The API key is 8 to 512 printable characters, without spaces."))
		}
	case in.ClearFalKey:
		next.FalKey = ""
	}
	next.Servers = mergeServers(cur, in.Servers, ve)
	seen := map[string]bool{}
	for i, row := range in.Models {
		if row.New && strings.TrimSpace(row.ID+row.Label+row.Endpoint) == "" {
			continue
		}
		if row.Remove {
			continue
		}
		field := func(name string) string { return "model_" + name + "_" + itoa(i) }
		m := Model{ID: strings.TrimSpace(row.ID), Label: strings.TrimSpace(row.Label), Provider: defaultProvider,
			Family: row.Family, Endpoint: strings.TrimSpace(row.Endpoint), Enabled: row.Enabled,
			Server: strings.TrimSpace(row.Server)}
		switch {
		case !modelIDRe.MatchString(m.ID):
			ve.add(field("id"), tr.N("The id is 1 to 40 lower-case letters, digits and hyphens."))
		case seen[m.ID]:
			ve.add(field("id"), tr.N("Another model has this id."))
		}
		seen[m.ID] = true
		if n := utf8.RuneCountInString(m.Label); n < 1 || n > maxLabelRunes {
			ve.add(field("label"), tr.N("The label is 1 to 60 characters."))
		}
		fam, ok := knownFamily(m.Family)
		if !ok {
			ve.add(field("family"), tr.N("Choose a family of the list."))
		} else {
			m.Provider = fam.Provider
			if fam.Local() {
				if sv, found := next.Server(m.Server); !found || sv.Kind != fam.Provider {
					ve.add(field("server"), tr.N("Choose a local server of the kind of its family: a ComfyUI for a ComfyUI family, an OpenAI-compatible server for the others."))
				}
			} else if m.Server != "" {
				ve.add(field("server"), tr.N("A fal.ai model runs on fal.ai: choose fal.ai as its server."))
			}
			checkEndpoint(m, fam, workflows, field("endpoint"), ve)
		}
		price := row.Price
		if ok && fam.Local() && strings.TrimSpace(price) == "" {
			price = "0" // a local model is free unless the owner sets an estimate
		}
		if p, ok := ParseUSD(price); !ok || p > MaxPriceMicros {
			ve.add(field("price"), tr.N("The price is a number of US dollars from 0 to 100, such as 0.15."))
		} else {
			m.PriceMicros = p
		}
		next.Models = append(next.Models, m)
	}
	if len(next.Models) == 0 {
		ve.add("models", tr.N("Keep at least one model."))
	}
	if len(next.Models) > MaxModels {
		ve.add("models", tr.M("At most %d models.", MaxModels))
	}
	next.DefaultModel = strings.TrimSpace(in.DefaultModel)
	if m, ok := next.Model(next.DefaultModel); len(next.Enabled()) > 0 && (!ok || !m.Enabled || m.IsCutout()) {
		ve.add("default_model", tr.N("Choose an enabled image generation model as the default."))
	}
	next.CutoutModel = strings.TrimSpace(in.CutoutModel)
	if m, ok := next.Model(next.CutoutModel); next.CutoutModel != "" && (!ok || !m.Enabled || !m.IsCutout()) {
		ve.add("cutout_model", tr.N("Choose an enabled background removal model, or none."))
	}
	if c, ok := ParseUSD(in.MonthlyCap); !ok || c > MaxCapMicros {
		ve.add("monthly_cap", tr.N("The monthly cap is a number of US dollars from 0 to 10,000 (0 refuses every paid job)."))
	} else {
		next.MonthlyCapMicros = c
	}
	next.ModelsDefault = false
	return next, ve.orNil()
}

func itoa(i int) string { return strconv.Itoa(i) }

// changed lists the columns whose value differs, in the order of the table.
func changed(a, b Settings) []string {
	var out []string
	if a.FalKey != b.FalKey {
		out = append(out, "fal_key")
	}
	if !slices.Equal(a.Servers, b.Servers) {
		out = append(out, "servers")
	}
	if a.ModelsDefault != b.ModelsDefault || !slices.Equal(a.Models, b.Models) {
		out = append(out, "models")
	}
	if a.DefaultModel != b.DefaultModel {
		out = append(out, "default_model")
	}
	if a.CutoutModel != b.CutoutModel {
		out = append(out, "cutout_model")
	}
	if a.MonthlyCapMicros != b.MonthlyCapMicros {
		out = append(out, "monthly_cap_micros")
	}
	return out
}

// Save validates and writes the settings in the name of the admin account actor. It returns a
// *ValidationError for rejected fields, ErrConflict if the settings changed since they were
// read (expected: the revision the form was built from; negative: no check).
func (s *Store) Save(ctx context.Context, actor, expected int64, in Update) (SaveResult, error) {
	if _, err := s.db.Exec(ctx, "INSERT INTO imagegen_settings(id) VALUES (1) ON CONFLICT(id) DO NOTHING;"); err != nil {
		return SaveResult{}, err
	}
	cur, err := s.Settings(ctx)
	if err != nil {
		return SaveResult{}, err
	}
	if expected >= 0 && expected != cur.Revision {
		return SaveResult{}, ErrConflict
	}
	list, err := s.Workflows(ctx)
	if err != nil {
		return SaveResult{}, err
	}
	workflows := map[string]Workflow{}
	for _, w := range list {
		workflows[w.ID] = w
	}
	next, err := merge(cur, in, workflows)
	if err != nil {
		return SaveResult{}, err
	}
	models, err := json.Marshal(next.Models)
	if err != nil {
		return SaveResult{}, err
	}
	servers := []byte("[]")
	if len(next.Servers) > 0 {
		if servers, err = json.Marshal(next.Servers); err != nil {
			return SaveResult{}, err
		}
	}
	next.Revision, next.UpdatedAt, next.UpdatedBy = cur.Revision+1, s.now().Unix(), actor
	res, err := s.db.Exec(ctx, "UPDATE imagegen_settings SET fal_key = $1, servers = $2, models = $3, default_model = $4,"+
		" cutout_model = $5, monthly_cap_micros = $6, revision = $7, updated_at = $8, updated_by = $9"+
		" WHERE id = 1 AND revision = $10;",
		next.FalKey, string(servers), string(models), next.DefaultModel, next.CutoutModel, next.MonthlyCapMicros, next.Revision,
		next.UpdatedAt, next.UpdatedBy, cur.Revision)
	if err != nil {
		return SaveResult{}, err
	}
	if res.AffectedRows() == 0 {
		return SaveResult{}, ErrConflict
	}
	return SaveResult{Before: cur, After: next, Changed: changed(cur, next)}, nil
}
