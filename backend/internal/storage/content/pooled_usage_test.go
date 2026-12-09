// Tests pooled organization and server storage ceilings, release, restart, limit changes, and shutdown on unreadable storage.

package content

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/maruel/ksid"

	"github.com/maruel/mddb/backend/internal/storage"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
)

// poolFixture holds organization A with workspaces a0 and a1, and
// organization B with workspace b0, each holding one page. Organization
// ceilings start practically unlimited and the server ceiling unlimited.
type poolFixture struct {
	t          *testing.T
	svc        *FileStoreService
	cfgDir     string
	orgA, orgB ksid.ID
	// a0, a1, b0.
	stores [3]*WorkspaceFileStore
	pages  [3]ksid.ID
	// shutdown is the callback of every service the fixture creates.
	shutdown func(error)
}

func newPoolFixture(t *testing.T) *poolFixture {
	f := &poolFixture{t: t, cfgDir: t.TempDir(), shutdown: failOnShutdown(t)}
	root := t.TempDir()
	orgs, err := identity.NewOrganizationService(filepath.Join(root, "organizations.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	workspaces, err := identity.NewWorkspaceService(filepath.Join(root, "workspaces.jsonl"), orgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ids [3]ksid.ID
	for i, name := range []string{"A", "B"} {
		org, err := orgs.Create(t.Context(), name, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		n := 2 - i
		for j := range n {
			ws, err := workspaces.Create(t.Context(), org.ID, name+strconv.Itoa(j), 0)
			if err != nil {
				t.Fatal(err)
			}
			ids[2*i+j] = ws.ID
		}
		if i == 0 {
			f.orgA = org.ID
		} else {
			f.orgB = org.ID
		}
	}
	cfg := &storagev1.ServerConfig{JWTSecret: bytes.Repeat([]byte{1}, 32), Quotas: storage.DefaultServerQuotas(false), RateLimits: storage.DefaultRateLimits()}
	cfg.Quotas.MaxTotalStorageBytes = 0
	if f.svc, err = NewFileStoreService(root, git.NewManager(root, "test", "test@test.com"), workspaces, orgs, storage.NewServerSettings(cfg), f.shutdown); err != nil {
		t.Fatal(err)
	}
	f.setOrgLimit(f.orgA, math.MaxInt64/4)
	f.setOrgLimit(f.orgB, math.MaxInt64/4)
	for i, id := range ids {
		if err := f.svc.InitWorkspace(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		if f.stores[i], err = f.svc.GetWorkspaceStore(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		n, err := f.stores[i].CreatePageUnderParent(t.Context(), 0, "Page", "body", git.Author{})
		if err != nil {
			t.Fatal(err)
		}
		f.pages[i] = n.ID
	}
	// Start from a measurement of every page, as after a restart.
	f.restart()
	return f
}

func (f *poolFixture) setOrgLimit(org ksid.ID, limit int64) {
	if _, err := f.svc.orgSvc.Modify(org, func(o *identityv1.Organization) error {
		o.Quotas.MaxTotalStorageBytes = limit
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *poolFixture) setServerLimit(limit int64) {
	if err := f.svc.settings.Update(f.cfgDir, func(next *storagev1.ServerConfig) error {
		next.Quotas.MaxTotalStorageBytes = limit
		return nil
	}, nil); err != nil {
		f.t.Fatal(err)
	}
}

// usage sums the measured content of stores.
func (f *poolFixture) usage(stores ...int) int64 {
	var total int64
	for _, i := range stores {
		u, err := scanUsage(f.stores[i].wsDir)
		if err != nil {
			f.t.Fatal(err)
		}
		total += u.bytes
	}
	return total
}

func (f *poolFixture) save(ctx context.Context, i int, name string, size int) error {
	_, err := f.stores[i].SaveAsset(ctx, f.pages[i], name, bytes.NewReader(make([]byte, size)), int64(size), git.Author{})
	return err
}

// restart replaces the service and its stores, as after a server restart.
func (f *poolFixture) restart() {
	svc, err := NewFileStoreService(f.svc.rootDir, git.NewManager(f.svc.rootDir, "test", "test@test.com"), f.svc.wsSvc, f.svc.orgSvc, f.svc.settings, f.shutdown)
	if err != nil {
		f.t.Fatal(err)
	}
	f.svc = svc
	for i, ws := range f.stores {
		if f.stores[i], err = svc.GetWorkspaceStore(f.t.Context(), ws.id); err != nil {
			f.t.Fatal(err)
		}
	}
}

// quotaScope returns the scope of the ceiling that rejected err, or "" for any other outcome.
func quotaScope(err error) QuotaScope {
	if q, ok := errors.AsType[*QuotaError](err); ok {
		return q.Scope
	}
	return ""
}

func TestStoragePool(t *testing.T) {
	t.Parallel()

	const unit = 1000
	t.Run("a pooled ceiling rejects growth that fits its workspace", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			scope    QuotaScope
			resource string
			// other is the store outside the pool, or -1 when every store shares it.
			other int
			limit func(f *poolFixture)
		}{
			{QuotaScopeOrganization, "organization storage", 2, func(f *poolFixture) { f.setOrgLimit(f.orgA, f.usage(0, 1)+unit) }},
			{QuotaScopeServer, "total storage", -1, func(f *poolFixture) { f.setServerLimit(f.usage(0, 1, 2) + unit) }},
		} {
			t.Run(string(tc.scope), func(t *testing.T) {
				t.Parallel()

				f := newPoolFixture(t)
				tc.limit(f)
				// Growth that reaches the ceiling exactly is admitted.
				if err := f.save(t.Context(), 0, "first.bin", unit); err != nil {
					t.Fatal(err)
				}
				// The workspace's next check measures that write for the pool.
				for _, i := range []int{0, 1} {
					err := f.save(t.Context(), i, "second.bin", 1)
					if q, ok := errors.AsType[*QuotaError](err); !ok || q.Scope != tc.scope || q.Resource != tc.resource {
						t.Fatalf("store %d: %v", i, err)
					}
				}
				if tc.other >= 0 {
					if err := f.save(t.Context(), tc.other, "other.bin", unit); err != nil {
						t.Fatalf("another organization: %v", err)
					}
				}
			})
		}
	})
	t.Run("a failed stream publishes nothing", func(t *testing.T) {
		t.Parallel()

		f := newPoolFixture(t)
		f.setOrgLimit(f.orgA, f.usage(0, 1)+unit)
		for _, src := range []io.Reader{
			&failingReader{err: errors.New("stream failed")},
			io.MultiReader(bytes.NewReader(make([]byte, unit/2)), &failingReader{err: context.Canceled}),
			bytes.NewReader(make([]byte, unit-1)),
		} {
			if _, err := f.stores[0].SaveAsset(t.Context(), f.pages[0], "a.bin", src, unit, git.Author{}); err == nil || quotaScope(err) != "" {
				t.Fatalf("unpublished stream: %v", err)
			}
		}
		if err := f.save(t.Context(), 1, "b.bin", unit); err != nil {
			t.Fatalf("pool after failed streams: %v", err)
		}
	})
	t.Run("deletion releases capacity to another workspace", func(t *testing.T) {
		t.Parallel()

		f := newPoolFixture(t)
		f.setOrgLimit(f.orgA, f.usage(0, 1)+unit)
		if err := f.save(t.Context(), 0, "a.bin", unit); err != nil {
			t.Fatal(err)
		}
		for _, i := range []int{0, 1} {
			if err := f.save(t.Context(), i, "b.bin", unit); quotaScope(err) != QuotaScopeOrganization {
				t.Fatalf("store %d over the pool: %v", i, err)
			}
		}
		if err := f.stores[0].DeleteAsset(t.Context(), f.pages[0], "a.bin", git.Author{}); err != nil {
			t.Fatal(err)
		}
		if err := f.save(t.Context(), 1, "b.bin", unit); err != nil {
			t.Fatalf("freed capacity: %v", err)
		}
	})
	t.Run("a deletion that fails part way is remeasured", func(t *testing.T) {
		t.Parallel()

		if runtime.GOOS == "windows" {
			t.Skip("directory permissions do not deny the owner on Windows")
		}
		f := newPoolFixture(t)
		if err := f.save(t.Context(), 0, "a.bin", unit); err != nil {
			t.Fatal(err)
		}
		child, err := f.stores[0].CreatePageUnderParent(t.Context(), f.pages[0], "Child", "body", git.Author{})
		if err != nil {
			t.Fatal(err)
		}
		// The child's entries cannot be removed, so the walk fails after
		// removing some of the parent's files.
		dir := f.stores[0].pageDir(child.ID, f.pages[0])
		if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // G302: a directory needs its search bit.
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // G302: a directory needs its search bit.
		// The pool is full once workspace 0 measures itself.
		f.setOrgLimit(f.orgA, f.usage(0, 1))
		for _, i := range []int{0, 1} {
			if err := f.save(t.Context(), i, "b.bin", 1); quotaScope(err) != QuotaScopeOrganization {
				t.Fatalf("store %d over the pool: %v", i, err)
			}
		}
		before := f.usage(0)
		if _, err := f.stores[0].DeletePage(t.Context(), f.pages[0], git.Author{}); err == nil {
			t.Fatal("deletion of an unremovable subtree succeeded")
		}
		if f.usage(0) == before {
			t.Fatal("the failed deletion removed nothing, so the test proves nothing")
		}
		if err := f.save(t.Context(), 1, "b.bin", 1); err != nil {
			t.Fatalf("growth into the bytes a failed deletion freed: %v", err)
		}
	})
	t.Run("lowered and raised ceilings apply to the next admission", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			scope QuotaScope
			limit func(f *poolFixture, limit int64)
		}{
			{QuotaScopeOrganization, func(f *poolFixture, n int64) { f.setOrgLimit(f.orgA, n) }},
			{QuotaScopeServer, func(f *poolFixture, n int64) { f.setServerLimit(n + f.usage(2)) }},
		} {
			t.Run(string(tc.scope), func(t *testing.T) {
				t.Parallel()

				f := newPoolFixture(t)
				if err := f.save(t.Context(), 0, "a.bin", 2*unit); err != nil {
					t.Fatal(err)
				}
				tc.limit(f, f.usage(0, 1)-unit)
				if err := f.save(t.Context(), 0, "b.bin", 1); quotaScope(err) != tc.scope {
					t.Fatalf("growth over a lowered ceiling: %v", err)
				}
				// Shrinking and equal replacements stay available over the ceiling.
				if err := f.save(t.Context(), 0, "a.bin", unit); err != nil {
					t.Fatalf("shrinking replacement: %v", err)
				}
				if err := f.save(t.Context(), 0, "a.bin", unit); err != nil {
					t.Fatalf("equal replacement: %v", err)
				}
				tc.limit(f, f.usage(0, 1)+unit)
				if err := f.save(t.Context(), 0, "b.bin", unit); err != nil {
					t.Fatalf("growth under a raised ceiling: %v", err)
				}
			})
		}
	})
	t.Run("restart measures existing content", func(t *testing.T) {
		t.Parallel()

		f := newPoolFixture(t)
		if err := f.save(t.Context(), 0, "a.bin", unit); err != nil {
			t.Fatal(err)
		}
		f.setOrgLimit(f.orgA, f.usage(0, 1)+unit)
		f.restart()
		if err := f.save(t.Context(), 1, "b.bin", unit+1); quotaScope(err) != QuotaScopeOrganization {
			t.Fatalf("growth past restarted pool: %v", err)
		}
		if err := f.save(t.Context(), 1, "b.bin", unit); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a growth check measures external content", func(t *testing.T) {
		t.Parallel()

		f := newPoolFixture(t)
		f.setOrgLimit(f.orgA, f.usage(0, 1)+unit)
		external := filepath.Join(f.stores[0].wsDir, f.pages[0].String(), "external.bin")
		if err := os.WriteFile(external, make([]byte, unit), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, i := range []int{0, 1} {
			if err := f.save(t.Context(), i, "b.bin", 1); quotaScope(err) != QuotaScopeOrganization {
				t.Fatalf("store %d past external usage: %v", i, err)
			}
		}
		if err := os.Remove(external); err != nil {
			t.Fatal(err)
		}
		if err := f.save(t.Context(), 0, "b.bin", 1); err != nil {
			t.Fatalf("growth after an external deletion: %v", err)
		}
		if err := f.save(t.Context(), 1, "b.bin", unit-1); err != nil {
			t.Fatalf("pooled growth after an external deletion: %v", err)
		}
	})
	t.Run("unreadable storage stops the server", func(t *testing.T) {
		t.Parallel()

		if runtime.GOOS == "windows" {
			t.Skip("directory permissions do not deny the owner on Windows")
		}
		// unreadable denies access to workspace 0's first page and returns
		// the prefix of the error that names the workspace.
		unreadable := func(t *testing.T, f *poolFixture) string {
			node := filepath.Join(f.stores[0].wsDir, f.pages[0].String())
			if err := os.Chmod(node, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(node, 0o700) }) //nolint:gosec // G302: a directory needs its search bit.
			return "measure workspace " + f.stores[0].id.String() + " at " + f.stores[0].wsDir + ": "
		}
		t.Run("at startup", func(t *testing.T) {
			t.Parallel()

			f := newPoolFixture(t)
			want := unreadable(t, f)
			_, err := NewFileStoreService(f.svc.rootDir, git.NewManager(f.svc.rootDir, "test", "test@test.com"), f.svc.wsSvc, f.svc.orgSvc, f.svc.settings, f.shutdown)
			if !errors.Is(err, fs.ErrPermission) || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("startup over an unreadable workspace: %v", err)
			}
		})
		for name, op := range map[string]func(t *testing.T, ws *WorkspaceFileStore, page ksid.ID) error{
			"at a growth check": func(t *testing.T, ws *WorkspaceFileStore, _ ksid.ID) error {
				_, err := ws.CreatePageUnderParent(t.Context(), 0, "Other", "body", git.Author{})
				return err
			},
			// The asset is removed; measuring what that freed fails.
			"after a deletion": func(t *testing.T, ws *WorkspaceFileStore, page ksid.ID) error {
				return ws.DeleteAsset(t.Context(), page, "a.bin", git.Author{})
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				f := newPoolFixture(t)
				fatal, shutdown := context.WithCancelCause(t.Context())
				f.shutdown = shutdown
				f.restart()
				page, err := f.stores[0].CreatePageUnderParent(t.Context(), 0, "Readable", "body", git.Author{})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.stores[0].SaveAsset(t.Context(), page.ID, "a.bin", bytes.NewReader(make([]byte, unit)), unit, git.Author{}); err != nil {
					t.Fatal(err)
				}
				want := unreadable(t, f)
				if err := op(t, f.stores[0], page.ID); !errors.Is(err, fs.ErrPermission) {
					t.Fatalf("request over an unreadable workspace: %v", err)
				}
				if err := context.Cause(fatal); !errors.Is(err, fs.ErrPermission) || !strings.HasPrefix(err.Error(), want) {
					t.Fatalf("shutdown cause: %v", err)
				}
			})
		}
	})
	t.Run("hosted import nodes charge the pools", func(t *testing.T) {
		t.Parallel()

		f := newPoolFixture(t)
		f.setOrgLimit(f.orgA, f.usage(0, 1)+unit)
		page := []byte("---\ntitle: \"Imported\"\n---\n\n" + strings.Repeat("x", unit))
		id := ksid.NewID()
		if err := f.stores[1].ImportNode(t.Context(), &ImportedNode{ID: id, New: true, Page: page}); quotaScope(err) != QuotaScopeOrganization {
			t.Fatalf("import over the pool: %v", err)
		}
		if _, err := os.Stat(filepath.Join(f.stores[1].wsDir, id.String())); !os.IsNotExist(err) {
			t.Fatalf("rejected node published: %v", err)
		}
		if err := f.stores[1].ImportNode(t.Context(), &ImportedNode{ID: id, New: true, Page: page[:len(page)-unit/2]}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a pull starts only while the pools have room", func(t *testing.T) {
		t.Parallel()

		for _, backend := range []git.Backend{git.BackendExec, git.BackendGoGit} {
			t.Run(strconv.Itoa(int(backend)), func(t *testing.T) {
				t.Parallel()

				sf := newSyncFixture(t, backend)
				sf.saveAsset(unit)
				sf.commit()
				local := sf.clone(sf.base, func(*storagev1.ResourceQuotas) {})
				before := local.usage()
				setLimit := func(n int64) {
					if _, err := local.ws.pool.orgSvc.Modify(local.ws.org, func(o *identityv1.Organization) error {
						o.Quotas.MaxTotalStorageBytes = n
						return nil
					}); err != nil {
						t.Fatal(err)
					}
				}
				setLimit(before.bytes - 1)
				if _, err := local.ws.Pull(t.Context(), "origin", ""); quotaScope(err) != QuotaScopeOrganization {
					t.Fatalf("pull over the pool: %v", err)
				}
				local.assertUnchanged(before)
				// A pull that starts at the ceiling may overshoot it by what it brings.
				setLimit(before.bytes)
				if changed, err := local.ws.Pull(t.Context(), "origin", ""); err != nil || !changed {
					t.Fatalf("pull at the pool ceiling: changed=%v err=%v", changed, err)
				}
				if after := local.usage(); after.bytes <= before.bytes {
					t.Fatalf("usage %d after the pull, want more than %d", after.bytes, before.bytes)
				}
			})
		}
	})
}

func BenchmarkStoragePool(b *testing.B) {
	// Admit sums the pools while they hold n workspaces.
	b.Run("Admit", func(b *testing.B) {
		for _, n := range []int{1, 10000} {
			b.Run(strconv.Itoa(n), func(b *testing.B) {
				orgs, err := identity.NewOrganizationService(filepath.Join(b.TempDir(), "organizations.jsonl"), nil)
				if err != nil {
					b.Fatal(err)
				}
				org, err := orgs.Create(b.Context(), "Bench", "", 0)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := orgs.Modify(org.ID, func(o *identityv1.Organization) error {
					o.Quotas.MaxTotalStorageBytes = math.MaxInt64 / 2
					return nil
				}); err != nil {
					b.Fatal(err)
				}
				cfg := &storagev1.ServerConfig{}
				cfg.Quotas.MaxTotalStorageBytes = math.MaxInt64 / 2
				p := newStoragePool(orgs, storage.NewServerSettings(cfg), failOnShutdown(b))
				for range n {
					p.workspaces[ksid.NewID()] = pooledWorkspace{org: org.ID, usage: workspaceUsage{bytes: 1000}}
				}
				b.ReportAllocs()
				for b.Loop() {
					if err := p.admit(org.ID, 1000); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	})
}
