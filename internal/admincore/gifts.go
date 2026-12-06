package admincore

// A player's gifts: the game's Presents box (user_presents, gme.AddUserPresent).
// The player claims the gift in game (PresentReceipt), which applies the caps and creates
// the unit or the item as everywhere else.

import (
	"context"
	"strconv"
	"unicode"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/push"
)

// GiftKind is a gift type (present_type of PresentReceipt,
// internal/gme/handlers/social). Only those the game can claim are offered: an
// unknown type would stay unclaimed.
type GiftKind struct {
	Name    string // API name ("unit", "gems"…)
	Label   i18n.Msg
	Code    int32 // present_type
	NeedsID bool  // target_id required
	Max     int64 // maximum quantity per gift
}

// GiftKinds lists the gift types, in API order.
var GiftKinds = []GiftKind{
	{"zel", tr.N("zel"), 3, false, 99999999},
	{"item", tr.N("item"), 4, true, 9999},
	{"material", tr.N("material"), 5, true, 9999},
	{"unit", tr.N("unit"), 6, true, 99},
	{"sphere", tr.N("sphere"), 7, true, 9999},
	{"gems", tr.N("gems"), 8, false, 9999},
	{"dungeon_key", tr.N("dungeon key"), 9, true, 99},
	{"karma", tr.N("karma"), 11, false, 99999999},
	{"medal", tr.N("medal"), 12, true, 9999},
	{"summoner_sp", tr.N("Summoner SP"), 17, false, 99999},
	{"summoner_arm", tr.N("Summoner weapon"), 18, true, 1},
	{"summon_ticket", tr.N("summon ticket"), 8000, false, 99},
	{"summon_ticket_v2", tr.N("summon ticket (v2)"), 8001, true, 99},
	{"guild_tokens", tr.N("guild tokens"), 8002, false, 99999},
	{"event_token", tr.N("event token"), 8004, true, 99999},
	{"selector_ticket", tr.N("selector ticket"), 8005, true, 99},
}

// FindGiftKind returns a type by its API name.
func FindGiftKind(name string) (GiftKind, bool) {
	for _, k := range GiftKinds {
		if k.Name == name {
			return k, true
		}
	}
	return GiftKind{}, false
}

// GiftKindName returns the API name of a present_type, "" if it is unknown.
func GiftKindName(code int32) string {
	for _, k := range GiftKinds {
		if k.Code == code {
			return k.Name
		}
	}
	return ""
}

// DefaultGiftText is the text shown in the Presents box.
const DefaultGiftText = "Gift from the server administrator"

// GiftRequest is a gift to send.
type GiftRequest struct {
	Type        string // a name from GiftKinds
	ID          string // target_id, depending on the type
	Count       *int64 // nil: 1
	Description string // gift text, 200 characters; empty: DefaultGiftText
	ExtraSkill  int32  // passive skill of a unit gift (unit_extra_skill), 0 if none
}

// ValidGiftID accepts a numeric id, or (medals) a simple word.
func ValidGiftID(k GiftKind, id string) bool {
	if id == "" || len(id) > 32 {
		return false
	}
	for _, c := range id {
		numeric := c >= '0' && c <= '9'
		word := unicode.IsLetter(c) || c == '_' || c == '-'
		if k.Code == 12 {
			if !numeric && !(word && c < 0x80) {
				return false
			}
		} else if !numeric {
			return false
		}
	}
	return true
}

// CheckGiftTarget checks, when the data is loaded, that the unit or item exists. An
// unknown id would go into the box and then stay UNCLAIMED.
func CheckGiftTarget(k GiftKind, id string) error {
	switch k.Code {
	case 6:
		u, err := strconv.ParseUint(id, 10, 32)
		if err != nil {
			return invalid("bad_id", tr.N("invalid unit id"))
		}
		if arch := archive.UnitArchiverInstance(); arch != nil && len(arch.All()) > 0 && !arch.Contains(uint32(u)) {
			return invalid("unknown_unit", tr.M("unit %s missing from the archive", id))
		}
		// Fix E24 (docs/intended-deviations.md): a unit the client does not know makes it
		// crash when opening the unit list. Rejected as long as its bundle
		// (server/client_units.json, extension X9) is not in service.
		if forge.ClientLacksUnit(uint32(u)) {
			return invalid("unknown_unit", tr.M("unit %s unknown to the client: giving it would crash their game; import its bundle first (server/client_units.json)", id))
		}
	case 4, 5, 7:
		n, err := strconv.ParseInt(id, 10, 32)
		if err != nil {
			return invalid("bad_id", tr.N("invalid item id"))
		}
		// Fix E41 (docs/intended-deviations.md): an item the client does not know makes it
		// crash when opening the Presents box. Rejected as long as its row is not
		// published to the client (server/client_units.json, extension X9, or the workshop).
		if err := CheckItemKnownToClient(n); err != nil {
			return err
		}
		c := cache.Instance()
		if c == nil || len(c.ItemMst()) == 0 {
			return nil
		}
		for _, it := range c.ItemMst() {
			if int64(it.ID) == n {
				return nil
			}
		}
		return invalid("unknown_item", tr.M("item %s missing from ItemMst", id))
	}
	return nil
}

