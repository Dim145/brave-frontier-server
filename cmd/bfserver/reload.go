package main

// Go extension X23 (docs/intended-deviations.md, docs/web/challenges.md § "Missing files"):
// the game files reloaded without a restart. The C++ (and the Go port before it) read some
// of them at startup only:
//   - in an S3 bucket, the index of the objects, listed at startup (outside the balance
//     overlay, relisted every BF_S3_POLL): a file uploaded since stayed missing;
//   - the index of the content names (a file found by its name elsewhere under content/);
//   - server/archive/ai.json, merged before the hand-built battles are checked: a battle that
//     uses a new AI stayed rejected ("dry run: ais");
//   - server/raids.json.
//
// The reloader checks ai.json and raids.json every 2 seconds (a stat each), and relists the
// storage and the names every BF_FILES_RELOAD (10 minutes by default) or on demand (admin
// "Reload the game files", MCP server_reload_files); then it looks for the missing files
// found again (X24, X25). The client tables published at startup (X9, X13, X17, X20, X21) are
// not reread: they change, with their version, at the next restart as before. MstVersions
// reads the storage at each Initialize: after a relisting, it announces what a restart would.
//
// Extension X42: the names indexed again also tell the stand-ins (content.Store.StandIns), and
// the check of the record keeps their paths among the files still wanted. The record is checked
// once at startup too, without waiting for the first reload.

import (
	"context"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/archive"
	"bfserver/internal/audit"
	"bfserver/internal/content"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/i18n"
	"bfserver/internal/storage"
)

// kDataCheck is the period of the check of ai.json and raids.json.
const kDataCheck = 2 * time.Second

// filesReloader reloads the game files (X23). One reload at a time.
type filesReloader struct {
	cs    *content.Store
	log   *slog.Logger
	every time.Duration // 0: by hand only
	mu    sync.Mutex
	last  atomic.Pointer[content.ReloadReport]
	next  atomic.Int64 // unix time of the next periodic reload; 0: none
}

// filesReload is the reloader in service (nil before serve, or in the tests).
var filesReload atomic.Pointer[filesReloader]

// startFilesReload starts the checks and the periodic reload until ctx is cancelled.
func startFilesReload(ctx context.Context, cs *content.Store, every time.Duration, log *slog.Logger) *filesReloader {
	r := &filesReloader{cs: cs, log: log, every: every}
	filesReload.Store(r)
	go r.run(ctx)
	return r
}

func (r *filesReloader) run(ctx context.Context) {
	r.checkRecordAtStart(ctx)
	check := time.NewTicker(kDataCheck)
	defer check.Stop()
	var periodic <-chan time.Time
	if r.every > 0 {
		t := time.NewTicker(r.every)
		defer t.Stop()
		periodic = t.C
		r.next.Store(time.Now().Add(r.every).Unix())
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-check.C:
			r.checkData()
		case <-periodic:
			r.next.Store(time.Now().Add(r.every).Unix())
			r.Reload(ctx, "")
		}
	}
}

// checkRecordAtStart compares the record of the missing files with what the index built at
// startup serves (extension X42): a stand-in is in the record from the start, and a file that
// came back while the server was stopped is found again.
func (r *filesReloader) checkRecordAtStart(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, err := r.cs.CheckRecord(ctx, time.Now())
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn("missing-files record: check at startup failed, the next reload retries", "error", err)
		}
		return
	}
	r.log.Info("missing-files record checked at startup", "found_again", len(res.Found), "stand_ins", r.cs.StandInCount(),
		"stand_ins_new", len(res.StandIns), "stand_ins_gone", len(res.Gone))
}

// checkData reads ai.json again if it changed, then raids.json if it changed or if the AIs
// changed (its battles are checked against them). Returns what changed.
func (r *filesReloader) checkData() (ais, raids bool) {
	defer func() {
		if p := recover(); p != nil {
			// A panic in a check must not stop the reloader; the next pass retries.
			r.log.Error("files reload: check of ai.json and raids.json failed", "panic", p)
		}
	}()
	ais = archive.MissionArchiverInstance().CheckAIs().Changed
	raids = forge.CheckRaids(gmeraid.OriginSource(), ais)
	return ais, raids
}

