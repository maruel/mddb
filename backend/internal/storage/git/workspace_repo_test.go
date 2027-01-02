// Tests saved workspace mutations and scoped, owner-canceled history recovery.

package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maruel/ksid"
)

func TestWorkspaceRepo(t *testing.T) {
	t.Parallel()

	t.Run("WriteTx", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			repo, err := NewManagerWithBackend(t.TempDir(), "test", "test@example.com", BackendGoGit).WorkspaceRepo(t.Context(), "ws", true)
			if err != nil {
				t.Fatal(err)
			}
			entered, release := make(chan struct{}), make(chan struct{})
			readDone := make(chan error, 1)
			go func() {
				readDone <- repo.ReadTx(t.Context(), func(*SavedFiles) error { close(entered); <-release; return nil })
			}()
			<-entered
			ctx, cancel := context.WithCancel(t.Context())
			writeDone := make(chan error, 1)
			called := false
			go func() { writeDone <- repo.WriteTx(ctx, func() error { called = true; return nil }) }()
			synctest.Wait()
			cancel()
			if err := <-writeDone; !errors.Is(err, context.Canceled) || called {
				t.Fatalf("canceled waiting import ran=%v, err=%v", called, err)
			}
			close(release)
			if err := <-readDone; err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("ReadTx", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			dir := t.TempDir()
			repo, err := NewManagerWithBackend(dir, "test", "test@example.com", BackendGoGit).WorkspaceRepo(t.Context(), "ws", true)
			if err != nil {
				t.Fatal(err)
			}
			entered := make(chan struct{})
			release := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- repo.ReadTx(t.Context(), func(*SavedFiles) error { close(entered); <-release; return nil })
			}()
			<-entered
			wrote := make(chan error, 1)
			go func() {
				wrote <- repo.CommitTx(t.Context(), Author{}, func() (string, []string, error) { return "", nil, nil })
			}()
			synctest.Wait()
			select {
			case e := <-wrote:
				if e != nil {
					t.Fatal(e)
				}
				t.Fatal("write entered during snapshot")
			default:
			}
			close(release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if err := <-wrote; err != nil {
				t.Fatal(err)
			}
		})
	})

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			t.Parallel()

			node := ksid.NewID().String()
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				mgr := NewManagerWithBackend(dir, "Test", "test@example.com", b.backend)
				repo, err := mgr.WorkspaceRepo(t.Context(), "ws", true)
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(dir, "ws", node, "index.md")
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				save := func(value string) error {
					return repo.CommitTx(t.Context(), Author{}, func() (string, []string, error) {
						return "save", []string{node + "/index.md"}, os.WriteFile(path, []byte(value), 0o600)
					})
				}
				if err := save("first"); err != nil {
					t.Fatal(err)
				}
				index := filepath.Join(dir, "ws", ".git", "index")
				if err := os.Rename(index, index+".saved"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(index, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := save("second"); err != nil {
					t.Fatalf("saved mutation failed: %v", err)
				}
				if !mgr.HasPendingChanges() {
					t.Fatal("missing pending history")
				}
				sentinel := errors.New("callback failed")
				if err := repo.CommitTx(t.Context(), Author{}, func() (string, []string, error) { return "", nil, sentinel }); !errors.Is(err, sentinel) {
					t.Fatalf("callback error=%v", err)
				}
				if err := os.WriteFile(filepath.Join(dir, "ws", "scratch"), []byte("private"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(filepath.Dir(path), ".jsonldb-unpublished"), []byte("private"), 0o600); err != nil {
					t.Fatal(err)
				}
				blobTemp := filepath.Join(filepath.Dir(path), "data.blobs", "tmp")
				if err := os.MkdirAll(blobTemp, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(blobTemp, "upload.tmp"), []byte("private"), 0o600); err != nil {
					t.Fatal(err)
				}

				// A saved request owns the repository while its callback is still running.
				// Health and owner shutdown must not wait behind that request.
				entered, release := make(chan struct{}), make(chan struct{})
				var requests sync.WaitGroup
				requests.Go(func() {
					if err := repo.CommitTx(t.Context(), Author{}, func() (string, []string, error) { close(entered); <-release; return "", nil, nil }); err != nil {
						t.Error(err)
					}
				})
				<-entered
				readCtx, stopRead := context.WithCancel(t.Context())
				readDone := make(chan error, 1)
				var reads sync.WaitGroup
				reads.Go(func() { _, err := repo.GetHistory(readCtx, node, 10); readDone <- err })
				synctest.Wait()
				stopRead()
				if err := <-readDone; !errors.Is(err, context.Canceled) {
					t.Fatalf("queued read cancellation=%v", err)
				}
				reads.Wait()
				if err := repo.Push(readCtx, "origin", ""); !errors.Is(err, context.Canceled) {
					t.Fatalf("queued remote cancellation=%v", err)
				}
				blockedCtx, stop := context.WithCancel(t.Context())
				var blocked sync.WaitGroup
				blocked.Go(func() { mgr.RunCommitRecovery(blockedCtx) })
				synctest.Wait()
				if !mgr.HasPendingChanges() {
					t.Fatal("active request hid pending history")
				}
				stop()
				blocked.Wait()
				close(release)
				requests.Wait()

				if err := repo.Push(t.Context(), "origin", ""); err == nil || !strings.Contains(err.Error(), "pending recovery") {
					t.Fatalf("push hid local pending changes: %v", err)
				}

				ctx, cancel := context.WithCancel(t.Context())
				var wg sync.WaitGroup
				wg.Go(func() { mgr.RunCommitRecovery(ctx) })
				synctest.Wait()
				if err := os.Remove(index); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(index+".saved", index); err != nil {
					t.Fatal(err)
				}
				if err := repo.CommitTx(t.Context(), Author{Name: "Request Author", Email: "request@example.com"}, func() (string, []string, error) {
					return "different saved mutation", []string{node + "/metadata.json"}, os.WriteFile(filepath.Join(filepath.Dir(path), "metadata.json"), []byte("{}"), 0o600)
				}); err != nil {
					t.Fatal(err)
				}
				if !mgr.HasPendingChanges() {
					t.Fatal("unrelated successful commit cleared pending history")
				}
				// An unrelated staged file must not hitchhike on recovery either.
				if out, err := gitOutput(t.Context(), filepath.Join(dir, "ws"), "add", "--", "scratch"); err != nil {
					t.Fatalf("stage scratch: %v %s", err, out)
				}
				time.Sleep(30 * time.Second)
				synctest.Wait()
				if !mgr.HasPendingChanges() {
					t.Fatal("unsafe staged scratch was committed")
				}
				if out, err := gitOutput(t.Context(), filepath.Join(dir, "ws"), "reset", "--", "scratch"); err != nil {
					t.Fatalf("unstage scratch: %v %s", err, out)
				}
				time.Sleep(30 * time.Second)
				synctest.Wait()
				if mgr.HasPendingChanges() {
					t.Fatal("history did not recover")
				}
				out, err := exec.CommandContext(t.Context(), "git", "-C", filepath.Join(dir, "ws"), "ls-tree", "-r", "--name-only", "HEAD").Output() //nolint:gosec // G204: fixed Git command over a test-owned repository.
				if err != nil {
					t.Fatal(err)
				}
				if string(out) != node+"/index.md\n"+node+"/metadata.json\n" {
					t.Fatalf("unsafe history files %q", out)
				}
				count, err := repo.CommitCount(t.Context())
				if err != nil || count != 3 {
					t.Fatalf("count=%d err=%v", count, err)
				}
				cancel()
				wg.Wait()
			})
		})
	}
	t.Run("RestartMoveDeleteAndRetire", func(t *testing.T) {
		t.Parallel()

		for _, b := range backends {
			t.Run(b.name, func(t *testing.T) {
				t.Parallel()

				node, parent, deleted := ksid.NewID().String(), ksid.NewID().String(), ksid.NewID().String()
				synctest.Test(t, func(t *testing.T) {
					dir := t.TempDir()
					mgr := NewManagerWithBackend(dir, "Test", "test@example.com", b.backend)
					repo, err := mgr.WorkspaceRepo(t.Context(), "ws", true)
					if err != nil {
						t.Fatal(err)
					}
					wsDir := filepath.Join(dir, "ws")
					for _, id := range []string{node, parent, deleted} {
						if err := os.MkdirAll(filepath.Join(wsDir, id), 0o700); err != nil {
							t.Fatal(err)
						}
						if err := repo.CommitTx(t.Context(), Author{}, func() (string, []string, error) {
							return "create", []string{id + "/index.md"}, os.WriteFile(filepath.Join(wsDir, id, "index.md"), []byte(id), 0o600)
						}); err != nil {
							t.Fatal(err)
						}
					}
					// These are saved snapshots left by a stopped process, including a move
					// and deletion with no request callback available to replay.
					if err := os.Rename(filepath.Join(wsDir, node), filepath.Join(wsDir, parent, node)); err != nil {
						t.Fatal(err)
					}
					if err := os.RemoveAll(filepath.Join(wsDir, deleted)); err != nil {
						t.Fatal(err)
					}
					index := filepath.Join(wsDir, ".git", "index")
					if err := os.Rename(index, index+".saved"); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(index, 0o700); err != nil {
						t.Fatal(err)
					}
					restarted := NewManagerWithBackend(dir, "Test", "test@example.com", b.backend)
					reopened, err := restarted.WorkspaceRepo(t.Context(), "ws", false)
					if err != nil {
						t.Fatal(err)
					}
					if !restarted.HasPendingChanges() {
						t.Fatal("startup hid dirty history")
					}
					if err := os.Remove(index); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(index+".saved", index); err != nil {
						t.Fatal(err)
					}
					ctx, cancel := context.WithCancel(t.Context())
					var wg sync.WaitGroup
					wg.Go(func() { restarted.RunCommitRecovery(ctx) })
					synctest.Wait()
					if restarted.HasPendingChanges() {
						t.Fatal("startup changes did not recover")
					}
					out, err := exec.CommandContext(t.Context(), "git", "-C", wsDir, "ls-tree", "-r", "--name-only", "HEAD").Output() //nolint:gosec // G204: fixed Git command over a test-owned repository.
					if err != nil {
						t.Fatal(err)
					}
					want := parent + "/index.md\n" + parent + "/" + node + "/index.md\n"
					paths := strings.Split(strings.TrimSuffix(want, "\n"), "\n")
					slices.Sort(paths)
					if string(out) != strings.Join(paths, "\n")+"\n" {
						t.Fatalf("move/delete history=%q want=%q", out, want)
					}
					// Retired aliases cannot save or allow background work to recreate data.
					restarted.ForgetRepo("./ws")
					if err := os.RemoveAll(wsDir); err != nil {
						t.Fatal(err)
					}
					called := false
					if err := reopened.CommitTx(t.Context(), Author{}, func() (string, []string, error) { called = true; return "", nil, nil }); err == nil || called {
						t.Fatalf("retired alias err=%v called=%t", err, called)
					}
					time.Sleep(30 * time.Second)
					synctest.Wait()
					if _, err := os.Stat(wsDir); !os.IsNotExist(err) {
						t.Fatalf("retired workspace resurrected: %v", err)
					}
					cancel()
					wg.Wait()
				})
			})
		}
	})
	t.Run("PublishedMetadataUnavailable", func(t *testing.T) {
		t.Parallel()

		for _, b := range backends {
			t.Run(b.name, func(t *testing.T) {
				t.Parallel()

				dir := t.TempDir()
				if err := os.Mkdir(filepath.Join(dir, "ws"), 0o700); err != nil {
					t.Fatal(err)
				}
				mgr := NewManagerWithBackend(dir, "Test", "test@example.com", b.backend)
				if _, err := mgr.WorkspaceRepo(t.Context(), "ws", false); err == nil {
					t.Fatal("missing published metadata initialized")
				}
				if !mgr.HasPendingChanges() {
					t.Fatal("missing metadata reported healthy")
				}
				if _, err := os.Stat(filepath.Join(dir, "ws", ".git")); !os.IsNotExist(err) {
					t.Fatalf("metadata recreated: %v", err)
				}
				mgr.ForgetRepo("ws")
				if mgr.HasPendingChanges() {
					t.Fatal("forgotten unavailable workspace remains pending")
				}
			})
		}
	})
	t.Run("OwnerCancelsActiveGit", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		mgr := NewManager(dir, "Test", "test@example.com")
		repo, err := mgr.WorkspaceRepo(t.Context(), "ws", true)
		if err != nil {
			t.Fatal(err)
		}
		wsDir := filepath.Join(dir, "ws")
		node := ksid.NewID().String()
		if err := os.Mkdir(filepath.Join(wsDir, node), 0o700); err != nil {
			t.Fatal(err)
		}
		lock := filepath.Join(wsDir, ".git", "index.lock")
		if err := os.WriteFile(lock, []byte("owned"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := repo.CommitTx(t.Context(), Author{}, func() (string, []string, error) {
			return "saved", []string{node + "/index.md"}, os.WriteFile(filepath.Join(wsDir, node, "index.md"), []byte("saved"), 0o600)
		}); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
		fifoPath := filepath.Join(wsDir, ".git", "recovery-started")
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
		hook := "#!/bin/sh\nprintf '%s\\n' \"$$\" > .git/recovery-started\nexec sleep 300\n"
		if err := os.WriteFile(filepath.Join(wsDir, ".git", "hooks", "pre-commit"), []byte(hook), 0o700); err != nil { //nolint:gosec // G306: Git requires an executable hook.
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
		workers.Go(func() { mgr.RunCommitRecovery(ctx); close(done) })
		select {
		case line := <-started:
			pid, err := strconv.Atoi(strings.TrimSpace(line))
			if err != nil {
				t.Fatal(err)
			}
			proc, err := os.FindProcess(pid)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := proc.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
					t.Error(err)
				}
			})
		case <-time.After(5 * time.Second):
			t.Fatal("recovery did not reach hook")
		}
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("active recovery ignored owner cancellation")
		}
		if !mgr.HasPendingChanges() {
			t.Fatal("canceled recovery lost pending history")
		}
	})
}

