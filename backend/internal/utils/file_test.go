// Tests changes to files that a reader holds open, which Windows refuses meanwhile.

package utils

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestRetryInUse(t *testing.T) {
	t.Parallel()

	for name, op := range map[string]func(path string) error{
		"remove": os.Remove,
		"move the directory": func(path string) error {
			return os.Rename(filepath.Dir(path), filepath.Dir(path)+"-moved")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "page", "index.md")
			if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("text"), 0o600); err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				// os.Open does not share deletion on Windows.
				reader, err := os.Open(path) //nolint:gosec // G304: test-owned temporary path.
				if err != nil {
					t.Fatal(err)
				}
				var wg sync.WaitGroup
				wg.Go(func() {
					time.Sleep(1900 * time.Millisecond)
					if err := reader.Close(); err != nil {
						t.Error(err)
					}
				})
				if err := RetryInUse(func() error { return op(path) }); err != nil {
					t.Error(err)
				}
				wg.Wait()
			})
		})
	}
}