// Reload relists the storage and the content names, looks for the missing files found again
// and for those a stand-in serves, then checks ai.json and raids.json. by: who asked (empty: the
// periodic reload).
func (r *filesReloader) Reload(ctx context.Context, by string) content.ReloadReport {
	r.mu.Lock()
	defer r.mu.Unlock()
	rep := content.ReloadReport{At: time.Now(), By: by}
	st, listed, err := storage.Refresh(ctx)
	if err != nil {
		rep.Errors = append(rep.Errors, err.Error())
	}
	rep.Listed = listed && err == nil
	rep.Objects, rep.Added, rep.Removed, rep.Changed = st.Objects, st.Added, st.Removed, st.Changed
	if is, err := r.cs.Reindex(); err != nil {
		rep.Errors = append(rep.Errors, "index of the content names: "+err.Error())
	} else {
		rep.Files, rep.Names, rep.NamesAdded, rep.NamesRemoved = is.Files, is.Names, is.Added, is.Removed
		rep.StandInFiles = is.StandIns
		rep.Errors = append(rep.Errors, is.Problems...)
	}
	if res, err := r.cs.CheckRecord(ctx, time.Now()); err != nil {
		rep.Errors = append(rep.Errors, "missing files: "+err.Error())
	} else {
		rep.Found, rep.StandIns, rep.StandInsGone = res.Found, res.StandIns, res.Gone
	}
	rep.AIs, rep.Raids = r.checkData()
	rep.Duration = time.Since(rep.At)
	r.last.Store(&rep)
	args := []any{"duration", rep.Duration.Round(time.Millisecond), "files", rep.Files, "names_added", rep.NamesAdded,
		"names_removed", rep.NamesRemoved, "found_again", len(rep.Found), "stand_ins", rep.StandInFiles,
		"stand_ins_new", len(rep.StandIns)}
	if rep.Listed {
		args = append(args, "objects", rep.Objects, "added", rep.Added, "removed", rep.Removed, "changed", rep.Changed)
	}
	if by != "" {
		args = append(args, "by", by)
	}
	if len(rep.Errors) > 0 {
		r.log.Warn("game files reloaded with errors", append(args, "errors", strings.Join(rep.Errors, "; "))...)
	} else {
		r.log.Info("game files reloaded", args...)
	}
	if rep.Listed {
		// A relisting replaces the index of the bucket and the index of the names: what they
		// held goes back to the system now, not minutes later when the runtime gets to it
		// (docs/s3.md "Memory of a listing").
		debug.FreeOSMemory()
	}
	return rep
}

// Last returns the last reload, false before the first one.
func (r *filesReloader) Last() (content.ReloadReport, bool) {
	if p := r.last.Load(); p != nil {
		return *p, true
	}
	return content.ReloadReport{}, false
}

// Next returns the time of the next periodic reload; zero: none.
func (r *filesReloader) Next() time.Time {
	if n := r.next.Load(); n > 0 {
		return time.Unix(n, 0)
	}
	return time.Time{}
}

// filesReloadView writes BF_FILES_RELOAD for the log and the Configuration page.
func filesReloadView(d time.Duration) string {
	if d <= 0 {
		return "0 (by hand only)"
	}
	return d.String()
}

// reloadFilesAudited runs a reload asked from the web admin by actor, and audits it
// (files.reload; an MCP call is audited by the MCP server).
func reloadFilesAudited(ctx context.Context, d *db.DB, log *slog.Logger, actor admincore.Actor) content.ReloadReport {
	rep := reloadFilesFor(ctx, "admin "+actor.Name)
	if d == nil {
		return rep
	}
	e := audit.Entry{ActorKind: actor.Kind, ActorID: actor.ID, ActorName: actor.Name, IP: actor.IP, Action: "files.reload",
		TargetKind: "storage", Summary: i18n.Encode(tr.M("Game files reloaded: %d name(s), %d file(s) found again", rep.Names, len(rep.Found))),
		After: map[string]any{"listed": rep.Listed, "objects": rep.Objects, "added": rep.Added, "removed": rep.Removed,
			"changed": rep.Changed, "names": rep.Names, "found": len(rep.Found), "stand_ins": rep.StandInFiles,
			"stand_ins_new": len(rep.StandIns), "ais": rep.AIs, "raids": rep.Raids}}
	if len(rep.Errors) > 0 {
		e.Result, e.Error = audit.ResultError, strings.Join(rep.Errors, "; ")
	}
	if _, err := audit.Write(ctx, d, e); err != nil && log != nil {
		log.Warn("game files reload: audit not written", "error", err)
	}
	return rep
}

// reloadFilesFor runs a reload asked by who (admin, MCP); before serve, its report says so.
func reloadFilesFor(ctx context.Context, who string) content.ReloadReport {
	if r := filesReload.Load(); r != nil {
		return r.Reload(ctx, who)
	}
	return content.ReloadReport{At: time.Now(), By: who, Errors: []string{"the reload of the game files is not started"}}
}
