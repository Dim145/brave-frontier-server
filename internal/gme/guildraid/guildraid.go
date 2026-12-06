// Package guildraid implements guild raids ("Guild Events"), a Go extension
// (docs/guild-raids.md, a private study).
//
// The mode is disabled by default (BF_GUILD_RAID): the server then responds as it does today,
// rejection E26 included. When on, it serves only the fixed client, which opens its Pusher
// WebSocket to us; it announces this with the ClientSignal suffix of its device name (iN7buP0j,
// sent in the header of every request, never read by the server). A client without this fix
// would join ws.pusherapp.com as soon as it receives a key: it never receives one.
package guildraid

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/realtime"
)

// ClientSignal is the suffix the client fix appends to getDeviceModel()
// (BraveFrontierJNI): "<model>_android<version>_bfrt1". rt: real time; 1: the contract
// version (WebSocket host taken from the authentication address).
const ClientSignal = "_bfrt1"

// AppKey is the Pusher application key given to the fixed client (login block, 32k0ahkD)
// and expected on /app/<key>. Public, as at Pusher.
const AppKey = "bfguildraid1"

// EventName is the single event of the channel; the client would add "client- " to it if it
// were missing (PusherInterface::setChannelAndEventName).
const EventName = "client-guildraid"

var enabled atomic.Bool

// SetEnabled sets BF_GUILD_RAID.
func SetEnabled(on bool) { enabled.Store(on) }

// Enabled: is the mode on?
func Enabled() bool { return enabled.Load() }

// ClientReady: does the client of this request have the Pusher fix?
func ClientReady(login packets.LoginInfoReq) bool {
	return strings.HasSuffix(login.DeviceName, ClientSignal)
}

// Active: mode on and fixed client: the Pusher key can be sent, the raid scene can open.
func Active(login packets.LoginInfoReq) bool { return Enabled() && ClientReady(login) }

// ---------------------------------------------------------------------------------------
// Channels

var (
	keyOnce    sync.Once
	channelKey []byte
)

// SetChannelKey sets the key of the channel tokens (at least 32 bytes recommended); without a
// call, a random key per process.
func SetChannelKey(k []byte) {
	keyOnce.Do(func() { channelKey = append([]byte(nil), k...) })
}

// DeriveKey returns a subkey of BF_GUILD_RAID_KEY for one use (channels, signatures).
func DeriveKey(secret, label string) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("bf-guild-raid/" + label))
	return m.Sum(nil)
}

func key() []byte {
	keyOnce.Do(func() {
		channelKey = make([]byte, 32)
		_, _ = rand.Read(channelKey)
	})
	return channelKey
}

// channelToken returns the secret token of a guild channel: only a member who received
// GuildRaidUserInfo knows it.
func channelToken(guildID int32) string {
	m := hmac.New(sha256.New, key())
	m.Write([]byte("guild:" + strconv.Itoa(int(guildID))))
	return hex.EncodeToString(m.Sum(nil))[:20]
}

// ChannelFor returns the presence channel of a guild.
func ChannelFor(guildID int32) string {
	return "presence-gr-" + strconv.Itoa(int(guildID)) + "-" + channelToken(guildID)
}

// ChannelLabel returns a channel as it is logged, without its token ("presence-gr-12-…").
func ChannelLabel(channel string) string {
	if rest, ok := strings.CutPrefix(channel, "presence-gr-"); ok {
		if id, _, ok := strings.Cut(rest, "-"); ok {
			return "presence-gr-" + id + "-…"
		}
	}
	return channel
}

// stateKeyName is the guild_raid_state row that keeps the mode's key when
// BF_GUILD_RAID_KEY is not given.
const stateKeyName = "hub_key"

// LoadOrCreateKey returns the mode's key kept in the database (guild_raid_state), created at
// first startup: channels and signatures do not change from one restart to the next.
func LoadOrCreateKey(ctx context.Context, database db.Database) (string, error) {
	rows, err := database.Exec(ctx, "SELECT value FROM guild_raid_state WHERE name = $1;", stateKeyName)
	if err != nil {
		return "", err
	}
	if !rows.Empty() {
		if v := rows.At(0).String("value"); len(v) >= 16 {
			return v, nil
		}
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	v := hex.EncodeToString(b)
	if _, err := database.Exec(ctx,
		"INSERT OR REPLACE INTO guild_raid_state (name, value) VALUES ($1, $2);", stateKeyName, v); err != nil {
		return "", err
	}
	return v, nil
}

// GuildOfChannel returns the guild of a channel, if it is authentic.
func GuildOfChannel(channel string) (int32, bool) {
	rest, ok := strings.CutPrefix(channel, "presence-gr-")
	if !ok {
		return 0, false
	}
	idPart, token, ok := strings.Cut(rest, "-")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(idPart, 10, 32)
	if err != nil || id <= 0 || strconv.Itoa(int(id)) != idPart {
		return 0, false
	}
	if !hmac.Equal([]byte(token), []byte(channelToken(int32(id)))) {
		return 0, false
	}
	return int32(id), true
}

// ---------------------------------------------------------------------------------------
// The hub

var hub atomic.Pointer[realtime.Hub]

// SetHub registers the real-time hub (nil: none).
func SetHub(h *realtime.Hub) { hub.Store(h) }

// Hub returns the real-time hub, or nil.
func Hub() *realtime.Hub { return hub.Load() }

// NewHub returns the mode's hub, with its subscription check: the channel must be authentic
// and the named player (user_id, from the client) a member of its guild; and with its relay
// rule: only what a game client sends, in the form the other clients read (relay.go).
func NewHub(database db.Database, cfg realtime.Config) *realtime.Hub {
	cfg.AppKey = AppKey
	cfg.ChannelLabel = ChannelLabel
	cfg.Authorize = Authorizer(database)
	cfg.OnClientEvent = AcceptClientEvent
	return realtime.New(cfg)
}

// Authorizer is the hub's subscription rule: authentic channel, named player a member of the
// channel's guild; its presence data: the player's name.
func Authorizer(database db.Database) func(context.Context, realtime.AuthRequest) (map[string]any, bool, error) {
	return func(ctx context.Context, req realtime.AuthRequest) (map[string]any, bool, error) {
		guildID, ok := GuildOfChannel(req.Channel)
		if !ok {
			return nil, false, nil
		}
		rows, err := database.Exec(ctx,
			"SELECT 1 FROM user_guild_members WHERE member_id = $1 AND guild_id = $2 LIMIT 1;",
			req.UserID, guildID)
		if err != nil {
			return nil, false, err
		}
		if rows.Empty() {
			return nil, false, nil
		}
		return map[string]any{"user_name": req.UserName}, true, nil
	}
}
