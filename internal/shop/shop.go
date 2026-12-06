// Package shop is the shop managed by the admin (extension X15, batch B1,
// docs/web/shop.md): the offer model and its validation, availability for a player,
// purchase, replay, refund and statistics.
//
// The package serves no page and answers no game request: the player's page (batch B3), the
// admin (batch B2) and the native bundles (batch B4) call it. Without an active offer,
// nothing changes in the game's responses.
//
// Common rules:
//   - the tables are those of the extension migration 14112026_Shop (internal/db);
//   - purchase and refund fit in ONE transaction, game write lock first
//     (gme.NewTransaction, gme.KTakeWriteLock): cost debited, content delivered, record
//     and audit succeed or fail together;
//   - the SQL guards (stock, per-player limit, balances, units) prevent selling beyond
//     what exists, even with two devices; the single connection serializes the
//     transactions;
//   - everything bought goes to the Presents box (gme.AddUserPresent), with the gift
//     types and bounds of the admin (admincore.GiftKinds, admincore.CheckGift); only
//     expansions apply directly, within the ShopUse caps;
//   - admin writes and purchases are in the audit log (internal/audit); an admin
//     rejection is there too, outside the transaction.
//
// Two families of errors: *Refusal for a rejection shown to the player (stable code, text
// in English and French), and for an admin rejection an *i18n.Error (its text in the reader's
// language) around an *admincore.Error (status, stable code). Any other error comes from the
// database.
package shop

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"strings"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
)

// Offer states (shop_offers.state). Only an active offer, within one of its periods,
// sells.
const (
	StateDraft    = "draft"    // draft: nothing is on sale
	StateActive   = "active"   // active
	StatePaused   = "paused"   // paused: no longer on sale, can be reactivated
	StateArchived = "archived" // archived: final (duplicate it to sell it again)
)

// Sales channels (shop_offers.channels).
const (
	ChannelPage   = "page"        // the player's page (batch B3)
	ChannelNative = "native"      // the Shop menu bundles (batch B4)
	ChannelBoth   = "page+native" // both
)

// Renewals of the per-player limit (shop_offers.limit_reset), in Paris time.
const (
	ResetNever  = "never"  // the limit applies forever
	ResetPeriod = "period" // at each period (default); "always": never
	ResetDaily  = "daily"  // every day at 00:00
	ResetWeekly = "weekly" // every Monday at 00:00
)

// Category states (shop_categories.state). Only an active category shows its offers; an
// offer without a category (0) is shown too.
const (
	CategoryDraft    = "draft"
	CategoryActive   = "active"
	CategoryArchived = "archived"
)

// Purchase states (shop_purchases.state).
const (
	PurchaseDone     = "done"
	PurchaseRefunded = "refunded"
)

// Unlimited means no limit (OfferView.PlayerLeft, StockLeft, Left).
const Unlimited int64 = -1

// Options is what the service reads from the server.
type Options struct {
	DB *db.DB
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
	Log *slog.Logger
}

// Service is the shop on a database.
type Service struct {
	db  *db.DB
	now func() time.Time
	log *slog.Logger
}

// New prepares the service.
func New(o Options) *Service {
	s := &Service{db: o.DB, now: o.Now, log: o.Log}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	return s
}

// DB returns the service's database.
func (s *Service) DB() *db.DB { return s.db }

// Now returns the service's time.
func (s *Service) Now() time.Time { return s.now() }

func (s *Service) unixNow() int64 { return s.now().Unix() }

// ---- Replay tokens ----------------------------------------------------------------------

// MaxRequestKey is the maximum length of a replay token.
const MaxRequestKey = 128

// NewRequestKey returns a fresh replay token (128 bits, hexadecimal), for a confirmation
// page. It is NOT the page token (authentication): it only serves to make the purchase
// idempotent.
func NewRequestKey() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// NativeRequestKey returns the replay token of a native purchase, from the client's
// RequestTag (the same on resend, a fresh one for each new request).
func NativeRequestKey(requestTag string) string { return "native:" + requestTag }

// ValidRequestKey reports whether k is 1 to MaxRequestKey printable characters (ASCII, no
// space).
func ValidRequestKey(k string) bool {
	if k == "" || len(k) > MaxRequestKey {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] <= ' ' || k[i] >= 0x7f {
			return false
		}
	}
	return true
}

