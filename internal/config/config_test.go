package config

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

const sample = `{
    // drogon listeners
    "listeners": [ { "address": "0.0.0.0", "port": 9960, "https": false, }, ],
    /* app block */
    "app": { "document_root": "./game_content" },
    "plugins": [
        { "name": "Other", "config": {} },
        {
            "name": "GimuServer",
            "config": {
                "extra_log": { "enable": true, "directory": "./log" },
                "server": {
                    "mst_root": "./mst",
                    "game_version": 21900,
                    "fps_cap": 30,
                    "vortex_always_open_dungeons": [],
                    "transfer_pbkdf2_iterations": 1000,
                    "require_session_token": 0,
                    "balance_root": "./balance", // final comment
                    "dup": 1,
                    "dup": "deux",
                }
            }
        }
    ]
}`

func TestParseDrogonConfig(t *testing.T) {
	f, err := ParseFile("/srv/deploy/config.json", []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if f.Dir != "/srv/deploy" || f.Resolve("./mst") != "/srv/deploy/mst" || f.Resolve("/abs") != "/abs" {
		t.Errorf("Resolve : %q, %q", f.Dir, f.Resolve("./mst"))
	}
	if got := f.BindHostname(); got != "0.0.0.0:9960" {
		t.Errorf("BindHostname = %q", got)
	}
	if got := f.HTTPBindHostname(); got != "http://0.0.0.0:9960/" {
		t.Errorf("HTTPBindHostname = %q", got)
	}
	if got := f.DocumentRoot(); got != "./game_content" {
		t.Errorf("DocumentRoot = %q", got)
	}
	if on, _ := f.ExtraLog().Member("enable").AsBool(); !on {
		t.Error("extra_log.enable")
	}
	server := f.Server()
	if v, _ := server.Member("dup").AsString(); v != "deux" {
		t.Errorf("repeated key: the last one wins, got %q", v)
	}
	cfg, err := NewServerConfig(server)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FpsCap != 30 || cfg.VortexAlwaysOpenDungeons.Len() != 0 || cfg.TransferPbkdf2Iterations != 100000 ||
		cfg.RequireSessionToken || cfg.TransferCodeTtlDays != 30 || cfg.TransferClaimTtlSeconds != 86400 ||
		cfg.BalanceRoot != "./balance" || cfg.VortexWeekendOpensAll {
		t.Errorf("ServerConfig : %+v", cfg)
	}
}

func TestServerConfigDefaults(t *testing.T) {
	cfg, err := NewServerConfig(Null())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FpsCap != 60 || !cfg.RequireSessionToken || cfg.TransferPbkdf2Iterations != 600000 ||
		!slices.Equal(cfg.VortexAlwaysOpenDungeons.Values(), []int32{100000, 100050, 100100, 100300}) || cfg.BalanceRoot != "" {
		t.Errorf("defaults: %+v", cfg)
	}
}

// TestServerConfigErrors checks that the conversions jsoncpp rejects stop the reading, like the
// C++ exception.
func TestServerConfigErrors(t *testing.T) {
	for _, text := range []string{
		`{"fps_cap": "60"}`,
		`{"fps_cap": -1}`,
		`{"vortex_weekend_opens_all": "yes"}`,
		`{"vortex_always_open_dungeons": [1, "x"]}`,
		`{"transfer_code_ttl_days": 5000000000}`,
		`[1, 2]`,
	} {
		v, err := Parse([]byte(text))
		if err != nil {
			t.Fatalf("%s : %v", text, err)
		}
		if _, err := NewServerConfig(v); err == nil {
			t.Errorf("%s: error expected", text)
		}
	}
	// An array instead of an object of days: its elements are read; a scalar gives no day.
	v, _ := Parse([]byte(`{"vortex_always_open_dungeons": 5}`))
	if cfg, err := NewServerConfig(v); err != nil || cfg.VortexAlwaysOpenDungeons.Len() != 0 {
		t.Errorf("scalar: %v, %v", cfg.VortexAlwaysOpenDungeons.Values(), err)
	}
}

func TestValueConversions(t *testing.T) {
	v, err := Parse([]byte(`{"i": -3, "u": 18446744073709551615, "big": 9223372036854775807, "r": 2.5, "s": "x", "t": true, "n": null, "e": 1e3}`))
	if err != nil {
		t.Fatal(err)
	}
	if m := v.Member("u"); m.Type() != UintValue {
		t.Errorf("u : type %v", m.Type())
	}
	if m := v.Member("big"); m.Type() != IntValue {
		t.Errorf("big : type %v", m.Type())
	}
	if m := v.Member("e"); m.Type() != RealValue {
		t.Errorf("e : type %v", m.Type())
	}
	if _, err := v.Member("i").AsUInt(); err == nil {
		t.Error("asUInt(-3) must fail")
	}
	if n, _ := v.Member("i").AsInt(); n != -3 {
		t.Errorf("asInt = %d", n)
	}
	if n, _ := v.Member("r").AsUInt(); n != 2 {
		t.Errorf("asUInt(2.5) = %d", n)
	}
	if s, _ := v.Member("r").AsString(); s != "2.5" {
		t.Errorf("asString(2.5) = %q", s)
	}
	if s, _ := v.Member("e").AsString(); s != "1000.0" {
		t.Errorf("asString(1e3) = %q", s)
	}
	if s, _ := v.Member("t").AsString(); s != "true" {
		t.Errorf("asString(true) = %q", s)
	}
	if b, _ := v.Member("n").AsBool(); b {
		t.Error("asBool(null)")
	}
	if _, err := v.Member("s").AsBool(); err == nil {
		t.Error("asBool(\"x\") must fail")
	}
	if _, err := v.Member("s").Index("k"); err == nil {
		t.Error("operator[] on a string must fail")
	}
	if g, _ := v.Get("absent", String("def")); func() string { s, _ := g.AsString(); return s }() != "def" {
		t.Error("get: default")
	}
	if g, _ := v.Get("n", String("def")); !g.IsNull() {
		t.Error("get: a null member is not replaced by the default")
	}
	if !slices.Equal(v.Keys(), []string{"big", "e", "i", "n", "r", "s", "t", "u"}) {
		t.Errorf("keys: %v", v.Keys())
	}
	if _, err := Parse([]byte(`{"a": /* unclosed`)); err == nil {
		t.Error("unclosed comment")
	}
	if _, err := Parse([]byte(`{"a" 1}`)); err == nil {
		t.Error("missing colon")
	}
}

// TestOracleConfig checks that the oracle's config.json (data/oracle) can be read.
func TestOracleConfig(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(file), "../../data/oracle/config.phase0.json")
	if _, err := os.Stat(path); err != nil {
		t.Skip("data/oracle absent")
	}
	f, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := NewServerConfig(f.Server())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BalanceRoot != "./balance" || cfg.FpsCap != 60 || cfg.TransferPbkdf2Iterations != 600000 {
		t.Errorf("%+v", cfg)
	}
	if v, _ := IndexString(f.Server(), "mst_root"); v != "./mst" {
		t.Errorf("mst_root = %q", v)
	}
	if f.BindHostname() != "0.0.0.0:9960" {
		t.Errorf("BindHostname = %q", f.BindHostname())
	}
}
