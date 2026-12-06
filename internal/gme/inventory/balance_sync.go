package inventory

// Port of gme/common/BalanceSync.hpp/.cpp: keeps owned units on the curve that the server's
// unit_mst gives them.
//
// user_units.base_* is not derived on read: it is FROZEN at grant, fusion and evolution time
// from the unit_mst curve (plus the rolled type growth). When the balance overlay changes a
// unit's min/max stats or max level, every owned copy keeps the old numbers. unit_stat_basis
// records the curve each unit was computed from; at startup, every owned row whose curve has
// moved is re-curved:
//
//	g      = base_X - statAt(old curve, unit_lvl)   -- type growth, kept
//	base_X = statAt(new curve, unit_lvl) + g
//
// and ext_X (the imps) is capped where its cap went down.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// statBasis is StatBasis, the part of a unit_mst row that user_units.base_* and ext_* depend
// on. The arrays are HP, ATK, DEF, REC.
type statBasis struct {
	maxLv   int32
	mins    [4]int32
	maxs    [4]int32
	impCaps string
}

// kStatNames is kStatNames.
var kStatNames = [4]string{"hp", "atk", "def", "rec"}

// joinImpCaps is joinImpCaps(caps), "HP:ATK:DEF:REC".
func joinImpCaps(caps []int32) string {
	var out strings.Builder
	for _, c := range caps {
		if out.Len() > 0 {
			out.WriteByte(':')
		}
		out.WriteString(itoa(c))
	}
	return out.String()
}

// parseImpCaps is parseImpCaps(text). A short or unreadable list: no imps allowed, as UnitMix
// reads param_max.
func parseImpCaps(text string) [4]int32 {
	var caps [4]int32
	start := 0
	for i := 0; i < len(caps) && start <= len(text); i++ {
		end := findFrom(text, ':', start)
		piece := text[start:]
		if end >= 0 {
			piece = text[start:end]
		}
		caps[i] = 0
		if piece != "" {
			if v, err := util.Stoi(piece); err == nil {
				caps[i] = v
			}
		}
		if end < 0 {
			break
		}
		start = end + 1
	}
	return caps
}

// basisOf is basisOf(unit).
func basisOf(unit *packets.UnitMst) statBasis {
	return statBasis{
		maxLv:   int32(unit.MaxLv),
		mins:    [4]int32{int32(unit.MinHp), int32(unit.MinAtk), int32(unit.MinDef), int32(unit.MinRec)},
		maxs:    [4]int32{int32(unit.MaxHp), int32(unit.MaxAtk), int32(unit.MaxDef), int32(unit.MaxRec)},
		impCaps: joinImpCaps(unit.ParamMax),
	}
}

// statAt is statAt(minV, maxV, level, maxLv), the base stat curve. It MUST stay identical to
// unitMix_statAtLevel (UnitMix.cpp) and scaleUnitBaseStats (Common.hpp).
func statAt(minV, maxV, level, maxLv int32) int32 {
	if maxLv <= 1 || level <= 1 {
		return minV
	}
	if level >= maxLv {
		return maxV
	}
	return minV + int32(float64(maxV-minV)*float64(level-1)/float64(maxLv-1))
}

// writeBasis is writeBasis(db, unitId, basis).
func writeBasis(ctx context.Context, database db.Database, unitID int32, basis statBasis) error {
	_, err := database.Exec(ctx,
		"INSERT OR REPLACE INTO unit_stat_basis(unit_id, max_lv, min_hp, max_hp,"+
			" min_atk, max_atk, min_def, max_def, min_rec, max_rec, imp_caps)"+
			" VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);",
		unitID, basis.maxLv,
		basis.mins[0], basis.maxs[0], basis.mins[1], basis.maxs[1],
		basis.mins[2], basis.maxs[2], basis.mins[3], basis.maxs[3],
		basis.impCaps)
	return err
}

// migrationCount is MigrationCount.
type migrationCount struct {
	rows    int
	clamped int
}

// migrateOwnedUnits, migrateOwnedUnits(db, unitId, before, after), re-curves every owned
// copy of a unit from before to after.
func migrateOwnedUnits(ctx context.Context, database db.Database, unitID int32, before, after statBasis) (migrationCount, error) {
	var count migrationCount
	oldCaps := parseImpCaps(before.impCaps)
	newCaps := parseImpCaps(after.impCaps)
	// The caps of an Omni+ copy are above those of the unit.
	cost := int32(0)
	for _, unit := range theCache().UnitMst() {
		if int32(unit.ID) == unitID {
			cost = int32(unit.Cost)
			break
		}
	}

	owned, err := database.Exec(ctx,
		"SELECT user_unit_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
			" ext_hp, ext_atk, ext_def, ext_rec, omni_level FROM user_units WHERE unit_id = $1;",
		unitID)
	if err != nil {
		return count, err
	}
	for _, row := range owned.Rows() {
		level := row.Int32("unit_lvl")
		omni := OmniImpBonus(cost, row.Int32("omni_level"))
		var base, ext [4]int32
		clamped := false
		for s := range kStatNames {
			stored := row.Int32("base_" + kStatNames[s])
			growth := stored - statAt(before.mins[s], before.maxs[s], level, before.maxLv)
			base[s] = statAt(after.mins[s], after.maxs[s], level, after.maxLv) + growth

			ext[s] = row.Int32("ext_" + kStatNames[s])
			capV := max(newCaps[s]+omni[s], 0)
			if newCaps[s] < oldCaps[s] && ext[s] > capV {
				ext[s] = capV
				clamped = true
			}
		}

		if _, err := database.Exec(ctx,
			"UPDATE user_units SET base_hp = $1, base_atk = $2, base_def = $3, base_rec = $4,"+
				" ext_hp = $5, ext_atk = $6, ext_def = $7, ext_rec = $8 WHERE user_unit_id = $9;",
			base[0], base[1], base[2], base[3], ext[0], ext[1], ext[2], ext[3],
			row.Int64("user_unit_id")); err != nil {
			return count, err
		}
		count.rows++
		if clamped {
			count.clamped++
		}
	}
	return count, nil
}

