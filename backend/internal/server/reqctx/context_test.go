// Tests for request context utilities.

package reqctx

import "testing"

func TestRequestID(t *testing.T) {
	t.Parallel()

	if got := RequestID(t.Context()); got != "" {
		t.Fatalf("missing hint: got %q", got)
	}
	if got := RequestID(WithRequestID(t.Context(), "write-one")); got != "write-one" {
		t.Errorf("got %q", got)
	}
}
