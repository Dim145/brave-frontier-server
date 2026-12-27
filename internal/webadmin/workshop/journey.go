package workshop

// The journey of a unit (docs/web/workshop.md § "The journey of a unit"): choose where to start
// from, then one page per question, the draft saved at each step. It writes through the same
// CreateWith and SaveWith as the page that holds every field: a step only sends its own fields,
// the others keep the value of the draft.

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	core "bfserver/internal/workshop"
)

// unitStep is a page of the journey: the fields and the sections of the unit's form it asks for.
type unitStep struct {
	ID       string
	Title    i18n.Msg
	Fields   []string // the essential ones, in order
	Expert   []string // folded
	Sections []string
}

var unitSteps = []unitStep{
	{ID: "identity", Title: tr.N("Identity##step"), Fields: []string{"name", "rarity", "element", "gender", "cost"}, Expert: []string{"id", "template", "price"},
		Sections: []string{"texts", "evolution"}},
	{ID: "stats", Title: tr.N("Stats##step"), Fields: []string{"hp_min", "hp_max", "atk_min", "atk_max", "def_min", "def_max", "rec_min", "rec_max"},
		Expert: []string{"max_level", "exp_type"}},
	{ID: "skills", Title: tr.N("Skills##step"), Sections: []string{"leader", "bb", "sbb", "ubb", "extra"}},
	{ID: "images", Title: tr.N("Pictures##step"), Sections: []string{"hit", "frames", "altart"}},
	{ID: "check", Title: tr.N("Check and publish##step")},
}

func stepIndex(id string) int {
	return slices.IndexFunc(unitSteps, func(s unitStep) bool { return s.ID == id })
}

// stepOfField returns the step that asks for a field; what no step names (the framing, the
// sprite, the files) belongs to the pictures.
func stepOfField(info core.KindInfo, name string) string {
	for _, f := range info.Fields {
		if f.Name != name {
			continue
		}
		for _, s := range unitSteps {
			if slices.Contains(s.Fields, name) || slices.Contains(s.Expert, name) || (f.Section != "" && slices.Contains(s.Sections, f.Section)) {
				return s.ID
			}
		}
	}
	return "images"
}

// stepForm returns the draft's form with the fields that step sent.
func stepForm(info core.KindInfo, draft, sent core.Form, step string) core.Form {
	out := core.Form{}
	for name, v := range draft {
		out[name] = v
	}
	for name, v := range sent {
		if stepOfField(info, name) == step {
			out[name] = v
		}
	}
	return out
}

func stepPath(id int64, step string) string {
	return "/workshop/" + strconv.FormatInt(id, 10) + "/step/" + step
}

// after returns where a save leads: the next step with "Save and continue", otherwise the page
// it came from, which says what was done.
func (m *module) after(r *http.Request, id int64, code string) string {
	step := r.PathValue("step")
	if step == "" {
		return "/workshop/" + strconv.FormatInt(id, 10) + "?done=" + code
	}
	if i := stepIndex(step); r.PostFormValue("op") == "next" && i >= 0 && i+1 < len(unitSteps) {
		return stepPath(id, unitSteps[i+1].ID)
	}
	return stepPath(id, step) + "?done=" + code
}

// backTo returns the page a small form of the files came from.
func backTo(r *http.Request, id int64) string {
	if r.PostFormValue("back") == "images" {
		return stepPath(id, "images")
	}
	return "/workshop/" + strconv.FormatInt(id, 10)
}

// ---- Where to start from ------------------------------------------------------------------

type modelCard struct {
	ID            int32
	Name, Element string
	Rarity        int
	Art, Href     string
}

type unitNewView struct {
	Query, Element, Rarity string
	Elements, Rarities     []core.Option
	Models                 []modelCard
	Found                  int
	NoneHref               string
	// Chosen is the model picked, nil: still to pick; None: no model in mind, Chosen is then the
	// skeleton the game needs.
	Chosen  *modelCard
	None    bool
	Name    string
	Copy    bool
	Refused string // why this model cannot serve
}

// modelsShown is how many models a search shows.
const modelsShown = 24

func (m *module) unitNew(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	q := r.URL.Query()
	m.unitNewPage(w, r, c, http.StatusOK, q.Get("model"), "", true, "")
}

func (m *module) cardOfUnit(u catalog.Unit) modelCard {
	v := modelCard{ID: u.ID, Name: u.Name, Element: u.Element, Rarity: int(u.Rarity)}
	if m.cfg.HasFile(u.Thumb()) {
		v.Art = "/content/" + u.Thumb()
	}
	return v
}