// SyncUnitStatBasis, syncUnitStatBasis(db), seeds or applies unit_stat_basis against the
// effective unit_mst, in one transaction. Once at startup, after the migrations and the cache
// load ("gme::syncUnitStatBasis" step of cmd/bfserver).
//
// An empty database (first startup) is seeded from the curve the owned units were computed
// from (the rows before any override), then synchronized like any startup. Never throws: a
// failure is logged and rolled back, the server goes on with the stored stats.
func SyncUnitStatBasis(ctx context.Context, database db.Database) {
	c := theCache()

	var effective util.SortedMap[int32, statBasis]
	units := c.UnitMst()
	for i := range units {
		effective.Set(int32(units[i].ID), basisOf(&units[i]))
	}
	if effective.Empty() {
		logWarn("balance: unit table is empty, stat basis left alone")
		return
	}

	tx, err := gme.NewTransactionSync(ctx, database)
	if err != nil {
		logError("balance: unit stat sync could not start: " + what(err))
		return
	}

	if err := syncUnitStatBasisTx(ctx, tx, c.UnitMstBeforeBalance(), &effective); err != nil {
		_ = tx.Rollback()
		logError("balance: unit stat sync rolled back: " + what(err))
		return
	}
	// The C++ commit callback: only a rejected COMMIT reports it.
	if err := tx.Commit(); err != nil {
		logError("balance: unit stat sync failed to commit; stored stats unchanged")
	}
}

// syncUnitStatBasisTx is the body of syncUnitStatBasis's inner try. A panic from a getter
// (as<T>) is returned as the exception it replaces.
func syncUnitStatBasisTx(ctx context.Context, tx *db.Tx, beforeBalance *util.SortedMap[int32, packets.UnitMst],
	effective *util.SortedMap[int32, statBasis]) (err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(error)
			if !ok {
				e = fmt.Errorf("%v", r)
			}
			var ex *util.Exception
			var conv *db.ConvError
			var dbe *db.Error
			if !errors.As(e, &ex) && !errors.As(e, &conv) && !errors.As(e, &dbe) {
				panic(r)
			}
			err = e
		}
	}()

	var basis util.SortedMap[int32, statBasis]
	stored, err := tx.Exec(ctx,
		"SELECT unit_id, max_lv, min_hp, max_hp, min_atk, max_atk,"+
			" min_def, max_def, min_rec, max_rec, imp_caps FROM unit_stat_basis;")
	if err != nil {
		return err
	}
	seeding := stored.Empty()
	if seeding {
		// Owned units were computed from the table before any override.
		for id, b := range effective.All() {
			basis.Set(id, b)
		}
		for id, unit := range beforeBalance.All() {
			basis.Set(id, basisOf(&unit))
		}
	} else {
		for _, row := range stored.Rows() {
			var b statBasis
			b.maxLv = row.Int32("max_lv")
			for s := range kStatNames {
				b.mins[s] = row.Int32("min_" + kStatNames[s])
				b.maxs[s] = row.Int32("max_" + kStatNames[s])
			}
			b.impCaps = row.String("imp_caps")
			basis.Set(row.Int32("unit_id"), b)
		}
	}

	var unitsChanged, unitsAdded, rowsMigrated, rowsClamped int
	for id, now := range effective.All() {
		previous, ok := basis.Get(id)
		if !ok {
			// A unit new in the table: nothing owned was computed from an older curve.
			if err := writeBasis(ctx, tx, id, now); err != nil {
				return err
			}
			unitsAdded++
			continue
		}
		if previous == now {
			if seeding {
				if err := writeBasis(ctx, tx, id, now); err != nil {
					return err
				}
			}
			continue
		}

		count, err := migrateOwnedUnits(ctx, tx, id, previous, now)
		if err != nil {
			return err
		}
		if err := writeBasis(ctx, tx, id, now); err != nil {
			return err
		}
		unitsChanged++
		rowsMigrated += count.rows
		rowsClamped += count.clamped
		msg := "balance: unit " + itoa(id) + " curve changed; " + itoa(count.rows) + " owned row(s) re-curved"
		if count.clamped != 0 {
			msg += ", " + itoa(count.clamped) + " imp clamp(s)"
		}
		logInfo(msg)
	}

	if seeding {
		logInfo("balance: seeded unit_stat_basis with " + itoa(effective.Len()) + " unit(s)")
	}
	logInfo("balance: unit stat sync -- " + itoa(unitsChanged) + " unit(s) changed, " +
		itoa(rowsMigrated) + " owned row(s) migrated, " + itoa(rowsClamped) + " imp clamp(s), " +
		itoa(unitsAdded) + " new unit(s) recorded")
	return nil
}
