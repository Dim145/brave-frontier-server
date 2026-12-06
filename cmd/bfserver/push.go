package main

// Push notifications (Go extension, BF_PUSH, docs/push-notifications.md): the
// internal/push module, its metrics, and the push-keys subcommand.

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/metrics"
	"bfserver/internal/push"
	"bfserver/internal/pushevents"
	"bfserver/internal/server"
)

// inGameWindow is the delay within which a player who has made a request is "in game" and
// receives no notification (they have the screen in front of them).
const inGameWindow = 2 * time.Minute

// startPush starts the module, its workers and its metrics; (nil, nil) without BF_PUSH. The
// result is the nil interface when the module is disabled (never a nil *push.Service).
func startPush(ctx context.Context, cfg settings, d *db.DB, log *slog.Logger) (server.WebPages, error) {
	if cfg.Push == nil {
		push.SetService(nil)
		return nil, nil
	}
	s, err := push.New(*cfg.Push, d, log)
	if err != nil {
		return nil, fmt.Errorf("BF_PUSH: %w", err)
	}
	push.SetInGame(func(userID string) bool {
		a, ok := gme.LastActivity(userID)
		return ok && time.Since(time.Unix(a.Last, 0)) < inGameWindow
	})
	push.SetService(s)
	s.Start(ctx)
	// Scheduled announcements: new week, fight and rewards of raid rounds.
	go pushevents.New(s, log).Run(ctx)
	metrics.RegisterGauge("bf_push_registered", "Push notifications: registered players.", func() float64 {
		n, err := push.Count(ctx, d)
		if err != nil {
			return -1
		}
		return float64(n)
	})
	metrics.RegisterGauge("bf_push_queued", "Push notifications: messages waiting to be sent.",
		func() float64 { return float64(s.QueueLen()) })
	metrics.RegisterGauge("bf_push_dropped_total", "Push notifications: messages dropped by a full queue since startup.",
		func() float64 { return float64(s.Dropped()) })
	metrics.RegisterGauge("bf_push_sent_total", "Push notifications: sends accepted by ntfy since startup.",
		func() float64 { return float64(s.Sent()) })
	metrics.RegisterGauge("bf_push_failed_total", "Push notifications: failed sends since startup.",
		func() float64 { return float64(s.Failed()) })
	metrics.RegisterGauge("bf_push_filtered_total", "Push notifications: messages held back (category disabled, player in game, hourly limit) since startup.",
		func() float64 { return float64(s.Filtered()) })
	metrics.ReserveRoutes(push.ConfigPath)
	log.Info("push notifications enabled", "ntfy", s.PublicURL().String(), "send_url", s.InternalURL().String())
	return s, nil
}

// pushKeys implements "bfserver push-keys": a new VAPID key pair, to put in
// BF_PUSH_VAPID_PUBLIC_KEY and BF_PUSH_VAPID_PRIVATE_KEY (the private one is a secret).
func pushKeys() error {
	pub, priv, err := push.GenerateVAPID()
	if err != nil {
		return err
	}
	fmt.Println("BF_PUSH_VAPID_PUBLIC_KEY=" + pub)
	fmt.Println("BF_PUSH_VAPID_PRIVATE_KEY=" + priv)
	return nil
}
