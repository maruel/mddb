// Tests for root repository management and workspace submodule registration.

package git

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maruel/ksid"
)

func TestRootRepo(t *testing.T) {
	t.Parallel()

	for _, operation := range []string{"add", "remove", "database"} {
		t.Run("unrelated unavailable workspace/"+operation, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "db"), 0o700); err != nil {
				t.Fatal(err)
			}
			rr, err := NewRootRepo(t.Context(), dir, "Test", "test@example.com")
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"unavailable", "target"} {
				path := filepath.Join(dir, id)
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
				initGitRepo(t, path)
				if id == "unavailable" || operation != "add" {
					if err := rr.AddWorkspaceSubmodule(t.Context(), id); err != nil {
						t.Fatal(err)
					}
				}
			}
			// Another workspace can be temporarily unavailable during external
			// recovery. Root operations must neither open nor repair its Git data.
			path := filepath.Join(dir, "unavailable", ".git")
			unavailable := "gitdir: ../.git/modules/missing\n"
			if err := os.WriteFile(path, []byte(unavailable), 0o600); err != nil {
				t.Fatal(err)
			}
			switch operation {
			case "add":
				err = rr.AddWorkspaceSubmodule(t.Context(), "target")
			case "remove":
				err = rr.RemoveWorkspaceSubmodule(t.Context(), "target")
			case "database":
				if err := os.WriteFile(filepath.Join(dir, "db", "rows.jsonl"), []byte("persisted\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				err = rr.CommitDBChanges(t.Context(), Author{}, "record saved database")
			}
			if err != nil {
				t.Fatalf("%s opened unrelated workspace metadata: %v", operation, err)
			}
			got, err := os.ReadFile(path) //nolint:gosec // G304: test-owned workspace path.
			if err != nil || string(got) != unavailable {
				t.Fatalf("unrelated Git pointer changed: %q %v", got, err)
			}
		})
	}

	t.Run("RunCommitRecovery", func(t *testing.T) {
		t.Parallel()
		t.Run("recovers pending snapshot without another mutation", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				if err := os.Mkdir(filepath.Join(dir, "db"), 0o700); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(dir, "db", "rows.jsonl")
				if err := os.WriteFile(path, []byte("original\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				rr, err := NewRootRepo(t.Context(), dir, "Test", "test@example.com")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("persisted mutation\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				lock := filepath.Join(dir, ".git", "index.lock")
				if err := os.WriteFile(lock, []byte("test owns lock"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := rr.CommitDBChanges(t.Context(), Author{}, "original mutation"); err == nil || !rr.HasPendingDBChanges() {
					t.Fatalf("failed history: err=%v pending=%t", err, rr.HasPendingDBChanges())
				}
				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel) // Bubble workers must stop before synctest.Test returns.
				var wg sync.WaitGroup
				wg.Go(func() { rr.RunCommitRecovery(ctx) })
				synctest.Wait()
				if !rr.HasPendingDBChanges() {
					t.Fatal("recovery cleared failure while Git lock remains")
				}
				if err := os.Remove(lock); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				synctest.Wait()
				if rr.HasPendingDBChanges() {
					t.Fatal("pending snapshot was not recovered")
				}
				out, err := gitOutput(t.Context(), dir, "show", "HEAD:db/rows.jsonl")
				if err != nil || string(out) != "persisted mutation\n" {
					t.Fatalf("recovered snapshot: %q %v", out, err)
				}
				out, err = gitOutput(t.Context(), dir, "rev-list", "--count", "HEAD")
				if err != nil || string(out) != "2\n" {
					t.Fatalf("history count: %q %v", out, err)
				}
				cancel()
				wg.Wait()
			})
		})
		t.Run("cancels active Git command", func(t *testing.T) {
			t.Parallel()
			for _, mode := range []string{"recovery", "startup"} {
				t.Run(mode, func(t *testing.T) {
					t.Parallel()
					dir := t.TempDir()
					if err := os.Mkdir(filepath.Join(dir, "db"), 0o700); err != nil {
						t.Fatal(err)
					}
					rr, err := NewRootRepo(t.Context(), dir, "Test", "test@example.com")
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, "db", "rows.jsonl"), []byte("persisted mutation\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					lock := filepath.Join(dir, ".git", "index.lock")
					if err := os.WriteFile(lock, []byte("test owns lock"), 0o600); err != nil {
						t.Fatal(err)
					}
					if err := rr.CommitDBChanges(t.Context(), Author{}, "failure"); err == nil {
						t.Fatal("Git lock did not fail commit")
					}
					if err := os.Remove(lock); err != nil {
						t.Fatal(err)
					}
					fifoPath := filepath.Join(dir, ".git", "recovery-started")
					mkfifo(t, fifoPath)
					fifo, err := os.OpenFile(fifoPath, os.O_RDWR, 0) //nolint:gosec // G304: test-owned FIFO in its temporary repository.
					if err != nil {
						t.Fatal(err)
					}
					var readers sync.WaitGroup
					t.Cleanup(func() {
						if err := fifo.Close(); err != nil {
							t.Error(err)
						}
						readers.Wait()
					})
					// Retain the hook's pipe handles after Git is canceled. Its PID lets
					// this test stop exactly the process it created during cleanup.
					hook := "#!/bin/sh\nprintf '%s\\n' \"$$\" > \"$GIT_DIR/recovery-started\"\nexec sleep 300\n"
					if err := os.WriteFile(filepath.Join(dir, ".git", "hooks", "pre-commit"), []byte(hook), 0o700); err != nil { //nolint:gosec // G306: Git requires an executable hook.
						t.Fatal(err)
					}
					started := make(chan string, 1)
					readers.Go(func() {
						line, err := bufio.NewReader(fifo).ReadString('\n')
						if err != nil && !errors.Is(err, os.ErrClosed) {
							t.Error(err)
						}
						started <- line
					})
					ctx, cancel := context.WithCancel(t.Context())
					done := make(chan struct{})
					var workers sync.WaitGroup
					t.Cleanup(func() { cancel(); workers.Wait() })
					var startupErr error
					workers.Go(func() {
						if mode == "startup" {
							_, startupErr = NewRootRepo(ctx, dir, "Test", "test@example.com")
						} else {
							rr.RunCommitRecovery(ctx)
						}
						close(done)
					})
					select {
					case line := <-started:
						pid, err := strconv.Atoi(strings.TrimSpace(line))
						if err != nil {
							t.Fatal(err)
						}
						hookProcess, err := os.FindProcess(pid)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() {
							if err := hookProcess.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
								t.Error(err)
							}
						})
					case <-time.After(5 * time.Second):
						t.Fatal("recovery did not reach commit hook")
					}
					cancel()
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						t.Fatal("recovery ignored cancellation")
					}
					workers.Wait()
					readers.Wait()
					if mode == "startup" && !errors.Is(startupErr, context.Canceled) {
						t.Fatalf("startup cancellation: %v, want context.Canceled", startupErr)
					}
					if mode == "recovery" && !rr.HasPendingDBChanges() {
						t.Fatal("canceled commit cleared pending history")
					}
				})
			}
		})
		t.Run("stops while request owns repository", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				if err := os.Mkdir(filepath.Join(dir, "db"), 0o700); err != nil {
					t.Fatal(err)
				}
				rr, err := NewRootRepo(t.Context(), dir, "Test", "test@example.com")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, ".git", "index.lock"), []byte("test owns lock"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := rr.CommitDBChanges(t.Context(), Author{}, "failure"); err == nil {
					t.Fatal("Git lock did not fail commit")
				}
				rr.repo.mu.Lock()
				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel) // Bubble workers must stop before synctest.Test returns.
				var wg sync.WaitGroup
				wg.Go(func() { rr.RunCommitRecovery(ctx) })
				synctest.Wait()
				cancel()
				wg.Wait()
				rr.repo.mu.Unlock()
			})
		})
	})
	t.Run("restart reconciles database history", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "db"), 0o700); err != nil {
				t.Fatal(err)
			}
			if _, err := NewRootRepo(t.Context(), dir, "Test", "test@example.com"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "db", "rows.jsonl"), []byte("survives restart\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			lock := filepath.Join(dir, ".git", "index.lock")
			if err := os.WriteFile(lock, []byte("test owns lock"), 0o600); err != nil {
				t.Fatal(err)
			}
			rr, err := NewRootRepo(t.Context(), dir, "Test", "test@example.com")
			if err != nil || !rr.HasPendingDBChanges() {
				t.Fatalf("restart while locked: pending=%t err=%v", rr != nil && rr.HasPendingDBChanges(), err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel) // Bubble workers must stop before synctest.Test returns.
			var wg sync.WaitGroup
			wg.Go(func() { rr.RunCommitRecovery(ctx) })
			synctest.Wait()
			if err := os.Remove(lock); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
			synctest.Wait()
			cancel()
			wg.Wait()
			if rr.HasPendingDBChanges() {
				t.Fatal("restart snapshot was not recovered")
			}
			out, err := gitOutput(t.Context(), dir, "show", "HEAD:db/rows.jsonl")
			if err != nil || string(out) != "survives restart\n" {
				t.Fatalf("restart snapshot: %q %v", out, err)
			}
		})
	})
	t.Run("Init", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		ctx := t.Context()

		// Create db dir and a file to ensure initial commit has content
		dbDir := filepath.Join(dir, "db")
		if err := os.MkdirAll(dbDir, 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dbDir, "users.jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		// A stray settings file in the data directory stays untracked.
		if err := os.WriteFile(filepath.Join(dir, "server_config.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}

		rr, err := NewRootRepo(ctx, dir, "Test", "test@example.com")
		if err != nil {
			t.Fatalf("NewRootRepo() failed: %v", err)
		}
		_ = rr

		// Verify .git exists
		if _, err := os.Stat(filepath.Join(dir, ".git")); os.IsNotExist(err) {
			t.Error(".git directory not created")
		}

		// Verify the embedded root .gitignore was written. It ships empty and is a
		// placeholder for helpers added to the data root later.
		if _, err := os.Stat(filepath.Join(dir, ".gitignore")); err != nil {
			t.Fatalf("root .gitignore not written: %v", err)
		}

		// Verify initial commit
		out, err := gitOutput(t.Context(), dir, "log", "--oneline")
		if err != nil {
			t.Fatalf("git log failed: %v", err)
		}
		if !strings.Contains(string(out), "initial commit") {
			t.Errorf("expected initial commit, got: %s", string(out))
		}

		// Verify files are tracked
		out, err = gitOutput(t.Context(), dir, "ls-files")
		if err != nil {
			t.Fatal(err)
		}
		tracked := string(out)
		if !strings.Contains(tracked, ".gitignore") {
			t.Error("root .gitignore should be tracked")
		}
		if !strings.Contains(tracked, "db/users.jsonl") {
			t.Error("db/users.jsonl should be tracked")
		}
		if strings.Contains(tracked, "server_config.json") {
			t.Errorf("server_config.json should not be tracked, got: %s", tracked)
		}
	})

	t.Run("InitIdempotent", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		ctx := t.Context()

		rr1, err := NewRootRepo(ctx, dir, "Test", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}

		// Second init should not fail or create duplicate commits
		rr2, err := NewRootRepo(ctx, dir, "Test", "test@example.com")
		if err != nil {
			t.Fatalf("second NewRootRepo() failed: %v", err)
		}
		if rr1.HasPendingDBChanges() || rr2.HasPendingDBChanges() {
			t.Fatal("empty root incorrectly reports pending history")
		}

		out, err := gitOutput(t.Context(), dir, "log", "--oneline")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) != 1 {
			t.Errorf("expected 1 commit, got %d: %s", len(lines), string(out))
		}
	})

	t.Run("CommitDBChanges", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		ctx := t.Context()

		dbDir := filepath.Join(dir, "db")
		if err := os.MkdirAll(dbDir, 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dbDir, "users.jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		rr, err := NewRootRepo(ctx, dir, "Test", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}

		// Modify a db file
		if err := os.WriteFile(filepath.Join(dbDir, "users.jsonl"), []byte("{\"id\":1}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Another request can still be writing an unpublished table snapshot.
		if err := os.WriteFile(filepath.Join(dbDir, ".jsonldb-in-progress"), []byte("partial JSON"), 0o600); err != nil {
			t.Fatal(err)
		}

		author := Author{Name: "User", Email: "user@example.com"}
		if err := rr.CommitDBChanges(ctx, author, "POST /api/mddb/v1/auth/register"); err != nil {
			t.Fatalf("CommitDBChanges() failed: %v", err)
		}
		out, err := gitOutput(t.Context(), dir, "ls-tree", "--name-only", "-r", "HEAD", "db/")
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != "db/users.jsonl\n" {
			t.Fatalf("committed database files = %q", out)
		}

		// Verify commit
		out, err = gitOutput(t.Context(), dir, "log", "-1", "--format=%s")
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(out)) != "POST /api/mddb/v1/auth/register" {
			t.Errorf("unexpected commit message: %s", string(out))
		}

		// Verify author
		out, err = gitOutput(t.Context(), dir, "log", "-1", "--format=%an <%ae>")
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(out)) != "User <user@example.com>" {
			t.Errorf("unexpected author: %s", string(out))
		}
	})

	t.Run("CommitDBChanges/error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		dbDir := filepath.Join(dir, "db")
		if err := os.MkdirAll(dbDir, 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dbDir, "users.jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rr, err := NewRootRepo(t.Context(), dir, "Test", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}
		head, err := gitOutput(t.Context(), dir, "rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		hash := strings.TrimSpace(string(head))
		// Staging still succeeds with a corrupt HEAD commit, but diff exits 128.
		// Preserve that failure instead of attempting a commit on a broken repo.
		obj := filepath.Join(dir, ".git", "objects", hash[:2], hash[2:])
		if err := os.Remove(obj); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(obj, []byte("corrupt object"), 0o600); err != nil {
			t.Fatal(err)
		}
		err = rr.CommitDBChanges(t.Context(), Author{}, "must not commit")
		if err == nil || !strings.Contains(err.Error(), "failed to inspect staged db changes") {
			t.Fatalf("CommitDBChanges() = %v, want diff inspection failure", err)
		}
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok || exit.ExitCode() != 128 {
			t.Fatalf("CommitDBChanges() = %v, want wrapped Git exit 128", err)
		}
	})

	t.Run("commit keeps a rewrite within the timestamp resolution detectable", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "db"), 0o700); err != nil {
			t.Fatal(err)
		}
		rr, err := NewRootRepo(t.Context(), dir, "Test", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}
		// Tests can fix modification times but not change times.
		if err := rr.repo.gitRun(t.Context(), "config", "core.trustctime", "false"); err != nil {
			t.Fatal(err)
		}
		rows := filepath.Join(dir, "db", "rows.jsonl")
		tick := time.Now().Add(-time.Hour)
		write := func(data string) {
			if err := os.WriteFile(rows, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(rows, tick, tick); err != nil {
				t.Fatal(err)
			}
		}
		write("old\n")
		if err := rr.repo.gitRun(t.Context(), "add", "--", "db/"); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(dir, ".git", "index"), tick, tick); err != nil {
			t.Fatal(err)
		}
		write("new\n")
		if err := rr.commitStagedLocked(t.Context(), Author{}, "old"); err != nil {
			t.Fatal(err)
		}
		if err := rr.CommitDBChanges(t.Context(), Author{}, "new"); err != nil {
			t.Fatal(err)
		}
		if out, err := gitOutput(t.Context(), dir, "show", "HEAD:db/rows.jsonl"); err != nil || string(out) != "new\n" {
			t.Fatalf("committed rows = %q, %v; want the rewrite", out, err)
		}
	})

	t.Run("CommitDBChangesNoop", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		ctx := t.Context()

		if err := os.MkdirAll(filepath.Join(dir, "db"), 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		rr, err := NewRootRepo(ctx, dir, "Test", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}

		// Commit without changes — should be a no-op
		if err := rr.CommitDBChanges(ctx, Author{}, "noop"); err != nil {
			t.Fatalf("CommitDBChanges(noop) failed: %v", err)
		}

		out, err := gitOutput(t.Context(), dir, "log", "--oneline")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) != 1 {
			t.Errorf("expected only initial commit, got %d", len(lines))
		}
	})

	t.Run("CommitDBChangesIfDirty", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		ctx := t.Context()
		dbDir := filepath.Join(dir, "db")
		if err := os.MkdirAll(dbDir, 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		rr, err := NewRootRepo(ctx, dir, "Test", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}
		// Unmarked write: CommitDBChangesIfDirty skips git completely (even with index.lock present).
		lock := filepath.Join(dir, ".git", "index.lock")
		if err := os.WriteFile(lock, []byte("lock"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := rr.CommitDBChangesIfDirty(ctx, Author{}, "skipped"); err != nil {
			t.Fatalf("expected clean fast-path to skip git, got: %v", err)
		}
		// Marked write hits the lock and records pending; removing lock lets the next call commit.
		if err := os.WriteFile(filepath.Join(dbDir, "users.jsonl"), []byte("{\"id\":1}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rr.MarkDBDirty()
		if err := rr.CommitDBChangesIfDirty(ctx, Author{}, "blocked"); err == nil {
			t.Fatal("expected dirty commit to fail while index.lock is held")
		}
		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
		if err := rr.CommitDBChangesIfDirty(ctx, Author{}, "committed"); err != nil {
			t.Fatalf("CommitDBChangesIfDirty retry failed: %v", err)
		}
		out, err := gitOutput(t.Context(), dir, "log", "-1", "--format=%s")
		if err != nil || strings.TrimSpace(string(out)) != "committed" {
			t.Fatalf("got commit %q (%v), want committed", out, err)
		}
		// After commit, fast-path is clean again even if index.lock returns.
		if err := os.WriteFile(lock, []byte("lock"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := rr.CommitDBChangesIfDirty(ctx, Author{}, "clean again"); err != nil {
			t.Fatalf("expected post-commit fast-path to skip git, got: %v", err)
		}
	})

	t.Run("AddAndRemoveSubmodule", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		ctx := t.Context()

		if err := os.MkdirAll(filepath.Join(dir, "db"), 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		rr, err := NewRootRepo(ctx, dir, "Test", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}

		// Create a workspace git repo
		wsID := "ws-abc123"
		wsDir := filepath.Join(dir, wsID)
		if err := os.MkdirAll(wsDir, 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		initGitRepo(t, wsDir)

		// Add as submodule
		if err := rr.AddWorkspaceSubmodule(ctx, wsID); err != nil {
			t.Fatalf("AddWorkspaceSubmodule() failed: %v", err)
		}

		// Verify .gitmodules lists the submodule
		data, err := os.ReadFile(filepath.Join(dir, ".gitmodules")) //nolint:gosec // G304: test path
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), wsID) {
			t.Errorf(".gitmodules should contain %s, got: %s", wsID, string(data))
		}

		// Verify submodule status
		out, err := gitOutput(t.Context(), dir, "submodule", "status")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out), wsID) {
			t.Errorf("submodule status should mention %s, got: %s", wsID, string(out))
		}

		// A later commit keeps the workspace entry and leaves nothing to record.
		if err := os.WriteFile(filepath.Join(dir, "db", "rows.jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := rr.CommitDBChanges(ctx, Author{}, "database"); err != nil {
			t.Fatal(err)
		}
		if out, err := gitOutput(t.Context(), dir, "ls-tree", "-r", "--name-only", "HEAD"); err != nil || string(out) != ".gitignore\n.gitmodules\ndb/rows.jsonl\n"+wsID+"\n" {
			t.Fatalf("committed files = %q, %v", out, err)
		}
		if out, err := gitOutput(t.Context(), dir, "status", "--porcelain"); err != nil || len(out) != 0 {
			t.Fatalf("status = %q, %v; want clean", out, err)
		}

		// Remove submodule
		if err := rr.RemoveWorkspaceSubmodule(ctx, wsID); err != nil {
			t.Fatalf("RemoveWorkspaceSubmodule() failed: %v", err)
		}

		// Verify .gitmodules is empty or gone
		if data, err := os.ReadFile(filepath.Join(dir, ".gitmodules")); err == nil { //nolint:gosec // G304: test path
			if strings.Contains(string(data), wsID) {
				t.Errorf(".gitmodules should not contain %s after removal", wsID)
			}
		}
	})

	t.Run("MigrateExistingWorkspaces", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		ctx := t.Context()

		if err := os.MkdirAll(filepath.Join(dir, "db"), 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		// Create a workspace git repo BEFORE initializing root repo
		wsID := "ws-migrate"
		wsDir := filepath.Join(dir, wsID)
		if err := os.MkdirAll(wsDir, 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		initGitRepo(t, wsDir)

		// Initialize root repo — should auto-detect and add ws-migrate as submodule
		rr, err := NewRootRepo(ctx, dir, "Test", "test@example.com")
		if err != nil {
			t.Fatalf("NewRootRepo() failed: %v", err)
		}
		_ = rr

		// Verify submodule was added
		data, err := os.ReadFile(filepath.Join(dir, ".gitmodules")) //nolint:gosec // G304: test path
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), wsID) {
			t.Errorf(".gitmodules should contain %s after migration", wsID)
		}
	})

	t.Run("CommitDBChangesDefaultAuthor", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		ctx := t.Context()

		if err := os.MkdirAll(filepath.Join(dir, "db"), 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "db", "users.jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rr, err := NewRootRepo(ctx, dir, "", "")
		if err != nil {
			t.Fatal(err)
		}

		// Modify file
		if err := os.WriteFile(filepath.Join(dir, "db", "users.jsonl"), []byte("{\"id\":1}\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Commit with empty author — should use defaults
		if err := rr.CommitDBChanges(ctx, Author{}, "POST /api/mddb/v1/auth/login"); err != nil {
			t.Fatalf("CommitDBChanges() failed: %v", err)
		}

		out, err := gitOutput(t.Context(), dir, "log", "-1", "--format=%an <%ae>")
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(out)) != "mddb <mddb@localhost>" {
			t.Errorf("expected default author, got: %s", string(out))
		}
	})

	t.Run("sessions stay out of history", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		ctx := t.Context()
		sessions := filepath.Join(dir, "db", "sessions.jsonl")
		if err := os.MkdirAll(filepath.Dir(sessions), 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		if err := os.WriteFile(sessions, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rr, err := NewRootRepo(ctx, dir, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sessions, []byte("{\"id\":1}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := rr.CommitDBChanges(ctx, Author{}, "login"); err != nil {
			t.Fatal(err)
		}
		if out, err := gitOutput(t.Context(), dir, "log", "--all", "--format=%h", "--", "db/sessions.jsonl"); err != nil || len(out) != 0 {
			t.Fatalf("sessions history = %q, %v; want none", out, err)
		}
	})
	t.Run("restart untracks sessions an older version committed", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		ctx := t.Context()
		if _, err := NewRootRepo(ctx, dir, "", ""); err != nil {
			t.Fatal(err)
		}
		// Reproduce an older root: no ignore rule and a committed sessions file.
		sessions := filepath.Join(dir, "db", "sessions.jsonl")
		if err := os.MkdirAll(filepath.Dir(sessions), 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		for _, f := range []struct{ path, data string }{{sessions, "{}\n"}, {filepath.Join(dir, ".gitignore"), ""}} {
			if err := os.WriteFile(f.path, []byte(f.data), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for _, args := range [][]string{{"add", "-f", "--", ".gitignore", "db/sessions.jsonl"}, {"commit", "-m", "older version"}} {
			if out, err := gitOutput(t.Context(), dir, args...); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}

		if _, err := NewRootRepo(ctx, dir, "", ""); err != nil {
			t.Fatal(err)
		}
		if out, err := gitOutput(t.Context(), dir, "ls-files", "--", "db/sessions.jsonl"); err != nil || len(out) != 0 {
			t.Fatalf("tracked sessions = %q, %v; want none", out, err)
		}
		if out, err := gitOutput(t.Context(), dir, "status", "--porcelain"); err != nil || len(out) != 0 {
			t.Fatalf("status = %q, %v; want clean", out, err)
		}
		if _, err := os.Stat(sessions); err != nil {
			t.Fatalf("sessions file: %v", err)
		}
	})

	t.Run("CommitDBChangesIgnoresServerConfig", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		ctx := t.Context()

		dbDir := filepath.Join(dir, "db")
		if err := os.MkdirAll(dbDir, 0o755); err != nil { //nolint:gosec // G301: test data
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dbDir, "users.jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		rr, err := NewRootRepo(ctx, dir, "Test", "test@example.com")
		if err != nil {
			t.Fatal(err)
		}

		// A settings file that predates the move out of the data directory must
		// not be staged along with the db changes.
		if err := os.WriteFile(filepath.Join(dir, "server_config.json"), []byte("{\"jwt_secret\":\"changed\"}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dbDir, "users.jsonl"), []byte("{\"id\":1}\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		if err := rr.CommitDBChanges(ctx, Author{}, "POST /api/mddb/v1/server/config"); err != nil {
			t.Fatalf("CommitDBChanges() failed: %v", err)
		}

		out, err := gitOutput(t.Context(), dir, "ls-files")
		if err != nil {
			t.Fatal(err)
		}
		tracked := string(out)
		if !strings.Contains(tracked, "db/users.jsonl") {
			t.Errorf("db/users.jsonl should be tracked, got: %s", tracked)
		}
		if strings.Contains(tracked, "server_config.json") {
			t.Errorf("server_config.json should not be tracked, got: %s", tracked)
		}

		// The settings file stays in the working tree as an untracked file.
		out, err = gitOutput(t.Context(), dir, "status", "--porcelain")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out), "?? server_config.json") {
			t.Errorf("expected untracked server_config.json, got: %s", string(out))
		}
	})
}

// initGitRepo initializes a git repo in dir with a single commit.
func initGitRepo(t *testing.T, dir string) {
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		// #nosec G204
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# ws"), 0o600); err != nil {
		t.Fatal(err)
	}
	// #nosec G204
	cmd := exec.CommandContext(t.Context(), "git", "add", ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add failed: %v\n%s", err, out)
	}
	// #nosec G204
	cmd = exec.CommandContext(t.Context(), "git", "commit", "-m", "init ws")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit failed: %v\n%s", err, out)
	}
}

func gitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	// #nosec G204
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	// As ExecRepo does. Git for Windows converts line endings by default.
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	return cmd.CombinedOutput()
}

func TestWorkspaceSubmodule(t *testing.T) {
	t.Parallel()

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			root, err := NewRootRepo(t.Context(), dir, "Test", "test@example.com")
			if err != nil {
				t.Fatal(err)
			}
			mgr := NewManagerWithBackend(dir, "Test", "test@example.com", b.backend)
			repo, err := mgr.WorkspaceRepo(t.Context(), "ws", true)
			if err != nil {
				t.Fatal(err)
			}
			if err := repo.CommitTx(t.Context(), Author{}, func() (string, []string, error) {
				return "initial", []string{"AGENTS.md"}, os.WriteFile(filepath.Join(dir, "ws", "AGENTS.md"), []byte("Workspace"), 0o600)
			}); err != nil {
				t.Fatal(err)
			}
			node := ksid.NewID().String()
			if err := os.Mkdir(filepath.Join(dir, "ws", node), 0o700); err != nil {
				t.Fatal(err)
			}
			index := filepath.Join(dir, "ws", ".git", "index")
			if err := os.Rename(index, index+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(index, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := repo.CommitTx(t.Context(), Author{}, func() (string, []string, error) {
				return "saved", []string{node + "/index.md"}, os.WriteFile(filepath.Join(dir, "ws", node, "index.md"), []byte("saved"), 0o600)
			}); err != nil {
				t.Fatal(err)
			}
			if !mgr.HasPendingChanges() {
				t.Fatal("saved mutation was not pending")
			}
			if err := os.Remove(index); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(index+".saved", index); err != nil {
				t.Fatal(err)
			}
			if err := root.AddWorkspaceSubmodule(t.Context(), "ws"); err != nil {
				t.Fatal(err)
			}
			// Concurrent readers see one replacement handle, with pending state intact.
			var readers sync.WaitGroup
			for range 3 {
				readers.Go(func() {
					if _, err := repo.CommitCount(t.Context()); err != nil {
						t.Error(err)
					}
					if _, err := repo.GetHistory(t.Context(), "AGENTS.md", 10); err != nil {
						t.Error(err)
					}
					file, err := repo.FSAtCommit(t.Context(), "HEAD").Open("AGENTS.md")
					if err != nil {
						t.Error(err)
						return
					}
					if err := file.Close(); err != nil {
						t.Error(err)
					}
				})
			}
			readers.Wait()
			if !mgr.HasPendingChanges() {
				t.Fatal("backend replacement lost pending history")
			}
			if err := repo.Push(t.Context(), "missing", ""); err == nil {
				t.Fatal("missing remote unexpectedly succeeded")
			}

			if mgr.HasPendingChanges() {
				t.Fatal("registered workspace cannot record history")
			}
		})
	}
}
