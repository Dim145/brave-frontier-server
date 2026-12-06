package catalog

// Names of the entities of events and of the login calendar (batch W8,
// docs/web/events.md): tokens, prizes of a Bazaar offer, prizes of a login day.

import (
	"fmt"
	"sort"
	"strconv"

	"bfserver/internal/i18n"
)

// Token is an event token (event_token_mst).
type Token struct {
	ID   int32
	Name string
}

// Tokens returns the tokens the game knows, by id.
func (s *Snapshot) Tokens() []Token {
	out := make([]Token, 0, len(s.tokens))
	for id := range s.tokens {
		out = append(out, Token{ID: id, Name: s.TokenName(id)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Thumb returns the token's icon, relative to content/ (TokenThumb); the caller checks that
// the file exists (Store.Has).
func (t Token) Thumb() string { return TokenThumb(t.ID) }

// TokenThumb returns the icon of an event token. event_token_mst has no image column: the
// client derives it from the id, on four digits, like its name (EVENT_TOKEN_%04d_NAME):
// mytown_top/event_token_<id>_item_icon.png (98 × 98; _icon and _small_icon are smaller).
// The "Rift Memorial" tokens (8054 and following) have no file in the content.
func TokenThumb(id int32) string { return fmt.Sprintf("mytown_top/event_token_%04d_item_icon.png", id) }

// KnownToken reports whether the token is in event_token_mst.
func (s *Snapshot) KnownToken(id int32) bool {
	_, ok := s.tokens[id]
	return ok
}

// RewardTypes is the prize types of a Bazaar offer (reward_type).
var RewardTypes = []struct {
	Type  int32
	Label i18n.Msg
}{{4, tr.N("item")}, {5, tr.N("material")}, {6, tr.N("unit")}, {7, tr.N("sphere")}}

// RewardTypeLabel returns "item", "material", "unit", "sphere"; a zero Msg for another type.
func RewardTypeLabel(t int32) i18n.Msg {
	for _, r := range RewardTypes {
		if r.Type == t {
			return r.Label
		}
	}
	return i18n.Msg{}
}

// Target is the target of a prize, named.
type Target struct {
	Name  i18n.Msg // the game's name, "#<id>" when the game has none
	Thumb string   // thumbnail relative to content/ ("": none)
	// Known: the target can be paid: a unit of the unit archive (type 6), an item of item_mst
	// (types 4, 5 and 7).
	Known bool
}

// OfferTarget returns the target of a Bazaar offer according to its prize type.
func (s *Snapshot) OfferTarget(rewardType, id int32) Target {
	if rewardType == 6 {
		u, ok := s.Unit(id)
		if !ok {
			return Target{Name: plain("#" + strconv.Itoa(int(id)))}
		}
		return Target{Name: plain(u.Name), Thumb: u.Thumb(), Known: u.InArchive}
	}
	it, ok := s.Item(id)
	if !ok {
		return Target{Name: plain("#" + strconv.Itoa(int(id)))}
	}
	return Target{Name: plain(it.Name), Thumb: it.Thumb(), Known: !RewardTypeLabel(rewardType).IsZero()}
}

// LoginKinds is the prize kinds of the login calendar, in the loader's order; NeedsID: the
// prize designates a unit, an item, a selector or a token.
var LoginKinds = []struct {
	Kind    string
	Label   i18n.Msg
	NeedsID bool
}{{"gem", tr.N("Gems"), false}, {"zel", tr.N("Zel"), false}, {"karma", tr.N("Karma"), false}, {"honor", tr.N("Honor"), false},
	{"unit", tr.N("Unit"), true}, {"item", tr.N("Item"), true}, {"ticket", tr.N("Summon ticket"), false},
	{"selector", tr.N("Selector ticket"), true}, {"token", tr.N("Event token"), true}}

// LoginKindLabel returns the kind; a zero Msg if the loader does not know it.
func LoginKindLabel(kind string) i18n.Msg {
	for _, k := range LoginKinds {
		if k.Kind == kind {
			return k.Label
		}
	}
	return i18n.Msg{}
}

// LoginPrizeTarget returns the target of a login prize (unit of unit_mst, item of item_mst,
// token of event_token_mst); Known is true for a kind without a target. Selectors are not
// in the catalog: the server checks them at validation.
func (s *Snapshot) LoginPrizeTarget(kind string, id int32) Target {
	switch kind {
	case "unit":
		u, ok := s.Unit(id)
		if !ok {
			return Target{Name: plain("#" + strconv.Itoa(int(id)))}
		}
		return Target{Name: plain(u.Name), Thumb: u.Thumb(), Known: true}
	case "item":
		it, ok := s.Item(id)
		if !ok {
			return Target{Name: plain("#" + strconv.Itoa(int(id)))}
		}
		return Target{Name: plain(it.Name), Thumb: it.Thumb(), Known: true}
	case "token":
		return Target{Name: plain(s.TokenName(id)), Known: s.KnownToken(id)}
	case "selector":
		return Target{Name: tr.M("selector %d", int(id)), Known: true}
	}
	return Target{Known: !LoginKindLabel(kind).IsZero()}
}
