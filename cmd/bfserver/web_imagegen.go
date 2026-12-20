package main

// Image generation (docs/web/imagegen.md): the "Image generation" module of the web admin, its
// worker (the jobs sent to the provider, two at a time) and its bf_imagegen_* metrics. Nothing
// exists without BF_IMAGEGEN=true: no page, no route, no worker, no metric; the game is not
// concerned either way. Batches IG3 and IG6: the module reaches the workshop (the drafts a job
// is bound to, "Use in the draft"), and the workshop's draft page links to the module through
// a small hook (imageGenHook), so that the workshop module does not import it.

import (
	"context"
	"sync/atomic"

	"bfserver/internal/forge"
	"bfserver/internal/imagegen"
	"bfserver/internal/webadmin"
	imagegenadmin "bfserver/internal/webadmin/imagegen"
	webworkshop "bfserver/internal/webadmin/workshop"
)

func init() { webModules = append(webModules, imageGenModule) }

// imageGenShared is the image generation of the current web stack (nil: off), read by the
// workshop's hook when a draft page is drawn.
var imageGenShared atomic.Pointer[imagegen.Service]

// imageGenModule returns the module, or the zero Module (dropped by webadmin.New) when
// BF_IMAGEGEN is off. With the server's context, it starts the worker and registers the
// metrics.
func imageGenModule(d WebModuleDeps) webadmin.Module {
	if !d.Cfg.Web.ImageGen {
		imageGenShared.Store(nil)
		return webadmin.Module{}
	}
	cfg := imagegen.Config{Store: imagegen.NewStore(d.DB, nil), Root: forge.BalanceRoot, KeyFile: d.Cfg.Web.ImageGenKey,
		Log: d.Log}
	if d.Content != nil {
		cfg.FindContent = d.Content.Find
	}
	svc := imagegen.New(cfg)
	imageGenShared.Store(svc)
	if d.Ctx != nil { // the server; nil in the tests that build the modules
		svc.Register(nil)
		go svc.Run(d.Ctx)
	}
	return imagegenadmin.Module(imagegenadmin.Config{Engine: d.Engine, Service: svc, Log: d.Log, Drafts: imageGenDrafts})
}

// imageGenDrafts returns the workshop for the jobs bound to a draft (nil: disabled workshop).
func imageGenDrafts() imagegenadmin.Drafts {
	if s := workshopService(); s != nil && s.Enabled() {
		return s
	}
	return nil
}

// imageGenHook is the image generation seen from the workshop's draft page.
type imageGenHook struct{}

// workshopGeneration returns the hook of the workshop module: nil when BF_IMAGEGEN is off.
func workshopGeneration(cfg settings) webworkshop.Generation {
	if !cfg.Web.ImageGen {
		return nil
	}
	return imageGenHook{}
}

func (imageGenHook) DraftJobs(ctx context.Context, id int64) (int, error) {
	svc := imageGenShared.Load()
	if svc == nil {
		return 0, nil
	}
	return svc.Store().DraftJobs(ctx, id)
}

func (imageGenHook) GenerateURL(id int64, slot string) string {
	return imagegenadmin.GenerateURL(id, slot)
}

func (imageGenHook) JobsURL(id int64) string { return imagegenadmin.DraftJobsURL(id) }
