package forge

// Port of forge/Tuning.hpp and Tuning.cpp: <balance_root>/server/tuning.json, a flat
// JSON object of numbers that an operator changes without recompiling. An absent key
// keeps its default, an unknown key is ignored. The file is reread when it changes
// (size and date checked at each call); an unreadable file or an out-of-range value
// keeps the last good values.
//
//	fusion_sp_chance_pct           20   chance (0-100) that a fused "SPUP!?" unit gives 1 SP
//	fusion_sp_chance_per_star_pct   1   added per star of that unit above 1
//	dup_evo_enabled                 1   1: evolution by consuming a copy of itself (#157)
//	dup_evo_zel_pct                 0   the Zel of this evolution, in % of the recipe
//	dup_evo_karma_pct               0   likewise for Karma
//	capture_floor_pct              40   capture floor applied at MissionStart (#164)
//	boss_drop_pct_r1 .. _r8         -   capture chance of a boss's base form per rarity
//	boss_drop_merit_pct             -   what a captured copy is worth, in % of a summoned one

import (
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"bfserver/internal/packets"
	"bfserver/internal/storage"
)

// Tuning is forge::Tuning.
type Tuning struct {
	FusionSpChancePct        float64
	FusionSpChancePerStarPct float64
	DupEvoEnabled            bool
	DupEvoZelPct             float64
	DupEvoKarmaPct           float64
	CaptureFloorPct          uint32
	BossDropPct              [9]*uint32 // [rarity]; index 0 unused
	BossDropMeritPct         *uint32
}

// DefaultTuning returns Tuning{}, the server's defaults without tuning.json.
func DefaultTuning() Tuning {
	return Tuning{FusionSpChancePct: 20, FusionSpChancePerStarPct: 1, DupEvoEnabled: true, CaptureFloorPct: 40}
}

// rawTuning: each member is a std::optional<double> (aggregate reflection: the keys are
// the member names).
type rawTuning struct {
	fusionSpChancePct, fusionSpChancePerStarPct, dupEvoEnabled, dupEvoZelPct, dupEvoKarmaPct *float64
	captureFloorPct                                                                          *float64
	bossDropPct                                                                              [9]*float64
	bossDropMeritPct                                                                         *float64
}

// kTuningOpts: unknown key ignored (a newer tool may add some), text after the value
// rejected.
var kTuningOpts = packets.Options{ValidateTrailingWhitespace: true}

func (raw *rawTuning) read(r *GlzReader) {
	fields := []GlzField{
		{"fusion_sp_chance_pct", false, func(r *GlzReader) { r.OptFloat64(&raw.fusionSpChancePct) }},
		{"fusion_sp_chance_per_star_pct", false, func(r *GlzReader) { r.OptFloat64(&raw.fusionSpChancePerStarPct) }},
		{"dup_evo_enabled", false, func(r *GlzReader) { r.OptFloat64(&raw.dupEvoEnabled) }},
		{"dup_evo_zel_pct", false, func(r *GlzReader) { r.OptFloat64(&raw.dupEvoZelPct) }},
		{"dup_evo_karma_pct", false, func(r *GlzReader) { r.OptFloat64(&raw.dupEvoKarmaPct) }},
		{"capture_floor_pct", false, func(r *GlzReader) { r.OptFloat64(&raw.captureFloorPct) }},
	}
	for rarity := 1; rarity <= 8; rarity++ {
		slot := &raw.bossDropPct[rarity]
		fields = append(fields, GlzField{"boss_drop_pct_r" + strconv.Itoa(rarity), false,
			func(r *GlzReader) { r.OptFloat64(slot) }})
	}
	fields = append(fields, GlzField{"boss_drop_merit_pct", false, func(r *GlzReader) { r.OptFloat64(&raw.bossDropMeritPct) }})
	r.Object(fields)
}

