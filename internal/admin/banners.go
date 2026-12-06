package admin

import (
	"encoding/json"
	"net/http"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/gme/summon"
)

// getBanners handles GET /admin/banners, what is active: the featured gates of the rotation
// (this game week and the next) and the tiles of the static rail.
//
// Read-only. To CHANGE the banners, go through the balance overlay (summon_rotation.json in
// BF_BALANCE_ROOT): see docs/operations.md.
func (a *api) getBanners(w http.ResponseWriter, r *http.Request) {
	now := a.now().Unix()
	out := map[string]any{
		"now":             now,
		"rotation_active": summon.SummonRotationActive(),
	}
	if summon.SummonRotationActive() {
		var rotation json.RawMessage = json.RawMessage(summon.SummonRotationJSON(now))
		if json.Valid(rotation) {
			out["rotation"] = rotation
		}
	}

	type tile struct {
		ID        int32   `json:"id"`
		DispOrder int32   `json:"disp_order"`
		Img       string  `json:"img"`
		Gates     []int32 `json:"gates"`
	}
	tiles := []tile{}
	if c := cache.Instance(); c != nil {
		for _, t := range c.GachaListRsp().GachaCategories {
			gates := []int32{}
			for _, f := range strings.Split(t.GachaIDList, ",") {
				var n int32
				ok := f != ""
				for _, ch := range f {
					if ch < '0' || ch > '9' {
						ok = false
						break
					}
					n = n*10 + int32(ch-'0')
				}
				if ok {
					gates = append(gates, n)
				}
			}
			tiles = append(tiles, tile{ID: int32(t.ID), DispOrder: int32(t.DispOrder), Img: t.Img, Gates: gates})
		}
	}
	out["static_tiles"] = tiles
	writeJSON(w, http.StatusOK, out)
}
