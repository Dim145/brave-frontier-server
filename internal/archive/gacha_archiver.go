package archive

// Port of archive/GachaArchiver.hpp and GachaArchiver.cpp: the archived summon gates
// (gacha.json). A record keeps only what the server replaces; the rest of GachaInfoMst
// comes from the GachaMst row with the same id.

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"

	"bfserver/internal/cache"
	"bfserver/internal/config"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// GachaID is GachaArchiver::GachaId.
type GachaID = uint32

// GachaArchiver serves the archived summon gates.
type GachaArchiver struct {
	log      *slog.Logger
	cache    map[GachaID]packets.GachaRecord
	mstCache map[GachaID]packets.GachaMst
	order    []GachaID // ids in gacha.json order
}

var gachaArchiver = &GachaArchiver{}

// GachaArchiverInstance returns GachaArchiver::instance().
func GachaArchiverInstance() *GachaArchiver { return gachaArchiver }

func (a *GachaArchiver) logger() *slog.Logger {
	if a.log == nil {
		return slog.Default()
	}
	return a.log
}

// forgeGachaProblem returns why the overlay's gacha.json record cannot be sold, or nil. An
// accepted record can be pulled.
func forgeGachaProblem(record *packets.GachaRecord, gates *util.SortedSet[int32], effectRarities *util.SortedSet[int32]) *string {
	gate := strconv.FormatUint(uint64(record.ID), 10)
	problem := func(s string) *string { return &s }
	if record.ID == 0 {
		return problem("A banner id must be above 0.")
	}
	if !gates.Contains(int32(uint32(record.ID))) {
		return problem("Banner " + gate + " has no gacha_mst row (its name and price); add the row first.")
	}
	if record.ID >= 20161 && record.ID <= 20213 {
		return problem("Banner " + gate + " is in 20161-20213, the ids Race Pick and Unit Pick use.")
	}
	if len(record.Pool) == 0 {
		return problem("Banner " + gate + " has no units in its pool.")
	}
	if len(record.Pool) > 5000 {
		return problem("Banner " + gate + " has more than 5,000 units in its pool.")
	}
	var total int64
	for i := range record.Pool {
		pull := &record.Pool[i]
		unit := strconv.FormatUint(uint64(pull.UnitID), 10)
		if pull.Weight < 1 || pull.Weight > 1_000_000 {
			return problem("Unit " + unit + "'s weight must be from 1 to 1,000,000.")
		}
		total += int64(pull.Weight)
		archived, ok := UnitArchiverInstance().Lookup(uint32(pull.UnitID))
		if !ok {
			return problem("Unit " + unit + " is not in the unit archive, so a pull that rolls it would fail.")
		}
		if !effectRarities.Contains(int32(uint32(archived.Rarity))) {
			return problem("Unit " + unit + "'s rarity has no summon effect (gacha_effect_mst), so a pull that rolls it would fail.")
		}
	}
	if total > math.MaxInt32 {
		return problem("Banner " + gate + "'s weights add up to more than 2,147,483,647.")
	}
	return nil
}

