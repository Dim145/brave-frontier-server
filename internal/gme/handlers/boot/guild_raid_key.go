package boot

// Go extension (guild raids, docs/guild-raids.md): the Pusher application key in the login
// block of the Initialize and UserInfo responses.

import (
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/packets"
)

// applyGuildRaidKey: 32k0ahkD (Unk6), empty in the C++, carries the Pusher key of the hub
// when the mode is on (BF_GUILD_RAID) and the request comes from a patched client
// (guildraid.ClientSignal). PusherInterface::initializeCommon passes it to
// BraveFrontierPusher.initialize on entering the raids. A client without the patch never
// receives it: it would join the real Pusher service.
func applyGuildRaidKey(login packets.LoginInfoReq, info *packets.LoginInfoResp) {
	if guildraid.Active(login) {
		info.Unk6 = guildraid.AppKey
	}
}