func (m *module) unitNewPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, model, name string, copyFiles bool, problem string) {
	k, ok := m.svc().Kind("unit")
	if !ok {
		m.fail(w, r, c, core.ErrNotFound)
		return
	}
	q := r.URL.Query()
	v := unitNewView{Query: strings.TrimSpace(q.Get("q")), Element: q.Get("element"), Rarity: q.Get("rarity"), Name: name, Copy: copyFiles, None: model == "none"}
	for _, f := range k.Info().Fields {
		switch f.Name {
		case "element":
			v.Elements = f.Options
		case "rarity":
			v.Rarities = f.Options
		}
	}
	cat := m.cfg.Catalog()
	if model != "" {
		from := model
		if v.None {
			from = ""
		}
		f, err := m.svc().NewFormWith(r.Context(), "unit", from, nil)
		if err != nil {
			v.Refused = c.Localize(err)
		} else if j, err := m.svc().JudgeForm(r.Context(), 0, "unit", withName(f, "x")); err == nil {
			for _, e := range j.Errors {
				if e.Field == "template" {
					v.Refused = c.Text(e.Msg)
				}
			}
		}
		id, _ := strconv.ParseInt(f.Get("template"), 10, 32)
		card := modelCard{ID: int32(id), Name: f.Get("template")}
		if cat != nil {
			if u, ok := cat.Unit(int32(id)); ok {
				card = m.cardOfUnit(u)
			}
		}
		if err != nil {
			card.Name = model
		}
		v.Chosen = &card
	}
	if v.Chosen == nil && cat != nil {
		rarity, _ := strconv.Atoi(v.Rarity)
		n, _ := strconv.Atoi(v.Element)
		element := catalog.ElementKey(int32(n))
		list := cat.Units()
		if v.Query != "" {
			list = cat.SearchUnits(catalog.ParseQuery(v.Query), 0)
		} else {
			list = slices.Clone(list)
			slices.SortStableFunc(list, func(a, b catalog.Unit) int { return int(b.Rarity-a.Rarity)*1_000_000_000 + int(b.ID-a.ID) })
		}
		for _, u := range list {
			if u.Kind != 0 || (rarity != 0 && int(u.Rarity) != rarity) || (element != "" && u.Element != element) {
				continue
			}
			v.Found++
			if len(v.Models) < modelsShown {
				card := m.cardOfUnit(u)
				card.Href = "/workshop/unit/new?model=" + strconv.Itoa(int(u.ID))
				v.Models = append(v.Models, card)
			}
		}
	}
	p := m.page(r, c, c.T("New unit"), web.Crumb{Label: c.T("New unit")})
	p.Lead = c.T("Choose the unit yours looks like: it gives its stats, its skills and its battle animations, and you change what you want.")
	line, mood := c.T("Pick a unit that fights like yours. You can change everything afterwards, even its pictures."), web.MoodNeutral
	switch {
	case v.Refused != "":
		line, mood = c.T("That one cannot serve as a model. Choose another."), web.MoodWorried
	case v.Chosen != nil:
		line, mood = c.T("Good choice. Give yours a name, and we begin."), web.MoodHappy
	}
	webadmin.Guide(p, line, mood)
	p.Problem = problem
	p.Data = v
	m.render(w, r, status, "unit_new", p)
}

func withName(f core.Form, name string) core.Form {
	out := core.Form{}
	for k, v := range f {
		out[k] = v
	}
	out["name"] = name
	return out
}

// unitCreate creates the draft of the journey: the model's values under a new name.
func (m *module) unitCreate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	model, name := strings.TrimSpace(r.PostFormValue("model")), strings.TrimSpace(r.PostFormValue("name"))
	copyFiles := r.PostFormValue("copy_template") != ""
	refuse := func(problem string) {
		m.unitNewPage(w, r, c, http.StatusUnprocessableEntity, model, name, copyFiles, problem)
	}
	if model == "" {
		http.Redirect(w, r, "/workshop/unit/new", http.StatusSeeOther)
		return
	}
	if name == "" {
		refuse(c.T("Give the unit a name: players read it everywhere."))
		return
	}
	from := model
	if model == "none" {
		from = ""
	}
	f, err := m.svc().NewFormWith(r.Context(), "unit", from, nil)
	if err != nil {
		refuse(c.Localize(err))
		return
	}
	f["name"] = name
	if model == "none" { // only the skeleton stays: its texts and its skills are not the new unit's
		for _, field := range []string{"description", "fusion_line", "evolution_line", "summon_line"} {
			f[field] = ""
		}
		for _, field := range []string{"leader", "bb", "sbb", "ubb", "extra"} {
			f[field] = ""
		}
	}
	d, err := m.svc().CreateWith(r.Context(), actorOf(c), "unit", f, core.Sent{CopyModel: copyFiles})
	var input *core.InputError
	switch {
	case errors.As(err, &input):
		var all []string
		for _, e := range input.Errors {
			all = append(all, c.Text(e.Msg))
		}
		refuse(strings.Join(all, " "))
	case err != nil:
		m.fail(w, r, c, err)
	default:
		http.Redirect(w, r, stepPath(d.ID, "identity")+"?done=started", http.StatusSeeOther)
	}
}

