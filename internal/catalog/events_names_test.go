package catalog

import "testing"

// A token's icon: derived from the id on four digits, like the client.
func TestTokenThumb(t *testing.T) {
	for id, want := range map[int32]string{8: "mytown_top/event_token_0008_item_icon.png",
		8092: "mytown_top/event_token_8092_item_icon.png"} {
		if got := (Token{ID: id}).Thumb(); got != want {
			t.Errorf("%d: %q, want %q", id, got, want)
		}
	}
}
