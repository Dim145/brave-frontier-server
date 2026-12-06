package events

// Port of gme/common/EventTokens.hpp: event tokens, currencies specific to each event.
// Token 8 ("Rift Token") is the Frontier Gate's, paid as a present of type 8004; the
// others belong to seasonal events. On the wire: EventTokenInfo under l234vdKs, a FULL
// REPLACEMENT.

import (
	"context"
	"slices"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

var tokenDungeonsMemo cacheMemo[map[int32]string]

// TokenDungeons is detail::tokenDungeons(), token -> the dungeons that pay it, as a ","
// list (0Dk4fc81). This field is what makes a token VISIBLE.
//
// Derived, not hand-written: F_FROGATE_REWARD_MST says which gate pays which token
// (present 8004, target_id = the token), FrontierGateMst which dungeon holds the gate.
// Built once (both tables are startup caches).
func TokenDungeons() map[int32]string {
	return tokenDungeonsMemo.get(func(c *cache.ServerCache) map[int32]string {
		byToken := map[int32]*util.SortedSet[int32]{}
		gateDungeon := map[int32]int32{}
		for _, gate := range c.FrontierGateMst() {
			gateDungeon[int32(gate.ID)] = int32(gate.DungeonID)
		}
		for _, reward := range c.FrontierGateRewardMst() {
			if reward.PresentType != 8004 {
				continue
			}
			dungeon, ok := gateDungeon[int32(reward.FrogateID)]
			if !ok || dungeon == 0 {
				continue
			}
			token, ok := stoi(reward.TargetID)
			if !ok {
				continue
			}
			set := byToken[token]
			if set == nil {
				set = &util.SortedSet[int32]{}
				byToken[token] = set
			}
			set.Insert(dungeon)
		}
		joined := map[int32]string{}
		for token, dungeons := range byToken {
			var list strings.Builder
			for _, dungeon := range dungeons.Values() {
				if list.Len() > 0 {
					list.WriteByte(',')
				}
				list.WriteString(itoa(dungeon))
			}
			joined[token] = list.String()
		}
		return joined
	})
}

// LoadEventTokens is loadEventTokens(database, identity), the player's token balances
// as l234vdKs rows, one per token of which they have a trace (zeros included).
//
// A token that has a Bazaar gets a zero row so the Bazaar opens before the first token
// is earned, but a featured event's token only during its week. Rows follow the order
// of the ids AS TEXT (std::map<std::string>): "13" before "8".
func LoadEventTokens(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.EventTokenInfo, error) {
	rows, err := database.Exec(ctx,
		"SELECT token_id, count FROM user_event_tokens WHERE user_id = $1 ORDER BY token_id;",
		identity.UserID)
	if err != nil {
		return nil, err
	}

	names := map[string]string{}
	for _, token := range theCache().EventTokenMst() {
		names[itoa(int32(token.TokenID))] = token.Name
	}

	var balances util.SortedMap[string, int32]
	for _, row := range rows.Rows() {
		balances.Set(row.String("token_id"), row.Int32("count"))
	}
	now := gme.UnixNow()
	catalog := EventExchangeCatalog()
	for _, offer := range catalog {
		if !IsRotatingToken(offer.TokenID) || FeaturedSecondsLeft(offer.TokenID, now) > 0 {
			balances.Emplace(itoa(offer.TokenID), 0)
		}
	}
	tokens := []packets.EventTokenInfo{}
	for tokenID, balance := range balances.All() {
		id, ok := stoi(tokenID)
		if !ok {
			continue
		}
		var info packets.EventTokenInfo
		info.TokenID = packets.I32Str(id)
		info.Name = names[tokenID]
		info.Amount = packets.I32Str(max(balance, 0))
		// EventTokenInfo::getTimeleft keeps -1; 0 is "expired" and
		// EventTokenTopScene::setLayout skips this token.
		info.Timeleft = -1
		if dungeons, ok := TokenDungeons()[id]; ok {
			info.DungeonIds = dungeons
		}
		// A featured event's token counts down to the end of its week and names its
		// dungeons; in other weeks it is 0 (hidden from the Bazaar, paid nowhere).
		// The balance is sent anyway.
		if IsRotatingToken(id) {
			info.Timeleft = packets.I64Str(FeaturedSecondsLeft(id, now))
			if info.Timeleft > 0 {
				info.DungeonIds = RotationTokenDungeons(id)
			} else {
				info.DungeonIds = ""
			}
		}
		for _, offer := range catalog {
			if offer.TokenID == id && offer.RewardType == 6 {
				if info.UnitIds != "" {
					info.UnitIds += ","
				}
				info.UnitIds += itoa(offer.TargetID)
			}
		}
		tokens = append(tokens, info)
	}
	return tokens, nil
}

// GrantEventToken is grantEventToken(database, identity, tokenId, count): adds tokens
// of one type (present 8004, Frontier Gate payouts…), at least 1.
func GrantEventToken(ctx context.Context, database db.Database, identity gme.UserIdentity, tokenID string, count int32) error {
	_, err := database.Exec(ctx,
		"INSERT INTO user_event_tokens (user_id, token_id, count) VALUES ($1, $2, $3)"+
			" ON CONFLICT(user_id, token_id) DO UPDATE SET count = count + $3;",
		identity.UserID, tokenID, max(count, 1))
	return err
}

// IsKnownEventToken is isKnownEventToken(tokenId), a token the client can name
// (event_token_mst). Used to reject an unknown token rather than credit one that would
// show as an empty slot.
func IsKnownEventToken(tokenID string) bool {
	id, ok := stoi(tokenID)
	if !ok {
		return false
	}
	return slices.ContainsFunc(theCache().EventTokenMst(), func(token packets.EventTokenInfo) bool {
		return int32(token.TokenID) == id
	})
}
