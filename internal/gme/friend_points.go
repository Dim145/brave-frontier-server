package gme

// Port of gme/common/FriendPoints.hpp: Honor (Friend Points), earned by borrowing a
// helper, spent by the Honor summon.

import "bfserver/internal/packets"

// KHonorPerFriendHelper is kHonorPerFriendHelper, the Honor for a friend helper
// (policy chosen by the server).
const KHonorPerFriendHelper int32 = 50

// KHonorPerNormalHelper is kHonorPerNormalHelper, for a helper who is not a friend.
const KHonorPerNormalHelper int32 = 10

// FriendPointInfo is friendPointInfo(), the 6e4b7sQt singleton (what a helper is worth),
// a one-element array to send whole.
func FriendPointInfo() []packets.FriendPointInfo {
	return []packets.FriendPointInfo{{
		FriendPointNum: itoa(KHonorPerFriendHelper),
		NormalPointNum: itoa(KHonorPerNormalHelper),
	}}
}

// BorrowedHelper is borrowedHelper(reinforceUserId): did MissionStart borrow a
// helper ("" and "0": solo run).
func BorrowedHelper(reinforceUserID string) bool {
	return reinforceUserID != "" && reinforceUserID != "0"
}

// KSyntheticHelperUserID is kSyntheticHelperUserId, the synthetic Summoner
// "DecompFriend", now the sender of the daily gift.
const KSyntheticHelperUserID = "n9ZMPC0t"

// HonorForMission is honorForMission(reinforceUserId, helperIsFriend), the Honor of a
// finished mission; the caller asks IsFriend for the friend.
func HonorForMission(reinforceUserID string, helperIsFriend bool) int32 {
	if !BorrowedHelper(reinforceUserID) {
		return 0
	}
	if helperIsFriend {
		return KHonorPerFriendHelper
	}
	return KHonorPerNormalHelper
}
