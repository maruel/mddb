// Tests for sync service: acquire/release locking, getAuthURL, push/pull error paths, and pulls refused before they start.

package syncsvc

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

// newTestService returns a sync service, its workspace service, and an
// organization to create workspaces in.
func newTestService(t *testing.T) (*Service, *identity.WorkspaceService, ksid.ID) {
	tmpDir := t.TempDir()
	orgSvc, err := identity.NewOrganizationService(filepath.Join(tmpDir, "organizations.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	org, err := orgSvc.Create(t.Context(), "Org", "owner@example.com", 0)
	if err != nil {
		t.Fatal(err)
	}
	wsSvc, err := identity.NewWorkspaceService(filepath.Join(tmpDir, "workspaces.jsonl"), orgSvc, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(wsSvc, nil, nil, nil)
	return svc, wsSvc, org.ID
}

func TestService(t *testing.T) {
	t.Parallel()

	t.Run("tryAcquire", func(t *testing.T) {
		t.Parallel()

		svc, _, _ := newTestService(t)
		id := ksid.NewID()

		if !svc.tryAcquire(id) {
			t.Fatal("expected to acquire")
		}
		if svc.tryAcquire(id) {
			t.Fatal("expected second acquire to fail")
		}

		svc.release(id)

		if !svc.tryAcquire(id) {
			t.Fatal("expected re-acquire after release")
		}
		svc.release(id)
	})

	t.Run("Push", func(t *testing.T) {
		t.Parallel()

		t.Run("no remote", func(t *testing.T) {
			t.Parallel()

			svc, wsSvc, orgID := newTestService(t)
			ctx := t.Context()

			ws, err := wsSvc.Create(ctx, orgID, "test-ws", 0)
			if err != nil {
				t.Fatal(err)
			}

			err = svc.Push(ctx, ws.ID)
			if err == nil || err.Error() != "no remote configured" {
				t.Fatalf("expected 'no remote configured', got %v", err)
			}
		})

		t.Run("not found", func(t *testing.T) {
			t.Parallel()

			svc, _, _ := newTestService(t)
			ctx := t.Context()

			err := svc.Push(ctx, ksid.NewID())
			if err == nil {
				t.Fatal("expected error for non-existent workspace")
			}
		})
	})

	t.Run("Pull", func(t *testing.T) {
		t.Parallel()

		t.Run("no remote", func(t *testing.T) {
			t.Parallel()

			svc, wsSvc, orgID := newTestService(t)
			ctx := t.Context()

			ws, err := wsSvc.Create(ctx, orgID, "test-ws", 0)
			if err != nil {
				t.Fatal(err)
			}

			err = svc.Pull(ctx, ws.ID)
			if err == nil || err.Error() != "no remote configured" {
				t.Fatalf("expected 'no remote configured', got %v", err)
			}
		})

		t.Run("quota rejection before the pull starts", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			root := t.TempDir()
			orgSvc, err := identity.NewOrganizationService(filepath.Join(root, "organizations.jsonl"), nil)
			if err != nil {
				t.Fatal(err)
			}
			wsSvc, err := identity.NewWorkspaceService(filepath.Join(root, "workspaces.jsonl"), orgSvc, nil)
			if err != nil {
				t.Fatal(err)
			}
			org, err := orgSvc.Create(ctx, "Org", "owner@example.com", 0)
			if err != nil {
				t.Fatal(err)
			}
			ws, err := wsSvc.Create(ctx, org.ID, "Workspace", 0)
			if err != nil {
				t.Fatal(err)
			}
			cfg := &storagev1.ServerConfig{JWTSecret: bytes.Repeat([]byte{1}, 32), Quotas: storage.DefaultServerQuotas(false), RateLimits: storage.DefaultRateLimits()}
			dataDir := filepath.Join(root, "data")
			fileStore, err := content.NewFileStoreService(dataDir, git.NewManager(dataDir, "test", "test@example.com"), wsSvc, orgSvc, storage.NewServerSettings(cfg), func(err error) { t.Errorf("server shutdown: %v", err) })
			if err != nil {
				t.Fatal(err)
			}
			if err := fileStore.InitWorkspace(ctx, ws.ID); err != nil {
				t.Fatal(err)
			}
			store, err := fileStore.GetWorkspaceStore(ctx, ws.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.CreatePageUnderParent(ctx, 0, "Local", "body", git.Author{}); err != nil {
				t.Fatal(err)
			}
			_, used, err := store.GetWorkspaceUsage()
			if err != nil {
				t.Fatal(err)
			}
			remote := filepath.Join(root, "remote")
			gitCLI := func(dir string, args ...string) string {
				cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "user.name=test", "-c", "user.email=test@example.com"}, args...)...) //nolint:gosec // Test-owned arguments.
				cmd.Dir = dir
				// As git.ExecRepo does. Git for Windows converts line endings by default.
				cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v: %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			wsDir := filepath.Join(dataDir, ws.ID.String())
			gitCLI(root, "clone", "-q", wsDir, remote)
			// The branch name must not make a quota rejection look like a conflict.
			gitCLI(remote, "checkout", "-q", "-b", "resolve-conflicts")
			page := filepath.Join(remote, ksid.NewID().String())
			if err := os.Mkdir(page, 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(page, "index.md"), []byte("---\ntitle: \"Pulled\"\n---\n\nbody"), 0o600); err != nil {
				t.Fatal(err)
			}
			gitCLI(remote, "add", "-A")
			gitCLI(remote, "commit", "-q", "-m", "page")
			tip := gitCLI(remote, "rev-parse", "HEAD")
			if _, err := wsSvc.Modify(ws.ID, func(w *identityv1.Workspace) error {
				w.Quotas.MaxStorageBytes = used - 1
				w.GitRemote.URL = remote
				w.GitRemote.Branch = "resolve-conflicts"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			// Quota edits take effect in a newly opened store.
			fileStore.InvalidateWorkspaceStore(ws.ID)
			svc := New(wsSvc, fileStore, nil, nil)

			if _, ok := errors.AsType[*content.QuotaError](svc.Pull(ctx, ws.ID)); !ok {
				t.Fatal("pull over the storage ceiling was not a quota rejection")
			}
			got, err := wsSvc.Get(ws.ID)
			if err != nil {
				t.Fatal(err)
			}
			// The cause keeps its code and quota for the app to explain.
			// The details compare as text: a stored number decodes as float64.
			r := got.GitRemote
			wantDetails := fmt.Sprint(map[string]any{"resource": "storage bytes", "limit": used - 1})
			if f := r.LastSyncFailure; r.SyncStatus != "error" || f.Operation != "pull" || f.Code != "QUOTA_EXCEEDED" || fmt.Sprint(f.Details) != wantDetails || f.Output != "" || !r.LastSync.IsZero() {
				t.Fatalf("sync status %q, failure %+v, last sync %v", r.SyncStatus, r.LastSyncFailure, r.LastSync)
			}

			// Raising the ceiling lets the pull start.
			if _, err := wsSvc.Modify(ws.ID, func(w *identityv1.Workspace) error { w.Quotas.MaxStorageBytes = -1; return nil }); err != nil {
				t.Fatal(err)
			}
			if err := svc.Pull(ctx, ws.ID); err != nil {
				t.Fatal(err)
			}
			if got, err = wsSvc.Get(ws.ID); err != nil || got.GitRemote.SyncStatus != "idle" || got.GitRemote.LastSync.IsZero() {
				t.Fatalf("sync after raising the ceiling: %+v, %v", got.GitRemote, err)
			}
			if head := gitCLI(wsDir, "rev-parse", "HEAD"); head != tip {
				t.Fatalf("HEAD %s, want %s", head, tip)
			}

			// Conflicting local and remote edits report a conflict.
			for dir, body := range map[string]string{wsDir: "local", remote: "remote"} {
				if err := os.WriteFile(filepath.Join(dir, filepath.Base(page), "index.md"), []byte("---\ntitle: Pulled\n---\n\n"+body), 0o600); err != nil {
					t.Fatal(err)
				}
				gitCLI(dir, "commit", "-q", "-am", body)
			}
			if _, ok := errors.AsType[*git.ConflictError](svc.Pull(ctx, ws.ID)); !ok {
				t.Fatal("conflicting pull was not a conflict")
			}
			if got, err = wsSvc.Get(ws.ID); err != nil || got.GitRemote.SyncStatus != "conflict" {
				t.Fatalf("sync status after a conflict: %+v, %v", got.GitRemote, err)
			}
			if f := got.GitRemote.LastSyncFailure; f.Operation != "pull" || f.Code != "CONFLICT" || f.Output == "" ||
				fmt.Sprint(f.Details) != fmt.Sprint(map[string]any{"files": []any{}, "pages": []any{map[string]any{"id": filepath.Base(page), "title": "Pulled"}}}) {
				t.Fatalf("conflict failure %+v", f)
			}
		})
	})

	t.Run("getAuthURL", func(t *testing.T) {
		t.Parallel()

		t.Run("token", func(t *testing.T) {
			t.Parallel()

			svc, _, _ := newTestService(t)
			ctx := t.Context()

			ws := &identityv1.Workspace{
				GitRemote: identityv1.GitRemote{
					URL:      "https://github.com/org/repo.git",
					Type:     "github",
					AuthType: "token",
					Token:    "ghp_testtoken",
				},
			}

			url, err := svc.getAuthURL(ctx, ws)
			if err != nil {
				t.Fatal(err)
			}
			if url != "https://x-access-token:ghp_testtoken@github.com/org/repo.git" {
				t.Fatalf("unexpected URL: %s", url)
			}
		})

		t.Run("no auth", func(t *testing.T) {
			t.Parallel()

			svc, _, _ := newTestService(t)
			ctx := t.Context()

			ws := &identityv1.Workspace{
				GitRemote: identityv1.GitRemote{
					URL:  "https://github.com/org/repo.git",
					Type: "github",
				},
			}

			url, err := svc.getAuthURL(ctx, ws)
			if err != nil {
				t.Fatal(err)
			}
			if url != "https://github.com/org/repo.git" {
				t.Fatalf("expected raw URL, got: %s", url)
			}
		})

		t.Run("github app nil client", func(t *testing.T) {
			t.Parallel()

			svc, _, _ := newTestService(t)
			ctx := t.Context()

			ws := &identityv1.Workspace{
				GitRemote: identityv1.GitRemote{
					URL:            "https://github.com/org/repo.git",
					AuthType:       "github_app",
					InstallationID: 42,
					RepoOwner:      "org",
					RepoName:       "repo",
				},
			}

			url, err := svc.getAuthURL(ctx, ws)
			if err != nil {
				t.Fatal(err)
			}
			if url != "https://github.com/org/repo.git" {
				t.Fatalf("expected raw URL fallback, got: %s", url)
			}
		})
	})

	t.Run("setSyncStatus", func(t *testing.T) {
		t.Parallel()

		svc, wsSvc, orgID := newTestService(t)
		ctx := t.Context()

		ws, err := wsSvc.Create(ctx, orgID, "test-ws", 0)
		if err != nil {
			t.Fatal(err)
		}

		svc.setSyncStatus(ws.ID, "syncing", identityv1.SyncFailure{})

		ws, err = wsSvc.Get(ws.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ws.GitRemote.SyncStatus != "syncing" {
			t.Fatalf("expected syncing, got %s", ws.GitRemote.SyncStatus)
		}

		broke := identityv1.SyncFailure{Operation: "push", Code: "REMOTE_FAILED", Output: "something broke"}
		svc.setSyncStatus(ws.ID, "error", broke)

		ws, err = wsSvc.Get(ws.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ws.GitRemote.SyncStatus != "error" {
			t.Fatalf("expected error, got %s", ws.GitRemote.SyncStatus)
		}
		if !reflect.DeepEqual(ws.GitRemote.LastSyncFailure, broke) {
			t.Fatalf("failure %+v, want %+v", ws.GitRemote.LastSyncFailure, broke)
		}
	})

	t.Run("updateLastSync", func(t *testing.T) {
		t.Parallel()

		svc, wsSvc, orgID := newTestService(t)
		ctx := t.Context()

		ws, err := wsSvc.Create(ctx, orgID, "test-ws", 0)
		if err != nil {
			t.Fatal(err)
		}

		// Set error status first.
		svc.setSyncStatus(ws.ID, "error", identityv1.SyncFailure{Operation: "pull", Code: "REMOTE_FAILED", Output: "old error"})

		// Update should clear error and set idle.
		svc.updateLastSync(ws.ID)

		ws, err = wsSvc.Get(ws.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ws.GitRemote.SyncStatus != "idle" {
			t.Fatalf("expected idle, got %s", ws.GitRemote.SyncStatus)
		}
		if f := ws.GitRemote.LastSyncFailure; !reflect.DeepEqual(f, identityv1.SyncFailure{}) {
			t.Fatalf("expected no failure, got %+v", f)
		}
		if ws.GitRemote.LastSync.IsZero() {
			t.Fatal("expected LastSync to be set")
		}
	})
}