// ---- The steps ----------------------------------------------------------------------------

type statRow struct {
	Label                string
	Min, Max             fieldView
	Model                int32 // the model's figure at the maximum level; 0: unknown
	Low, High            int32 // the usual ones of the rarity; 0: unknown
	Under, Over, Unusual bool
}

type stepError struct{ Text, Href string }

type stepViewPage struct {
	contentView
	ID              int64
	Wizard          []web.Step
	Title           string
	Essential       []fieldView
	Expert          []fieldView
	ExpertOpen      bool
	Parts           []sectionView
	Files           *filesView
	Stats           []statRow
	StatsOf         string // the rarity, in words
	StatsUnits      int
	Model           *modelCard
	Back, Next      string
	NextName        string
	Wrong           []stepError
	Portrait        string
	Plan            *publishView // the last step
	RarityN         int
	ElementKey      string
	Live, Scheduled bool
}

// Form is the view of the whole form, for the pieces shared with the page that holds it all.
func (v stepViewPage) Form() contentView { return v.contentView }

func (m *module) step(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	d, k, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	if d.Kind != "unit" || stepIndex(r.PathValue("step")) < 0 {
		m.fail(w, r, c, core.ErrNotFound)
		return
	}
	var j *core.Judgment
	if m.svc().Enabled() {
		var err error
		if j, err = m.svc().Judge(r.Context(), d); err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	m.stepPage(w, r, c, http.StatusOK, k, d, d.Form, nil, j, "", r.PathValue("step"))
}

// stepSave saves the fields of a step (save, with the merge of stepForm).
func (m *module) stepSave(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if i := stepIndex(r.PathValue("step")); i < 0 || i == len(unitSteps)-1 {
		m.fail(w, r, c, core.ErrNotFound)
		return
	}
	m.save(w, r, c)
}

func (m *module) stepPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, k core.Kind, d *core.Draft,
	form core.Form, errs []core.FieldError, j *core.Judgment, problem, step string) {
	at := stepIndex(step)
	if d.Kind != "unit" || at < 0 {
		m.fail(w, r, c, core.ErrNotFound)
		return
	}
	s := unitSteps[at]
	cv := m.viewOf(r, c, k, d, form, errs, j)
	cv.Step = step
	v := stepViewPage{contentView: cv, ID: d.ID, Title: c.Text(s.Title), Portrait: m.artOf(d), ElementKey: elementKey(form.Get("element"))}
	v.RarityN, _ = strconv.Atoi(form.Get("rarity"))
	if cv.Check != nil {
		v.Live, v.Scheduled = cv.Check.State == diag.ContentLive, cv.Check.State == diag.ContentScheduled
	}
	// The fields and the sections of this step, among those of the whole form.
	fields := map[string]fieldView{}
	for _, f := range cv.Fields {
		fields[f.Name] = f
	}
	pick := func(names []string) []fieldView {
		var out []fieldView
		for _, n := range names {
			if f, ok := fields[n]; ok {
				out = append(out, f)
			}
		}
		return out
	}
	v.Expert = pick(s.Expert)
	for _, f := range v.Expert {
		v.ExpertOpen = v.ExpertOpen || f.Error != ""
	}
	for _, id := range s.Sections {
		for _, sec := range cv.Sections {
			if sec.ID == id {
				v.Parts = append(v.Parts, sec)
			}
		}
	}
	switch step {
	case "stats":
		m.stats(c, &v, pick(s.Fields), form)
	case "images":
		for _, sv := range cv.Steps {
			if sv.Files != nil {
				v.Files = sv.Files
			}
		}
	case "check":
		if j != nil && c.Account.Can(adminauth.PermImport) && d.Pending() && len(errs) == 0 {
			plan, err := m.svc().PlanOf(r.Context(), []int64{d.ID})
			if err != nil {
				m.fail(w, r, c, err)
				return
			}
			pv := m.planView(r, c, plan)
			v.Plan = &pv
		}
	default:
		v.Essential = pick(s.Fields)
	}
	id, _ := strconv.ParseInt(form.Get("template"), 10, 32)
	if cat := m.cfg.Catalog(); cat != nil {
		if u, ok := cat.Unit(int32(id)); ok {
			card := m.cardOfUnit(u)
			v.Model = &card
		}
	}
	for _, e := range errs { // each refusal leads to the step that asks for the field
		we := stepError{Text: c.Text(e.Msg), Href: "#f-" + e.Field}
		if own := stepOfField(k.Info(), e.Field); own != step && e.Field != "" {
			we.Href = stepPath(d.ID, own) + "#f-" + e.Field
		}
		v.Wrong = append(v.Wrong, we)
	}
	for i, x := range unitSteps {
		v.Wizard = append(v.Wizard, web.Step{Name: c.Text(x.Title), Href: stepPath(d.ID, x.ID), Done: m.stepDone(cv, x), Current: i == at})
	}
	if at > 0 {
		v.Back = stepPath(d.ID, unitSteps[at-1].ID)
	}
	if at+1 < len(unitSteps) {
		v.Next, v.NextName = stepPath(d.ID, unitSteps[at+1].ID), c.Text(unitSteps[at+1].Title)
	}
	p := m.page(r, c, d.Name(), web.Crumb{Label: d.Name()})
	p.Lead = c.Text(stepLeads[step])
	webadmin.Guide(p, c.Text(stepAdvice[step]), web.MoodNeutral)
	if step == "check" {
		m.guideFor(p, c, cv)
	}
	if problem != "" {
		p.Problem = problem
	}
	p.Data = v
	m.render(w, r, status, "step", p)
}

