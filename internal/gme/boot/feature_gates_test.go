package boot

import (
	"testing"

	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// TestFeatureGatesColosseum (intended deviation E28) checks that the Colosseum row (feature
// 16) follows the C++ one, req_id 0, with its locked text in English, then in the player's
// language ("server" section of the language bundle, X14); BF_LOCK_FIXES=false: the only C++
// row, byte for byte.
func TestFeatureGatesColosseum(t *testing.T) {
	c := useCache(t)
	c.InitializeResp().Defines.MaxTeamLv = 999
	const cxx = `{"e63D1BV0":"15","De5dk137":"Challenge Arena (second arena id; setNewForArena marks both)","3NHiD5Ei":"1","37DXiFyl":"1000"}`

	// Enabled by default.
	if !gme.LockFixes() {
		t.Fatal("BF_LOCK_FIXES: enabled by default")
	}
	gates := FeatureGates(nil)
	if len(gates) != 2 || string(packets.Marshal(&gates[0])) != cxx {
		t.Fatalf("padlocks: %+v", gates)
	}
	if got := string(packets.Marshal(&gates[1])); got != `{"e63D1BV0":"16","De5dk137":"Colosseum","3NHiD5Ei":"0","37DXiFyl":"0",`+
		`"6d8Njpq9":"Reach <param=rankreq> rank in the Arena to unlock the <param=featurename>."}` {
		t.Fatalf("line 16: %s", got)
	}

	// In the player's language: the name and the text, through the "server" section (X14).
	restore := forge.SetServerTextsForTest("fr", map[string]string{
		ColosseumName:       "Colisée",
		ColosseumLockedText: "Atteignez le rang <param=rankreq> dans l'Arène pour débloquer le <param=featurename>.",
	})
	defer restore()
	fr := func(s string) string {
		if v, ok := forge.ServerTextFor("fr", s); ok {
			return v
		}
		return s
	}
	gates = FeatureGates(fr)
	if len(gates) != 2 || string(packets.Marshal(&gates[0])) != cxx {
		t.Fatalf("padlocks in French: %+v", gates)
	}
	if got := string(packets.Marshal(&gates[1])); got != `{"e63D1BV0":"16","De5dk137":"Colisée","3NHiD5Ei":"0","37DXiFyl":"0",`+
		`"6d8Njpq9":"Atteignez le rang <param=rankreq> dans l'Arène pour débloquer le <param=featurename>."}` {
		t.Fatalf("line 16 in French: %s", got)
	}

	// Disabled: the C++ response, a single row, whatever the language.
	gme.SetLockFixes(false)
	defer gme.SetLockFixes(true)
	for _, localize := range []func(string) string{nil, fr} {
		gates = FeatureGates(localize)
		if len(gates) != 1 || string(packets.Marshal(&gates[0])) != cxx {
			t.Fatalf("disabled: %+v", gates)
		}
	}
}
