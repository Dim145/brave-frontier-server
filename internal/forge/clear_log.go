package forge

// Port of forge/ClearLog.hpp and ClearLog.cpp (namespace forge::clears, hence
// the Clears prefix): the difficulty log, one line per finished quest, for
// GET /bf/gme/forgeClears.php.
//
// A run opens at MissionStart (ClearsStarted) and ends as:
//   - clear    MissionEnd with mission_status 2 (or no status, read as a win);
//   - fail     MissionEnd with another status (lost or given up);
//   - abandon  the same player started another battle first.
// Each finished run appends a JSON line to forge-clears.jsonl in the save
// directory (BF_FORGE_CLEARS_FILE wins; /data if it exists, otherwise the
// working directory; disk or S3 bucket, internal/storage: in a bucket, the
// file is kept in memory and sent whole every BF_S3_FLUSH): the time, the
// mission, the result, the real seconds, the turns, and the summed
// HP/ATK/DEF/REC of the squad (helper included) with its maximum rarity. NO
// PLAYER ID. Open runs live only in memory. File capped (8 MiB) with a
// rotation (.1); aggregates rebuilt from both files at startup.
// Nothing here may make a battle fail: each entry point swallows and logs its
// errors.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/storage"
	"bfserver/internal/util"
)

// kSamplesPerMission: the medians only read recent runs; the counts are exact.
const kSamplesPerMission = 1000

// kClearsMaxBytes is the cap of a file (8 MiB); beyond it the file becomes .1.
// A variable for the tests.
var kClearsMaxBytes int64 = 8 << 20

type clearResult uint8

const (
	resultClear clearResult = iota
	resultFail
	resultAbandon
)

func resultName(r clearResult) string {
	switch r {
	case resultClear:
		return "clear"
	case resultFail:
		return "fail"
	}
	return "abandon"
}

// Strength is forge::clears::Strength: the squad of a run, summed (helper
// included); all 0 if it is unknown.
type Strength struct {
	Hp, Atk, Def, Rec int64
	TopRarity         int32
	Units             int32 // units summed, helper included
}

type clearRecord struct {
	at      int64 // Unix seconds at the end of the run
	mission int32
	result  clearResult
	seconds int64 // start -> end; -1 unknown
	turns   int64 // 0 unknown
	squad   Strength
	status  int32 // the j3g5P4cq of the MissionEnd of a failure
}

type clearSample struct {
	clear   bool
	seconds int64
	turns   int64
	atk     int64 // 0 if the squad is unknown
	hp      int64
}

type clearAggregate struct {
	runs, clears, fails, abandons int64
	since, last                   int64
	topRarity                     util.SortedMap[int32, int64] // runs with a known squad, by max rarity
	samples                       []clearSample
}

type openRun struct {
	mission   int32
	serial    uint32
	startedAt time.Time
	squad     Strength
}

var clearsState = struct {
	sync.Mutex
	open         map[string]openRun // by player id; never leaves this file
	missions     util.SortedMap[int32, *clearAggregate]
	since        int64
	records      int64
	skippedLines int64
	cached       string
	dirty        bool
}{open: map[string]openRun{}, dirty: true}

// clearsNow: unixNow() from ClearLog.cpp (system_clock); clearsSteady: steady_clock.
var (
	clearsNow    = func() int64 { return time.Now().Unix() }
	clearsSteady = time.Now
)

var clearsPath struct {
	sync.Mutex
	baseDir string
	path    string
}

// SetClearsBaseDir sets the C++ server's working directory (the one of config.json,
// where main.cpp does chdir), against which the relative name "forge-clears.jsonl"
// resolves. To be called before the first use of the log.
func SetClearsBaseDir(dir string) {
	clearsPath.Lock()
	defer clearsPath.Unlock()
	clearsPath.baseDir = dir
}

// clearsLogName is logPath(): fixed on the first call (static), as the C++
// server writes it in its logs.
func clearsLogName() string {
	clearsPath.Lock()
	defer clearsPath.Unlock()
	if clearsPath.path == "" {
		switch {
		case os.Getenv("BF_FORGE_CLEARS_FILE") != "":
			clearsPath.path = os.Getenv("BF_FORGE_CLEARS_FILE")
		case isDir("/data"):
			clearsPath.path = "/data/forge-clears.jsonl"
		default:
			clearsPath.path = "forge-clears.jsonl"
		}
	}
	return clearsPath.path
}

