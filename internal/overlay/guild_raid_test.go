package overlay

// server/guild_raid.json in the overlay (extension X18) and the files the registry does not
// describe: neither one stays "waiting for restart" forever.

import (
	"encoding/json"
	"testing"

	"bfserver/internal/gme/guildraid"
)

// guildRaidContent returns minimal guild raid data, accepted by their reader.
func guildRaidContent() *guildraid.Content {
	c := &guildraid.Content{Format: 1}
	for _, k := range []string{guildraid.KindGuildSkill, guildraid.KindActiveSkill, guildraid.KindGuardianSummon} {
		c.Research.Windows = append(c.Research.Windows, guildraid.Window{Kind: k, StartHour: 0, Hours: 4,
			ZelLimit: 30000, KarmaLimit: 10000, GemCost: 3, ZelPerCont: 15000, KarmaPerCont: 5000, GemPerCont: 1})
	}
	c.Research.Rates = guildraid.Rates{ZelPerCP: 3000, KarmaPerCP: 1000, CPPerToken: 1, GemPerCP: 75,
		GuardianSummonZel: 15000, GuardianSummonKar: 5000, BaseGuardianLimit: 2}
	c.Research.MemberSkills = []guildraid.MemberSkill{
		{ID: 1, Level: 1, GuildLevel: 1, Zel: 15000, Karma: 5000, ProcessID: 1, ProcessParam: "10"},
	}
	c.Research.StartingGuardians = []int32{80101}
	c.Guardians.Groups = []guildraid.GuardianGroup{{ID: 80101, FusionType: 1, MaxLevel: 1}}
	c.Guardians.Stats = []guildraid.Stat{{Group: 80101, Level: 1, HP: 1000, Atk: 10, Def: 5, Rec: 3}}
	c.Guardians.Parts = []guildraid.Part{{ID: 8910101, Group: 80101, Main: true, ImgAnime: "guardian_8910101",
		SkillSlots: "1:L,2:M,3:H", ResistGroup: 1, PassiveSkills: "5001", Position: "160:300"}}
	c.Guardians.PartLevels = []guildraid.PartLevel{{ID: 101, ResistGroup: 1, Level: 1, BadStateResists: "0:0:0:0:0:0",
		DebuffResist: "0", DamageResist: "0"}}
	c.Guardians.Passives = []guildraid.Passive{{ID: 5001, Group: 5001, Level: 1, ProcessID: "1", ProcessParam: "10,0,0,0,0"}}
	return c
}

func TestUnknownFileNeverPending(t *testing.T) {
	f := newFixture(t, map[string]string{"server/inconnu.json": `{}`, "autre/notes.txt": "x"})
	for _, p := range []string{"server/inconnu.json", "autre/notes.txt"} {
		st, err := f.s.State(ctx, p)
		if err != nil || st.Pending || st.State != StateUnread {
			t.Errorf("%s: %+v %v", p, st, err)
		}
	}
	if sum, err := f.s.Summary(ctx); err != nil || len(sum.Pending) != 0 {
		t.Fatalf("summary: %+v %v", sum, err)
	}
}

func TestGuildRaidState(t *testing.T) {
	t.Cleanup(func() { guildraid.SetEnabled(false); guildraid.SetContent(nil) })
	b, err := json.Marshal(guildRaidContent())
	if err != nil {
		t.Fatal(err)
	}
	c, err := guildraid.ParseContent(b)
	if err != nil {
		t.Fatalf("test data refused: %v", err)
	}
	f := newFixture(t, map[string]string{PathGuildRaid: string(b)})
	state := func() FileState {
		t.Helper()
		st, err := f.s.State(ctx, PathGuildRaid)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := state(); st.Spec.Kind.ID != KindGuildRaid || st.Verdict.Refused() {
		t.Fatalf("kind or verdict: %+v", st)
	}

	guildraid.SetEnabled(false)
	if st := state(); st.Pending || st.State != StateUnread {
		t.Errorf("mode off: %+v", st)
	}

	guildraid.SetEnabled(true)
	guildraid.SetContent(nil)
	if st := state(); !st.Pending || st.State != StatePending {
		t.Errorf("mode on, nothing in service: %+v", st)
	}

	guildraid.SetContent(c) // like LoadContent at startup, or "Reload"
	if st := state(); st.Pending || st.State != StateApplied {
		t.Errorf("in service: %+v", st)
	}
	if sum, err := f.s.Summary(ctx); err != nil || len(sum.Pending) != 0 {
		t.Errorf("summary: %+v %v", sum, err)
	}

	write(t, f.root+"/"+PathGuildRaid, `{"format":1,"inconnu":1}`)
	if st := state(); st.State != StateRefused || !st.Verdict.Refused() {
		t.Errorf("file refused: %+v", st)
	}
}
