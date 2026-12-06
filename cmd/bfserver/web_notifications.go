package main

// "Notifications" module of the web admin (docs/web/notifications.md): state of the push
// notifications, subscribers, sending to one player or to all.

import (
	"bfserver/internal/push"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/notifications"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		return notifications.Module(notifications.Config{Engine: d.Engine, Log: d.Log, Service: push.Current})
	})
}
