// Package summon holds the gme/common modules of batch L4 (summons and lotteries): summon
// gates (SummonGates), weekly banner rotation (SummonRotation), summon tickets
// (SummonTickets), selector banners and rotation (SelectorBanners, SelectorRotation), 50-gem
// unit pick and level 999 race (UnitPick), Brave Slots (BraveSlots), daily spin (DailySpin)
// and mystery chests (MysteryChest).
//
// One Go file per C++ file, same function names in CamelCase, SQL copied word for word (see
// README.md). Coroutines become ordinary calls with a context.Context as first parameter; a
// C++ exception becomes a returned error.
package summon

import (
	"log/slog"
	"strconv"

	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// noCache is the empty cache returned by theCache when none is installed (tests).
var noCache = cache.New()

// theCache is theServer()->cache(). With no cache installed, an empty cache: the tables are
// empty, as before ServerCache::Setup.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// logger is the C++ server's log (LOG_INFO, LOG_WARN…), that of gme.
func logger() *slog.Logger { return gme.Logger() }

// itoa is std::to_string of a signed integer.
func itoa[T int32 | int64 | int](v T) string { return strconv.FormatInt(int64(v), 10) }

// utoa is std::to_string of an unsigned integer.
func utoa[T uint32 | uint64](v T) string { return strconv.FormatUint(uint64(v), 10) }

// runtimeError is throw std::runtime_error(what).
func runtimeError(what string) error {
	return &util.Exception{Type: util.RuntimeError, What: what}
}

// kUnixEndOfTime is pkg::unix_to_chrono(2147483647, …), the opening end of the rail tiles
// (the client truncates the end date to signed 32 bits), in milliseconds like
// packets.DatetimeUnix.
const kUnixEndOfTime packets.DatetimeUnix = 2147483647 * 1000

// glzDefaultOpts is glz::opts{} (glz::read_file_json, glz::read<glz::opts{}>): an unknown key
// is an error, a missing key keeps the default value, text after the value is ignored.
var glzDefaultOpts = packets.Options{ErrorOnUnknownKeys: true}

// readFields reads data into a hand-written structure (glaze aggregate reflection) with
// glz::opts{}.
func readFields(data []byte, fields []forge.GlzField) error {
	r := forge.NewGlzReader(data, glzDefaultOpts)
	return r.Read(func(r *forge.GlzReader) { r.Object(fields) })
}

// loadJSONFields is LoadJson<T>(root, file) for a hand-written structure: the path root + "/"
// + file, the error "Cannot read JSON file …" if reading fails.
func loadJSONFields(root, file string, fields []forge.GlzField) error {
	path := util.JoinRoot(root, file)
	data, err := util.LoadJSONBytes(path)
	if err != nil {
		return err
	}
	if err := readFields(data, fields); err != nil {
		return &util.LoadError{Path: path, Err: err}
	}
	return nil
}
