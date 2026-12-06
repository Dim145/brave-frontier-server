package server

// Port of drogon/GimuServer.cpp (the plugin that loads everything at startup) and of the
// startup order of standalone_frontend/main.cpp:
//
//  1. GimuServer::initAndStart: extra_log (dumps), then PluginSteps;
//  2. registerBeginningAdvice: PRAGMA (db.Open), migrations (DB.Migrate), then
//     BeginningAdviceSteps;
//  3. opening of the listener.
//
// The steps belong to other batches (cache and archives: C; gme and forge: G0, G).
// cmd/bfserver provides their code by name; a step without code is reported at startup
// ("non portée") and skipped.

import (
	"context"
	"fmt"
	"log/slog"

	"bfserver/internal/gme/handlers"
)

// PluginSteps are GimuServer::initAndStart after extra_log, in the C++ order.
var PluginSteps = []string{
	"ServerCache::Setup",
	"UnitArchiver::setup",
	"UnitArchiver::applyBalanceStats",
	"MissionArchiver::setup",
	"GachaArchiver::setup",
	"gme::loadDailySpinArchive",
	"gme::loadMysteryChestArchive",
	"gme::loadBraveSlotArchive",
	"gme::loadSummonerJournalArchive",
	"gme::loadFriendArchive",
	"gme::loadLoginCampaignArchive",
	"gme::loadSelectorRotation",
	"gme::loadUnitPick",
	"gme::loadSummonRotation",
	"gme::loadEventRotation",
	"gme::loadExchangeArchive",
	"forge::finishMstLoads",
	"forge::reportUnusedMstOverlays",
	"forge::reportUnusedArchiveOverlays",
	"forge::loadRulesAtBoot",
	"forge::loadStarterAtBoot",
	// Go extensions (X8, X13, docs/intended-deviations.md): absent from the C++ server.
	"forge::loadRaidsAtBoot",
	"forge::loadClientTextsAtBoot",
	"forge::clears::loadAtBoot",
	"forge::setBootInfo",
}

// BeginningAdviceSteps is the registerBeginningAdvice of main.cpp after the PRAGMAs and
// MigrationManager::RunMigrations.
var BeginningAdviceSteps = []string{
	"gme::loadDayShifts",
	"gme::syncUnitStatBasis",
}

// BootStep is the code of a startup step.
type BootStep func(ctx context.Context) error

// RunBootSteps runs the named steps, in the order of names. A step missing from impl is
// reported and skipped; the first error stops everything (the C++ server throws an
// exception and quits). A name of impl missing from names is a wiring error.
func RunBootSteps(ctx context.Context, names []string, impl map[string]BootStep, log *slog.Logger) error {
	known := map[string]bool{}
	for _, n := range names {
		known[n] = true
	}
	for n := range impl {
		if !known[n] {
			return fmt.Errorf("unknown startup step: %s", n)
		}
	}
	var missing []string
	for _, n := range names {
		run := impl[n]
		if run == nil {
			missing = append(missing, n)
			continue
		}
		if err := run(ctx); err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
	}
	if len(missing) > 0 {
		log.Warn("startup steps not ported yet", "steps", missing)
	}
	return nil
}

// InitAndStart is GimuServer::initAndStart. extraLog configures the HTTP dumps and the DLC
// log, then the PluginSteps run.
func InitAndStart(ctx context.Context, extraLog handlers.DumpLogConfig, impl map[string]BootStep, log *slog.Logger) error {
	handlers.ConfigureDumpLogs(extraLog, log)
	return RunBootSteps(ctx, PluginSteps, impl, log)
}