// CheckItemKnownToClient (fix E41, docs/intended-deviations.md) rejects with "unknown_item"
// an item the client does not know (neither in its item table, nor published by
// server/client_units.json or by the workshop): giving it would crash their game when
// opening the Presents box. nil when the client table cannot be read. The admin modules
// that name a giftable item call it too.
func CheckItemKnownToClient(id int64) error {
	if id > 0 && id <= 1<<32-1 && forge.ClientLacksItem(uint32(id)) {
		return invalid("unknown_item", ItemUnknownToClientText(id))
	}
	return nil
}

// ItemUnknownToClientText returns the rejection of fix E41.
func ItemUnknownToClientText(id int64) i18n.Msg {
	return tr.M("item %d unknown to the client: giving it would crash their game when opening the Presents box; publish its row to the client first (workshop, or server/client_units.json)", id)
}

// Gift is a gift in a player's box.
type Gift struct {
	PresentID   int64
	PresentType int64
	Type        string // API name, "" for an unknown type
	ID          string // target_id
	Count       int64
	Description string
	PresentDate int64
	ReceiptDate int64
	Claimed     bool
}

// SentGift is a sent gift.
type SentGift struct {
	PresentID   int64
	Kind        GiftKind
	ID          string
	Count       int64
	Description string
	ExtraSkill  int32
}

// checkGift returns the validated request (type, quantity, target, text).
func checkGift(req GiftRequest) (SentGift, error) {
	kind, ok := FindGiftKind(req.Type)
	if !ok {
		names := ""
		for i, k := range GiftKinds {
			if i > 0 {
				names += " "
			}
			names += k.Name
		}
		return SentGift{}, invalid("bad_type", tr.M("unknown gift type %s; types: [%s]", strconv.Quote(req.Type), names))
	}
	count := int64(1)
	if req.Count != nil {
		count = *req.Count
	}
	if count < 1 || count > kind.Max {
		return SentGift{}, invalid("out_of_bounds", tr.M("count: between 1 and %d for %s", kind.Max, kind.Name))
	}
	switch {
	case kind.NeedsID && !ValidGiftID(kind, req.ID):
		return SentGift{}, invalid("bad_id", tr.M("\"id\" required and valid for the type %s", kind.Name))
	case !kind.NeedsID && req.ID != "":
		return SentGift{}, invalid("bad_id", tr.M("the type %s has no \"id\"", kind.Name))
	}
	if kind.NeedsID {
		if err := CheckGiftTarget(kind, req.ID); err != nil {
			return SentGift{}, err
		}
	}
	if req.ExtraSkill < 0 || (req.ExtraSkill != 0 && kind.Code != 6) {
		return SentGift{}, invalid("bad_extra_skill", tr.N("extra_skill: positive, and only for units"))
	}
	text := truncate(req.Description, 200)
	if text == "" {
		text = DefaultGiftText
	}
	return SentGift{Kind: kind, ID: req.ID, Count: count, Description: text, ExtraSkill: req.ExtraSkill}, nil
}

// CheckGift is checkGift for the other packages (shop, internal/shop, batch B1): the
// validated request (type from GiftKinds, quantity within its bounds, target known to the
// archive and the client, or to item_mst, text), or the rejection (*Error).
func CheckGift(req GiftRequest) (SentGift, error) { return checkGift(req) }