// parseTuning is parse(text, out): the reason for a rejection, or "" and out filled.
func parseTuning(text string, out *Tuning) string {
	var raw rawTuning
	r := NewGlzReader([]byte(text), kTuningOpts)
	if err := r.Read(raw.read); err != nil {
		return "not valid JSON: " + glzFormatError(err, []byte(text))
	}
	next := DefaultTuning()
	percent := func(v *float64, into *float64, key string) string {
		if v == nil {
			return ""
		}
		if !(*v >= 0.0 && *v <= 100.0) {
			return key + " must be from 0 to 100"
		}
		*into = *v
		return ""
	}
	if why := percent(raw.fusionSpChancePct, &next.FusionSpChancePct, "fusion_sp_chance_pct"); why != "" {
		return why
	}
	if why := percent(raw.fusionSpChancePerStarPct, &next.FusionSpChancePerStarPct, "fusion_sp_chance_per_star_pct"); why != "" {
		return why
	}
	if raw.dupEvoEnabled != nil {
		if *raw.dupEvoEnabled != 0.0 && *raw.dupEvoEnabled != 1.0 {
			return "dup_evo_enabled must be 0 or 1"
		}
		next.DupEvoEnabled = *raw.dupEvoEnabled == 1.0
	}
	if why := percent(raw.dupEvoZelPct, &next.DupEvoZelPct, "dup_evo_zel_pct"); why != "" {
		return why
	}
	if why := percent(raw.dupEvoKarmaPct, &next.DupEvoKarmaPct, "dup_evo_karma_pct"); why != "" {
		return why
	}
	// Integer percentages: they become uint32 chances on the wire.
	take := func(v *float64, key string, into func(uint32)) string {
		if v == nil {
			return ""
		}
		if !(*v >= 0.0 && *v <= 100.0) || *v != float64(uint32(*v)) {
			return key + " must be a whole number from 0 to 100"
		}
		into(uint32(*v))
		return ""
	}
	if why := take(raw.captureFloorPct, "capture_floor_pct", func(n uint32) { next.CaptureFloorPct = n }); why != "" {
		return why
	}
	for rarity := 1; rarity < 9; rarity++ {
		if why := take(raw.bossDropPct[rarity], "boss_drop_pct_r"+strconv.Itoa(rarity),
			func(n uint32) { next.BossDropPct[rarity] = &n }); why != "" {
			return why
		}
	}
	if why := take(raw.bossDropMeritPct, "boss_drop_merit_pct", func(n uint32) { next.BossDropMeritPct = &n }); why != "" {
		return why
	}
	*out = next
	return ""
}

// liveFile is what Tuning.cpp and Capture.cpp watch of the file (size, modification
// date) to know whether it changed; in an S3 bucket, the ETag as well (internal/storage;
// always empty on disk).
type liveFile struct {
	looked bool
	size   int64
	mtime  time.Time
	etag   string
}

// changed returns true if the file differs from the last look (and records it).
func (l *liveFile) changed(path string) (present bool, changed bool) {
	fi, err := storage.Stat(path)
	present = err == nil && fi.Mode().IsRegular()
	var size int64
	var mtime time.Time
	var etag string
	if present {
		size, mtime, etag = fi.Size(), fi.ModTime(), storage.ETag(fi)
	}
	if l.looked && size == l.size && mtime.Equal(l.mtime) && etag == l.etag {
		return present, false
	}
	l.looked, l.size, l.mtime, l.etag = true, size, mtime, etag
	return present, true
}

var tuningState = struct {
	sync.Mutex
	file   liveFile
	values Tuning
}{values: DefaultTuning()}

func formatPct(v float64) string { return strconv.FormatFloat(v, 'g', 6, 64) }

func refreshTuning() {
	l := &tuningState
	root := BalanceRoot()
	if root == "" {
		return
	}
	path := filepath.Join(root, "server", "tuning.json")
	present, changed := l.file.changed(path)
	if !changed {
		return
	}
	if !present {
		l.values = DefaultTuning()
		logger().Info("forge: no tuning.json; the server's own defaults apply")
		return
	}
	b, _ := storage.ReadFile(path)
	if why := parseTuning(string(b), &l.values); why != "" {
		logger().Warn("forge: tuning.json REJECTED: " + why + "; the last good values stay in force")
		return
	}
	v := l.values
	overrides := 0
	for _, p := range v.BossDropPct {
		if p != nil {
			overrides++
		}
	}
	dup := "0"
	if v.DupEvoEnabled {
		dup = "1"
	}
	msg := "forge: tuning.json taken: fusion_sp_chance_pct " + formatPct(v.FusionSpChancePct) +
		", fusion_sp_chance_per_star_pct " + formatPct(v.FusionSpChancePerStarPct) +
		", dup_evo_enabled " + dup +
		", dup_evo_zel_pct " + formatPct(v.DupEvoZelPct) +
		", dup_evo_karma_pct " + formatPct(v.DupEvoKarmaPct) +
		", capture_floor_pct " + strconv.FormatUint(uint64(v.CaptureFloorPct), 10) +
		", boss drop overrides " + strconv.Itoa(overrides)
	if v.BossDropMeritPct != nil {
		msg += ", boss_drop_merit_pct " + strconv.FormatUint(uint64(*v.BossDropMeritPct), 10)
	}
	logger().Info(msg)
}

// GetTuning is forge::tuning(): the values in force (defaults without a file).
func GetTuning() Tuning {
	tuningState.Lock()
	defer tuningState.Unlock()
	refreshTuning()
	return tuningState.values
}