// clearsLogPath is logPath() resolved against the C++ server's working directory.
func clearsLogPath() string {
	p := clearsLogName()
	clearsPath.Lock()
	defer clearsPath.Unlock()
	if !filepath.IsAbs(p) && clearsPath.baseDir != "" {
		p = filepath.Join(clearsPath.baseDir, p)
	}
	return p
}

func isDir(path string) bool {
	fi, err := storage.Stat(path)
	return err == nil && fi.IsDir()
}

func clearsRotatedPath() string { return clearsLogPath() + ".1" }

func clearLine(r *clearRecord) string {
	v := newJSONObject()
	v.set("t", jsonInt64(r.at))
	v.set("m", jsonInt64(int64(r.mission)))
	v.set("r", jsonStr(resultName(r.result)))
	if r.seconds >= 0 {
		v.set("s", jsonInt64(r.seconds))
	}
	if r.turns > 0 {
		v.set("turns", jsonInt64(r.turns))
	}
	if r.squad.Units > 0 {
		v.set("hp", jsonInt64(r.squad.Hp))
		v.set("atk", jsonInt64(r.squad.Atk))
		v.set("def", jsonInt64(r.squad.Def))
		v.set("rec", jsonInt64(r.squad.Rec))
		v.set("rar", jsonInt64(int64(r.squad.TopRarity)))
		v.set("n", jsonInt64(int64(r.squad.Units)))
	}
	if r.status >= 0 {
		v.set("st", jsonInt64(int64(r.status)))
	}
	return compactJSON(v) + "\n"
}

func wholeField(v *jsonValue, key string, fallback int64) int64 {
	if f := v.get(key); f.isInt64() {
		return f.asInt64()
	}
	return fallback
}

// parseClearLine is parseLine: a line of the log, or false. err is the
// jsoncpp exception (stackLimit), which stops reading the log.
func parseClearLine(line string) (clearRecord, bool, error) {
	if line == "" {
		return clearRecord{}, false, nil
	}
	v, _, ok, rerr := jsonParse([]byte(line), jsonDefaultFeatures)
	if rerr != nil {
		return clearRecord{}, false, rerr
	}
	if !ok || !v.isObject() {
		return clearRecord{}, false, nil
	}
	r := clearRecord{at: wholeField(v, "t", 0), mission: int32(wholeField(v, "m", 0))}
	result := ""
	if rv := v.get("r"); rv.isString() {
		result = rv.s
	}
	switch result {
	case "clear":
		r.result = resultClear
	case "fail":
		r.result = resultFail
	case "abandon":
		r.result = resultAbandon
	default:
		return clearRecord{}, false, nil
	}
	if r.at <= 0 || r.mission <= 0 {
		return clearRecord{}, false, nil
	}
	r.seconds = wholeField(v, "s", -1)
	r.turns = wholeField(v, "turns", 0)
	r.squad.Units = int32(wholeField(v, "n", 0))
	r.squad.Hp = wholeField(v, "hp", 0)
	r.squad.Atk = wholeField(v, "atk", 0)
	r.squad.Def = wholeField(v, "def", 0)
	r.squad.Rec = wholeField(v, "rec", 0)
	r.squad.TopRarity = int32(wholeField(v, "rar", 0))
	r.status = int32(wholeField(v, "st", -1))
	return r, true, nil
}

// foldClear is called with the lock held.
func foldClear(r *clearRecord) {
	s := &clearsState
	a, ok := s.missions.Get(r.mission)
	if !ok {
		a = &clearAggregate{}
		s.missions.Set(r.mission, a)
	}
	a.runs++
	switch r.result {
	case resultClear:
		a.clears++
	case resultFail:
		a.fails++
	default:
		a.abandons++
	}
	if a.since == 0 || r.at < a.since {
		a.since = r.at
	}
	a.last = max(a.last, r.at)
	if r.squad.Units > 0 {
		n, _ := a.topRarity.Get(r.squad.TopRarity)
		a.topRarity.Set(r.squad.TopRarity, n+1)
	}
	sample := clearSample{clear: r.result == resultClear, seconds: r.seconds, turns: r.turns}
	if r.squad.Units > 0 {
		sample.atk, sample.hp = r.squad.Atk, r.squad.Hp
	}
	a.samples = append(a.samples, sample)
	if len(a.samples) > kSamplesPerMission {
		a.samples = a.samples[1:]
	}
	if s.since == 0 || r.at < s.since {
		s.since = r.at
	}
	s.records++
	s.dirty = true
}

