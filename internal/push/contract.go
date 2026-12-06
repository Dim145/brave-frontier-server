package push

// Versions of the contract with the patched client (docs/push-notifications.md § 3.2, 3.4).
//
// The client says which contract it speaks in the prefix of its registration string:
//   - "up1|…" (contract 1, the clients built before 2026-12-06): payload {"v":1,…}, with the
//     French category and tag words of that contract (contract1Categories, contract1Tag), byte
//     for byte what those clients have always received;
//   - "up2|…" (contract 2): payload {"v":2,…}, with the Go names (English) of the categories and
//     of the tags.
//
// The endpoint row remembers the contract it registered with (push_endpoints.contract, 1 by
// default: the rows written before the column existed are contract 1). Contract 1 is kept for
// good: there is no end date, a phone with an old patched client keeps working.

import (
	"strconv"
	"strings"
)

// The contracts.
const (
	Contract1 = 1
	Contract2 = 2
	// LatestContract is the newest contract the server speaks (announced by /bf/push/config).
	LatestContract = Contract2
)

// contract1Categories is the only table of the contract 1 category words: what an "up1"
// endpoint receives in "c", and the words accepted as input (ParseCategory: admin forms and
// MCP calls written before the English names).
var contract1Categories = map[Category]string{
	Raid:   "raid",
	Event:  "evenement",
	Gift:   "cadeau",
	Friend: "ami",
	Server: "serveur",
}

// contract1Tags: the contract 1 word of each fixed tag; contract1TagPrefixes: of each tag that
// ends with a number ("week-12" -> "semaine-12"). A tag missing from both ("admin",
// "raid-<room>") is the same in both contracts.
var (
	contract1Tags = map[string]string{
		TagGift:           "cadeau",
		TagFriendRequest:  "ami-demande",
		TagFriendAccepted: "ami-accepte",
		TagRaidRound:      "raid-manche",
		TagRaidRewards:    "raid-recompenses",
		TagServer:         "serveur",
	}
	contract1TagPrefixes = [][2]string{
		{TagCampaignPrefix, "campagne-"},
		{TagWeekPrefix, "semaine-"},
	}
)

// The tags ("g": a notification with the same tag replaces the previous one on the phone).
const (
	TagGift           = "gift"
	TagCampaignPrefix = "campaign-" // + campaign id
	TagFriendRequest  = "friend-request"
	TagFriendAccepted = "friend-accepted"
	TagRaidPrefix     = "raid-" // + room id
	TagRaidRound      = "raid-round"
	TagRaidRewards    = "raid-rewards"
	TagWeekPrefix     = "week-" // + game week
	TagServer         = "server"
	TagAdmin          = "admin"
)

// Canonical returns the category of a contract 1 word (cadeau: gift…), c itself otherwise.
func (c Category) Canonical() Category {
	for k, w := range contract1Categories {
		if string(c) == w {
			return k
		}
	}
	return c
}

// ParseCategory returns the category named s, by its name or by its contract 1 word; false if
// none.
func ParseCategory(s string) (Category, bool) {
	c := Category(strings.TrimSpace(s)).Canonical()
	return c, c.Bit() != 0
}

// wireCategory returns the "c" of a payload for an endpoint of contract contract.
func wireCategory(contract int, c Category) string {
	c = c.Canonical()
	if contract == Contract1 {
		if w, ok := contract1Categories[c]; ok {
			return w
		}
	}
	return string(c)
}

// wireTag returns the "g" of a payload for an endpoint of contract contract.
func wireTag(contract int, tag string) string {
	if contract != Contract1 {
		return tag
	}
	if w, ok := contract1Tags[tag]; ok {
		return w
	}
	for _, p := range contract1TagPrefixes {
		if rest, ok := strings.CutPrefix(tag, p[0]); ok {
			if _, err := strconv.ParseInt(rest, 10, 64); err == nil {
				return p[1] + rest
			}
		}
	}
	return tag
}

// contractOf returns the contract of a registration prefix ("up1", "up2"); 0 if unknown.
func contractOf(prefix string) int {
	switch prefix {
	case "up1":
		return Contract1
	case "up2":
		return Contract2
	}
	return 0
}
