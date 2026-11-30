// Defines git repositories, their manager, pull conflicts, and bounded saved-file version identities.

package git

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// InjectTokenInURL injects an authentication token into a git remote URL.
// Supports GitHub (x-access-token) and GitLab (oauth2) URL patterns.
func InjectTokenInURL(remoteURL, token, remoteType string) string {
	if token == "" {
		return remoteURL
	}
	switch {
	case strings.Contains(remoteURL, "github.com") || remoteType == "github":
		return strings.Replace(remoteURL, "https://github.com", fmt.Sprintf("https://x-access-token:%s@github.com", token), 1)
	case strings.Contains(remoteURL, "gitlab.com") || remoteType == "gitlab":
		return strings.Replace(remoteURL, "https://gitlab.com", fmt.Sprintf("https://oauth2:%s@gitlab.com", token), 1)
	default:
		return remoteURL
	}
}

// Repository is the interface for git operations on a single repository.
type Repository interface {
	// FS returns a read-only filesystem view of the repository's working directory.
	FS() fs.FS
	// FSAtCommit returns a read-only filesystem view at a specific commit.
	FSAtCommit(ctx context.Context, hash string) fs.FS
	// ReadTx executes a saved-file snapshot read under the mutation gate.
	// It does not refresh or require Git metadata. The callback must not call repository methods.
	// SavedFiles is valid only during the callback and tracks repository-owned saved-file mutations.
	ReadTx(ctx context.Context, fn func(*SavedFiles) error) error
	// WriteTx serializes imported saved-file replacements without recording history.
	// It invalidates file versions even after a partial failed write.
	WriteTx(ctx context.Context, fn func() error) error
	// CommitTx executes fn while holding a lock and commits the returned files atomically.
	// If fn returns an error or no files, no commit is made.
	CommitTx(ctx context.Context, author Author, fn func() (msg string, files []string, err error)) error
	// CommitCount returns the total number of commits in the repository.
	CommitCount(ctx context.Context) (int, error)
	// GetHistory returns commit history for a specific path, limited to n commits.
	// n is capped at 1000. If n <= 0, defaults to 1000.
	GetHistory(ctx context.Context, path string, n int) ([]*Commit, error)
	// GetFileAtCommit retrieves the content of a file at a specific commit.
	GetFileAtCommit(ctx context.Context, hash, filePath string) ([]byte, error)
	// SetRemote adds or updates a remote in the repository.
	// If url is empty, the remote is removed.
	SetRemote(ctx context.Context, name, url string) error
	// Push pushes changes to a remote repository.
	Push(ctx context.Context, remoteName, branch string) error
	// Fetch fetches from a remote repository.
	Fetch(ctx context.Context, remoteName, branch string) error
	// Pull fetches branch from a remote and moves HEAD to it: a fast-forward,
	// or, when histories diverged, a merge commit of both; the go-git backend
	// only fast-forwards. Before HEAD, index or working tree change, it
	// refuses a symbolic link or submodule among the entries that differ
	// between HEAD and the fetched branch. A *ConflictError or a refusal keeps
	// the fetched objects and remote-tracking branch and leaves HEAD, index and
	// working tree unchanged. changed reports that HEAD moved.
	Pull(ctx context.Context, remoteName, branch string) (changed bool, err error)
}

// ConflictError reports that a pull's histories diverged with conflicting
// changes, so it cannot merge them.
type ConflictError struct {
	Err error
}

// Error describes the conflict.
func (e *ConflictError) Error() string { return fmt.Sprintf("merge conflicts detected: %v", e.Err) }

// Unwrap returns the Git failure.
func (e *ConflictError) Unwrap() error { return e.Err }

// FileVersion identifies one saved-file generation. Immutable.
// Tokens remain distinct across eviction and repository reopenings.
type FileVersion byte

// SavedFiles tracks bounded file generations under the repository mutation gate.
// Arbitrary external in-place writers are outside the saved-file transaction contract.
// A version may be discarded at any time; equality proves freshness, inequality
// requires re-reading. No file content or serialized cache is retained here.
type SavedFiles struct {
	versions map[string]*FileVersion
}

// Version returns a token for a repository-relative file during ReadTx.
func (s *SavedFiles) Version(path string) *FileVersion {
	path = filepath.ToSlash(filepath.Clean(path))
	if v := s.versions[path]; v != nil {
		return v
	}
	if len(s.versions) >= 128 {
		clear(s.versions)
	}
	if s.versions == nil {
		s.versions = make(map[string]*FileVersion)
	}
	v := new(FileVersion)
	s.versions[path] = v
	return v
}

