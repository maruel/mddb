// Skips the partial-write tests on platforms without POSIX resource limits.

//go:build !unix

package jsonldb

import "testing"

func limitFileSize(t *testing.T, _ uint64) {
	t.Skip("requires POSIX file size limits")
}
