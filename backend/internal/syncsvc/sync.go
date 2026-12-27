// Provides background sync operations (push/pull) between workspace git repos and remotes.

package syncsvc

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/githubapp"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/errmap"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

// Service manages push/pull sync operations for workspaces.
type Service struct {
	wsSvc     *identity.WorkspaceService
	fileStore *content.FileStoreService
	githubApp *githubapp.Client // nil if not configured
	rootRepo  *git.RootRepo

	mu      sync.Mutex
	active  map[ksid.ID]struct{}
	timers  map[ksid.ID]*time.Timer
	cancels map[ksid.ID]context.CancelFunc
}

// New creates a new sync service.
func New(wsSvc *identity.WorkspaceService, fileStore *content.FileStoreService, githubApp *githubapp.Client, rootRepo *git.RootRepo) *Service {
	return &Service{
		wsSvc:     wsSvc,
		fileStore: fileStore,
		githubApp: githubApp,
		rootRepo:  rootRepo,
		active:    make(map[ksid.ID]struct{}),
		timers:    make(map[ksid.ID]*time.Timer),
		cancels:   make(map[ksid.ID]context.CancelFunc),
	}
}

// TriggerPush starts an async debounced push for a workspace if GitAutoPush is enabled.
func (s *Service) TriggerPush(wsID ksid.ID) {
	ws, err := s.wsSvc.Get(wsID)
	if err != nil || ws.GitRemote.IsZero() || !ws.Settings.GitAutoPush {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Cancel any existing timer.
	if cancel, ok := s.cancels[wsID]; ok {
		cancel()
	}
	if t, ok := s.timers[wsID]; ok {
		t.Stop()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	s.cancels[wsID] = cancel
	s.timers[wsID] = time.AfterFunc(autoPushDebounce, func() {
		defer cancel()
		if err := s.Push(ctx, wsID); err != nil {
			slog.Error("Auto-push failed", "wsID", wsID, "err", err)
		}
	})
}

// Push pushes workspace changes to the configured remote.
func (s *Service) Push(ctx context.Context, wsID ksid.ID) error {
	if !s.tryAcquire(wsID) {
		return nil // another sync in progress
	}
	defer s.release(wsID)

	ws, err := s.wsSvc.Get(wsID)
	if err != nil {
		return err
	}
	if ws.GitRemote.IsZero() {
		return errors.New("no remote configured")
	}

	s.setSyncStatus(wsID, "syncing", identityv1.SyncFailure{})

	wsStore, err := s.fileStore.GetWorkspaceStore(ctx, wsID)
	if err != nil {
		s.setSyncStatus(wsID, "error", syncFailure(opPush, err))
		return fmt.Errorf("get workspace store: %w", err)
	}
	repo := wsStore.Repo()

	url, err := s.getAuthURL(ctx, ws)
	if err != nil {
		s.setSyncStatus(wsID, "error", syncFailure(opPush, err))
		return err
	}

	if err := repo.SetRemote(ctx, "origin", url); err != nil {
		s.setSyncStatus(wsID, "error", syncFailure(opPush, err))
		return fmt.Errorf("set remote: %w", err)
	}

	branch := ws.GitRemote.Branch
	if err := repo.Push(ctx, "origin", branch); err != nil {
		s.setSyncStatus(wsID, "error", syncFailure(opPush, err))
		return fmt.Errorf("push: %w", err)
	}

	s.updateLastSync(wsID)
	return nil
}

// Pull syncs the remote branch into the workspace; [content.WorkspaceFileStore.Pull]
// defines when it is refused. A failure sets the sync status to "conflict" or
// "error" with the failure's cause and leaves LastSync unchanged.
func (s *Service) Pull(ctx context.Context, wsID ksid.ID) error {
	if !s.tryAcquire(wsID) {
		return nil
	}
	defer s.release(wsID)

	ws, err := s.wsSvc.Get(wsID)
	if err != nil {
		return err
	}
	if ws.GitRemote.IsZero() {
		return errors.New("no remote configured")
	}

	s.setSyncStatus(wsID, "syncing", identityv1.SyncFailure{})

	wsStore, err := s.fileStore.GetWorkspaceStore(ctx, wsID)
	if err != nil {
		s.setSyncStatus(wsID, "error", syncFailure(opPull, err))
		return fmt.Errorf("get workspace store: %w", err)
	}
	url, err := s.getAuthURL(ctx, ws)
	if err != nil {
		s.setSyncStatus(wsID, "error", syncFailure(opPull, err))
		return err
	}

	if err := wsStore.Repo().SetRemote(ctx, "origin", url); err != nil {
		s.setSyncStatus(wsID, "error", syncFailure(opPull, err))
		return fmt.Errorf("set remote: %w", err)
	}

	branch := ws.GitRemote.Branch
	changed, pullErr := wsStore.Pull(ctx, "origin", branch)
	if changed || pullErr != nil {
		s.fileStore.InvalidateWorkspaceStore(wsID)
	}
	err = pullErr
	if err != nil {
		failure := syncFailure(opPull, err)
		if failure.Code == string(dto.ErrorCodeConflict) {
			s.setSyncStatus(wsID, "conflict", failure)
		} else {
			s.setSyncStatus(wsID, "error", failure)
		}
		return fmt.Errorf("pull: %w", err)
	}

	s.updateLastSync(wsID)
	return nil
}

// getAuthURL returns the remote URL with authentication injected.
func (s *Service) getAuthURL(ctx context.Context, ws *identityv1.Workspace) (string, error) {
	remote := &ws.GitRemote

	if remote.AuthType == "github_app" && s.githubApp != nil {
		token, _, err := s.githubApp.GetInstallationToken(ctx, remote.InstallationID)
		if err != nil {
			return "", fmt.Errorf("get installation token: %w", err)
		}
		url := fmt.Sprintf("https://x-access-token:%s@github.com/%s/%s.git", token, remote.RepoOwner, remote.RepoName)
		return url, nil
	}

	url := remote.URL
	if remote.AuthType == "token" && remote.Token != "" {
		url = git.InjectTokenInURL(url, remote.Token, remote.Type)
	}
	return url, nil
}

func (s *Service) tryAcquire(wsID ksid.ID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.active[wsID]; ok {
		return false
	}
	s.active[wsID] = struct{}{}
	return true
}

func (s *Service) release(wsID ksid.ID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.active, wsID)
}

// Sync operations that a [identityv1.SyncFailure] names.
const (
	opPush = "push"
	opPull = "pull"
)

// syncFailure returns the cause of a sync operation op that failed with err:
// the code and details of [errmap.Of] err, and, for a remote or a merge
// conflict, the Git output that diagnoses it.
func syncFailure(op string, err error) identityv1.SyncFailure {
	e := errmap.Of(err)
	f := identityv1.SyncFailure{Operation: op, Code: string(e.Code), Details: jsonDetails(e.Details)}
	if e.Code == dto.ErrorCodeRemoteFailed || e.Code == dto.ErrorCodeConflict {
		f.Output = err.Error()
	}
	return f
}

// jsonDetails returns details as JSON decodes them, the form that
// [identityv1.SyncFailure] Details holds, or nil when they do not encode.
func jsonDetails(details map[string]any) map[string]any {
	if len(details) == 0 {
		return nil
	}
	b, err := json.Marshal(details)
	var out map[string]any
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	if err != nil {
		slog.Error("Failed to encode sync failure details", "err", err)
		return nil
	}
	return out
}

func (s *Service) setSyncStatus(wsID ksid.ID, status string, failure identityv1.SyncFailure) {
	if _, err := s.wsSvc.Modify(wsID, func(ws *identityv1.Workspace) error {
		ws.GitRemote.SyncStatus = status
		ws.GitRemote.LastSyncError = ""
		ws.GitRemote.LastSyncFailure = failure
		return nil
	}); err != nil {
		slog.Error("Failed to update sync status", "wsID", wsID, "err", err)
	}
}

func (s *Service) updateLastSync(wsID ksid.ID) {
	if _, err := s.wsSvc.Modify(wsID, func(ws *identityv1.Workspace) error {
		ws.GitRemote.SyncStatus = "idle"
		ws.GitRemote.LastSyncError = ""
		ws.GitRemote.LastSyncFailure = identityv1.SyncFailure{}
		ws.GitRemote.LastSync = apidto.Now()
		return nil
	}); err != nil {
		slog.Error("Failed to update last sync", "wsID", wsID, "err", err)
	}
}

const autoPushDebounce = 5 * time.Second
