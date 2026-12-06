package config

// Port of drogon/ServerConfig.hpp and of the reads ServerCache::Setup makes of it
// (ServerCache.cpp, l. 215 to 237), identical keys and defaults: the same config.json serves
// the oracle and the Go server.

import (
	"bfserver/internal/util"
)

// DefaultVortexAlwaysOpenDungeons is the default of vortex_always_open_dungeons:
// 100000 and 100050 (Monday), 100100 (Tuesday), 100300 (weekend).
var DefaultVortexAlwaysOpenDungeons = []int32{100000, 100050, 100100, 100300}

// MinTransferPbkdf2Iterations is the floor of transfer_pbkdf2_iterations.
const MinTransferPbkdf2Iterations = 100000

// ServerConfig is the C++ structure of the same name.
type ServerConfig struct {
	// Identical to the C++: InitialLevel, InitialZel, InitialKarma and InitialBraveCoins are
	// declared but neither read nor filled by the C++ server (initial_level, initial_zel… of
	// config.json are useless); they stay at zero here.
	InitialLevel      uint32
	InitialZel        uint32
	InitialKarma      uint32
	InitialBraveCoins uint32

	// FpsCap: fps_cap (60), frames-per-second cap of the offline proxy; 0 disables it.
	FpsCap uint32

	// VortexWeekendOpensAll: vortex_weekend_opens_all (false); Saturday and Sunday then open
	// all the Vortex weekday dungeons.
	VortexWeekendOpensAll bool

	// VortexAlwaysOpenDungeons: vortex_always_open_dungeons (std::set<int32_t>), dungeons of
	// the rotation open every day; [] restores the rotation.
	VortexAlwaysOpenDungeons util.SortedSet[int32]

	// RequireSessionToken: require_session_token (true); each GME request must carry the
	// token of the last guest login.
	RequireSessionToken bool

	// TransferCodeTtlDays: transfer_code_ttl_days (30); 0: no expiry.
	TransferCodeTtlDays uint32

	// TransferPbkdf2Iterations: transfer_pbkdf2_iterations (600000), at least 100000.
	TransferPbkdf2Iterations uint32

	// TransferClaimTtlSeconds: transfer_claim_ttl_seconds (86400).
	TransferClaimTtlSeconds uint32

	// BalanceRoot: balance_root ("": disabled), root of the balance overrides, relative to the
	// directory of config.json like the others.
	BalanceRoot string
}

// NewServerConfig reads the "server" section like ServerCache::Setup, in the same order: the
// first impossible conversion returns the error jsoncpp would throw (the C++ server then
// stops at startup).
func NewServerConfig(serverObj Value) (ServerConfig, error) {
	var c ServerConfig
	var err error

	if c.FpsCap, err = getUInt(serverObj, "fps_cap", 60); err != nil {
		return c, err
	}
	if c.VortexWeekendOpensAll, err = getBool(serverObj, "vortex_weekend_opens_all", false); err != nil {
		return c, err
	}
	c.VortexAlwaysOpenDungeons = util.NewSortedSet(DefaultVortexAlwaysOpenDungeons...)
	member, err := serverObj.IsMember("vortex_always_open_dungeons")
	if err != nil {
		return c, err
	}
	if member {
		c.VortexAlwaysOpenDungeons.Clear()
		ids, err := serverObj.Index("vortex_always_open_dungeons")
		if err != nil {
			return c, err
		}
		for _, id := range ids.Elems() {
			v, err := id.AsInt()
			if err != nil {
				return c, err
			}
			c.VortexAlwaysOpenDungeons.Insert(v)
		}
	}
	if c.RequireSessionToken, err = getBool(serverObj, "require_session_token", true); err != nil {
		return c, err
	}
	if c.TransferCodeTtlDays, err = getUInt(serverObj, "transfer_code_ttl_days", 30); err != nil {
		return c, err
	}
	if c.TransferPbkdf2Iterations, err = getUInt(serverObj, "transfer_pbkdf2_iterations", 600000); err != nil {
		return c, err
	}
	c.TransferPbkdf2Iterations = max(MinTransferPbkdf2Iterations, c.TransferPbkdf2Iterations)
	if c.TransferClaimTtlSeconds, err = getUInt(serverObj, "transfer_claim_ttl_seconds", 86400); err != nil {
		return c, err
	}
	if c.BalanceRoot, err = GetString(serverObj, "balance_root", ""); err != nil {
		return c, err
	}
	return c, nil
}

func getUInt(v Value, key string, def uint32) (uint32, error) {
	m, err := v.Get(key, Uint(uint64(def)))
	if err != nil {
		return 0, err
	}
	return m.AsUInt()
}

func getBool(v Value, key string, def bool) (bool, error) {
	m, err := v.Get(key, Bool(def))
	if err != nil {
		return false, err
	}
	return m.AsBool()
}

// GetString is v.get(key, def).asString().
func GetString(v Value, key, def string) (string, error) {
	m, err := v.Get(key, String(def))
	if err != nil {
		return "", err
	}
	return m.AsString()
}

// IndexString is v[key].asString().
func IndexString(v Value, key string) (string, error) {
	m, err := v.Index(key)
	if err != nil {
		return "", err
	}
	return m.AsString()
}
