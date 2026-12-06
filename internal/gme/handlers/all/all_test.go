package all

import (
	"testing"

	"bfserver/internal/gme/handlers"
)

// All subpackages imported, their init() have run: a double registration would already have
// panicked (as at server startup). The port is complete: no handler goes through the default
// stub any more.
func TestNoStubs(t *testing.T) {
	if stubs := handlers.Stubs(); len(stubs) != 0 {
		t.Errorf("%d handlers still go through the default stub: %v", len(stubs), stubs)
	}
	if n := len(handlers.Ported()); n != 188 {
		t.Errorf("%d handlers registered, 188 expected (Handlers.hpp)", n)
	}
}