// appendClear is called with the lock held; it adds the run to the aggregates,
// then the line to the file (rotating first if it is full).
func appendClear(r *clearRecord) {
	foldClear(r)
	line := clearLine(r)
	path := clearsLogPath()
	if fi, err := storage.Stat(path); err == nil && fi.Size()+int64(len(line)) > kClearsMaxBytes {
		if err := storage.Rename(path, path+".1"); err != nil {
			logger().Warn("forge clears: could not rotate " + clearsLogName() + ": " + errnoText(err))
		}
	}
	f, err := storage.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		_, err = io.WriteString(f, line)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		logger().Warn("forge clears: could not append to " + clearsLogName())
	}
}

// loadClearFile reads a file line by line (std::getline).
func loadClearFile(path string) error {
	f, err := storage.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	rd := bufio.NewReader(f)
	for {
		line, rerr := rd.ReadString('\n')
		if rerr != nil && line == "" {
			return nil
		}
		if len(line) > 0 && line[len(line)-1] == '\n' {
			line = line[:len(line)-1]
		}
		r, ok, perr := parseClearLine(line)
		if perr != nil {
			return perr
		}
		if ok {
			foldClear(&r)
		} else if line != "" {
			clearsState.skippedLines++
		}
		if rerr != nil {
			return nil
		}
	}
}

// median returns the median (mean of the two middle values for an even count); null without
// a value.
func median(v []int64) *jsonValue {
	if len(v) == 0 {
		return jsonNullValue
	}
	v = slices.Clone(v)
	slices.Sort(v)
	n := len(v)
	if n%2 == 1 {
		return jsonInt64(v[n/2])
	}
	sum := v[n/2-1] + v[n/2]
	if sum%2 == 0 {
		return jsonInt64(sum / 2)
	}
	return jsonDouble(float64(sum) / 2.0)
}

// p90 returns the 90th percentile by nearest rank; null without a value.
func p90(v []int64) *jsonValue {
	if len(v) == 0 {
		return jsonNullValue
	}
	v = slices.Clone(v)
	slices.Sort(v)
	rank := (len(v)*9 + 9) / 10 // ceil(0.9 n)
	return jsonInt64(v[rank-1])
}

func missionClearJSON(a *clearAggregate) *jsonValue {
	var seconds, turns, atk, hp []int64
	for _, s := range a.samples {
		if s.clear && s.seconds >= 0 {
			seconds = append(seconds, s.seconds)
		}
		if s.clear && s.turns > 0 {
			turns = append(turns, s.turns)
		}
		if s.atk > 0 {
			atk = append(atk, s.atk)
		}
		if s.hp > 0 {
			hp = append(hp, s.hp)
		}
	}
	m := newJSONObject()
	m.set("runs", jsonInt64(a.runs))
	m.set("clears", jsonInt64(a.clears))
	m.set("fails", jsonInt64(a.fails))
	m.set("abandons", jsonInt64(a.abandons))
	m.set("clear_seconds_median", median(seconds))
	m.set("clear_seconds_p90", p90(seconds))
	m.set("clear_turns_median", median(turns))
	m.set("squad_atk_median", median(atk))
	m.set("squad_hp_median", median(hp))
	rarity := newJSONObject()
	for r, count := range a.topRarity.All() {
		rarity.set(strconv.Itoa(int(r)), jsonInt64(count))
	}
	m.set("top_rarity", rarity)
	m.set("samples", jsonInt64(int64(len(a.samples))))
	m.set("since", jsonInt64(a.since))
	m.set("last", jsonInt64(a.last))
	return m
}

func addUnit(s *Strength, unitID int32, hp, atk, def, rec int64) {
	s.Hp += hp
	s.Atk += atk
	s.Def += def
	s.Rec += rec
	s.Units++
	if facts, ok := GetUnitFacts(unitID); ok {
		s.TopRarity = max(s.TopRarity, facts.Rarity)
	}
}