var stepLeads = map[string]i18n.Msg{
	"identity": tr.N("Who it is: the name, the rarity and the element players see first."),
	"stats":    tr.N("How strong it is, next to its model and to the units of its rarity."),
	"skills":   tr.N("What it does in battle: a skill of the game as it is, or your own version of it."),
	"images":   tr.N("What it looks like: its artwork, its portrait and its battle animation."),
	"check":    tr.N("Read it back, see it as in the game, then publish."),
}

var stepAdvice = map[string]i18n.Msg{
	"identity": tr.N("Name, rarity, element: the rest already comes from the model."),
	"stats":    tr.N("Stay within the usual figures of its rarity, or it will make the others useless."),
	"skills":   tr.N("Keep the model's skills for a first version. You can come back to them later."),
	"images":   tr.N("One full artwork is enough: the portrait and the thumbnail are cut out of it."),
	"check":    tr.N("Read it once more, then publish."),
}

// stepDone reports whether nothing is left to do in a step.
func (m *module) stepDone(v contentView, s unitStep) bool {
	if v.Check == nil {
		return false
	}
	if s.ID == "check" {
		return v.Draft.IsPublished() && !v.Draft.Pending()
	}
	if v.Judgment != nil {
		for _, e := range v.Judgment.Errors {
			if stepOfField(v.Info, e.Field) == s.ID {
				return false
			}
		}
		if s.ID == "images" {
			return len(v.Judgment.FileProblems) == 0 && !slices.ContainsFunc(v.Judgment.Files, func(f core.SlotState) bool { return !f.Ready() })
		}
	}
	return true
}

func elementKey(v string) string {
	n, _ := strconv.Atoi(v)
	return catalog.ElementKey(int32(n))
}

// stats builds the table of the figures: at level 1, at the maximum, the model's, the usual ones.
func (m *module) stats(c *webadmin.Ctx, v *stepViewPage, fields []fieldView, form core.Form) {
	rarity, _ := strconv.Atoi(form.Get("rarity"))
	ref, _ := m.cfg.Diag.UnitStatsReference(int32(rarity))
	v.StatsUnits = ref.Units
	for _, f := range v.Info.Fields {
		if f.Name == "rarity" {
			for _, o := range f.Options {
				if o.Value == form.Get("rarity") {
					v.StatsOf = c.Text(o.Label)
				}
			}
		}
	}
	var model catalog.Unit
	if cat := m.cfg.Catalog(); cat != nil {
		id, _ := strconv.ParseInt(form.Get("template"), 10, 32)
		model, _ = cat.Unit(int32(id))
	}
	usual := []diag.StatRange{ref.HP, ref.ATK, ref.DEF, ref.REC}
	models := []int32{model.HP, model.ATK, model.DEF, model.REC}
	names := []i18n.Msg{tr.N("HP##figure"), tr.N("ATK##figure"), tr.N("DEF##figure"), tr.N("REC##figure")}
	for i := range usual {
		if 2*i+1 >= len(fields) {
			break
		}
		row := statRow{Label: c.Text(names[i]), Min: fields[2*i], Max: fields[2*i+1], Model: models[i], Low: usual[i].Low, High: usual[i].High}
		if n, err := strconv.ParseInt(row.Max.Value, 10, 32); err == nil && row.High > 0 {
			row.Under, row.Over = int32(n) < row.Low, int32(n) > row.High
			row.Unusual = row.Under || row.Over
		}
		v.Stats = append(v.Stats, row)
	}
}

// announceLink is the address that begins the announcement of a creation.
func announceLink(title string) string {
	return "/news/announce?" + url.Values{"title": {title}}.Encode()
}
