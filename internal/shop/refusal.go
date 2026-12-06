package shop

// The rejections shown to the player (docs/web/shop.md § 5, "Messages to the player"),
// in English and in French. The code is stable: the page (batch B3) and the native channel
// (batch B4) can also choose their own text from it.

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/gme"
	"bfserver/internal/i18n"
)

// Rejection codes.
const (
	RefuseBadRequest    = "bad_request"      // malformed replay token, quantity, channel or units
	RefusePlayer        = "player_not_found" // unknown player
	RefuseNoOffer       = "offer_not_found"  // unknown offer
	RefuseClosed        = "offer_closed"     // offer not (or no longer) on sale: state, category
	RefuseOutOfPeriod   = "out_of_period"    // outside its periods
	RefuseChanged       = "offer_changed"    // the version has changed since preparation
	RefuseChannel       = "wrong_channel"    // not sold on this channel
	RefuseLevel         = "level_too_low"    // minimum level (N)
	RefuseSandbox       = "sandbox"          // Sandbox mode excluded
	RefuseQuantity      = "bad_quantity"     // quantity outside 1…max per purchase (N)
	RefuseSoldOut       = "sold_out"         // global stock sold out
	RefuseLimit         = "limit_reached"    // per-player limit reached (RenewsAt)
	RefuseNotEnough     = "not_enough"       // not enough What (gems, zel, karma, item, guild_tokens, event_token)
	RefuseUnitChoice    = "unit_choice"      // chosen units: wrong number or wrong species (N: expected number)
	RefuseUnitProtected = "unit_protected"   // chosen unit protected (squad, favorite, bond) or missing
	RefuseTooManyGems   = "too_many_gems"    // more than 9,999 gems, pending gifts included
	RefuseExpansionCap  = "expansion_cap"    // expansion beyond the cap (What: unit_box, item_box, friend)
	RefuseInvalidOffer  = "invalid_offer"    // the offer no longer passes validation (unit unknown to the client…)
)

// Refusal is a rejected purchase, with nothing debited.
type Refusal struct {
	Code     string
	What     string   // not_enough: the missing cost; expansion_cap: the expansion
	N        int64    // level_too_low: the level; bad_quantity: the maximum quantity; unit_choice: the expected number
	RenewsAt int64    // limit_reached: start of the next window (0: never)
	Detail   i18n.Msg // for the logs (English) and the admin
}

func (r *Refusal) Error() string {
	if !r.Detail.IsZero() {
		return "shop: " + r.Code + " (" + r.Detail.String() + ")"
	}
	return "shop: " + r.Code
}

// AsRefusal returns the rejection carried by err, nil otherwise.
func AsRefusal(err error) *Refusal {
	var r *Refusal
	if errors.As(err, &r) {
		return r
	}
	return nil
}

func refuse(code string, detail i18n.Msg) *Refusal { return &Refusal{Code: code, Detail: detail} }

// whatNames maps a cost to its name, in English and in French.
var whatNames = map[string][2]string{
	CostGems:        {"Gems", "gemmes"},
	CostZel:         {"Zel", "zel"},
	CostKarma:       {"Karma", "karma"},
	CostItem:        {"items", "objets"},
	CostUnit:        {"units", "unités"},
	CostGuildTokens: {"Guild Tokens", "jetons de guilde"},
	CostEventToken:  {"event tokens", "jetons d'événement"},
}

