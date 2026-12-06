package admin

import (
	"net/http"
	"strconv"

	"bfserver/internal/admincore"
)

// defaultGiftText is the text shown in the Presents box.
const defaultGiftText = admincore.DefaultGiftText

type giftRequest struct {
	// Type is a name from admincore.GiftKinds ("unit", "gems"…).
	Type string `json:"type"`
	// ID is the target_id (unit, item, key id…), depending on the type.
	ID string `json:"id"`
	// Count is the quantity (1 by default).
	Count *int64 `json:"count"`
	// Description is the text of the gift (200 characters).
	Description string `json:"description"`
	// ExtraSkill is the passive skill of a unit gift (unit_extra_skill), 0 for none.
	ExtraSkill int32 `json:"extra_skill"`
}

// postGift handles POST /admin/players/{id}/gifts
//
//	{"type":"unit","id":"10017","count":1,"description":"Cadeau"}
//	{"type":"gems","count":50}
//
// The gift goes into user_presents (admincore.SendGift, gme.AddUserPresent): the player
// claims it in game (PresentReceipt), which applies the caps and creates the unit or the
// item as everywhere else.
func (a *api) postGift(w http.ResponseWriter, r *http.Request) {
	id, err := playerID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	var req giftRequest
	if err := decode(w, r, &req); err != nil {
		a.fail(w, r, err)
		return
	}
	gift, err := a.core.SendGift(r.Context(), a.coreActor(r), id, admincore.GiftRequest{Type: req.Type, ID: req.ID,
		Count: req.Count, Description: req.Description, ExtraSkill: req.ExtraSkill})
	a.audit(r, "players.gift.send", id, map[string]any{
		"type": gift.Kind.Name, "present_type": gift.Kind.Code, "id": req.ID, "quantity": gift.Count,
		"description": gift.Description, "extra_skill": req.ExtraSkill, "present_id": gift.PresentID}, err)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"player": id, "present_id": gift.PresentID, "type": gift.Kind.Name, "present_type": gift.Kind.Code,
		"id": req.ID, "count": gift.Count, "description": gift.Description,
		"note": "the player claims it in their Presents box (PresentReceipt)",
	})
}

// listGifts handles GET /admin/players/{id}/gifts?limit=50, the most recent gifts first
// (claimed or not).
func (a *api) listGifts(w http.ResponseWriter, r *http.Request) {
	id, err := playerID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	limit, err := intParam(r, "limit", 50, 1, 500)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	list, err := a.core.ListGifts(r.Context(), id, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	gifts := []map[string]any{}
	for _, g := range list {
		gifts = append(gifts, map[string]any{
			"present_id":   g.PresentID,
			"present_type": g.PresentType,
			"type":         g.Type,
			"id":           g.ID,
			"count":        g.Count,
			"description":  g.Description,
			"present_date": g.PresentDate,
			"receipt_date": g.ReceiptDate,
			"claimed":      g.Claimed,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"player": id, "gifts": gifts})
}

// deleteGift handles DELETE /admin/players/{id}/gifts/{present}, removes an UNCLAIMED gift
// (an input mistake). A gift already claimed cannot be removed: its content is paid out.
func (a *api) deleteGift(w http.ResponseWriter, r *http.Request) {
	id, err := playerID(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	pid, perr := strconv.ParseInt(r.PathValue("present"), 10, 64)
	if perr != nil || pid < 1 {
		a.fail(w, r, badRequest("bad_present_id", "invalid gift id"))
		return
	}
	err = a.core.DeleteGift(r.Context(), a.coreActor(r), id, pid)
	a.audit(r, "players.gift.withdraw", id, map[string]any{"present_id": pid}, err)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"player": id, "present_id": pid, "deleted": true})
}
