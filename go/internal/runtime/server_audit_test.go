package runtime

import (
	"testing"
)

func TestServerCloseNilHTTP(t *testing.T) {
	s := &Server{}
	// Must not panic when Close is called on a Server that was never started via Serve().
	s.Close()
}
