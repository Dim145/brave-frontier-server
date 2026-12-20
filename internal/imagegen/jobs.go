package imagegen

// The jobs (table imagegen_jobs): one row per generation request, written when it is accepted,
// then by the worker.

import (
	"context"
	"encoding/json"
	"strconv"
	"time"
)

// Ref is a reference image of a job: the SHA-256 of the file as read (before it was reduced),
// where it came from ("unit:850328", "unit:850328:2" for an alternate art, "upload:<name>",
// "draft:<id>:<slot>" for a workshop draft's file, "candidate:<sha256>" for the image a
// background removal starts from), and its size in bytes.
type Ref struct {
	SHA256 string `json:"sha256"`
	Source string `json:"source"`
	Bytes  int    `json:"bytes"`
}

// Job is a generation job.
type Job struct {
	ID           int64
	CreatedAt    int64
	CreatedBy    int64
	CreatedLogin string
	State        string
	// Op is what the job does: OpGenerate, or OpCutout (a background removal of the candidate
	// SourceSHA).
	Op        string
	SourceSHA string
	// DraftID, Slot: the workshop draft and the slot (its target path) the job is bound to
	// (batches IG3 and IG6); 0 and "": none.
	DraftID  int64
	Slot     string
	Model    string
	Provider string
	// Server is the id of the local server the job runs on (batch IG5; "": fal).
	Server     string
	Endpoint   string
	Family     string
	Prompt     string
	Params     Params
	Refs       []Ref
	Images     int
	CostMicros int64
	// Counted: the job counts toward the month's spending (false: it ended before the provider
	// was asked, or the provider answered an error and drew nothing).
	Counted bool
	// Results are the SHA-256 of the candidates written, in the order of the answer.
	Results []string
	// Error is the message of a failed job, written by i18n.Encode.
	Error      string
	StartedAt  int64
	FinishedAt int64
	DeletedAt  int64
	DeletedBy  int64
}

// Finished reports whether the job is done or failed.
func (j Job) Finished() bool { return j.State == StateDone || j.State == StateError }

// IsCutout reports whether the job is a background removal.
func (j Job) IsCutout() bool { return j.Op == OpCutout }

// HasResult reports whether sha is one of the job's candidates, still kept.
func (j Job) HasResult(sha string) bool {
	if j.DeletedAt != 0 {
		return false
	}
	for _, r := range j.Results {
		if r == sha {
			return true
		}
	}
	return false
}

const jobColumns = "id, created_at, created_by, created_login, state, op, source_sha, draft_id, slot, model, provider," +
	" server, endpoint, family, prompt, params, refs, images, cost_micros, counted, results, error, started_at, finished_at," +
	" deleted_at, deleted_by"

