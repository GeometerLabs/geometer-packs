// From dedun/core/runtime/openorders_test.go, 5 Dec 2026; changes: module path renamed.

package runtime_test

import (
	"errors"
	"testing"

	"github.com/GeometerLabs/markets/core/runtime"
)

func TestCheckOpenOrders(t *testing.T) {
	for _, tt := range []struct {
		name          string
		legs, maxOpen int
		refused       bool
	}{
		{"within the limit", 20, 20, false},
		{"past the limit", 21, 20, true},
		{"a wide book", 24, 20, true},
		{"no limit", 24, 0, false},
		{"nothing to judge", 0, 20, false},
	} {
		err := runtime.CheckOpenOrders(tt.legs, tt.maxOpen)
		if (err != nil) != tt.refused || (err != nil && !errors.Is(err, runtime.ErrOpenOrders)) {
			t.Errorf("%s: err = %v, want refused=%v", tt.name, err, tt.refused)
		}
	}
}
