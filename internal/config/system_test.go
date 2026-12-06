package config

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"bfserver/internal/packets"
)

// upstreamSystem returns deploy/system of the C++ server (upstream/, outside git).
func upstreamSystem(t *testing.T, name string) []byte {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	b, err := os.ReadFile(filepath.Join(filepath.Dir(file), "../../upstream/bf-private-server/server/deploy/system", name))
	if err != nil {
		t.Skip("upstream/bf-private-server absent")
	}
	return b
}

// TestDefaultsLikeUpstream checks that, without a variable, featureCheck.php and NoticeInfo
// give the bytes the C++ server draws from its files.
func TestDefaultsLikeUpstream(t *testing.T) {
	var want packets.FeatureCheck
	if err := packets.UnmarshalStrict(upstreamSystem(t, "features.json"), &want); err != nil {
		t.Fatal(err)
	}
	got, err := Features("")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(packets.Marshal(&got), packets.Marshal(&want)) {
		t.Fatalf("features :\n%s\n%s", packets.Marshal(&got), packets.Marshal(&want))
	}
	var notice packets.NoticeInfo
	if err := packets.UnmarshalStrict(upstreamSystem(t, "notice_info.json"), &notice); err != nil {
		t.Fatal(err)
	}
	def := DefaultNoticeInfo()
	if !bytes.Equal(packets.Marshal(&def), packets.Marshal(&notice)) {
		t.Fatalf("notice_info: %s, expected %s", packets.Marshal(&def), packets.Marshal(&notice))
	}
}

func TestFeaturesOverride(t *testing.T) {
	base, err := Features("")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Features(` {"guild": 0, "raid_beta": 1, "bb_timer": 1500} `)
	if err != nil {
		t.Fatal(err)
	}
	if !base.EnableGuilds || base.RaidBeta || got.EnableGuilds || !got.RaidBeta || got.BbTimer != 1500 {
		t.Fatalf("override not applied: guild %v, raid_beta %v, bb_timer %v", got.EnableGuilds, got.RaidBeta, got.BbTimer)
	}
	// The other flags keep their default.
	got.EnableGuilds, got.RaidBeta, got.BbTimer = base.EnableGuilds, base.RaidBeta, base.BbTimer
	if !bytes.Equal(packets.Marshal(&got), packets.Marshal(&base)) {
		t.Fatal("an override touched other flags")
	}
	for _, bad := range []string{`{"inconnu": 1}`, `[1]`, `{"guild": 0} x`, `{"guild": "x"}`} {
		if _, err := Features(bad); err == nil {
			t.Errorf("BF_FEATURES=%s accepted", bad)
		}
	}
}