// ---- Admin rejections -------------------------------------------------------------------

// Admin rejections (adminErr: an *i18n.Error around the *admincore.Error of the status and
// the code; compare them with errors.Is).
var (
	ErrNoOffer        = adminErr(admincore.StatusNotFound, "offer_not_found", tr.N("unknown offer"))
	ErrNoCategory     = adminErr(admincore.StatusNotFound, "category_not_found", tr.N("unknown category"))
	ErrNoPurchase     = adminErr(admincore.StatusNotFound, "purchase_not_found", tr.N("unknown purchase"))
	ErrOfferState     = conflict("offer_state", tr.N("the state of the offer does not allow this action"))
	ErrStaleVersion   = conflict("stale_version", tr.N("the offer has been changed in the meantime: reload it"))
	ErrRefunded       = conflict("already_refunded", tr.N("purchase already refunded"))
	ErrClaimed        = conflict("already_claimed", tr.N("a gift of this purchase has already been claimed: it can no longer be refunded"))
	ErrApplied        = conflict("expansion_applied", tr.N("the purchase expanded a capacity, applied directly: it cannot be refunded"))
	ErrStockBelowSold = conflict("stock_below_sold", tr.N("the stock cannot go below the number of sales"))
)

// ---- Audited writes ---------------------------------------------------------------------

// change is an audited admin write.
type change struct {
	actor   admincore.Actor
	action  string // shop.offer.create…
	kind    string // offre, categorie, joueur
	target  string
	summary i18n.Msg
	before  any
	after   any
}

func (c *change) entry(result, why string) audit.Entry {
	return audit.Entry{ActorKind: c.actor.Kind, ActorID: c.actor.ID, ActorName: c.actor.Name, IP: c.actor.IP,
		Action: c.action, TargetKind: c.kind, TargetID: c.target, Result: result, Summary: encodeSummary(c.summary),
		Before: c.before, After: c.after, Error: why}
}

// gameTx runs fn in a transaction opened by gme.NewTransaction (game write lock taken
// first); committed if fn succeeds, rolled back otherwise (error or panic of a getter).
func (s *Service) gameTx(ctx context.Context, fn func(tx *db.Tx) error) (err error) {
	defer db.Recover(&err)
	tx, err := gme.NewTransaction(ctx, s.db)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// write runs fn in a game transaction, then c's audit row in the same transaction; a
// rejection or an error is audited outside the transaction.
func (s *Service) write(ctx context.Context, c *change, fn func(tx *db.Tx) error) error {
	err := s.gameTx(ctx, func(tx *db.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		_, err := audit.Write(ctx, tx, c.entry(audit.ResultOK, ""))
		return err
	})
	if err != nil {
		s.refused(ctx, c, err)
	}
	return err
}

// refused writes the audit row of a rejection or an error, outside the transaction.
func (s *Service) refused(ctx context.Context, c *change, err error) {
	result, why := audit.ResultError, i18n.Encode(tr.N("internal error (see the server log)"))
	if e := admincore.AsError(err); e != nil {
		result, why = audit.ResultRefused, storedError(err)
	} else if r := AsRefusal(err); r != nil {
		result, why = audit.ResultRefused, encodeSummary(r.Detail)
	} else {
		s.log.Error("shop: write failed", "action", c.action, "target", c.target, "error", err)
	}
	_, _ = audit.Write(context.WithoutCancel(ctx), s.db, c.entry(result, why))
}

// ---- Helpers ----------------------------------------------------------------------------------

// encodeSummary returns a text for an audit column (i18n.Encode), "" for none.
func encodeSummary(m i18n.Msg) string {
	if m.IsZero() {
		return ""
	}
	return i18n.Encode(m)
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// joinIDs returns "1,2,3".
func joinIDs(ids []int64) string {
	var b strings.Builder
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(itoa(id))
	}
	return b.String()
}

// splitIDs is the inverse of joinIDs; unreadable pieces are skipped.
func splitIDs(s string) []int64 {
	var out []int64
	for _, part := range strings.Split(s, ",") {
		if n, ok := atoi(strings.TrimSpace(part)); ok {
			out = append(out, n)
		}
	}
	return out
}
