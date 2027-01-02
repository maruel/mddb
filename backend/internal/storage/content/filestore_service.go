// Manages workspace storage, pooled usage, and effective quota caches from published settings.

// Package content provides versioned file storage for the mddb system.
package content

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"

	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	"github.com/maruel/mddb/backend/internal/utils"
)

// FileStoreService manages versioned file storage for all workspaces.
// Each workspace has its own WorkspaceFileStore instance.
// Global operations (org quotas, workspace initialization) are handled here.
type FileStoreService struct {
	rootDir  string
	git      *git.Manager
	wsSvc    *identity.WorkspaceService
	orgSvc   *identity.OrganizationService
	settings *storage.ServerSettings
	pool     *storagePool

	mu           sync.RWMutex
	serverQuotas storagev1.ResourceQuotas
	stores       map[ksid.ID]*WorkspaceFileStore // wsID -> WorkspaceFileStore
}

// NewFileStoreService creates a versioned file store service.
// gitMgr is required - all operations are versioned.
// wsSvc provides quota limits for workspaces.
// orgSvc provides quota limits for organizations.
// settings provides published server resource quotas for effective quota computation.
//
// It measures every workspace and fails when one cannot be read. Afterwards,
// a workspace measurement or a DataDirectoryUsage walk that cannot read
// storage calls shutdown with the cause, and the call that hit the failure
// returns it too. shutdown must stop the server gracefully; it may be called
// concurrently and more than once. One unreadable entry thus stops the server
// for every tenant until an operator fixes it; see storagePool.
func NewFileStoreService(rootDir string, gitMgr *git.Manager, wsSvc *identity.WorkspaceService, orgSvc *identity.OrganizationService, settings *storage.ServerSettings, shutdown func(error)) (*FileStoreService, error) {
	if gitMgr == nil {
		return nil, errors.New("git manager is required")
	}
	if wsSvc == nil {
		return nil, errors.New("workspace service is required")
	}
	if orgSvc == nil {
		return nil, errors.New("organization service is required")
	}
	if settings == nil {
		return nil, errors.New("server settings is required")
	}
	if shutdown == nil {
		return nil, errors.New("shutdown is required")
	}
	if err := os.MkdirAll(rootDir, 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for user data directories
		return nil, fmt.Errorf("failed to create root directory: %w", err)
	}

	svc := &FileStoreService{
		rootDir:      rootDir,
		git:          gitMgr,
		wsSvc:        wsSvc,
		orgSvc:       orgSvc,
		settings:     settings,
		pool:         newStoragePool(orgSvc, settings, shutdown),
		serverQuotas: settings.Snapshot().Quotas.ResourceQuotas,
		stores:       make(map[ksid.ID]*WorkspaceFileStore),
	}
	// No store exists yet, so no application writer can race the measurement.
	for ws := range wsSvc.Iter(0) {
		if _, err := svc.pool.measure(ws.ID, ws.OrganizationID, filepath.Join(rootDir, ws.ID.String())); err != nil {
			return nil, err
		}
	}
	return svc, nil
}

// ReconcileHistory discovers published workspaces before serving requests. Missing
// Git metadata degrades health and is retried without initializing new history.
func (svc *FileStoreService) ReconcileHistory(ctx context.Context) error {
	for ws := range svc.wsSvc.Iter(0) {
		if _, err := svc.git.WorkspaceRepo(ctx, ws.ID.String(), false); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.ErrorContext(ctx, "Published workspace history is unavailable", "err", err)
		}
	}
	return ctx.Err()
}

// HasPendingHistory reports workspace history health independently of store caches.
func (svc *FileStoreService) HasPendingHistory() bool { return svc.git.HasPendingChanges() }

// RunCommitRecovery owns workspace history retries until its caller cancels.
func (svc *FileStoreService) RunCommitRecovery(ctx context.Context) { svc.git.RunCommitRecovery(ctx) }

// GetWorkspaceStore returns a WorkspaceFileStore for the given workspace.
// Creates and caches the store on first access.
func (svc *FileStoreService) GetWorkspaceStore(ctx context.Context, wsID ksid.ID) (*WorkspaceFileStore, error) {
	if wsID.IsZero() {
		return nil, errWSIDRequired
	}

	current := svc.settings.Snapshot().Quotas.ResourceQuotas

	// Fast path: a quota change invalidates the cache before it can be reused.
	svc.mu.RLock()
	if store, ok := svc.stores[wsID]; ok && svc.serverQuotas == current {
		svc.mu.RUnlock()
		return store, nil
	}
	svc.mu.RUnlock()

	// Slow path: load and cache
	svc.mu.Lock()
	defer svc.mu.Unlock()

	if svc.serverQuotas != current {
		clear(svc.stores)
		svc.serverQuotas = current
	}

	// Double-check after acquiring lock
	if store, ok := svc.stores[wsID]; ok {
		return store, nil
	}

	// Fetch workspace config and git repo
	ws, err := svc.wsSvc.Get(wsID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace: %w", err)
	}

	org, err := svc.orgSvc.Get(ws.OrganizationID)
	if err != nil {
		return nil, fmt.Errorf("failed to get organization: %w", err)
	}

	repo, err := svc.git.WorkspaceRepo(ctx, wsID.String(), false)
	if err != nil {
		return nil, fmt.Errorf("failed to get git repo: %w", err)
	}

	// Compute effective quotas from server, org, and workspace layers.
	effective := storage.EffectiveQuotas(current, org.Quotas.ResourceQuotas, ws.Quotas)

	wsDir := filepath.Join(svc.rootDir, wsID.String())
	store := newWorkspaceFileStore(wsDir, wsID, ws.OrganizationID, repo, &effective, svc.pool)
	svc.stores[wsID] = store

	// Backlinks build their content index on demand.

	return store, nil
}