func addRow(s *Strength, row db.Row) {
	addUnit(s, row.Int32("unit_id"), row.Int64("hp"), row.Int64("atk"), row.Int64("def"), row.Int64("rec"))
}

const kStats = "u.unit_id, u.base_hp + u.ext_hp AS hp, u.base_atk + u.ext_atk AS atk," +
	" u.base_def + u.ext_def AS def, u.base_rec + u.ext_rec AS rec"

// ClearsReadStrength is forge::clears::readStrength: the squad MissionStart
// opens the battle with, read as the squad rules read it (user_decks deckNum,
// or for a trial the strongest of its trial squads). The helper: a unit of the
// player (MYUNIT, rawHelperID) from user_units, the leader lent by a real
// player from their card, a computer helper at its max stats from unit_mst. A
// quest with an imposed squad reads nothing. Never throws.
func ClearsReadStrength(ctx context.Context, database db.Database, identity Identity, missionID, deckNum int32,
	rawHelperID, recordedHelper string, fixedParty bool) Strength {
	if fixedParty {
		return Strength{}
	}
	out, err := readStrength(ctx, database, identity, missionID, deckNum, rawHelperID, recordedHelper)
	if err != nil {
		logger().Warn("forge clears: squad of " + identity.UserID + " for quest " + strconv.Itoa(int(missionID)) +
			" not read: " + err.Error())
		return Strength{}
	}
	return out
}

func readStrength(ctx context.Context, database db.Database, identity Identity, missionID, deckNum int32,
	rawHelperID, recordedHelper string) (out Strength, err error) {
	defer func() {
		if p := recover(); p != nil {
			if e, ok := p.(error); ok {
				err = e
			} else {
				err = errors.New(fmt.Sprint(p))
			}
		}
	}()
	if first, last, trial := TrialDeckRange(missionID); trial {
		// Strategy Zone reserves (member_type 2) wait on the bench: not summed.
		rows, err := database.Exec(ctx,
			"SELECT t.deck_num, "+kStats+" FROM user_trial_decks t"+
				" JOIN user_units u ON u.user_id = t.user_id AND u.user_unit_id = t.user_unit_id"+
				" WHERE t.user_id = $1 AND t.deck_num BETWEEN $2 AND $3 AND t.user_unit_id > 0"+
				" AND t.member_type != 2 ORDER BY t.deck_num, t.disp_order;",
			identity.UserID, first, last)
		if err != nil {
			return Strength{}, err
		}
		var byDeck util.SortedMap[int32, Strength]
		for _, row := range rows.Rows() {
			deck := row.Int32("deck_num")
			s, _ := byDeck.Get(deck)
			addRow(&s, row)
			byDeck.Set(deck, s)
		}
		for _, squad := range byDeck.All() {
			if squad.Atk > out.Atk || (squad.Atk == out.Atk && squad.Hp > out.Hp) {
				out = squad
			}
		}
	} else {
		rows, err := database.Exec(ctx,
			"SELECT "+kStats+" FROM user_decks d"+
				" JOIN user_units u ON u.user_id = d.user_id AND u.user_unit_id = d.user_unit_id"+
				" WHERE d.user_id = $1 AND d.deck_type = 1 AND d.deck_num = $2 AND d.user_unit_id > 0;",
			identity.UserID, deckNum)
		if err != nil {
			return Strength{}, err
		}
		for _, row := range rows.Rows() {
			addRow(&out, row)
		}
	}

	h := gmeFns()
	if own, ok := ownHelperUnitID(rawHelperID); ok {
		rows, err := database.Exec(ctx,
			"SELECT "+kStats+" FROM user_units u WHERE u.user_id = $1 AND u.user_unit_id = $2;",
			identity.UserID, own)
		if err != nil {
			return Strength{}, err
		}
		if !rows.Empty() {
			addRow(&out, rows.At(0))
		}
	} else if borrowedHelper(recordedHelper) {
		isReal := false
		if h.IsRealPlayer != nil {
			if isReal, err = h.IsRealPlayer(ctx, database, recordedHelper); err != nil {
				return Strength{}, err
			}
		}
		if isReal {
			if h.LoadPlayerCard != nil {
				card, found, err := h.LoadPlayerCard(ctx, database, recordedHelper)
				if err != nil {
					return Strength{}, err
				}
				if found && card.UnitID != 0 {
					addUnit(&out, card.UnitID, int64(card.BaseHp+card.ExtHp), int64(card.BaseAtk+card.ExtAtk),
						int64(card.BaseDef+card.ExtDef), int64(card.BaseRec+card.ExtRec))
				}
			}
		} else if h.HelperLeader != nil {
			leader, err := h.HelperLeader(ctx, database, identity, recordedHelper)
			if err != nil {
				return Strength{}, err
			}
			if leader != 0 {
				if facts, ok := GetUnitFacts(leader); ok {
					addUnit(&out, leader, int64(facts.MaxHp), int64(facts.MaxAtk), int64(facts.MaxDef), int64(facts.MaxRec))
				}
			}
		}
	}
	return out, nil
}

