package social

import (
	"strings"
	"testing"

	"bfserver/internal/gme/guildraid"
	"bfserver/internal/realtime"
)

// raidBody returns a player's GuildRaidInfo body, with a device name.
func raidBody(p player, device string) string {
	return `{"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token +
		`","iN7buP0j":"` + device + `"}]}`
}

// TestGuildRaidInfoMode checks: disabled (BF_GUILD_RAID) or client without the fix: the E26
// rejection; on, patched client, guild member: the clock and their guild's channel.
func TestGuildRaidInfoMode(t *testing.T) {
	noCacheInstalled(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	a := insertPlayer(t, d, "RA", 10, "21")
	b := insertPlayer(t, d, "RB", 10, "22")
	exec(t, d, "UPDATE user_info SET zel = 60000 WHERE id = 'RA';")
	success(t, GuildCreate, a.body(`"IkdSufj5":[{"sD73jd20":"0","s35idar9":"Raid","qp37xTDh":"","dDKCN293":"1"}]`))

	patched := "Pixel_android16" + guildraid.ClientSignal
	t.Cleanup(func() { guildraid.SetEnabled(false) })

	guildraid.SetEnabled(false)
	refused(t, GuildRaidInfo, raidBody(a, patched), GuildRaidClosedMessage, false, true)

	guildraid.SetEnabled(true)
	refused(t, GuildRaidInfo, raidBody(a, "Pixel_android16"), GuildRaidClosedMessage, false, true)
	refused(t, GuildRaidInfo, raidBody(b, patched), GuildRaidClosedMessage, false, true) // without a guild
	refused(t, GuildRaidInfo, raidBody(a, patched), GuildRaidClosedMessage, false, true) // no season

	// A one-round season: preparation until two days from now.
	const now = 1_800_000_000
	if err := guildraid.SaveSeason(ctx, d, guildraid.Season{ID: 1, MapID: 801, ResultEnd: now + 400000, End: now + 500000,
		Rounds: []guildraid.RoundTimes{{Round: 1, Match: 1, PrepStart: now - 3600, PrepEnd: now + 172800, BattleStart: now + 180000,
			BattleEnd: now + 208800, ConsolidationEnd: now + 300000}}}); err != nil {
		t.Fatal(err)
	}

	got := decode(t, success(t, GuildRaidInfo, raidBody(a, patched)))
	round := list(got, guildraid.GroupRoundInfo)
	if len(round) != 1 || round[0]["djaB081u"] != "PREP" || round[0]["dk39bDa1"] != "1" ||
		round[0]["z1I0P1Qk"] != "1800000000" || round[0]["ka8D1i0b"] != "172800" {
		t.Errorf("clock = %v", round)
	}
	user := list(got, guildraid.GroupUserInfo)
	channel, _ := user[0]["kjP2h9a7"].(string)
	if len(user) != 1 || user[0]["Oapo42iv"] != guildraid.EventName || user[0]["8VYd6xSX"] != "0" ||
		!strings.HasPrefix(channel, "presence-gr-1-") {
		t.Errorf("player state = %v", user)
	}
	if id, ok := guildraid.GuildOfChannel(channel); !ok || id != 1 {
		t.Errorf("GuildOfChannel(%q) = %d, %v", channel, id, ok)
	}
	if s := list(got, guildraid.GroupSeasonData); len(s) != 1 || s[0]["dk39bDa1"] != "1" {
		t.Errorf("seasons = %v", s)
	}
	if s := list(got, guildraid.GroupSeasonMst); len(s) != 1 || s[0]["H9sx5D08"] != "801" || s[0]["81tacsfJ"] != "1" {
		t.Errorf("season table = %v", s)
	}
}

// TestGuildRaidKeyAndAuthorize checks that the mode key is created once then reloaded
// (guild_raid_state); the subscription is signed only for a member of the channel's guild.
func TestGuildRaidKeyAndAuthorize(t *testing.T) {
	noCacheInstalled(t)
	d := newTestDB(t)
	k1, err := guildraid.LoadOrCreateKey(ctx, d)
	if err != nil || len(k1) != 64 {
		t.Fatalf("LoadOrCreateKey: %q, %v", k1, err)
	}
	if k2, err := guildraid.LoadOrCreateKey(ctx, d); err != nil || k2 != k1 {
		t.Fatalf("second read: %q, %v", k2, err)
	}
	a := insertPlayer(t, d, "KA", 10, "31")
	insertPlayer(t, d, "KB", 10, "32")
	exec(t, d, "UPDATE user_info SET zel = 60000 WHERE id = 'KA';")
	success(t, GuildCreate, a.body(`"IkdSufj5":[{"sD73jd20":"0","s35idar9":"Cle","qp37xTDh":"","dDKCN293":"1"}]`))
	hub := guildraid.NewHub(d, realtime.Config{})
	defer hub.Close()
	if !hub.Match(realtime.AuthPath) || !hub.Match("/app/"+guildraid.AppKey) || hub.Match("/bf/gme/action.php") {
		t.Fatal("Match")
	}
	if got := guildraid.ChannelLabel(guildraid.ChannelFor(1)); got != "presence-gr-1-…" {
		t.Errorf("ChannelLabel = %q", got)
	}
	auth := guildraid.Authorizer(d)
	for _, c := range []struct {
		channel, user string
		ok            bool
	}{
		{guildraid.ChannelFor(1), "KA", true},     // member
		{guildraid.ChannelFor(1), "KB", false},    // without a guild
		{guildraid.ChannelFor(2), "KA", false},    // other guild
		{"presence-gr-1-0000000000", "KA", false}, // wrong token
		{"presence-other", "KA", false},           // foreign channel
	} {
		info, ok, err := auth(ctx, realtime.AuthRequest{Channel: c.channel, UserID: c.user, UserName: "n " + c.user})
		if err != nil || ok != c.ok || (ok && info["user_name"] != "n "+c.user) {
			t.Errorf("Authorizer(%s, %s) = %v, %v, %v", guildraid.ChannelLabel(c.channel), c.user, info, ok, err)
		}
	}
}