// InvalidateWorkspaceStore removes a cached workspace store so that
// the next GetWorkspaceStore call recomputes effective quotas.
func (svc *FileStoreService) InvalidateWorkspaceStore(wsID ksid.ID) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	delete(svc.stores, wsID)
}

// InitWorkspace initializes storage for a new workspace.
// Creates the workspace directory structure and initializes git.
func (svc *FileStoreService) InitWorkspace(ctx context.Context, wsID ksid.ID) error {
	if wsID.IsZero() {
		return errWSIDRequired
	}
	wsDir := filepath.Join(svc.rootDir, wsID.String())
	pagesDir := filepath.Join(wsDir, "pages")
	if err := os.MkdirAll(pagesDir, 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for data directories
		return fmt.Errorf("failed to create workspace directory: %w", err)
	}

	// Getting the repo initializes git if needed
	repo, err := svc.git.WorkspaceRepo(ctx, wsID.String(), true)
	if err != nil {
		return fmt.Errorf("failed to initialize git repo for workspace %s: %w", wsID, err)
	}

	// Write embedded static files (AGENTS.md, etc.) to the workspace.
	written, err := storage.WriteWorkspaceStaticFiles(wsDir)
	if err != nil {
		return fmt.Errorf("failed to write workspace static files: %w", err)
	}

	// Commit static files using default author.
	if len(written) > 0 {
		if err := repo.CommitTx(ctx, git.Author{}, func() (string, []string, error) {
			return "initial: add static files", written, nil
		}); err != nil {
			return fmt.Errorf("failed to commit static files: %w", err)
		}
	}
	return nil
}

// DiscardWorkspace removes storage for a workspace that was never published to a member.
func (svc *FileStoreService) DiscardWorkspace(wsID ksid.ID) error {
	if wsID.IsZero() {
		return errWSIDRequired
	}
	svc.InvalidateWorkspaceStore(wsID)
	svc.git.ForgetRepo(wsID.String())
	err := os.RemoveAll(filepath.Join(svc.rootDir, wsID.String()))
	svc.pool.remove(wsID)
	return err
}

// PooledUsage reports the logical bytes that the server storage ceiling
// checks growth against: the sum of each workspace's last measurement.
func (svc *FileStoreService) PooledUsage() int64 {
	return svc.pool.total()
}

// DataDirectoryUsage sums the data directory's raw size in one walk; it
// follows no links.
type DataDirectoryUsage struct {
	// All counts every entry that is not a directory, including Git history,
	// staging, and server tables.
	All int64
	// OutsideGit omits entries below .git directories.
	OutsideGit int64
}

// DataDirectoryUsage walks the data directory. An entry it cannot read stops
// the server; see NewFileStoreService.
func (svc *FileStoreService) DataDirectoryUsage() (DataDirectoryUsage, error) {
	var u DataDirectoryUsage
	// Windows refuses to list a directory that another process is deleting.
	err := utils.RetryInUse(func() error {
		u = DataDirectoryUsage{}
		return filepath.WalkDir(svc.rootDir, func(p string, d fs.DirEntry, err error) error {
			var info fs.FileInfo
			if err == nil {
				if d.IsDir() {
					return nil
				}
				info, err = d.Info()
			}
			// An entry removed during the walk holds nothing.
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			u.All += info.Size()
			if rel, err := filepath.Rel(svc.rootDir, filepath.Dir(p)); err == nil && !slices.Contains(strings.Split(filepath.ToSlash(rel), "/"), ".git") {
				u.OutsideGit += info.Size()
			}
			return nil
		})
	})
	if err != nil {
		err = fmt.Errorf("walk data directory: %w", err)
		svc.pool.shutdown(err)
		return DataDirectoryUsage{}, err
	}
	return u, nil
}

// RootDir returns the root directory for all workspace storage.
func (svc *FileStoreService) RootDir() string {
	return svc.rootDir
}

// page is an internal type for reading/writing page markdown files.
type page struct {
	title    string
	content  string
	created  apidto.Time
	modified apidto.Time
	tags     []string
	icon     string // emoji character or MDI icon name
	cover    string // asset filename used as cover image
}