func TestWorkspaceIndex(t *testing.T) {
	t.Parallel()

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			t.Parallel()

			t.Run("UnresolvedMerge", func(t *testing.T) {
				t.Parallel()

				mgr, repo, dir, node := workspaceIndexFixture(t, b.backend, []string{"index.md"})
				branch := strings.TrimSpace(string(workspaceGit(t, dir, "branch", "--show-current")))
				workspaceGit(t, dir, "checkout", "-b", "other")
				path := filepath.Join(dir, node, "index.md")
				if err := os.WriteFile(path, []byte("other branch\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				workspaceGit(t, dir, "commit", "-am", "other branch")
				workspaceGit(t, dir, "checkout", branch)
				if err := os.WriteFile(path, []byte("current branch\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				workspaceGit(t, dir, "commit", "-am", "current branch")
				if out, err := gitOutput(t.Context(), dir, "merge", "other"); err == nil {
					t.Fatalf("fixture did not conflict: %s", out)
				}
				head := workspaceGit(t, dir, "rev-parse", "HEAD")
				index, err := os.ReadFile(filepath.Join(dir, ".git", "index")) //nolint:gosec // G304: file in the test-owned repository.
				if err != nil {
					t.Fatal(err)
				}
				content, err := os.ReadFile(path) //nolint:gosec // G304: file in the test-owned repository.
				if err != nil {
					t.Fatal(err)
				}
				if err := repo.Push(t.Context(), "missing", ""); err == nil {
					t.Fatal("conflicted recovery succeeded")
				}
				if !mgr.HasPendingChanges() {
					t.Error("unresolved merge was reported healthy")
				}
				if got := workspaceGit(t, dir, "rev-parse", "HEAD"); !bytes.Equal(got, head) {
					t.Error("recovery committed an unresolved merge")
				}
				got, err := os.ReadFile(filepath.Join(dir, ".git", "index")) //nolint:gosec // G304: file in the test-owned repository.
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, index) {
					t.Error("recovery rewrote conflict index entries")
				}
				got, err = os.ReadFile(path) //nolint:gosec // G304: file in the test-owned repository.
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, content) {
					t.Error("recovery changed conflict content")
				}
				if len(workspaceGit(t, dir, "ls-files", "--unmerged")) == 0 {
					t.Error("recovery resolved the merge")
				}
			})
			t.Run("LiteralDeletedMetacharacter", func(t *testing.T) {
				t.Parallel()

				if runtime.GOOS == "windows" {
					t.Skip("Windows refuses this file name")
				}
				mgr, repo, dir, node := workspaceIndexFixture(t, b.backend, []string{"*"})
				if err := os.Remove(filepath.Join(dir, node, "*")); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, node, ".jsonldb-secret"), []byte("unpublished"), 0o600); err != nil {
					t.Fatal(err)
				}
				temp := filepath.Join(dir, node, "data.blobs", "tmp")
				if err := os.MkdirAll(temp, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(temp, "upload"), []byte("unpublished"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := repo.Push(t.Context(), "missing", ""); err == nil {
					t.Fatal("missing remote succeeded")
				}
				if mgr.HasPendingChanges() {
					t.Error("literal deletion did not recover")
				}
				if got := workspaceGit(t, dir, "ls-tree", "-r", "--name-only", "HEAD"); len(got) != 0 {
					t.Errorf("excluded files entered history: %q", got)
				}
				count, err := repo.CommitCount(t.Context())
				if err != nil || count != 2 {
					t.Errorf("deletion history count=%d err=%v", count, err)
				}
			})
			t.Run("WhollyStagedDeletion", func(t *testing.T) {
				t.Parallel()

				mgr, repo, dir, node := workspaceIndexFixture(t, b.backend, []string{"index.md"})
				workspaceGit(t, dir, "rm", "--", node+"/index.md")
				if err := repo.Push(t.Context(), "missing", ""); err == nil {
					t.Fatal("missing remote succeeded")
				}
				if mgr.HasPendingChanges() {
					t.Error("staged deletion did not recover")
				}
				if got := workspaceGit(t, dir, "ls-tree", "-r", "--name-only", "HEAD"); len(got) != 0 {
					t.Errorf("deletion was not recorded: %q", got)
				}
				if got := workspaceGit(t, dir, "diff", "--cached", "--name-only"); len(got) != 0 {
					t.Errorf("pending deletion hidden: %q", got)
				}
				count, err := repo.CommitCount(t.Context())
				if err != nil || count != 2 {
					t.Errorf("deletion history count=%d err=%v", count, err)
				}
			})
			t.Run("UnsafeStagedRename", func(t *testing.T) {
				t.Parallel()

				mgr, repo, dir, node := workspaceIndexFixture(t, b.backend, []string{"index.md"})
				scratch := filepath.Join(dir, "scratch")
				if err := os.WriteFile(scratch, []byte("tracked scratch"), 0o600); err != nil {
					t.Fatal(err)
				}
				workspaceGit(t, dir, "add", "--", "scratch")
				workspaceGit(t, dir, "commit", "-m", "existing scratch")
				workspaceGit(t, dir, "mv", "--", "scratch", node+"/asset")
				head := workspaceGit(t, dir, "rev-parse", "HEAD")
				index, err := os.ReadFile(filepath.Join(dir, ".git", "index")) //nolint:gosec // G304: file in the test-owned repository.
				if err != nil {
					t.Fatal(err)
				}
				if err := repo.Push(t.Context(), "missing", ""); err == nil {
					t.Fatal("unsafe recovery succeeded")
				}
				if !mgr.HasPendingChanges() {
					t.Error("unsafe staged rename reported healthy")
				}
				if got := workspaceGit(t, dir, "rev-parse", "HEAD"); !bytes.Equal(got, head) {
					t.Error("unsafe staged rename was committed")
				}
				got, err := os.ReadFile(filepath.Join(dir, ".git", "index")) //nolint:gosec // G304: file in the test-owned repository.
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, index) {
					t.Error("unsafe index was changed")
				}
			})
		})
	}
}

func workspaceIndexFixture(t *testing.T, backend Backend, files []string) (mgr *Manager, repo Repository, dir, node string) {
	dir = t.TempDir()
	mgr = NewManagerWithBackend(dir, "Test", "test@example.com", backend)
	_, err := mgr.Repo(t.Context(), "ws")
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "ws")
	node = ksid.NewID().String()
	if err := os.Mkdir(filepath.Join(dir, node), 0o700); err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, len(files))
	for _, file := range files {
		path := node + "/" + file
		if err := os.WriteFile(filepath.Join(dir, path), []byte("initial\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	// Git's CLI creates literal fixture paths even when their names contain '*'.
	args := append([]string{"--literal-pathspecs", "add", "--"}, paths...)
	workspaceGit(t, dir, args...)
	workspaceGit(t, dir, "commit", "-m", "initial")
	repo, err = mgr.WorkspaceRepo(t.Context(), "ws", false)
	if err != nil {
		t.Fatal(err)
	}
	if mgr.HasPendingChanges() {
		t.Fatal("clean fixture has pending history")
	}
	return mgr, repo, dir, node
}

func workspaceGit(t *testing.T, dir string, args ...string) []byte {
	out, err := gitOutput(t.Context(), dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}