// ClearsStarted is forge::clears::started: MissionStart opened the battle
// serial; the player's previous open run, if there is one, is recorded as
// abandoned.
func ClearsStarted(userID string, missionID int32, serial uint32, strength Strength) {
	s := &clearsState
	s.Lock()
	defer s.Unlock()
	if prev, ok := s.open[userID]; ok {
		// The same battle again (a resent start keeps its number): still the same run.
		if prev.serial == serial {
			return
		}
		r := clearRecord{at: clearsNow(), mission: prev.mission, result: resultAbandon, seconds: -1, status: -1, squad: prev.squad}
		appendClear(&r)
	}
	s.open[userID] = openRun{mission: missionID, serial: serial, startedAt: clearsSteady(), squad: strength}
}

// ClearsEnded is forge::clears::ended: MissionEnd settled the battle serial
// (after the "once per battle" guard). status: the j3g5P4cq of MissionEnd
// (2 = won), -1 if the client did not send one; turns: the client's total
// of turns, 0 if it is unknown.
func ClearsEnded(userID string, missionID int32, serial uint32, status int32, turns int64) {
	s := &clearsState
	s.Lock()
	defer s.Unlock()
	r := clearRecord{at: clearsNow(), mission: missionID, seconds: -1, status: -1, turns: max(turns, 0)}
	if status < 0 || status == 2 {
		r.result = resultClear
	} else {
		r.result = resultFail
		r.status = status
	}
	if prev, ok := s.open[userID]; ok && prev.serial == serial {
		r.seconds = int64(clearsSteady().Sub(prev.startedAt) / time.Second)
		r.squad = prev.squad
		delete(s.open, userID)
	}
	appendClear(&r)
}

// ClearsLoadAtBoot is forge::clears::loadAtBoot: at the end of startup, the
// aggregates drawn from forge-clears.jsonl(.1).
func ClearsLoadAtBoot() {
	s := &clearsState
	s.Lock()
	defer s.Unlock()
	if err := loadClearFile(clearsRotatedPath()); err != nil {
		logger().Warn("forge clears: the log could not be read: " + err.Error())
		return
	}
	if err := loadClearFile(clearsLogPath()); err != nil {
		logger().Warn("forge clears: the log could not be read: " + err.Error())
		return
	}
	msg := fmt.Sprintf("forge clears: %d runs over %d quests from %s", s.records, s.missions.Len(), clearsLogName())
	if s.skippedLines > 0 {
		msg += " (" + strconv.FormatInt(s.skippedLines, 10) + " unreadable lines skipped)"
	}
	logger().Info(msg)
}

// ClearsAggregatesJSON is forge::clears::aggregatesJson(): the body of
// forgeClears.php, aggregates per mission, nothing per player.
func ClearsAggregatesJSON() string {
	s := &clearsState
	s.Lock()
	defer s.Unlock()
	if !s.dirty {
		return s.cached
	}
	out := newJSONObject()
	out.set("format", jsonInt64(1))
	if s.since > 0 {
		out.set("since", jsonInt64(s.since))
	} else {
		out.set("since", jsonNullValue)
	}
	out.set("runs", jsonInt64(s.records))
	out.set("samples_per_quest", jsonInt64(kSamplesPerMission))
	missions := newJSONObject()
	for id, a := range s.missions.All() {
		missions.set(strconv.Itoa(int(id)), missionClearJSON(a))
	}
	out.set("missions", missions)
	s.cached = compactJSON(out)
	s.dirty = false
	return s.cached
}
