package main

// "Overlay" module of the web admin (batch W3, docs/web/overlay.md): the files of the
// balance overlay (BF_BALANCE_ROOT), their state, the expert mode editor, the versions, import
// and export; the "pending restart" state on the dashboard; the controlled restart
// (BF_WEB_RESTART: clean shutdown, as on SIGTERM, then exit with code 3, which Docker
// restarts).

import (
	"context"
	"os"
	"sync/atomic"
	"syscall"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/push"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/overlayui"
)

// restartExitCode is the exit code of a restart requested from the admin.
const restartExitCode = 3

// restartRequested: main exits with restartExitCode when serve() has finished.
var restartRequested atomic.Bool

// overlayService is the overlay, shared with the dashboard; nil without web admin.
var overlayService atomic.Pointer[overlay.Service]

// requestRestart performs the same shutdown as SIGTERM (listeners closed cleanly, S3 writes
// sent, database closed), after a short delay so the confirmation page gets out.
func requestRestart() error {
	restartRequested.Store(true)
	go func() {
		// Push notifications (BF_PUSH): "the server is restarting" to all subscribers, the queue
		// drained (5 s at most) before the shutdown.
		if s := push.Current(); s != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.Broadcast(ctx, push.RestartNotification())
			s.Drain(ctx)
			cancel()
		}
		time.Sleep(300 * time.Millisecond)
		if p, err := os.FindProcess(os.Getpid()); err == nil {
			_ = p.Signal(syscall.SIGTERM)
		}
	}()
	return nil
}

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		cfg := d.Cfg
		var restart func() error
		if cfg.Web.Restart {
			restart = requestRestart
		}
		s := overlay.New(overlay.Config{Root: forge.BalanceRoot(), MstRoot: resolveDir(cfg.BaseDir, cfg.MstRoot),
			ArchiveRoot: resolveDir(cfg.BaseDir, cfg.ArchiveRoot), DB: d.DB, Log: d.Log, Restart: restart,
			Sessions: d.Sessions, Commit: forge.ServerCommit()})
		overlayService.Store(s)
		if s.Enabled() {
			// The state of each file (fingerprints, dry-run verdicts) prepared in the background
			// (batch 129): the first dashboard does not validate the whole overlay.
			go func() {
				start := time.Now()
				if err := s.Warm(); err != nil {
					d.Log.Warn("overlay: state not prepared", "error", err)
					return
				}
				d.Log.Info("overlay: state prepared", "duration", time.Since(start).Round(time.Millisecond))
			}()
			if d.Ctx != nil {
				// The scheduled changes (extension X31): written at their date.
				go s.RunScheduler(d.Ctx, overlay.ScheduleInterval)
			}
		}
		return overlayui.Module(overlayui.Config{Engine: d.Engine, Service: s, Log: d.Log, Diag: newDiagnostics(d)})
	})
}

// overlayDashboard returns the overlay for the dashboard; nil if it is disabled. late: its
// state did not arrive before the end of ctx (the dashboard's deadline); the computation goes
// on and fills the cache of List for the next display (batch 129).
func overlayDashboard(ctx context.Context) (d *webadmin.OverlayDashboard, late bool) {
	s := overlayService.Load()
	if s == nil || !s.Enabled() {
		return nil, false
	}
	type result struct {
		sum  overlay.Summary
		list []overlay.FileState
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		// Without the page's cancellation: the computation finishes and keeps its results.
		sum, list, err := s.SummaryList(context.WithoutCancel(ctx))
		ch <- result{sum, list, err}
	}()
	var r result
	select {
	case r = <-ch:
	case <-ctx.Done():
		return nil, true
	}
	if r.err != nil {
		return nil, false
	}
	sum, list := r.sum, r.list
	d = &webadmin.OverlayDashboard{Files: sum.Files, Pending: sum.Pending, Refused: len(sum.Refused),
		External: len(sum.External), RestartEnabled: sum.RestartEnabled}
	for _, f := range list {
		// The fixed registry files the overlay does not have are not shown: only those present,
		// deleted since startup (pending) or unreadable.
		if !f.Present && !f.Pending && f.State != overlay.StateRefused {
			continue
		}
		d.List = append(d.List, webadmin.OverlayFile{Path: f.Spec.Path, Label: f.StateLabel(), Pill: f.StatePill(), Detail: f.Detail})
	}
	return d, false
}

// overlayPending returns the overlay files that wait for a restart, for the top bar of the admin
// (webadmin.Config.Pending); from the cache of List, which a write refreshes.
func overlayPending(ctx context.Context) webadmin.Pending {
	s := overlayService.Load()
	if s == nil || !s.Enabled() {
		return webadmin.Pending{}
	}
	sum, list, err := s.SummaryList(ctx)
	if err != nil {
		return webadmin.Pending{}
	}
	out := webadmin.Pending{CanRestart: sum.RestartEnabled}
	for _, f := range list {
		if f.Pending {
			out.Files = append(out.Files, webadmin.PendingFile{Path: f.Spec.Path, Label: f.Spec.Label})
		}
	}
	return out
}
