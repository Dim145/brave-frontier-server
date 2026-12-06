package playeraccount

import "testing"

// The game's field (filterText, mode 4) rejects " # ' * , < > \ : the page must not
// accept a password the player could not type again in the game.
func TestValidPasswordGameFilter(t *testing.T) {
	for _, c := range []string{`"`, "#", "'", "*", ",", "<", ">", `\`} {
		if ValidPassword("abcdefg" + c) {
			t.Errorf("password with %q accepted, the game cannot type it", c)
		}
	}
	for _, ok := range []string{"abcdefgh", "Abc_123-x", "p@ss!word$%", "a.b:c;d=e?f[g]", "~^&()+{}|/`"} {
		if !ValidPassword(ok) {
			t.Errorf("password %q wrongly refused", ok)
		}
	}
}