// Setup loads archive_root/gacha.json and takes the GachaMst rows from the cache (already
// merged with the gacha_mst overlay): GachaArchiver::setup.
func (a *GachaArchiver) Setup(serverObj config.Value, c *cache.ServerCache, opts Options) {
	a.log = opts.logger()
	a.log.Info("Setting up gacha archiver cache. If you see this after initialization, it is a bug.")

	// A non-convertible value throws in C++ (startup aborted): here, it is logged.
	archiveRoot, err1 := config.IndexString(serverObj, "archive_root")
	mstRoot, err2 := config.IndexString(serverObj, "mst_root")
	if err := errors.Join(err1, err2); err != nil {
		a.log.Error("Unable to set up gacha archiver cache: " + err.Error())
		return
	}
	if archiveRoot == "" || mstRoot == "" {
		// Identical to the C++: booleans go through an ostream, as 0/1.
		a.log.Error(fmt.Sprintf("Unable to set up gacha archiver cache: archive_root_empty=%d, mst_root_empty=%d",
			b2i(archiveRoot == ""), b2i(mstRoot == "")))
		return
	}

	records, err := util.LoadJSONSlice[packets.GachaRecord](util.JoinRoot(opts.resolve(archiveRoot), "gacha.json"))
	if err != nil {
		a.log.Error("Unable to set up gacha archiver cache: " + err.Error())
		return
	}
	// The cache copy: a single merge, the same price and the same name in Initialize,
	// GachaInfo and what a pull costs.
	gachas := util.DeepCopy(c.InitializeResp().Gachas)

	{
		var gates, effectRarities util.SortedSet[int32]
		for i := range gachas {
			gates.Insert(int32(gachas[i].ID))
		}
		for _, effect := range c.InitializeResp().GachaEffects {
			if effect.Weight > 0 {
				effectRarities.Insert(int32(uint32(effect.Rarity)))
			}
		}
		forge := opts.Forge
		records = MergeRecords(&forge, a.log, "gacha.json", records,
			func(r *packets.GachaRecord) string { return strconv.FormatUint(uint64(r.ID), 10) },
			func(text string, out *packets.GachaRecord) *string { return readStrict(&forge, text, out) },
			func(r *packets.GachaRecord) *string { return forgeGachaProblem(r, &gates, &effectRarities) },
			false)
	}

	a.cache = make(map[GachaID]packets.GachaRecord, len(records))
	a.order = a.order[:0]
	for _, record := range records {
		if _, ok := a.cache[GachaID(record.ID)]; !ok {
			a.order = append(a.order, GachaID(record.ID))
		}
		a.cache[GachaID(record.ID)] = record
	}

	a.mstCache = make(map[GachaID]packets.GachaMst, len(gachas))
	for _, gacha := range gachas {
		a.mstCache[GachaID(uint32(int32(gacha.ID)))] = gacha
	}
	a.log.Info(fmt.Sprintf("Loaded %d gacha archive records from %s/gacha.json", len(a.cache), archiveRoot))
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Lookup returns a copy of the record; false, with an error in the log, if it is missing.
func (a *GachaArchiver) Lookup(gachaID GachaID) (packets.GachaRecord, bool) {
	rec, ok := a.cache[gachaID]
	if !ok {
		a.logger().Error(fmt.Sprintf("Unable to find gacha archive record %d", gachaID))
		return packets.GachaRecord{}, false
	}
	return util.DeepCopy(rec), true
}

// PopulatePacket fills a GachaInfoMst row; false if the GachaMst row is missing.
func (a *GachaArchiver) PopulatePacket(record *packets.GachaRecord, mst *packets.GachaInfoMst) bool {
	gachaMst, ok := a.mstCache[GachaID(record.ID)]
	if !ok {
		a.logger().Error(fmt.Sprintf("Unable to populate gacha info: missing GachaMst row %d", record.ID))
		return false
	}
	valueOr := func(p *string, def string) string {
		if p != nil {
			return *p
		}
		return def
	}
	mst.ID = gachaMst.ID
	mst.Gems = gachaMst.NeedGems
	mst.Button = valueOr(record.Button, gachaMst.BtnImg)
	mst.Background = valueOr(record.Background, gachaMst.BgImg)
	mst.Door = valueOr(record.Door, gachaMst.DoorImg)
	mst.CaptionMsg = valueOr(record.CaptionMsg, gachaMst.CaptionMsg)
	mst.DetailMsg = valueOr(record.DetailMsg, gachaMst.DetailMsg)
	mst.Name = gachaMst.Name
	mst.Type = gachaMst.Type
	mst.Priority = packets.I32Str(int32(uint32(record.Priority)))
	mst.FriendPoints = gachaMst.NeedFriendPoint
	mst.GroupID = gachaMst.GachaGroupID
	return true
}

// SummonFrom pulls count units from the gate; the rarest ends last (the client only
// animates the last one).
func (a *GachaArchiver) SummonFrom(record *packets.GachaRecord, count uint32) []uint32 {
	var total uint32
	var pulls []*packets.GachaPull
	for i := range record.Pool {
		if record.Pool[i].Weight > 0 {
			pulls = append(pulls, &record.Pool[i])
			total += uint32(record.Pool[i].Weight)
		}
	}
	if len(pulls) == 0 {
		a.logger().Error(fmt.Sprintf("Unable to summon from gacha archive record %d: empty unit pool", record.ID))
		return nil
	}

	units := make([]uint32, 0, count)
	for i := uint32(0); i < count; i++ {
		roll := util.RandomUInt(1, total)
		for _, pull := range pulls {
			if roll <= uint32(pull.Weight) {
				units = append(units, uint32(pull.UnitID))
				break
			}
			roll -= uint32(pull.Weight)
		}
	}

	// Identical to the C++: std::sort (not stable) by rarity; a unit missing from the
	// archive logs then throws std::runtime_error.
	ua := UnitArchiverInstance()
	rarity := func(id uint32) (uint32, bool) {
		rec, ok := ua.find(id)
		if !ok {
			ua.logger().Error(fmt.Sprintf("Unable to find unit archive record %d", id))
			return 0, false
		}
		return uint32(rec.Rarity), true
	}
	util.Sort(units, func(lhs, rhs uint32) bool {
		left, okL := rarity(lhs)
		right, okR := rarity(rhs)
		if !okL || !okR {
			util.Throw(util.RuntimeError, "Unable to sort summoned units by rarity")
		}
		return left < right
	})
	return units
}

// PopulateAllPackets returns the GachaInfoMst rows of all gates, the last record first (a
// tile that names several gates scrolls them in the reverse order of their arrival).
func (a *GachaArchiver) PopulateAllPackets() []packets.GachaInfoMst {
	msts := make([]packets.GachaInfoMst, 0, len(a.order))
	for i := len(a.order) - 1; i >= 0; i-- {
		record := a.cache[a.order[i]]
		var mst packets.GachaInfoMst
		if a.PopulatePacket(&record, &mst) {
			msts = append(msts, mst)
		}
	}
	return msts
}