func (s *SavedFiles) invalidate(paths []string, all bool) {
	if all {
		clear(s.versions)
		return
	}
	for file := range s.versions {
		for _, path := range paths {
			path = filepath.ToSlash(filepath.Clean(path))
			if file == path || strings.HasPrefix(file, path+"/") || strings.HasPrefix(path, file+"/") {
				delete(s.versions, file)
				break
			}
		}
	}
}

// Backend selects which git implementation to use.
type Backend int

const (
	// BackendExec uses the git CLI via os/exec (default).
	BackendExec Backend = iota
	// BackendGoGit uses go-git (pure Go, no git binary needed).
	BackendGoGit
)

// Manager creates and caches git repositories.
type Manager struct {
	rootDir      string
	defaultName  string
	defaultEmail string
	backend      Backend
	mu           contextGate
	repos        sync.Map // path -> Repository
	workspaces   sync.Map // path -> *workspaceRepo
	unavailable  sync.Map // path -> struct{}
}

// NewManager creates a new git repository manager using the exec backend.
func NewManager(rootDir, defaultName, defaultEmail string) *Manager {
	return NewManagerWithBackend(rootDir, defaultName, defaultEmail, BackendExec)
}

// NewManagerWithBackend creates a new git repository manager with the given backend.
func NewManagerWithBackend(rootDir, defaultName, defaultEmail string, backend Backend) *Manager {
	if defaultName == "" {
		defaultName = "mddb"
	}
	if defaultEmail == "" {
		defaultEmail = "mddb@localhost"
	}
	return &Manager{
		rootDir:      rootDir,
		defaultName:  defaultName,
		defaultEmail: defaultEmail,
		backend:      backend,
		mu:           make(contextGate, 1),
	}
}

// Repo returns or creates a repository for the given subdirectory.
// The subdir is relative to the manager's root directory.
func (m *Manager) Repo(ctx context.Context, subdir string) (Repository, error) {
	if err := m.mu.LockContext(ctx); err != nil {
		return nil, err
	}
	defer m.mu.Unlock()
	if r, ok := m.workspaces.Load(filepath.Join(m.rootDir, subdir)); ok {
		return r.(*workspaceRepo), nil
	}
	return m.repoLocked(ctx, subdir)
}

func (m *Manager) repoLocked(ctx context.Context, subdir string) (Repository, error) {
	dir := filepath.Join(m.rootDir, subdir)
	if r, ok := m.repos.Load(dir); ok {
		return r.(Repository), nil
	}

	var r Repository
	var err error
	switch m.backend {
	case BackendGoGit:
		r, err = newGoGitRepo(ctx, dir, m.defaultName, m.defaultEmail)
	default:
		r, err = newExecRepo(ctx, dir, m.defaultName, m.defaultEmail)
	}
	if err != nil {
		return nil, err
	}

	m.repos.Store(dir, r)
	return r, nil
}

// ForgetRepo removes a repository from the cache after its directory is discarded.
func (m *Manager) ForgetRepo(subdir string) {
	dir := filepath.Join(m.rootDir, subdir)
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.workspaces.LoadAndDelete(dir); ok {
		r := r.(*workspaceRepo)
		r.mu.Lock()
		r.retired = true
		r.pending.Store(false)
		r.mu.Unlock()
	}
	m.unavailable.Delete(dir)
	m.repos.Delete(dir)
}

// WorkspaceRepo returns the shared history owner for a workspace. Only explicit
// creation may initialize Git; published storage must retain its existing metadata.
func (m *Manager) WorkspaceRepo(ctx context.Context, subdir string, create bool) (Repository, error) {
	if err := m.mu.LockContext(ctx); err != nil {
		return nil, err
	}
	defer m.mu.Unlock()
	return m.workspaceRepoLocked(ctx, subdir, create)
}