// SendGift puts a gift in the player's box, in a transaction, audited (action
// players.gift.send).
func (s *Service) SendGift(ctx context.Context, actor Actor, id string, req GiftRequest) (SentGift, error) {
	c := &change{actor: actor, action: "players.gift.send", kind: "player", target: id,
		after: map[string]any{"type": req.Type, "id": req.ID, "description": truncate(req.Description, 200)}}
	gift, err := checkGift(req)
	if err != nil {
		c.summary = tr.N("gift rejected")
		s.refused(ctx, c, err)
		return SentGift{}, err
	}
	c.summary = tr.M("gift: %s ×%d", gift.Kind.Label, gift.Count)
	if gift.ID != "" {
		c.summary = tr.M("gift: %s ×%d (%s)", gift.Kind.Label, gift.Count, gift.ID)
	}
	c.after = map[string]any{"type": gift.Kind.Name, "present_type": gift.Kind.Code, "id": gift.ID,
		"quantity": gift.Count, "description": gift.Description, "extra_skill": gift.ExtraSkill}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		rows, err := tx.Exec(ctx, "SELECT gumi_user_id FROM user_info WHERE id = $1;", id)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return ErrNoPlayer
		}
		identity := gme.UserIdentity{GumiUserID: rows.At(0).String("gumi_user_id"), UserID: id}
		if err := gme.AddUserPresent(ctx, tx, identity, gift.Kind.Code, gift.ID, int32(gift.Count), 0, gift.Description, gift.ExtraSkill); err != nil {
			return err
		}
		last, err := tx.Exec(ctx, "SELECT MAX(present_id) AS id FROM user_presents WHERE user_id = $1;", id)
		if err != nil {
			return err
		}
		gift.PresentID = last.At(0).Int64("id")
		c.after.(map[string]any)["present_id"] = gift.PresentID
		return nil
	})
	if err != nil {
		return SentGift{}, err
	}
	// Go extension (push notifications, BF_PUSH): the player is notified, after the commit.
	push.NotifyGift(id, gift.Description)
	return gift, nil
}

// ListGifts returns a player's gifts, most recent first (claimed or not), limit
// at most; ErrNoPlayer if the player does not exist.
func (s *Service) ListGifts(ctx context.Context, id string, limit int) (out []Gift, err error) {
	defer db.Recover(&err)
	if _, err := s.PlayerName(ctx, id); err != nil {
		return nil, err
	}
	rows, err := s.db.Exec(ctx,
		"SELECT present_id, present_type, target_id, target_cnt, description, present_date,"+
			" receipt_date, is_receipt FROM user_presents WHERE user_id = $1"+
			" ORDER BY present_id DESC LIMIT $2;", id, limit)
	if err != nil {
		return nil, err
	}
	out = []Gift{}
	for _, row := range rows.Rows() {
		out = append(out, Gift{
			PresentID:   row.Int64("present_id"),
			PresentType: row.Int64("present_type"),
			Type:        GiftKindName(int32(row.Int64("present_type"))),
			ID:          row.String("target_id"),
			Count:       row.Int64("target_cnt"),
			Description: row.String("description"),
			PresentDate: row.Int64("present_date"),
			ReceiptDate: row.Int64("receipt_date"),
			Claimed:     row.Int64("is_receipt") != 0,
		})
	}
	return out, nil
}

// Rejections of a gift removal.
var (
	ErrNoPresent      = &Error{StatusNotFound, "present_not_found", tr.N("gift unknown for this player")}
	ErrAlreadyClaimed = &Error{StatusConflict, "already_claimed", tr.N("gift already claimed: it can no longer be removed")}
)

// DeleteGift removes an UNCLAIMED gift (an input mistake), audited (action
// players.gift.withdraw). A gift already claimed cannot be removed: its content is paid.
func (s *Service) DeleteGift(ctx context.Context, actor Actor, id string, presentID int64) error {
	c := &change{actor: actor, action: "players.gift.withdraw", kind: "player", target: id,
		summary: tr.M("removal of gift %d", presentID), before: map[string]any{"present_id": presentID}}
	return s.write(ctx, c, func(tx *db.Tx) error {
		rows, err := tx.Exec(ctx,
			"SELECT is_receipt, present_type, target_id, target_cnt, description FROM user_presents"+
				" WHERE present_id = $1 AND user_id = $2;", presentID, id)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return ErrNoPresent
		}
		row := rows.At(0)
		if row.Int64("is_receipt") != 0 {
			return ErrAlreadyClaimed
		}
		c.before = map[string]any{"present_id": presentID, "present_type": row.Int64("present_type"),
			"id": row.String("target_id"), "quantity": row.Int64("target_cnt"), "description": row.String("description")}
		_, err = tx.Exec(ctx, "DELETE FROM user_presents WHERE present_id = $1 AND user_id = $2 AND is_receipt = 0;", presentID, id)
		return err
	})
}