func readJob(r interface {
	Int64(string) int64
	String(string) string
}) Job {
	j := Job{ID: r.Int64("id"), CreatedAt: r.Int64("created_at"), CreatedBy: r.Int64("created_by"),
		CreatedLogin: r.String("created_login"), State: r.String("state"), Op: r.String("op"),
		SourceSHA: r.String("source_sha"), DraftID: r.Int64("draft_id"), Slot: r.String("slot"), Model: r.String("model"),
		Provider: r.String("provider"), Server: r.String("server"), Endpoint: r.String("endpoint"), Family: r.String("family"),
		Prompt: r.String("prompt"), Images: int(r.Int64("images")), CostMicros: r.Int64("cost_micros"),
		Counted: r.Int64("counted") != 0, Error: r.String("error"), StartedAt: r.Int64("started_at"),
		FinishedAt: r.Int64("finished_at"), DeletedAt: r.Int64("deleted_at"), DeletedBy: r.Int64("deleted_by")}
	_ = json.Unmarshal([]byte(r.String("params")), &j.Params)
	_ = json.Unmarshal([]byte(r.String("refs")), &j.Refs)
	_ = json.Unmarshal([]byte(r.String("results")), &j.Results)
	if j.Op == "" {
		j.Op = OpGenerate
	}
	return j
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

// insertJob writes a new job, queued; it returns the job with its id.
func (s *Store) insertJob(ctx context.Context, j Job) (Job, error) {
	if j.Refs == nil {
		j.Refs = []Ref{}
	}
	if j.Op == "" {
		j.Op = OpGenerate
	}
	res, err := s.db.Exec(ctx, "INSERT INTO imagegen_jobs (created_at, created_by, created_login, state, op, source_sha,"+
		" draft_id, slot, model, provider, server, endpoint, family, prompt, params, refs, images, cost_micros, counted, results)"+
		" VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20);",
		j.CreatedAt, j.CreatedBy, j.CreatedLogin, StateQueued, j.Op, j.SourceSHA, j.DraftID, j.Slot, j.Model, j.Provider,
		j.Server, j.Endpoint, j.Family, j.Prompt, mustJSON(j.Params), mustJSON(j.Refs), j.Images, j.CostMicros, 1, "[]")
	if err != nil {
		return Job{}, err
	}
	j.ID, j.State, j.Counted, j.Results = res.InsertID(), StateQueued, true, nil
	return j, nil
}

// Job returns the job of this id (ErrNotFound).
func (s *Store) Job(ctx context.Context, id int64) (Job, error) {
	res, err := s.db.Exec(ctx, "SELECT "+jobColumns+" FROM imagegen_jobs WHERE id = $1;", id)
	if err != nil {
		return Job{}, err
	}
	if res.Empty() {
		return Job{}, ErrNotFound
	}
	return readJob(res.At(0)), nil
}

// Jobs returns a page of jobs, the latest first, and their total; draft > 0: only the jobs bound
// to that workshop draft.
func (s *Store) Jobs(ctx context.Context, draft int64, limit, offset int) ([]Job, int64, error) {
	where, args := "", []any{}
	if draft > 0 {
		where, args = " WHERE draft_id = $1", []any{draft}
	}
	n, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM imagegen_jobs"+where+";", args...)
	if err != nil {
		return nil, 0, err
	}
	p := len(args)
	res, err := s.db.Exec(ctx, "SELECT "+jobColumns+" FROM imagegen_jobs"+where+" ORDER BY id DESC LIMIT $"+
		strconv.Itoa(p+1)+" OFFSET $"+strconv.Itoa(p+2)+";", append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	var out []Job
	for _, r := range res.Rows() {
		out = append(out, readJob(r))
	}
	return out, n.At(0).Int64("n"), nil
}

// DraftJobs returns the number of jobs bound to workshop draft id.
func (s *Store) DraftJobs(ctx context.Context, id int64) (int, error) {
	res, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM imagegen_jobs WHERE draft_id = $1;", id)
	if err != nil {
		return 0, err
	}
	return int(res.At(0).Int64("n")), nil
}

// markRunning moves a queued job to running; false if it was no longer queued.
func (s *Store) markRunning(ctx context.Context, id int64) (bool, error) {
	res, err := s.db.Exec(ctx, "UPDATE imagegen_jobs SET state = $1, started_at = $2 WHERE id = $3 AND state = $4;",
		StateRunning, s.now().Unix(), id, StateQueued)
	if err != nil {
		return false, err
	}
	return res.AffectedRows() > 0, nil
}

// finish ends a job with its candidates.
func (s *Store) finish(ctx context.Context, id int64, results []string) error {
	if results == nil {
		results = []string{}
	}
	_, err := s.db.Exec(ctx, "UPDATE imagegen_jobs SET state = $1, results = $2, finished_at = $3 WHERE id = $4;",
		StateDone, mustJSON(results), s.now().Unix(), id)
	return err
}

// fail ends a job with an error (stored: i18n.Encode); counted false when nothing can have been
// billed.
func (s *Store) fail(ctx context.Context, id int64, stored string, counted bool) error {
	c := 0
	if counted {
		c = 1
	}
	_, err := s.db.Exec(ctx, "UPDATE imagegen_jobs SET state = $1, error = $2, counted = $3, finished_at = $4 WHERE id = $5;",
		StateError, stored, c, s.now().Unix(), id)
	return err
}

// recover ends the jobs a stopped server left: queued ones were never sent (not counted);
// running ones may have been billed (fal), or are free (a local server: runningLocal, not
// counted).
func (s *Store) recoverJobs(ctx context.Context, queued, running, runningLocal string) (int64, error) {
	now := s.now().Unix()
	a, err := s.db.Exec(ctx, "UPDATE imagegen_jobs SET state = $1, error = $2, counted = 0, finished_at = $3 WHERE state = $4;",
		StateError, queued, now, StateQueued)
	if err != nil {
		return 0, err
	}
	l, err := s.db.Exec(ctx, "UPDATE imagegen_jobs SET state = $1, error = $2, counted = 0, finished_at = $3"+
		" WHERE state = $4 AND server <> '';", StateError, runningLocal, now, StateRunning)
	if err != nil {
		return a.AffectedRows(), err
	}
	b, err := s.db.Exec(ctx, "UPDATE imagegen_jobs SET state = $1, error = $2, finished_at = $3 WHERE state = $4;",
		StateError, running, now, StateRunning)
	if err != nil {
		return a.AffectedRows() + l.AffectedRows(), err
	}
	return a.AffectedRows() + l.AffectedRows() + b.AffectedRows(), nil
}

// markDeleted records that a job's candidates were deleted; false if they already were.
func (s *Store) markDeleted(ctx context.Context, id, actor int64) (bool, error) {
	res, err := s.db.Exec(ctx, "UPDATE imagegen_jobs SET deleted_at = $1, deleted_by = $2 WHERE id = $3 AND deleted_at = 0;",
		s.now().Unix(), actor, id)
	if err != nil {
		return false, err
	}
	return res.AffectedRows() > 0, nil
}

// Spent returns the estimated cost of the counted jobs created in [from, to), in micro-USD.
func (s *Store) Spent(ctx context.Context, from, to time.Time) (int64, error) {
	res, err := s.db.Exec(ctx, "SELECT COALESCE(SUM(cost_micros), 0) AS spent FROM imagegen_jobs WHERE counted = 1"+
		" AND created_at >= $1 AND created_at < $2;", from.Unix(), to.Unix())
	if err != nil {
		return 0, err
	}
	return res.At(0).Int64("spent"), nil
}

// Count is a number of jobs of a model in a state.
type Count struct {
	Model, State string
	N            int64
}

// counts returns the number of jobs by model and state, and the estimated cost of all the
// counted jobs.
func (s *Store) counts(ctx context.Context) ([]Count, int64, error) {
	res, err := s.db.Exec(ctx, "SELECT model, state, COUNT(*) AS n FROM imagegen_jobs GROUP BY model, state ORDER BY model, state;")
	if err != nil {
		return nil, 0, err
	}
	var out []Count
	for _, r := range res.Rows() {
		out = append(out, Count{Model: r.String("model"), State: r.String("state"), N: r.Int64("n")})
	}
	tot, err := s.db.Exec(ctx, "SELECT COALESCE(SUM(cost_micros), 0) AS spent FROM imagegen_jobs WHERE counted = 1;")
	if err != nil {
		return nil, 0, err
	}
	return out, tot.At(0).Int64("spent"), nil
}

// MonthBounds returns the month of t in loc: [first day 00:00, first day of the next month).
func MonthBounds(t time.Time, loc *time.Location) (time.Time, time.Time) {
	t = t.In(loc)
	from := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, loc)
	return from, from.AddDate(0, 1, 0)
}