func (m *Manager) workspaceRepoLocked(ctx context.Context, subdir string, create bool) (Repository, error) {
	dir := filepath.Join(m.rootDir, subdir)
	if r, ok := m.workspaces.Load(dir); ok {
		return r.(*workspaceRepo), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !create {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			m.unavailable.Store(dir, struct{}{})
			return nil, fmt.Errorf("workspace history unavailable: %w", err)
		}
	}
	raw, err := m.repoLocked(ctx, subdir)
	if err != nil {
		m.unavailable.Store(dir, struct{}{})
		return nil, err
	}
	r := &workspaceRepo{Repository: raw, dir: dir, mu: make(contextGate, 1)}
	r.pending.Store(true)
	m.workspaces.Store(dir, r)
	m.unavailable.Delete(dir)
	// Discover dirty state before serving, without holding a request-owned lock.
	r.mu.Lock()
	err = r.recoverLocked(ctx)
	r.mu.Unlock()
	if err != nil {
		slog.ErrorContext(ctx, "Failed to reconcile workspace history", "err", err)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return r, nil
}

// HasPendingChanges reports degraded workspace history without waiting for Git.
func (m *Manager) HasPendingChanges() bool {
	pending := false
	m.unavailable.Range(func(_, _ any) bool { pending = true; return false })
	if pending {
		return true
	}
	m.workspaces.Range(func(_, value any) bool { pending = value.(*workspaceRepo).pending.Load(); return !pending })
	return pending
}

// RunCommitRecovery retries current saved workspace snapshots on a bounded cadence.
// The caller owns this worker and must cancel and wait for it at shutdown.
func (m *Manager) RunCommitRecovery(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		// Do not wait behind request construction or writes during shutdown.
		if m.mu.TryLock() {
			m.unavailable.Range(func(key, _ any) bool {
				subdir, err := filepath.Rel(m.rootDir, key.(string))
				if err == nil {
					attempt, cancel := context.WithTimeout(ctx, 5*time.Minute)
					_, err = m.workspaceRepoLocked(attempt, subdir, false)
					cancel()
				}
				if err != nil && ctx.Err() == nil {
					slog.ErrorContext(ctx, "Workspace history remains unavailable", "err", err)
				}
				return ctx.Err() == nil
			})
			m.mu.Unlock()
		}
		m.workspaces.Range(func(_, value any) bool {
			r := value.(*workspaceRepo)
			if r.pending.Load() && r.mu.TryLock() {
				if !r.retired {
					attempt, cancel := context.WithTimeout(ctx, 5*time.Minute)
					err := r.recoverLocked(attempt)
					cancel()
					if err != nil && ctx.Err() == nil {
						slog.ErrorContext(ctx, "Failed to recover workspace history", "err", err)
					}
				}
				r.mu.Unlock()
			}
			return ctx.Err() == nil
		})
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// contextGate serializes repository lifecycle operations while allowing queued
// read, initialization, and remote callers to stop with their owners.
type contextGate chan struct{}

func (g contextGate) Lock() { g <- struct{}{} }
func (g contextGate) LockContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case g <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (g contextGate) TryLock() bool {
	select {
	case g <- struct{}{}:
		return true
	default:
		return false
	}
}
func (g contextGate) Unlock() { <-g }

// Author identifies who made a change for git commits.
type Author struct {
	Name  string
	Email string
}

// Commit represents a commit in git history.
type Commit struct {
	Hash           string    `json:"hash"`
	Message        string    `json:"message"` // Subject line.
	Body           string    `json:"body"`    // Commit body (may be empty).
	Author         string    `json:"author"`
	AuthorEmail    string    `json:"author_email"`
	AuthorDate     time.Time `json:"author_date"`
	Committer      string    `json:"committer"`
	CommitterEmail string    `json:"committer_email"`
	CommitDate     time.Time `json:"commit_date"`
}

// commitDir implements fs.File for a directory in a commit.
type commitDir struct {
	fs   *commitFS
	name string
}

func (d *commitDir) Stat() (fs.FileInfo, error) {
	return &dirInfo{name: filepath.Base(d.name)}, nil
}

func (d *commitDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.name, Err: fs.ErrInvalid}
}

func (d *commitDir) Close() error {
	return nil
}

// dirInfo implements fs.FileInfo for a directory.
type dirInfo struct {
	name string
}

func (d *dirInfo) Name() string       { return d.name }
func (d *dirInfo) Size() int64        { return 0 }
func (d *dirInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o755 }
func (d *dirInfo) ModTime() time.Time { return time.Time{} }
func (d *dirInfo) IsDir() bool        { return true }
func (d *dirInfo) Sys() any           { return nil }

// memFile implements fs.File for an in-memory file.
type memFile struct {
	name   string
	data   []byte
	offset int
}

func (f *memFile) Stat() (fs.FileInfo, error) {
	return &fileInfo{name: f.name, size: int64(len(f.data))}, nil
}

// TODO: Read returns fs.ErrClosed at the end of valid content instead of
// io.EOF, so io.ReadAll and fs.ReadFile report an error for a complete read.
// Return io.EOF.
func (f *memFile) Read(b []byte) (int, error) {
	if f.offset >= len(f.data) {
		return 0, &fs.PathError{Op: "read", Path: f.name, Err: fs.ErrClosed}
	}
	n := copy(b, f.data[f.offset:])
	f.offset += n
	return n, nil
}

func (f *memFile) Close() error {
	return nil
}

// fileInfo implements fs.FileInfo for a file.
type fileInfo struct {
	name string
	size int64
}

func (f *fileInfo) Name() string       { return f.name }
func (f *fileInfo) Size() int64        { return f.size }
func (f *fileInfo) Mode() fs.FileMode  { return 0o644 }
func (f *fileInfo) ModTime() time.Time { return time.Time{} }
func (f *fileInfo) IsDir() bool        { return false }
func (f *fileInfo) Sys() any           { return nil }
