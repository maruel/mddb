// Tests exec-backed pull merges and conflicts, Git failures, and completion of automatic maintenance.

package git

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

//nolint:tparallel // UnavailableExecutable calls t.Setenv, which needs every ancestor sequential.
func TestExecRepo(t *testing.T) {
	t.Run("Pull", func(t *testing.T) {
		t.Parallel()

		t.Run("valid", func(t *testing.T) {
			t.Parallel()

			remote, local, repo := newPullFixture(t, BackendExec, map[string]string{"a": "a\n"})
			head := commitFiles(t, local, map[string]string{"local": "local\n"})
			tip := commitFiles(t, remote, map[string]string{"remote": "remote\n"})
			if changed, err := repo.Pull(t.Context(), "origin", ""); err != nil || !changed {
				t.Fatalf("pull: changed=%v, err=%v", changed, err)
			}
			if parents := gitCLI(t, local, "rev-parse", "HEAD^1", "HEAD^2"); parents != head+"\n"+tip {
				t.Fatalf("merge parents %q", parents)
			}
			if status := gitCLI(t, local, "status", "--porcelain"); status != "" {
				t.Fatalf("merge left changes: %s", status)
			}
		})
		t.Run("error", func(t *testing.T) {
			t.Parallel()

			remote, local, repo := newPullFixture(t, BackendExec, map[string]string{"row": "base\n"})
			head := commitFiles(t, local, map[string]string{"row": "local\n"})
			commitFiles(t, remote, map[string]string{"row": "remote\n"})
			if _, err := repo.Pull(t.Context(), "origin", ""); err == nil {
				t.Fatal("merged conflicting histories")
			} else if _, ok := errors.AsType[*ConflictError](err); !ok {
				t.Fatalf("pull error %v", err)
			}
			if got := gitCLI(t, local, "rev-parse", "HEAD"); got != head {
				t.Fatalf("conflict moved HEAD to %s", got)
			}
			if _, err := os.Stat(filepath.Join(local, ".git", "MERGE_HEAD")); !os.IsNotExist(err) {
				t.Fatalf("conflict left a merge in progress: %v", err)
			}
			if b, err := os.ReadFile(filepath.Join(local, "row")); err != nil || string(b) != "local\n" { //nolint:gosec // G304: test-owned temporary repository.
				t.Fatalf("conflict changed saved body: %q, %v", b, err)
			}
			if err := repo.CommitTx(t.Context(), Author{}, func() (string, []string, error) {
				return "after", []string{"row"}, os.WriteFile(filepath.Join(local, "row"), []byte("after\n"), 0o600)
			}); err != nil {
				t.Fatalf("commit after conflict: %v", err)
			}
		})
	})

	t.Run("UnavailableExecutable", func(t *testing.T) {
		repo, err := NewManager(t.TempDir(), "Test", "test@example.com").Repo(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", t.TempDir())
		if _, err := repo.CommitCount(t.Context()); !errors.Is(err, exec.ErrNotFound) {
			t.Errorf("CommitCount lost missing git executable: %v", err)
		}
		if _, err := repo.GetHistory(t.Context(), "row", 10); !errors.Is(err, exec.ErrNotFound) {
			t.Errorf("GetHistory lost missing git executable: %v", err)
		}
	})

	t.Run("CommitTx", func(t *testing.T) {
		t.Parallel()

		t.Run("AutomaticMaintenance", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			ctx := t.Context()
			if out, err := gitOutput(t.Context(), dir, "init"); err != nil {
				t.Fatalf("init repo: %v\n%s", err, out)
			}

			// Force maintenance and request background execution in an existing repo.
			for _, cfg := range [][2]string{
				{"gc.autoDetach", "true"},
				{"maintenance.autoDetach", "true"},
				{"maintenance.commit-graph.auto", "-1"},
				{"maintenance.commit-graph.enabled", "true"},
				{"maintenance.gc.enabled", "false"},
				{"user.email", "test@example.com"},
				{"user.name", "Test User"},
			} {
				if out, err := gitOutput(t.Context(), dir, "config", cfg[0], cfg[1]); err != nil {
					t.Fatalf("configure %s: %v\n%s", cfg[0], err, out)
				}
			}
			mgr := NewManager(dir, "Test User", "test@example.com")
			repo, err := mgr.Repo(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := repo.CommitTx(ctx, Author{}, func() (string, []string, error) {
				err := os.WriteFile(filepath.Join(dir, "test.txt"), []byte("content"), 0o600)
				return "Initial commit", []string{"test.txt"}, err
			}); err != nil {
				t.Fatal(err)
			}

			// The graph must exist before CommitTx returns, not after a delay.
			if _, err := os.Stat(filepath.Join(dir, ".git", "objects", "info", "commit-graphs", "commit-graph-chain")); err != nil {
				t.Fatalf("automatic maintenance did not finish before CommitTx returned: %v", err)
			}
			for _, key := range []string{"gc.autoDetach", "maintenance.autoDetach"} {
				out, err := gitOutput(t.Context(), dir, "config", "--local", "--bool", "--get", key)
				if err != nil {
					t.Fatalf("read %s: %v\n%s", key, err, out)
				}
				if strings.TrimSpace(string(out)) != "true" {
					t.Errorf("repository setting %s changed: %s", key, out)
				}
			}
		})
	})
}
