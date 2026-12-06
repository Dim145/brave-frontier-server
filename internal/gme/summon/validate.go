package summon

// "Dry run" validation of server/archive/summon_rotation.json (Go extension, batch W3 of
// the web interface, docs/web/overlay.md): the verdict of loadForgeRotation on given
// bytes, without touching the rotation in service or the forge report; and the calendar a
// rotation would give (effects of a change).

import (
	"slices"

	"bfserver/internal/archive"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
)

// RotationLookups is what the check reads outside the file. A nil field: the data in
// service (gate archive, static rail of the cache), like the loader; otherwise those of
// the proposed state of the overlay (gacha.json, gacha_category_mst).
type RotationLookups struct {
	// GachaKnown: the gate is in gacha.json (gate archive).
	GachaKnown func(gate uint32) bool
	// StaticTiles: the tiles of the static rail (gacha_category_mst).
	StaticTiles func() []int32
}

func (lk RotationLookups) gachaKnown(gate uint32) bool {
	if lk.GachaKnown != nil {
		return lk.GachaKnown(gate)
	}
	return archive.GachaArchiverInstance().Has(gate)
}

func (lk RotationLookups) staticTiles() []int32 {
	if lk.StaticTiles != nil {
		return lk.StaticTiles()
	}
	var out []int32
	for _, tile := range theCache().GachaListRsp().GachaCategories {
		out = append(out, int32(tile.ID))
	}
	return out
}

// dryRotationKeys are the keys the override must carry (loadForgeRotation).
var dryRotationKeys = []string{"first_week", "grace_seconds", "default_art", "after_tile", "slot_tiles", "pool"}

// ValidateRotationOverlay says why the summon_rotation.json override would be rejected at
// startup (the image's rotation is then served), "" if it would be taken.
func ValidateRotationOverlay(b []byte, lk RotationLookups) string {
	var file rotationFile
	if missing, ok := forge.MissingTopKey(b, dryRotationKeys); ok {
		return missing
	}
	if err := readFields(b, file.fields()); err != nil {
		return "The file does not read: " + forge.PlainReadError(err, b)
	}
	if problem, ok := dryRotationProblem(&file, lk); ok {
		return problem
	}
	return ""
}

// dryRotationProblem is forgeRotationProblem, with the lookups of lk.
func dryRotationProblem(file *rotationFile, lk RotationLookups) (string, bool) {
	if _, ok := gme.GameWeekOfDate(file.firstWeek); !ok {
		return "first_week " + file.firstWeek + " is not a YYYY-MM-DD Monday.", true
	}
	if file.graceSeconds < 0 || file.graceSeconds > 86400 {
		return "grace_seconds must be from 0 to 86400.", true
	}
	seen := map[uint32]bool{}
	for _, entry := range file.pool {
		if !lk.gachaKnown(entry.gate) {
			return "Banner " + utoa(entry.gate) + " is not in gacha.json, so it cannot rotate.", true
		}
		if seen[entry.gate] {
			return "Banner " + utoa(entry.gate) + " is in the pool twice.", true
		}
		seen[entry.gate] = true
	}
	if len(file.slotTiles) == 0 {
		return "slot_tiles must list at least one tile.", true
	}
	if len(file.pool) < len(file.slotTiles) {
		return "The pool has " + itoa(len(file.pool)) + " banners for " + itoa(len(file.slotTiles)) +
			" featured slots; it needs at least one per slot.", true
	}
	staticTiles := map[int32]bool{}
	for _, tile := range lk.staticTiles() {
		staticTiles[tile] = true
	}
	for _, tile := range file.slotTiles {
		if staticTiles[tile] {
			return "Featured slot tile " + itoa(tile) + " is also a tile in gacha_category_mst; pick another id.", true
		}
	}
	if !staticTiles[file.afterTile] {
		return "after_tile " + itoa(file.afterTile) + " is not a tile in gacha_category_mst.", true
	}
	return "", false
}

// OverlayRotationWeek holds the featured gates of one game week, one per slot.
type OverlayRotationWeek struct {
	Week  int64
	Start int64 // Monday 08:00 UTC
	Gates []uint32
}

// OverlayRotationSchedule returns the featured gates of weeks from to from+weeks-1
// according to a written rotation (file of the overlay, or of the image), as FeaturedGates
// computes them; false if the file cannot be read. The pool is taken as written (an
// accepted override is accepted entirely).
func OverlayRotationSchedule(b []byte, from int64, weeks int) ([]OverlayRotationWeek, bool) {
	var file rotationFile
	if err := readFields(b, file.fields()); err != nil {
		return nil, false
	}
	first, ok := gme.GameWeekOfDate(file.firstWeek)
	if !ok || len(file.slotTiles) == 0 || len(file.pool) < len(file.slotTiles) {
		return nil, false
	}
	slots, size := int64(len(file.slotTiles)), int64(len(file.pool))
	out := make([]OverlayRotationWeek, 0, weeks)
	for w := from; w < from+int64(weeks); w++ {
		row := OverlayRotationWeek{Week: w, Start: gme.GameWeekStart(w)}
		for slot := int64(0); slot < slots; slot++ {
			row.Gates = append(row.Gates, file.pool[floorMod((w-first)*slots+slot, size)].gate)
		}
		out = append(out, row)
	}
	return out, true
}

// OverlayRotationPool returns the gates of the pool of a written rotation, in order.
func OverlayRotationPool(b []byte) ([]uint32, bool) {
	var file rotationFile
	if err := readFields(b, file.fields()); err != nil {
		return nil, false
	}
	out := make([]uint32, 0, len(file.pool))
	for _, e := range file.pool {
		out = append(out, e.gate)
	}
	return slices.Clip(out), true
}
