package admincore

import (
	"testing"

	"bfserver/internal/forge"
)

// TestComebackGiftKinds: the gift types of comeback_gift.json (extension X29, forge) are the
// gift types of the admin, with the same codes and bounds.
func TestComebackGiftKinds(t *testing.T) {
	if len(forge.ComebackGiftKinds) != len(GiftKinds) {
		t.Fatalf("%d types in forge, %d in admincore", len(forge.ComebackGiftKinds), len(GiftKinds))
	}
	for i, k := range GiftKinds {
		f := forge.ComebackGiftKinds[i]
		if f.Name != k.Name || f.Code != k.Code || f.NeedsID != k.NeedsID || f.Max != k.Max {
			t.Errorf("type %d: forge %+v, admincore %s %d %v %d", i, f, k.Name, k.Code, k.NeedsID, k.Max)
		}
	}
}
