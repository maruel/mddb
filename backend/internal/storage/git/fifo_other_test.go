// Skips tests that need named pipes on platforms without them.

//go:build !unix

package git

import "testing"

func mkfifo(t *testing.T, _ string) {
	t.Skip("requires named pipes")
}
