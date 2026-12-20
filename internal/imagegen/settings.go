package imagegen

// The settings of the image generation (table imagegen_settings, one row): the provider key, a
// secret written by the owner and never shown back; the models (JSON); the default model; the
// monthly cap; the background removal model (batches IG3 and IG6). Saved with a revision check,
// like the backup settings.

import (
	"context"
	"encoding/json"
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
}

// Settings are the stored settings.
type Settings struct {
	FalKey       string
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

// Secrets are the secret columns: their value never goes to the log, nor to a page.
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

// Value returns the value of a column, for the audit log (a secret: whether it is set).
func (s Settings) Value(column string) any {
	switch column {
	case "fal_key":
		return s.FalKey != ""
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
	res, err := s.db.Exec(ctx, "SELECT fal_key, models, default_model, cutout_model, monthly_cap_micros, revision,"+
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
	Enabled, Remove                    bool
	// New: the blank row of the form (its id is typed; an empty row is ignored).
	New bool
}

// Update is a submitted settings form. The key is write-only: empty keeps the stored one,
// ClearFalKey removes it.
type Update struct {
	FalKey       string
	ClearFalKey  bool
	Models       []ModelInput
	DefaultModel string
	// CutoutModel: the background removal model ("": none).
	CutoutModel string
	MonthlyCap  string
}

// UpdateFrom returns the form of the stored settings (without the key).
func UpdateFrom(s Settings) Update {
	u := Update{DefaultModel: s.DefaultModel, CutoutModel: s.CutoutModel, MonthlyCap: FormatUSD(s.MonthlyCapMicros, "")}
	u.MonthlyCap = strings.TrimPrefix(u.MonthlyCap, "$")
	for _, m := range s.Models {
		u.Models = append(u.Models, ModelInput{ID: m.ID, Label: m.Label, Family: m.Family, Endpoint: m.Endpoint,
			Price: strings.TrimPrefix(FormatUSD(m.PriceMicros, ""), "$"), Enabled: m.Enabled})
	}
	return u
}

// SaveResult is a save: the settings before and after, and the columns that changed.
type SaveResult struct {
	Before, After Settings
	Changed       []string
}

var modelIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// knownFamily returns the family of this id among the providers' families.
func knownFamily(id string) (Family, bool) {
	for _, f := range falFamilies {
		if f.ID == id {
			return f, true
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

// merge returns the settings cur changed by the form in, or the rejected fields.
func merge(cur Settings, in Update) (Settings, error) {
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
			Family: row.Family, Endpoint: strings.TrimSpace(row.Endpoint), Enabled: row.Enabled}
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
		}
		if !ValidEndpoint(m.Endpoint) {
			ve.add(field("endpoint"), tr.N("The endpoint is a model id of the provider, such as fal-ai/nano-banana-pro/edit."))
		}
		if p, ok := ParseUSD(row.Price); !ok || p > MaxPriceMicros {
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
		ve.add("monthly_cap", tr.N("The monthly cap is a number of US dollars from 0 to 10,000 (0 refuses every job)."))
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
	next, err := merge(cur, in)
	if err != nil {
		return SaveResult{}, err
	}
	models, err := json.Marshal(next.Models)
	if err != nil {
		return SaveResult{}, err
	}
	next.Revision, next.UpdatedAt, next.UpdatedBy = cur.Revision+1, s.now().Unix(), actor
	res, err := s.db.Exec(ctx, "UPDATE imagegen_settings SET fal_key = $1, models = $2, default_model = $3,"+
		" cutout_model = $4, monthly_cap_micros = $5, revision = $6, updated_at = $7, updated_by = $8"+
		" WHERE id = 1 AND revision = $9;",
		next.FalKey, string(models), next.DefaultModel, next.CutoutModel, next.MonthlyCapMicros, next.Revision,
		next.UpdatedAt, next.UpdatedBy, cur.Revision)
	if err != nil {
		return SaveResult{}, err
	}
	if res.AffectedRows() == 0 {
		return SaveResult{}, ErrConflict
	}
	return SaveResult{Before: cur, After: next, Changed: changed(cur, next)}, nil
}
