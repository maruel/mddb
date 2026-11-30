// Limits file sizes for the partial-write tests on platforms with POSIX resource limits.

//go:build unix

package jsonldb

import (
	"syscall"
	"testing"
)

// limitFileSize caps the size of files this process writes at n bytes until
// the test ends.
func limitFileSize(t *testing.T, n uint64) {
	var original syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &original); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &original); err != nil {
			t.Error(err)
		}
	})
	limited := original
	limited.Cur = n
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limited); err != nil {
		t.Fatal(err)
	}
}
