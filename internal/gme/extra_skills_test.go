package gme

import (
	"strings"
	"testing"

	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func TestRandomElgifSkillSQL(t *testing.T) {
	sql := RandomElgifSkillSQL()
	if !strings.HasPrefix(sql, "CASE abs(random()) % 15 WHEN 0 THEN 1012700 WHEN 1 THEN 1012710") ||
		!strings.HasSuffix(sql, " WHEN 14 THEN 1015840 END") {
		t.Errorf("SQL = %s", sql)
	}
	util.SeedRandomEngine(7)
	g := util.NewMT19937SeedSeq(util.NewSeedSeq(7))
	for range 20 {
		if got, want := RandomElgifSkill(), KElgifDropSkills[util.UniformInt(g, uint64(0), uint64(14))]; got != want {
			t.Fatalf("RandomElgifSkill = %d, want %d", got, want)
		}
	}
}

func TestExtraSkills(t *testing.T) {
	useOracle(t)
	var known int32
	for _, s := range theCache().InitializeResp().ExtraPassiveSkills {
		known = int32(s.ID)
		break
	}
	for _, c := range []struct {
		packed string
		want   int32
	}{
		{"6:50792:1:1:1:" + itoa(known), known},
		{"1:0:" + itoa(known), known},
		{itoa(known), 0},                // no ":"
		{"1:0:" + itoa(known) + "x", 0}, // trailing text
		{"1:0:-5", 0},
		{"1:0:999999999", 0}, // unknown
		{"1:0:", 0},
	} {
		if got := ExtraSkillFromParam(c.packed); got != c.want {
			t.Errorf("ExtraSkillFromParam(%q) = %d, want %d", c.packed, got, c.want)
		}
	}

	// The unit's own skill comes from UnitMst, on every read (PacketReadHook).
	var unitID, skill int32
	for _, u := range theCache().UnitMst() {
		if u.ExtraPassiveSkillID > 0 {
			unitID, skill = int32(u.ID), int32(u.ExtraPassiveSkillID)
			break
		}
	}
	if UnitOwnExtraSkill(uint32(unitID)) != skill || UnitOwnExtraSkill(1) != 0 {
		t.Errorf("UnitOwnExtraSkill(%d) = %d, want %d", unitID, UnitOwnExtraSkill(uint32(unitID)), skill)
	}
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	if _, err := AddUserUnit(ctx, d, id, packets.UserUnitInfo{UnitID: packets.U32Str(unitID), UnitTypeID: 1}, true); err != nil {
		t.Fatal(err)
	}
	units, err := db.PacketInterfaceFor[packets.UserUnitInfo]{}.Read(ctx, d, "user_units", db.Lookup("user_id", "U1"))
	if err != nil || len(units.Data) != 1 || int32(units.Data[0].ExtraPassiveSkillID) != skill {
		t.Errorf("read = %+v, %v", units.Data, err)
	}
}