// Text returns the message to the player, in their language ("fr", otherwise English). In
// French, the formal "vous" of the Account page and of the translated game texts (batch B3).
func (r *Refusal) Text(lang string) string {
	fr := lang == "fr"
	pick := func(en, f string) string {
		if fr {
			return f
		}
		return en
	}
	switch r.Code {
	case RefusePlayer:
		return pick("Unknown player. Reopen the shop from the game.", "Joueur inconnu. Rouvrez la boutique depuis le jeu.")
	case RefuseNoOffer, RefuseClosed:
		return pick("This offer is no longer on sale.", "Cette offre n'est plus en vente.")
	case RefuseOutOfPeriod:
		return pick("This offer is not on sale right now.", "Cette offre n'est pas en vente en ce moment.")
	case RefuseChanged:
		return pick("This offer has changed. Please check it again.", "L'offre a changé : vérifiez-la de nouveau.")
	case RefuseChannel:
		return pick("This offer is not sold here.", "Cette offre ne se vend pas ici.")
	case RefuseLevel:
		n := strconv.FormatInt(r.N, 10)
		return pick("Reach level "+n+" to buy this offer.", "Atteignez le niveau "+n+" pour acheter cette offre.")
	case RefuseSandbox:
		return pick("This offer is not available in Sandbox mode.", "Cette offre n'est pas disponible en mode Sandbox.")
	case RefuseQuantity:
		n := strconv.FormatInt(max(r.N, 1), 10)
		return pick("Choose a quantity between 1 and "+n+".", "Choisissez une quantité entre 1 et "+n+".")
	case RefuseSoldOut:
		return pick("Sold out.", "Épuisé.")
	case RefuseLimit:
		if r.RenewsAt > 0 {
			return pick("Purchase limit reached. It renews on "+FormatDate("en", r.RenewsAt)+".",
				"Limite d'achat atteinte. Elle se renouvelle le "+FormatDate("fr", r.RenewsAt)+".")
		}
		return pick("Purchase limit reached.", "Limite d'achat atteinte.")
	case RefuseNotEnough:
		name, ok := whatNames[r.What]
		if !ok {
			name = [2]string{r.What, r.What}
		}
		de := "de "
		if first, _ := utf8.DecodeRuneInString(name[1]); strings.ContainsRune("aeiouéèêh", first) {
			de = "d'" // "Pas assez d'unités", "d'objets"
		}
		return pick("Not enough "+name[0]+".", "Pas assez "+de+name[1]+".")
	case RefuseUnitChoice:
		n := strconv.FormatInt(r.N, 10)
		return pick("Choose exactly "+n+" unit(s) to give.", "Choisissez exactement "+n+" unité(s) à donner.")
	case RefuseUnitProtected:
		return pick("A chosen unit is protected (squad, favorite, bond) or no longer exists.",
			"Une unité choisie est protégée (escouade, favorite, lien) ou n'existe plus.")
	case RefuseTooManyGems:
		return pick("You would hold more than 9,999 Gems (gifts waiting in your Presents Box included).",
			"Vous dépasseriez 9 999 gemmes (cadeaux en attente dans votre Coffre compris).")
	case RefuseExpansionCap:
		return pick("This capacity is already at its maximum.", "Cette capacité est déjà au maximum.")
	case RefuseInvalidOffer:
		return pick("This offer cannot be sold at the moment.", "Cette offre ne peut pas être vendue pour l'instant.")
	}
	return pick("Invalid request.", "Requête invalide.")
}

// FormatDate returns a date in the server's time zone followed by its abbreviation,
// "15/11/2026 à 00:00 CET" or "15 Nov 2026, 00:00 CET".
func FormatDate(lang string, unix int64) string {
	t := gme.GameTime(unix)
	abbr, _ := gme.ZoneAbbrev(unix)
	if lang == "fr" {
		return t.Format("02/01/2006") + " à " + t.Format("15:04") + " " + abbr
	}
	return t.Format("2 Jan 2006, 15:04") + " " + abbr
}

// GiftText returns the text of a purchase's gifts, "Shop: <title>" (200 characters at
// most). The title is the one in the player's language; "Shop:" stays in English and is
// translated on display, like the other gift texts (PresentList, X14: "server" section of
// server/client_texts.json, pattern "Shop: {x}").
func GiftText(o *Offer, lang string) string {
	return truncate("Shop: "+strings.TrimSpace(o.Title(lang)), 200)
}

// RefundText returns the text of a refund's gifts, "Shop refund: <title>".
func RefundText(o *Offer, lang string) string {
	return truncate("Shop refund: "+strings.TrimSpace(o.Title(lang)), 200)
}
