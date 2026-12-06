package guildraid

import (
	"encoding/json"
	"testing"

	"bfserver/internal/packets"
)

func TestClientSignal(t *testing.T) {
	t.Cleanup(func() { SetEnabled(false) })
	patched := packets.LoginInfoReq{DeviceName: "SM-F946B_android17_bfrt1"}
	plain := packets.LoginInfoReq{DeviceName: "SM-F946B_android17"}
	if !ClientReady(patched) || ClientReady(plain) || ClientReady(packets.LoginInfoReq{}) {
		t.Fatal("ClientReady")
	}
	SetEnabled(false)
	if Active(patched) {
		t.Fatal("disabled mode: never active")
	}
	SetEnabled(true)
	if !Active(patched) || Active(plain) {
		t.Fatal("enabled mode: only the patched client")
	}
}

func TestChannels(t *testing.T) {
	c := ChannelFor(42)
	if id, ok := GuildOfChannel(c); !ok || id != 42 {
		t.Fatalf("GuildOfChannel(%q) = %d, %v", c, id, ok)
	}
	if c == ChannelFor(43) {
		t.Fatal("two guilds, one channel")
	}
	for _, bad := range []string{"", "presence-gr-42", "presence-gr-42-", "presence-gr-042-" + channelToken(42),
		"presence-gr-43-" + channelToken(42), "private-gr-42-" + channelToken(42), "presence-gr--1-x",
		c[:len(c)-1] + "0"} {
		if _, ok := GuildOfChannel(bad); ok && bad != c {
			t.Errorf("GuildOfChannel(%q) accepted", bad)
		}
	}
}

func TestInfoResponse(t *testing.T) {
	r := Round{SeasonID: 3, RoundID: 2, ServerTime: 100, PreparationEnd: 200, BattlePreparationEnd: 210,
		BattleEnd: 300, ConsolidationEnd: 400, Phase: PhaseBattle, PhaseRemaining: 200, OutpostRelocateRemain: 60}
	raw := InfoResponse(r, []int32{3, 2, 1}, UserInfo{RoomID: 7, Channel: "presence-x", Event: EventName})
	var got map[string][]map[string]string
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"dk39bDa1": "3", "81tacsfJ": "2", "z1I0P1Qk": "100", "qS4wLauD": "200", "l4txLZJ1": "210",
		"WhVJkLa1": "300", "6lldENEG": "400", "djaB081u": "BATTLE", "ka8D1i0b": "200", "d3B6aKl3": "60"}
	for k, v := range want {
		if got[GroupRoundInfo][0][k] != v {
			t.Errorf("%s = %q, expected %q", k, got[GroupRoundInfo][0][k], v)
		}
	}
	u := got[GroupUserInfo][0]
	if u["8VYd6xSX"] != "7" || u["kjP2h9a7"] != "presence-x" || u["Oapo42iv"] != EventName {
		t.Errorf("state = %v", u)
	}
	if s := got[GroupSeasonData]; len(s) != 3 || s[0]["dk39bDa1"] != "3" || s[2]["dk39bDa1"] != "1" {
		t.Errorf("seasons = %v", s)
	}
}
