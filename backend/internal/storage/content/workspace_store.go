// Owns quota-checked page, record, hosted-import, and sync-pull mutations, conditional writes, discovery, and canonical snapshots.

package content

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"

	"github.com/maruel/ksid"

	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/mddb/backend/internal/jsonldb"
	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/utils"
)

// relativeLinkRe matches markdown links ending in /index.md (relative file paths on disk).
// Group 1: link text, Group 2: relative href ending in /index.md.
var relativeLinkRe = regexp.MustCompile(`\[([^\]]*)\]\(([^)]+/index\.md)\)`)

// WorkspaceFileStore is a versioned file storage system for a single workspace.
// All mutations are committed to git.
// Storage model: Each page (document or table) is an ID-based directory within the workspace.
//   - Pages: ID directory containing index.md with YAML front matter.
//   - Tables: ID directory containing metadata.json, data.jsonl, or both; classifyNode decides.
//   - Assets: files within each page's directory namespace.
type WorkspaceFileStore struct {
	wsDir        string                    // Pre-computed: rootDir/wsID
	id, org      ksid.ID                   // The workspace and its organization. Immutable.
	repo         git.Repository            // Cached git repository
	quotas       *storagev1.ResourceQuotas // Effective quotas (min of server/org/ws)
	pool         *storagePool              // Measured workspace and pooled usage. Immutable.
	mu           sync.RWMutex              // Protects ancestry and discovery indexes
	cache        map[ksid.ID]ksid.ID       // path identity -> parent, including retained containers
	pathChildren map[ksid.ID][]ksid.ID
	discoverable map[ksid.ID]struct{}
	indexParents map[ksid.ID]ksid.ID // Published ancestry; legacy refreshes never mutate it.
	indexReady   bool
	nodeIDs      []ksid.ID
	childIDs     map[ksid.ID][]ksid.ID
	links        linkCache // In-memory backlink index

	titlesMu     sync.Mutex // Protects importTitles
	importTitles importTitles

	// snapshotRevisions is bounded and protected by the repository mutation gate.
	snapshotRevisions map[ksid.ID]snapshotRevision
}

// newWorkspaceFileStore creates a store for workspace id of organization org.
// This is called internally by FileStoreService.GetWorkspaceStore.
func newWorkspaceFileStore(wsDir string, id, org ksid.ID, repo git.Repository, quotas *storagev1.ResourceQuotas, pool *storagePool) *WorkspaceFileStore {
	return &WorkspaceFileStore{
		wsDir:        wsDir,
		id:           id,
		org:          org,
		repo:         repo,
		quotas:       quotas,
		pool:         pool,
		cache:        make(map[ksid.ID]ksid.ID),
		pathChildren: make(map[ksid.ID][]ksid.ID),
		discoverable: make(map[ksid.ID]struct{}),
	}
}

// ImportNode admits and publishes one hosted-import node: index.md,
// metadata.json, data.jsonl with its schema header and every record, and the
// node's downloaded assets, which StageAsset streamed into private staging
// first.
//
// Admission happens once, before anything is written: the node's page and
// table slots, its column and record counts, and its incoming size, the sum of
// its files, records and assets, checked as for any growing write; see
// admitGrowth. A node that creates no page or table and writes no more bytes
// than the files it replaces hold is not checked, so a re-import stays usable
// over a lowered limit. StageAsset already bounded each asset by the asset
// ceiling. A refused node publishes nothing and leaves no new directory. The
// caller owns the staged assets and discards whatever this call did not
// publish. A filesystem failure can leave part of a node published; the node's
// files precede its assets, so a partial node stays discoverable, and the
// error reports it.
//
// Every published node is retained progress, so an interrupted or refused
// import keeps the nodes published before it. Imports record no history: the
// repository's recovery worker commits saved nodes later, and a node awaiting
// that recovery is already retained content and usage. Existing-page snapshots
// refresh immediately; new-node discovery is published when the importer
// retires workspace indexes after completion or failure. Ordinary document
// edits must use revision-conditional UpdatePage or AppendPage.
func (ws *WorkspaceFileStore) ImportNode(ctx context.Context, n *ImportedNode) error {
	if n.Page == nil && n.Metadata == nil && n.Table == nil && len(n.Assets) == 0 {
		return nil
	}
	return ws.repo.WriteTx(ctx, func() (err error) {
		var parent ksid.ID
		if !n.New {
			parent = ws.getParent(n.ID)
		}
		dir := ws.pageDir(n.ID, parent)
		pagePath, metadataPath, recordsPath := filepath.Join(dir, "index.md"), filepath.Join(dir, "metadata.json"), filepath.Join(dir, "data.jsonl")
		// old is what the files this node writes hold now.
		oldPage, hasPage, err := storedFile(pagePath)
		if err != nil {
			return err
		}
		oldMetadata, hasMetadata, err := storedFile(metadataPath)
		if err != nil {
			return err
		}
		oldRecords, hasRecords, err := storedFile(recordsPath)
		if err != nil {
			return err
		}
		pages, tables, size, old := 0, 0, int64(len(n.Page)+len(n.Metadata)), int64(0)
		if n.Page != nil {
			old += oldPage
			if !hasPage {
				pages = 1
			}
		}
		if n.Metadata != nil {
			old += oldMetadata
		}
		if (n.Metadata != nil || n.Table != nil) && !hasMetadata && !hasRecords {
			tables = 1
		}
		assetPaths := make([]string, len(n.Assets))
		for i, a := range n.Assets {
			if assetPaths[i], err = ws.assetPath(n.ID, parent, a.Name); err != nil {
				return err
			}
			b, err := fileBytes(assetPaths[i])
			if err != nil {
				return err
			}
			size += a.File.Size
			old += b
		}
		var table *jsonldb.Table[*contentv1.DataRecord]
		if n.Table != nil {
			if table, err = jsonldb.NewTable[*contentv1.DataRecord](recordsPath, nil); err != nil {
				return fmt.Errorf("open records: %w", err)
			}
			before, err := countColumns(table.Properties())
			if err != nil {
				return err
			}
			after, err := countColumns(n.Table.Properties)
			if err != nil {
				return err
			}
			if err := quotaGrowth("columns per table", int64(before), int64(after), int64(ws.quotas.MaxColumnsPerTable)); err != nil {
				return err
			}
			if err := quotaGrowth("records per table", int64(table.Len()), int64(len(n.Table.Records)), int64(ws.quotas.MaxRecordsPerTable)); err != nil {
				return err
			}
			old += oldRecords
			size += int64(len(n.Table.Properties))
			for _, r := range n.Table.Records {
				b, err := json.Marshal(r)
				if err != nil {
					return err
				}
				size += int64(len(b))
			}
		}
		if size > old || pages > 0 || tables > 0 {
			if err := ws.admitGrowth(pages, tables, size); err != nil {
				return err
			}
		}

		// A failed new node leaves no empty directory behind.
		created := false
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			created = true
		} else if err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for user data directories
			return fmt.Errorf("failed to create directory: %w", err)
		}
		published := false
		defer func() {
			if err != nil && created && !published {
				err = errors.Join(err, os.Remove(dir))
			}
			if err != nil && published {
				err = errors.Join(err, ws.remeasure())
			}
		}()
		if table != nil {
			if err := table.Replace(n.Table.Properties, n.Table.Records); err != nil {
				return err
			}
			published = true
		}
		if n.Page != nil {
			if err := storage.WriteFile(pagePath, n.Page); err != nil {
				return fmt.Errorf("failed to write page: %w", err)
			}
			published = true
		}
		if n.Metadata != nil {
			if err := storage.WriteFile(metadataPath, n.Metadata); err != nil {
				return fmt.Errorf("failed to write metadata: %w", err)
			}
			published = true
		}
		for i, a := range n.Assets {
			if err := a.File.Publish(assetPaths[i]); err != nil {
				return fmt.Errorf("failed to publish asset %s: %w", a.Name, err)
			}
			published = true
		}
		return nil
	})
}

// StageAsset streams one downloaded asset of unknown length into private
// staging for its node without taking the mutation gate; ImportNode admits
// and publishes it. Staging reads at most the asset ceiling, or the existing
// asset's size when larger, plus one byte; a longer stream is a quota
// refusal. Every failure removes the staging. The caller must Discard the
// returned file unless ImportNode publishes it. newNode has the meaning of
// ImportedNode.New: such a node has no existing asset to look up.
func (ws *WorkspaceFileStore) StageAsset(ctx context.Context, nodeID ksid.ID, newNode bool, name string, data io.Reader) (*ImportedAsset, error) {
	old := int64(0)
	if newNode {
		if _, err := ws.assetPath(nodeID, 0, name); err != nil {
			return nil, err
		}
	} else if err := ws.repo.ReadTx(ctx, func(*git.SavedFiles) error {
		p, err := ws.assetPath(nodeID, ws.getParent(nodeID), name)
		if err != nil {
			return err
		}
		old, err = fileBytes(p)
		return err
	}); err != nil {
		return nil, err
	}
	limit := ws.quotas.MaxAssetSizeBytes
	staged, err := storage.StageFile(ws.wsDir, data, max(limit, old))
	if errors.Is(err, storage.ErrFileTooLarge) {
		return nil, &QuotaError{Scope: QuotaScopeWorkspace, Resource: "asset bytes", Limit: limit}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to stage asset: %w", err)
	}
	return &ImportedAsset{Name: name, File: staged}, nil
}

// Pull syncs branch from remote into the workspace and reports whether HEAD
// moved. A pull's size is unknown before its fetch, so it is admitted as
// growth of nothing before it starts: it is refused while the workspace or a
// pool already exceeds its storage ceiling. It then may overshoot every
// ceiling by what it brings. Repository.Pull refuses links and
// submodules in the pulled content and leaves HEAD unchanged on any failure; a
// conflict is a *[ConflictError]. The caller must retire workspace indexes
// after a pull that moved HEAD or failed.
func (ws *WorkspaceFileStore) Pull(ctx context.Context, remote, branch string) (bool, error) {
	if err := ws.repo.ReadTx(ctx, func(*git.SavedFiles) error { return ws.admitGrowth(0, 0, 0) }); err != nil {
		return false, err
	}
	changed, err := ws.repo.Pull(ctx, remote, branch)
	if conflict, ok := errors.AsType[*git.ConflictError](err); ok {
		// The aborted merge left HEAD and the working tree unchanged, so the
		// conflicting files still name the nodes they hold.
		e := &ConflictError{Err: err}
		e.Nodes, e.Files = ws.conflictNodes(ctx, conflict.Paths)
		err = e
	}
	if changed || err != nil {
		// The pull holds the mutation gate inside the repository, so its
		// usage is measured in a new gated read right after.
		err = errors.Join(err, ws.repo.ReadTx(context.WithoutCancel(ctx), func(*git.SavedFiles) error {
			return ws.remeasure()
		}))
	}
	return changed, err
}

// EffectiveQuotas returns the effective resource quotas for this workspace.
func (ws *WorkspaceFileStore) EffectiveQuotas() storagev1.ResourceQuotas {
	return *ws.quotas
}

// PageExists checks if a page exists.
func (ws *WorkspaceFileStore) PageExists(id ksid.ID) bool {
	if id.IsZero() {
		return false // No node with ID 0 exists
	}
	parentID := ws.getParent(id)
	_, err := os.Stat(ws.pageIndexFile(id, parentID))
	return err == nil
}

// ReadPage reads a page by ID.
func (ws *WorkspaceFileStore) ReadPage(id ksid.ID) (*Node, error) {
	parentID := ws.getParent(id)
	data, err := os.ReadFile(ws.pageIndexFile(id, parentID))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNodeNotFound
		}
		return nil, fmt.Errorf("failed to read page: %w", err)
	}

	p := ParseMarkdown(data)
	return &Node{
		ID:       id,
		ParentID: parentID,
		Title:    p.title,
		Type:     NodeTypeDocument,
		Content:  p.content,
		Created:  p.created,
		Modified: p.modified,
		Icon:     p.icon,
		Cover:    p.cover,
	}, nil
}

// UpdatePage replaces a page only when expectedRevision matches its canonical content.
func (ws *WorkspaceFileStore) UpdatePage(ctx context.Context, id ksid.ID, title, body, expectedRevision string, author git.Author) (*Node, error) {
	return ws.mutatePage(ctx, id, expectedRevision, author, func(p *page) { p.title = title; p.content = body })
}

// AppendPage appends markdown atomically against the revision the caller read.
func (ws *WorkspaceFileStore) AppendPage(ctx context.Context, id ksid.ID, body, expectedRevision string, author git.Author) (*Node, error) {
	return ws.mutatePage(ctx, id, expectedRevision, author, func(p *page) {
		if p.content == "" {
			p.content = body
		} else {
			p.content = strings.TrimRight(p.content, "\n") + "\n\n" + body
		}
	})
}

// UpdatePageFrontmatter updates the icon and cover fields of a page and commits to git.
// Pass empty string to clear a field.
func (ws *WorkspaceFileStore) UpdatePageFrontmatter(ctx context.Context, id ksid.ID, icon, cover string, author git.Author) (*Node, error) {
	var node *Node
	err := ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		parentID := ws.getParent(id)
		data, err := os.ReadFile(ws.pageIndexFile(id, parentID))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", nil, ErrNodeNotFound
			}
			return "", nil, fmt.Errorf("failed to read page: %w", err)
		}

		p := ParseMarkdown(data)
		changed := p.icon != icon || p.cover != cover
		p.icon = icon
		p.cover = cover

		if changed {
			if err := ws.writePageFile(id, parentID, p); err != nil {
				return "", nil, err
			}
		}

		node = &Node{
			Changes:  NodeChanges{Metadata: changed},
			ID:       id,
			ParentID: parentID,
			Title:    p.title,
			Type:     NodeTypeDocument,
			Content:  p.content,
			Created:  p.created,
			Modified: p.modified,
			Icon:     p.icon,
			Cover:    p.cover,
		}
		files := []string{ws.gitPath(parentID, id, "index.md")}
		if !changed {
			return "", nil, nil
		}
		return "update: frontmatter " + id.String(), files, nil
	})
	return node, err
}

// DeletePage deletes a page and commits to git.
func (ws *WorkspaceFileStore) DeletePage(ctx context.Context, id ksid.ID, author git.Author) (deleted NodeDeletion, err error) {
	err = ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		deleted.NodeID, deleted.ParentID = id, ws.getParent(id)
		ws.mu.RLock()
		var collect func(ksid.ID)
		collect = func(node ksid.ID) {
			if len(deleted.IDs) == 128 {
				deleted.Resync = true
				return
			}
			deleted.IDs = append(deleted.IDs, node)
			for _, child := range ws.pathChildren[node] {
				collect(child)
				if deleted.Resync {
					return
				}
			}
		}
		collect(id)
		ws.mu.RUnlock()
		files, err := ws.deletePage(id)
		if err != nil {
			return "", nil, err
		}
		return "delete: page " + id.String(), files, nil
	})
	if err == nil {
		ws.links.remove(id)
	}
	return deleted, err
}

// IterPages returns an iterator over all pages in the workspace.
// Recursively traverses the directory tree to include child pages under parents.
func (ws *WorkspaceFileStore) IterPages() (iter.Seq[*Node], error) {
	return func(yield func(*Node) bool) {
		ws.iterPagesRecursive(ws.wsDir, 0, yield)
	}, nil
}

// ReadNode reads a node (page or table or hybrid) by ID.
func (ws *WorkspaceFileStore) ReadNode(ctx context.Context, id ksid.ID) (*Node, error) {
	parentID := ws.getParent(id)
	nodeDir := ws.pageDir(id, parentID)
	node, p, err := ws.readNodeFromPath(nodeDir, id, parentID)
	if err != nil {
		return nil, err
	}

	if p != nil {
		node.Revision, err = Revision(ctx, p.title, strings.NewReader(p.content), int64(len(p.content)))
		if err != nil {
			return nil, err
		}
	}

	// Detect children for UI to show expand arrow
	entries, _ := os.ReadDir(nodeDir)
	for _, entry := range entries {
		if entry.IsDir() {
			if _, err := ksid.Parse(entry.Name()); err == nil {
				node.Children = []*Node{} // Has children - set empty slice to indicate expandable
				break
			}
		}
	}

	return node, nil
}

// GetWorkspaceUsage returns the page count and storage usage for the workspace.
func (ws *WorkspaceFileStore) GetWorkspaceUsage() (pageCount int, storageUsage int64, err error) {
	u, err := scanUsage(ws.wsDir)
	return u.pages, u.bytes, err
}

// CommitCount returns the number of git commits in the workspace repository.
func (ws *WorkspaceFileStore) CommitCount(ctx context.Context) (int, error) {
	return ws.repo.CommitCount(ctx)
}

// TableExists reports whether a node holds a table, as classifyNode decides.
func (ws *WorkspaceFileStore) TableExists(id ksid.ID) bool {
	dir := ws.pageDir(id, ws.getParent(id))
	_, page := os.Stat(filepath.Join(dir, "index.md"))
	_, metadata := os.Stat(filepath.Join(dir, "metadata.json"))
	_, records := os.Stat(filepath.Join(dir, "data.jsonl"))
	k := classifyNode(page == nil, metadata == nil, records == nil)
	return k == NodeTypeTable || k == NodeTypeHybrid
}

// ReadTable reads a table by ID.
func (ws *WorkspaceFileStore) ReadTable(id ksid.ID) (*Node, error) {
	parentID := ws.getParent(id)
	dir := ws.pageDir(id, parentID)
	_, err := os.Stat(filepath.Join(dir, "index.md"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("failed to inspect page: %w", err)
	}
	t, err := ws.readTable(dir, id, err == nil, 0)
	if err != nil {
		return nil, err
	}
	node := &Node{ID: id, ParentID: parentID}
	t.apply(node)
	// The table node describes the table part alone, even beside a page.
	node.Type = NodeTypeTable
	node.Created, node.Modified = t.created.Time(), t.modified.Time()
	return node, nil
}

// WriteTable writes table metadata and commits to git.
func (ws *WorkspaceFileStore) WriteTable(ctx context.Context, node *Node, isNew bool, author git.Author) error {
	parentID := node.ParentID
	return ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		if !isNew {
			before, err := ws.readNodeSummary(ctx, node.ID, MaxSnapshotMetadataBytes)
			if err != nil {
				return "", nil, err
			}
			if node.Changes, err = tableChanges(before, node); err != nil {
				return "", nil, err
			}
			if !node.Changes.Title && !node.Changes.Schema {
				return "", nil, nil
			}
		}
		if err := ws.writeTable(node, isNew); err != nil {
			return "", nil, err
		}
		files := []string{ws.gitPath(parentID, node.ID, "metadata.json")}
		return "update: table " + node.ID.String(), files, nil
	})
}

// MutateTable reads and changes table metadata while holding the repository's
// mutation gate. The returned node describes the committed state.
func (ws *WorkspaceFileStore) MutateTable(ctx context.Context, id ksid.ID, author git.Author, mutate func(*Node) error) (*Node, error) {
	var node *Node
	err := ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		var err error
		node, err = ws.ReadTable(id)
		if err != nil {
			return "", nil, err
		}
		before, err := ws.readNodeSummary(ctx, id, MaxSnapshotMetadataBytes)
		if err != nil {
			return "", nil, err
		}
		if err := mutate(node); err != nil {
			return "", nil, err
		}
		if node.Changes, err = tableChanges(before, node); err != nil {
			return "", nil, err
		}
		if !node.Changes.Title && !node.Changes.Schema {
			return "", nil, nil
		}
		if err := ws.writeTable(node, false); err != nil {
			return "", nil, err
		}
		saved, err := ws.ReadTable(id)
		if err != nil {
			return "", nil, err
		}
		saved.Changes = node.Changes
		node = saved
		return "update: table " + id.String(), []string{ws.gitPath(node.ParentID, id, "metadata.json")}, nil
	})
	if err != nil {
		return nil, err
	}
	return node, nil
}

// AppendRecord appends a record to a table and commits to git.
func (ws *WorkspaceFileStore) AppendRecord(ctx context.Context, tableID ksid.ID, record *contentv1.DataRecord, author git.Author) error {
	return ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		parentID := ws.getParent(tableID)
		if err := ws.appendRecord(tableID, parentID, record); err != nil {
			return "", nil, err
		}
		files := []string{ws.gitPath(parentID, tableID, "data.jsonl")}
		return "create: record " + record.ID.String(), files, nil
	})
}

// IterRecords iterates over all records in a table.
func (ws *WorkspaceFileStore) IterRecords(id ksid.ID) (iter.Seq[*contentv1.DataRecord], error) {
	parentID := ws.getParent(id)
	filePath := ws.tableRecordsFile(id, parentID)

	if _, err := os.Stat(filePath); errors.Is(err, fs.ErrNotExist) {
		return func(yield func(*contentv1.DataRecord) bool) {}, nil
	}

	table, err := jsonldb.NewTable[*contentv1.DataRecord](filePath, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to read records: %w", err)
	}

	return table.Iter(0), nil
}

// CountRecords returns the number of records in a table.
func (ws *WorkspaceFileStore) CountRecords(id ksid.ID) (int, error) {
	parentID := ws.getParent(id)
	filePath := ws.tableRecordsFile(id, parentID)

	if _, err := os.Stat(filePath); errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}

	table, err := jsonldb.NewTable[*contentv1.DataRecord](filePath, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to read records: %w", err)
	}

	return table.Len(), nil
}

// ReadRecordsPage reads a page of records for a table using jsonldb abstraction.
func (ws *WorkspaceFileStore) ReadRecordsPage(id ksid.ID, offset, limit int) ([]*contentv1.DataRecord, error) {
	parentID := ws.getParent(id)
	filePath := ws.tableRecordsFile(id, parentID)

	if _, err := os.Stat(filePath); errors.Is(err, fs.ErrNotExist) {
		return []*contentv1.DataRecord{}, nil
	}

	table, err := jsonldb.NewTable[*contentv1.DataRecord](filePath, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to read records: %w", err)
	}

	offset = max(0, offset)
	if offset >= table.Len() {
		return []*contentv1.DataRecord{}, nil
	}
	end := min(offset+limit, table.Len())

	var records []*contentv1.DataRecord
	idx := 0
	for r := range table.Iter(0) {
		if idx >= offset {
			records = append(records, r)
		}
		idx++
		if idx >= end {
			break
		}
	}
	return records, nil
}

// ReplaceRecord conditionally replaces one record using its record and schema revisions.
func (ws *WorkspaceFileStore) ReplaceRecord(ctx context.Context, tableID, recordID ksid.ID, data map[string]any, expectedRevision, expectedSchemaRevision string, author git.Author) (*contentv1.DataRecord, error) {
	var record *contentv1.DataRecord
	err := ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		node, err := ws.ReadTable(tableID)
		if err != nil {
			return "", nil, err
		}
		if node.SchemaRevision != expectedSchemaRevision {
			return "", nil, &SchemaRevisionConflictError{CurrentRevision: node.SchemaRevision}
		}
		parentID := node.ParentID
		table, err := jsonldb.NewTable[*contentv1.DataRecord](ws.tableRecordsFile(tableID, parentID), nil)
		if err != nil {
			return "", nil, fmt.Errorf("open records: %w", err)
		}
		current := table.Get(recordID)
		if current == nil {
			return "", nil, ErrRecordNotFound
		}
		revision, err := RecordRevision(current)
		if err != nil {
			return "", nil, err
		}
		if revision != expectedRevision {
			return "", nil, &RevisionConflictError{CurrentRevision: revision}
		}
		coerced := CoerceRecordData(data, node.Properties)
		if coerced == nil {
			coerced = make(map[string]any)
		}
		record = &contentv1.DataRecord{ID: recordID, Data: coerced, Created: current.Created, Modified: apidto.Now()}
		canonical, err := CanonicalRecord(record)
		if err != nil {
			return "", nil, err
		}
		before, err := json.Marshal(current)
		if err != nil {
			return "", nil, err
		}
		after, err := json.Marshal(record)
		if err != nil {
			return "", nil, err
		}
		if len(after) > len(before) {
			if err := ws.admitGrowth(0, 0, int64(len(after))); err != nil {
				return "", nil, err
			}
		}
		if _, err := table.Update(record); err != nil {
			return "", nil, err
		}
		record = canonical
		files := []string{ws.gitPath(parentID, tableID, "data.jsonl")}
		return "update: record " + record.ID.String(), files, nil
	})
	if err != nil {
		return nil, err
	}
	return record, nil
}

// DeleteRecord deletes a record only if its current revision matches the caller's snapshot.
func (ws *WorkspaceFileStore) DeleteRecord(ctx context.Context, tableID, recordID ksid.ID, expectedRevision string, author git.Author) error {
	return ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		node, err := ws.ReadTable(tableID)
		if err != nil {
			return "", nil, err
		}
		table, err := jsonldb.NewTable[*contentv1.DataRecord](ws.tableRecordsFile(tableID, node.ParentID), nil)
		if err != nil {
			return "", nil, fmt.Errorf("open records: %w", err)
		}
		current := table.Get(recordID)
		if current == nil {
			return "", nil, ErrRecordNotFound
		}
		revision, err := RecordRevision(current)
		if err != nil {
			return "", nil, err
		}
		if expectedRevision != revision {
			return "", nil, &RevisionConflictError{CurrentRevision: revision}
		}
		if _, err := table.Delete(recordID); err != nil {
			return "", nil, fmt.Errorf("delete record: %w", err)
		}
		if err := ws.remeasure(); err != nil {
			return "", nil, err
		}
		return "delete: record " + recordID.String(), []string{ws.gitPath(node.ParentID, tableID, "data.jsonl")}, nil
	})
}

// SaveAsset streams an asset of the declared size and commits it to git. The
// asset ceiling applies to an asset that grows, and size is its incoming size
// for admitGrowth. A stream that fails or whose length differs from size
// preserves the prior asset and releases private staging.
func (ws *WorkspaceFileStore) SaveAsset(ctx context.Context, nodeID ksid.ID, assetName string, data io.Reader, size int64, author git.Author) (*Asset, error) {
	var asset *Asset
	err := ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		parentID := ws.getParent(nodeID)
		var err error
		asset, err = ws.saveAsset(nodeID, parentID, assetName, data, size)
		if err != nil {
			return "", nil, err
		}
		files := []string{ws.gitPath(parentID, nodeID, assetName)}
		return "create: asset " + assetName, files, nil
	})
	return asset, err
}

// OpenAsset opens an asset for reading. The caller must close it. A later
// replacement or deletion of the asset does not change what the file reads.
func (ws *WorkspaceFileStore) OpenAsset(nodeID ksid.ID, assetName string) (*os.File, fs.FileInfo, error) {
	filePath, err := ws.assetPath(nodeID, ws.getParent(nodeID), assetName)
	if err != nil {
		return nil, nil, err
	}
	// A root refuses a symbolic link to another directory, which a Git remote can
	// bring. On Windows, it also lets utils.ReplaceFile and a deletion proceed
	// while somebody downloads the file.
	f, err := os.OpenInRoot(filepath.Dir(filePath), filepath.Base(filePath))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, errAssetNotFound
		}
		return nil, nil, fmt.Errorf("failed to open asset: %w", err)
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errAssetNotFound
	}
	if err != nil {
		return nil, nil, errors.Join(err, f.Close())
	}
	return f, info, nil
}

// DeleteAsset deletes an asset and commits to git.
func (ws *WorkspaceFileStore) DeleteAsset(ctx context.Context, nodeID ksid.ID, assetName string, author git.Author) error {
	return ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		parentID := ws.getParent(nodeID)
		if err := ws.deleteAsset(nodeID, parentID, assetName); err != nil {
			return "", nil, err
		}
		files := []string{ws.gitPath(parentID, nodeID, assetName)}
		return "delete: asset " + assetName, files, nil
	})
}

// IterAssets returns an iterator over all assets for a page. The root node has
// no assets.
func (ws *WorkspaceFileStore) IterAssets(nodeID ksid.ID) (iter.Seq[*Asset], error) {
	if nodeID.IsZero() {
		return func(yield func(*Asset) bool) {}, nil
	}
	parentID := ws.getParent(nodeID)
	dir := ws.pageDir(nodeID, parentID)

	// Check if directory exists
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// Page directory doesn't exist, so no assets
			return func(yield func(*Asset) bool) {}, nil
		}
		return nil, fmt.Errorf("failed to list assets: %w", err)
	}

	return func(yield func(*Asset) bool) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}

		for _, entry := range entries {
			if entry.IsDir() || !isAssetName(entry.Name()) {
				continue
			}

			info, err := entry.Info()
			if err != nil {
				continue
			}

			asset := &Asset{
				ID:       entry.Name(),
				Name:     entry.Name(),
				MimeType: AssetMIMEType(entry.Name()),
				Size:     info.Size(),
				Created:  apidto.FromTime(info.ModTime()),
				Path:     filepath.Join(dir, entry.Name()),
			}

			if !yield(asset) {
				return
			}
		}
	}, nil
}

// History operations

// GetHistory returns the commit history for a node, limited to n commits.
// n is capped at 1000. If n <= 0, defaults to 1000.
func (ws *WorkspaceFileStore) GetHistory(ctx context.Context, id ksid.ID, n int) ([]*git.Commit, error) {
	if id.IsZero() {
		return nil, ErrNodeNotFound // No node with ID 0 exists
	}
	// Use the full relative path including parent chain, otherwise nested nodes won't find their history.
	parentID := ws.getParent(id)
	return ws.repo.GetHistory(ctx, ws.relativeDir(id, parentID), n)
}

// GetPageContentAtCommit returns the content of a node's index.md file at a specific commit,
// with front matter stripped. This correctly handles nested nodes by resolving the git path.
func (ws *WorkspaceFileStore) GetPageContentAtCommit(ctx context.Context, hash string, id ksid.ID) (string, error) {
	parentID := ws.getParent(id)
	data, err := ws.repo.GetFileAtCommit(ctx, hash, ws.gitPath(parentID, id, "index.md"))
	if err != nil {
		return "", err
	}
	p := ParseMarkdown(data)
	return p.content, nil
}

// CreateNode creates a new node (can be document, table, or hybrid) and commits to git.
// If parentID is zero, creates a top-level node in the workspace.
// Otherwise, creates a child under the specified parent node.
func (ws *WorkspaceFileStore) CreateNode(ctx context.Context, title string, nodeType NodeType, parentID ksid.ID, author git.Author) (*Node, error) {
	// Verify parent exists if specified.
	if !parentID.IsZero() && !ws.PageExists(parentID) && !ws.TableExists(parentID) {
		return nil, fmt.Errorf("parent node not found: %w", ErrNodeNotFound)
	}

	var node *Node
	err := ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		var files []string
		var err error
		node, files, err = ws.createNode(title, nodeType, parentID)
		if err != nil {
			return "", nil, err
		}
		msg := "create: " + string(nodeType) + " " + node.ID.String() + " - " + title
		if !parentID.IsZero() {
			msg += " (parent: " + parentID.String() + ")"
		}
		return msg, files, nil
	})
	return node, err
}

// MoveNode reparents a node to a new parent (or root if newParentID is zero).
// It validates that the node exists, the new parent exists (unless root),
// and that the move would not create a cycle in the tree.
func (ws *WorkspaceFileStore) MoveNode(ctx context.Context, id, newParentID ksid.ID, author git.Author) (move NodeMove, err error) {
	err = ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		if id.IsZero() {
			return "", nil, ErrNodeNotFound
		}

		// Verify node exists.
		oldParentID := ws.getParent(id)
		if !ws.PageExists(id) && !ws.TableExists(id) {
			return "", nil, ErrNodeNotFound
		}

		// Verify new parent exists (unless root).
		if !newParentID.IsZero() && !ws.PageExists(newParentID) && !ws.TableExists(newParentID) {
			return "", nil, fmt.Errorf("new parent not found: %w", ErrNodeNotFound)
		}

		// No-op if already under the requested parent.
		if oldParentID == newParentID {
			return "", nil, nil
		}

		// Cycle check: walk from newParentID up to root; if we hit id, it's a cycle.
		for p := newParentID; !p.IsZero(); p = ws.getParent(p) {
			if p == id {
				return "", nil, errCycleDetected
			}
		}

		oldDir := ws.pageDir(id, oldParentID)
		oldRelDir := ws.relativeDir(id, oldParentID)

		// Compute new directory before moving (uses current cache state for newParentID chain).
		newRelDir := ws.relativeDir(id, newParentID)
		newDir := filepath.Join(ws.wsDir, newRelDir)

		if err := utils.RetryInUse(func() error { return os.Rename(oldDir, newDir) }); err != nil {
			return "", nil, fmt.Errorf("failed to move node: %w", err)
		}
		ws.setParent(id, newParentID)
		move = NodeMove{OldParentID: oldParentID, ParentID: newParentID, Changed: true}

		files := []string{oldRelDir, newRelDir}
		return "move: node " + id.String() + " to parent " + newParentID.String(), files, nil
	})
	return move, err
}

// Repo returns the git Repository for the workspace. This is exported for handlers
// that need direct git operations (e.g., git remotes).
func (ws *WorkspaceFileStore) Repo() git.Repository {
	return ws.repo
}

// CreatePageUnderParent creates a new page under a parent node and commits to git.
// If parentID is zero, creates a top-level page in the workspace.
// Otherwise, creates a child under the specified parent node.
// Returns the new node with the page content.
func (ws *WorkspaceFileStore) CreatePageUnderParent(ctx context.Context, parentID ksid.ID, title, content string, author git.Author) (*Node, error) {
	// Verify parent exists if specified.
	if !parentID.IsZero() && !ws.PageExists(parentID) && !ws.TableExists(parentID) {
		return nil, fmt.Errorf("parent node not found: %w", ErrNodeNotFound)
	}

	var node *Node
	err := ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		id := ksid.NewID()
		now := apidto.Now()

		p := &page{
			title:    title,
			content:  content,
			created:  now,
			modified: now,
		}
		pageData := formatMarkdownFile(p)

		if err := ws.admitGrowth(1, 0, int64(len(pageData))); err != nil {
			return "", nil, err
		}

		if err := os.MkdirAll(ws.pageDir(id, parentID), 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for user data directories
			return "", nil, fmt.Errorf("failed to create directory: %w", err)
		}

		if err := storage.WriteFile(ws.pageIndexFile(id, parentID), pageData); err != nil {
			return "", nil, fmt.Errorf("failed to write page: %w", err)
		}

		ws.setParent(id, parentID)

		node = &Node{
			ID:       id,
			ParentID: parentID,
			Title:    title,
			Content:  content,
			Type:     NodeTypeDocument,
			Created:  now,
			Modified: now,
		}

		files := []string{ws.gitPath(parentID, id, "index.md")}
		msg := "create: page " + id.String() + " - " + title + " (parent: " + parentID.String() + ")"
		return msg, files, nil
	})
	if err == nil {
		ws.links.update(node.ID, node.Content)
	}
	return node, err
}

// DeletePageFromNode removes the page content (index.md) from a node.
// The node directory is kept if table content exists.
func (ws *WorkspaceFileStore) DeletePageFromNode(ctx context.Context, id ksid.ID, author git.Author) (remaining *Node, deleted NodeDeletion, err error) {
	if id.IsZero() {
		return nil, deleted, ErrNodeNotFound // No node with ID 0 exists
	}

	err = ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		parentID := ws.getParent(id)
		deleted = NodeDeletion{NodeID: id, ParentID: parentID, IDs: []ksid.ID{id}}
		before, err := ws.readNodeSummary(ctx, id, 0)
		if err != nil {
			return "", nil, err
		}
		dir := ws.pageDir(id, parentID)
		// The table part as it reads once index.md is gone: a hybrid's, or a
		// data.jsonl that becomes a JSONL-only table.
		t, err := ws.readTable(dir, id, false, 0)
		switch {
		case err == nil:
			remaining = &Node{ID: id, ParentID: parentID, HasChildren: before.HasChildren}
			t.apply(remaining)
			remaining.Changes = NodeChanges{Body: true, Metadata: true, Type: true, Title: before.Title != remaining.Title}
		case !errors.Is(err, ErrTableNotFound):
			return "", nil, err
		}
		if err := utils.RetryInUse(func() error { return os.Remove(ws.pageIndexFile(id, parentID)) }); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", nil, ErrNodeNotFound
			}
			return "", nil, fmt.Errorf("failed to delete page: %w", err)
		}

		// If no table content exists, remove the directory too
		if remaining == nil {
			// Check if directory is empty (besides the removed index.md)
			entries, _ := os.ReadDir(dir)
			if len(entries) == 0 {
				_ = os.Remove(dir)
				ws.deleteFromCache(id)
			} else {
				ws.hideNode(id)
			}
		}
		if err := ws.remeasure(); err != nil {
			return "", nil, err
		}

		files := []string{ws.gitPath(parentID, id, "index.md")}
		return "delete: page " + id.String(), files, nil
	})
	if err == nil {
		ws.links.remove(id)
	}
	return remaining, deleted, err
}

// CreateTableUnderParent creates a new table under a parent node and commits to git.
// Returns the new node with the table schema.
func (ws *WorkspaceFileStore) CreateTableUnderParent(ctx context.Context, parentID ksid.ID, title string, properties []contentv1.Property, author git.Author) (*Node, error) {
	// Verify parent exists if parentID is specified (non-root)
	if !parentID.IsZero() && !ws.PageExists(parentID) && !ws.TableExists(parentID) {
		return nil, fmt.Errorf("parent node not found: %w", ErrNodeNotFound)
	}

	var node *Node
	err := ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		if err := quotaGrowth("columns per table", 0, int64(len(properties)), int64(ws.quotas.MaxColumnsPerTable)); err != nil {
			return "", nil, err
		}
		id := ksid.NewID()
		now := apidto.Now()

		metadataData, err := marshalTableMetadata(title, contentv1.NewTimestamp(now), now, properties, nil)
		if err != nil {
			return "", nil, err
		}

		if err := ws.admitGrowth(0, 1, int64(len(metadataData))); err != nil {
			return "", nil, err
		}

		if err := os.MkdirAll(ws.pageDir(id, parentID), 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for user data directories
			return "", nil, fmt.Errorf("failed to create directory: %w", err)
		}

		if err := storage.WriteFile(ws.tableMetadataFile(id, parentID), metadataData); err != nil {
			return "", nil, fmt.Errorf("failed to write metadata: %w", err)
		}

		ws.setParent(id, parentID)

		node = &Node{
			ID:         id,
			ParentID:   parentID,
			Title:      title,
			Type:       NodeTypeTable,
			Properties: properties,
			Created:    now,
			Modified:   now,
		}

		files := []string{ws.gitPath(parentID, id, "metadata.json")}
		msg := "create: table " + id.String() + " - " + title
		if !parentID.IsZero() {
			msg += " (parent: " + parentID.String() + ")"
		}
		return msg, files, nil
	})
	return node, err
}

// importTitles caches the table titles of the Notion import manifest with the
// file information it was parsed from, or the failure that left it empty.
type importTitles struct {
	info    os.FileInfo
	failure string
	titles  map[ksid.ID]string
}

// manifestEntry holds the fields of a Notion import manifest line,
// notionv1.NodeEntry, that name a table.
type manifestEntry struct {
	ID    ksid.ID `json:"id"`
	Type  string  `json:"type"`
	Title string  `json:"title"`
}

// DeleteTableFromNode removes the table content (metadata.json and data.jsonl) from a node.
// The node directory is kept if page content exists.
func (ws *WorkspaceFileStore) DeleteTableFromNode(ctx context.Context, id ksid.ID, author git.Author) (remaining *Node, deleted NodeDeletion, err error) {
	if id.IsZero() {
		return nil, deleted, ErrTableNotFound // No node with ID 0 exists
	}

	err = ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		parentID := ws.getParent(id)
		deleted = NodeDeletion{NodeID: id, ParentID: parentID, IDs: []ksid.ID{id}}
		before, err := ws.readNodeSummary(ctx, id, 0)
		if err != nil {
			return "", nil, err
		}
		if before.Type == NodeTypeDocument {
			return "", nil, ErrTableNotFound
		}
		if before.Type == NodeTypeHybrid {
			var header *page
			remaining, header, err = ws.readSummary(ctx, ws.pageDir(id, parentID), id, parentID, 0)
			if err != nil {
				return "", nil, err
			}
			remaining.Title, remaining.Type = header.title, NodeTypeDocument
			remaining.Properties, remaining.Views = nil, nil
			remaining.Changes = NodeChanges{Schema: true, Metadata: true, Type: true, Title: before.Title != header.title}
		}
		// Record only the table files that existed: a JSONL-only table has no
		// metadata.json to stage.
		var files []string
		for _, name := range []string{"metadata.json", "data.jsonl"} {
			err := utils.RetryInUse(func() error { return os.Remove(filepath.Join(ws.pageDir(id, parentID), name)) })
			if err == nil {
				files = append(files, ws.gitPath(parentID, id, name))
			} else if !errors.Is(err, fs.ErrNotExist) {
				// The first file may be gone already.
				return "", nil, errors.Join(fmt.Errorf("failed to delete %s: %w", name, err), ws.remeasure())
			}
		}

		// If no page content exists, remove the directory too
		if !ws.PageExists(id) {
			dir := ws.pageDir(id, parentID)
			// Check if directory is empty
			entries, _ := os.ReadDir(dir)
			if len(entries) == 0 {
				_ = os.Remove(dir)
				ws.deleteFromCache(id)
			} else {
				ws.hideNode(id)
			}
		}
		if err := ws.remeasure(); err != nil {
			return "", nil, err
		}

		return "delete: table " + id.String(), files, nil
	})
	return remaining, deleted, err
}

// ListChildren returns all direct children of a node.
// In single-root model:
//   - If parentID is zero (root), returns children from workspace dir.
//   - Otherwise, returns children from parent's subdirectory.
func (ws *WorkspaceFileStore) ListChildren(parentID ksid.ID) ([]*Node, error) {
	dir := ws.wsDir
	if !parentID.IsZero() {
		// Children of non-root nodes are in subdirectories.
		parentParentID := ws.getParent(parentID)
		dir = ws.pageDir(parentID, parentParentID)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	var nodes []*Node
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id, err := ksid.Parse(entry.Name())
		if err != nil {
			continue
		}

		nodePath := filepath.Join(dir, entry.Name())
		node, _, err := ws.readNodeFromPath(nodePath, id, parentID)
		if err != nil {
			continue
		}

		// Check if this child has its own children
		childEntries, _ := os.ReadDir(nodePath)
		for _, childEntry := range childEntries {
			if childEntry.IsDir() {
				if _, decErr := ksid.Parse(childEntry.Name()); decErr == nil {
					node.HasChildren = true
					break
				}
			}
		}

		nodes = append(nodes, node)
	}

	return nodes, nil
}

// readManifestTitles parses the table titles of the import manifest at name,
// skipping and counting lines that are overlong, malformed or partial. It
// returns the titles read before any read failure.
func readManifestTitles(name string) (titles map[ksid.ID]string, bad int, err error) {
	titles = make(map[ksid.ID]string)
	f, err := os.Open(name) //nolint:gosec // G304: the workspace owns the manifest path.
	if err != nil {
		return titles, 0, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	r := bufio.NewReaderSize(f, MaxSnapshotMetadataBytes)
	for {
		line, e := r.ReadSlice('\n')
		if errors.Is(e, bufio.ErrBufferFull) {
			bad++
			for errors.Is(e, bufio.ErrBufferFull) {
				_, e = r.ReadSlice('\n')
			}
		} else if len(bytes.TrimSpace(line)) > 0 {
			var entry manifestEntry
			if json.Unmarshal(line, &entry) != nil {
				bad++
			} else if entry.Type == string(NodeTypeTable) {
				titles[entry.ID] = entry.Title
			}
		}
		if e == io.EOF {
			return titles, bad, nil
		}
		if e != nil {
			return titles, bad, e
		}
	}
}

// tableSchemaRevision hashes properties as metadata.json persists them; nil and
// empty are equal.
func tableSchemaRevision(properties []contentv1.Property) (string, error) {
	data, err := json.Marshal(properties)
	if err != nil {
		return "", fmt.Errorf("encode table schema revision: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// tableChanges compares title and schema as metadata.json persists them. The file omits empty
// nested slices, so a resubmitted schema whose empty options or view filters are non-nil is
// unchanged; rewriting it would only advance "modified" and charge its bytes to the quota.
func tableChanges(before, after *Node) (NodeChanges, error) {
	props, err := persistedDiffer(before.Properties, after.Properties)
	if err != nil {
		return NodeChanges{}, err
	}
	views, err := persistedDiffer(before.Views, after.Views)
	if err != nil {
		return NodeChanges{}, err
	}
	return NodeChanges{Title: before.Title != after.Title, Schema: props || views}, nil
}

// persistedDiffer reports whether a and b have different JSON encodings; encoding/json/v2
// writes nil and empty alike.
func persistedDiffer[T any](a, b []T) (bool, error) {
	ea, err := json.Marshal(a, json.Deterministic(true))
	if err != nil {
		return false, fmt.Errorf("encode table schema: %w", err)
	}
	eb, err := json.Marshal(b, json.Deterministic(true))
	if err != nil {
		return false, fmt.Errorf("encode table schema: %w", err)
	}
	return !bytes.Equal(ea, eb), nil
}

// GetBacklinks returns all nodes that link to the given node.
// Uses an in-memory cache that is lazily built on first call and
// incrementally updated on page mutations.
func (ws *WorkspaceFileStore) GetBacklinks(ctx context.Context, targetID ksid.ID) ([]BacklinkInfo, error) {
	if err := ws.links.ensureBuilt(ws.IterPages); err != nil {
		return nil, err
	}
	sourceIDs := ws.links.backlinks(targetID)
	backlinks := make([]BacklinkInfo, 0, len(sourceIDs))
	for _, srcID := range sourceIDs {
		node, err := ws.ReadNode(ctx, srcID)
		if err != nil {
			continue // node may have been deleted between cache and read
		}
		backlinks = append(backlinks, BacklinkInfo{NodeID: srcID, Title: node.Title})
	}
	return backlinks, nil
}

// GetNodeTitles returns a map of node IDs to their titles for the given IDs.
func (ws *WorkspaceFileStore) GetNodeTitles(ctx context.Context, ids []ksid.ID) (map[ksid.ID]string, error) {
	titles := make(map[ksid.ID]string)
	for _, id := range ids {
		node, err := ws.ReadNode(ctx, id)
		if err != nil {
			// Node might have been deleted, skip it
			continue
		}
		titles[id] = node.Title
	}
	return titles, nil
}

// checkTableMetadataVersion accepts any 1.x metadata.json version. A missing version is
// 1.0: the Notion importer and hand-edited workspaces omit it.
func checkTableMetadataVersion(v string) error {
	if v == "" || strings.HasPrefix(v, "1.") {
		return nil
	}
	return fmt.Errorf("unsupported table metadata version %q (expected 1.x)", v)
}

// marshalTableMetadata encodes metadata.json for every table writer, so a rewrite keeps the
// layout and quota admission sees only content growth. A nil created is omitted, as are
// empty views: readers treat a missing key as no views. No properties is always []. Map keys
// in view filter values are sorted, so an unchanged table keeps its bytes.
func marshalTableMetadata(title string, created contentv1.Timestamp, modified apidto.Time, properties []contentv1.Property, views []contentv1.View) ([]byte, error) {
	data, err := json.Marshal(&contentv1.Table{
		Created:    created,
		Modified:   contentv1.NewTimestamp(modified),
		Properties: properties,
		Title:      title,
		Version:    contentv1.TableVersion,
		Views:      views,
	}, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("failed to marshal metadata: %w", err)
	}
	return data, nil
}

// ReadPageSnapshot returns a complete schema and at most limit UTF-8 body bytes.
// A bounded digest cache reuses verified revisions across windows. Repository
// transactions invalidate changed files; atomic import replacement is detected
// through opened-file identity. Arbitrary external in-place writers are outside
// the saved-file snapshot contract. Metadata is read fresh on every request.
func (ws *WorkspaceFileStore) ReadPageSnapshot(ctx context.Context, id ksid.ID, offset int64, limit int) (out PageSnapshot, err error) {
	if err := validateContentWindow(offset, limit); err != nil {
		return out, err
	}
	err = ws.repo.ReadTx(ctx, func(saved *git.SavedFiles) (snapshotErr error) {
		parent, dir, e := ws.indexedNodePath(ctx, id)
		if e != nil {
			return e
		}
		n, p, e := ws.readSummary(ctx, dir, id, parent, MaxSnapshotMetadataBytes)
		if e != nil {
			return e
		}
		out.Node = *n
		if p == nil {
			if offset != 0 {
				return errors.New("table has no content continuation")
			}
			return nil
		}
		f, e := os.Open(filepath.Join(dir, "index.md")) //nolint:gosec // G304: dir is constructed from validated ids
		if e != nil {
			return e
		}
		defer func() { snapshotErr = errors.Join(snapshotErr, f.Close()) }()
		// Parse the same opened file used for hashing, including its canonical title.
		p, start, size, e := pageHeader(ctx, f)
		if e != nil {
			return e
		}
		out.Node.Content = ""
		st, e := f.Stat()
		if e != nil {
			return e
		}
		version := saved.Version(ws.gitPath(parent, id, "index.md"))
		cached, ok := ws.snapshotRevisions[id]
		if ok && cached.version == version && os.SameFile(cached.info, st) &&
			cached.info.Size() == st.Size() && cached.info.ModTime().Equal(st.ModTime()) {
			out.Revision = cached.revision
			start = cached.bodyStart
		} else {
			start, e = canonicalBodyStart(ctx, f, start, size)
			if e != nil {
				return e
			}
			out.Revision, e = Revision(ctx, p.title, io.NewSectionReader(f, start, size-start), size-start)
			if e != nil {
				return e
			}
			if len(ws.snapshotRevisions) >= 128 {
				clear(ws.snapshotRevisions)
			}
			if ws.snapshotRevisions == nil {
				ws.snapshotRevisions = make(map[ksid.ID]snapshotRevision)
			}
			ws.snapshotRevisions[id] = snapshotRevision{version: version, info: st, revision: out.Revision, bodyStart: start}
		}
		out.ContentBytes = size - start
		if offset > out.ContentBytes {
			return errors.New("content offset is outside document")
		}
		chunk := make([]byte, min(int64(limit+utf8.UTFMax), out.ContentBytes-offset))
		_, e = f.ReadAt(chunk, start+offset)
		if e != nil {
			return e
		}
		out.Node.Content, out.NextOffset, e = contentWindow(string(chunk), offset, limit)
		if e != nil {
			return e
		}
		out.Node.Created = p.created
		out.Node.Modified = p.modified
		out.Node.Icon = p.icon
		out.Node.Cover = p.cover
		if n.Type == NodeTypeDocument {
			out.Node.Title = p.title
		}
		return nil
	})
	return out, err
}

// ListNodeSummaries pages all nodes when parent is nil, otherwise direct children.
// Ordering is stable ascending node ID. Only the selected headers are opened.
func (ws *WorkspaceFileStore) ListNodeSummaries(ctx context.Context, parent *ksid.ID, after ksid.ID, limit int) (out NodeSummaryPage, err error) {
	err = ws.repo.ReadTx(ctx, func(*git.SavedFiles) error {
		var e error
		out, e = ws.listNodeSummaries(ctx, parent, after, limit)
		return e
	})
	return out, err
}

// NodeParent reads indexed ancestry without loading node content or metadata.
// It shares the repository read boundary with the discovery projection.
func (ws *WorkspaceFileStore) NodeParent(ctx context.Context, id ksid.ID) (parent ksid.ID, err error) {
	err = ws.repo.ReadTx(ctx, func(*git.SavedFiles) error {
		parent, _, err = ws.indexedNodePath(ctx, id)
		return err
	})
	return parent, err
}

// ReadNodeSummary reads bounded metadata without loading or hashing the body.
func (ws *WorkspaceFileStore) ReadNodeSummary(ctx context.Context, id ksid.ID) (out *Node, err error) {
	err = ws.repo.ReadTx(ctx, func(*git.SavedFiles) error {
		out, err = ws.readNodeSummary(ctx, id, MaxSnapshotMetadataBytes)
		return err
	})
	return out, err
}

// conflictNodes returns the existing nodes that hold the conflicting files at
// Git paths, each once, and the files that belong to none. A node's files sit
// in a directory named after its ID.
func (ws *WorkspaceFileStore) conflictNodes(ctx context.Context, paths []string) (nodes []ConflictNode, files []string) {
	seen := map[ksid.ID]struct{}{}
	for _, p := range paths {
		if id, err := ksid.Parse(path.Base(path.Dir(p))); err == nil && !id.IsZero() {
			if _, ok := seen[id]; ok {
				continue
			}
			if node, err := ws.ReadNode(ctx, id); err == nil {
				seen[id] = struct{}{}
				nodes = append(nodes, ConflictNode{ID: id, Title: node.Title})
				continue
			}
		}
		files = append(files, p)
	}
	return nodes, files
}

// refreshCache rebuilds only the legacy parent cache. It must never change
// the published bounded index or the ancestry used by bounded readers.
func (ws *WorkspaceFileStore) refreshCache() error {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	paths := newNodePathIndex(false)
	if err := paths.scan(func() error { return nil }, ws.wsDir); err != nil {
		return err
	}
	ws.cache = paths.parents
	return nil
}

// scanIndex publishes complete identity/ancestry data from a repository read transaction.
func (ws *WorkspaceFileStore) scanIndex(check func() error) error {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	paths := newNodePathIndex(true)
	if err := paths.scan(check, ws.wsDir); err != nil {
		return err
	}
	ws.cache = maps.Clone(paths.parents)
	ws.indexParents = paths.parents
	ws.pathChildren = paths.children
	ws.discoverable = paths.discoverable
	ws.rebuildIndexLocked()
	return nil
}

// getParent returns the parent ID for a node.
// Returns 0 if the node is at the root or not found (caller handles not found via file system).
// Refreshes cache if node is not found.
func (ws *WorkspaceFileStore) getParent(id ksid.ID) ksid.ID {
	ws.mu.RLock()
	if parent, found := ws.cache[id]; found {
		ws.mu.RUnlock()
		return parent
	}
	ws.mu.RUnlock()

	// Not found in cache, try refreshing
	if err := ws.refreshCache(); err != nil {
		slog.Error("failed to refresh cache", "error", err)
		return 0
	}

	ws.mu.RLock()
	defer ws.mu.RUnlock()
	return ws.cache[id]
}

// setParent updates the cache with a new parent relationship.
func (ws *WorkspaceFileStore) setParent(id, parentID ksid.ID) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.setIndexParentLocked(id, parentID)
}

// deleteFromCache removes a node from the cache.
func (ws *WorkspaceFileStore) deleteFromCache(id ksid.ID) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.deleteIndexSubtreeLocked(id)
}

// admitGrowth refuses a growing write that adds pages and tables and brings
// size incoming bytes when a count would exceed its ceiling, or the measured usage plus size would exceed
// the workspace, organization or server storage ceiling. Byte limits are
// coarse: size is the new content's length, never net of what it replaces, so
// one write may overshoot a ceiling by its own size and concurrent writers in
// different workspaces by their combined size. Counts are exact: callers hold
// the repository mutation gate, and admitGrowth scans the workspace and
// records the scan in the pool. Other workspaces see that scan; they miss
// this write until the workspace's next check or deletion, within the same
// overshoot. Callers decide what grows: replacing content with fewer or equal
// bytes is never checked, so it stays usable over a lowered limit.
// Administrators are checked like every caller. A failed scan stops the
// server; see measure.
func (ws *WorkspaceFileStore) admitGrowth(pages, tables int, size int64) error {
	u, err := ws.measure()
	if err != nil {
		return err
	}
	if err := quotaGrowth("pages", int64(u.pages), int64(u.pages+pages), int64(ws.quotas.MaxPages)); err != nil {
		return err
	}
	if err := quotaGrowth("tables per workspace", int64(u.tables), int64(u.tables+tables), int64(ws.quotas.MaxTablesPerWorkspace)); err != nil {
		return err
	}
	if u.bytes+size > ws.quotas.MaxStorageBytes {
		return &QuotaError{Scope: QuotaScopeWorkspace, Resource: "storage bytes", Limit: ws.quotas.MaxStorageBytes}
	}
	return ws.pool.admit(ws.org, size)
}

// admitFile admits writing size bytes to the file name, creating tables
// tables: only a write that grows the file or creates a table is checked.
func (ws *WorkspaceFileStore) admitFile(name string, size int64, tables int) error {
	old, err := fileBytes(name)
	if err != nil {
		return err
	}
	if size <= old && tables == 0 {
		return nil
	}
	return ws.admitGrowth(0, tables, size)
}

// measure records this workspace's current usage in the pool. A failure
// stops the server, as storagePool specifies, and is returned so the request
// that hit it fails. Callers hold the repository mutation gate.
func (ws *WorkspaceFileStore) measure() (workspaceUsage, error) {
	u, err := ws.pool.measure(ws.id, ws.org, ws.wsDir)
	if err != nil {
		ws.pool.shutdown(err)
	}
	return u, err
}

// remeasure measures this workspace after a mutation, so other workspaces
// see what a deletion freed or a failed write left.
func (ws *WorkspaceFileStore) remeasure() error {
	_, err := ws.measure()
	return err
}

// Path helpers

// relativeDir returns the directory of a node relative to the workspace, with
// slashes on every system, as Git expects.
// Top-level nodes (parentID=0) are stored directly in workspace dir.
// Nested nodes include their parent chain in the path.
func (ws *WorkspaceFileStore) relativeDir(id, parentID ksid.ID) string {
	// Build path from parent chain, stopping at workspace level (parentID=0).
	var parts []string
	for p := parentID; !p.IsZero(); p = ws.getParent(p) {
		parts = append(parts, p.String())
	}
	slices.Reverse(parts)
	parts = append(parts, id.String())
	return path.Join(parts...)
}

// pageDir returns the absolute directory path for a node.
func (ws *WorkspaceFileStore) pageDir(id, parentID ksid.ID) string {
	return filepath.Join(ws.wsDir, ws.relativeDir(id, parentID))
}

func (ws *WorkspaceFileStore) pageIndexFile(id, parentID ksid.ID) string {
	return filepath.Join(ws.pageDir(id, parentID), "index.md")
}

func (ws *WorkspaceFileStore) tableRecordsFile(id, parentID ksid.ID) string {
	return filepath.Join(ws.pageDir(id, parentID), "data.jsonl")
}

func (ws *WorkspaceFileStore) tableMetadataFile(id, parentID ksid.ID) string {
	return filepath.Join(ws.pageDir(id, parentID), "metadata.json")
}

// gitPath builds a git-relative path by walking up the parent chain.
// parentID must be passed explicitly because during node creation,
// the node doesn't exist in the cache yet (it's added after gitPath is called).
func (ws *WorkspaceFileStore) gitPath(parentID, id ksid.ID, fileName string) string {
	return path.Join(ws.relativeDir(id, parentID), fileName)
}

// writePageFile writes the page file.
func (ws *WorkspaceFileStore) writePageFile(id, parentID ksid.ID, p *page) error {
	data := formatMarkdownFile(p)
	filePath := ws.pageIndexFile(id, parentID)
	if err := ws.admitFile(filePath, int64(len(data)), 0); err != nil {
		return err
	}
	if err := os.MkdirAll(ws.pageDir(id, parentID), 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for user data directories
		return fmt.Errorf("failed to create directory: %w", err)
	}
	if err := storage.WriteFile(filePath, data); err != nil {
		return fmt.Errorf("failed to write page: %w", err)
	}
	return nil
}

func (ws *WorkspaceFileStore) mutatePage(ctx context.Context, id ksid.ID, expectedRevision string, author git.Author, mutate func(*page)) (*Node, error) {
	var node *Node
	err := ws.repo.CommitTx(ctx, author, func() (string, []string, error) {
		parent := ws.getParent(id)
		current, p, err := ws.readNodeFromPath(ws.pageDir(id, parent), id, parent)
		if err != nil {
			return "", nil, err
		}
		if p == nil {
			return "", nil, ErrNodeNotFound
		}
		revision, err := Revision(ctx, p.title, strings.NewReader(p.content), int64(len(p.content)))
		if err != nil {
			return "", nil, err
		}
		if expectedRevision == "" || revision != expectedRevision {
			return "", nil, &RevisionConflictError{CurrentRevision: revision}
		}
		previousPageTitle, previousBody := p.title, p.content
		previousTitle := current.Title
		mutate(p)
		p.modified = apidto.Now()
		// Parse the exact bytes being persisted so normalization and the returned
		// revision describe one saved snapshot, without a post-transaction read.
		data := formatMarkdownFile(p)
		canonical := ParseMarkdown(data)
		revision, err = Revision(ctx, canonical.title, strings.NewReader(canonical.content), int64(len(canonical.content)))
		if err != nil {
			return "", nil, err
		}
		if previousBody == canonical.content && previousPageTitle == canonical.title {
			node = current
			node.Revision = revision
			return "", nil, nil
		}
		if err := ws.admitFile(ws.pageIndexFile(id, parent), int64(len(data)), 0); err != nil {
			return "", nil, err
		}
		if err := storage.WriteFile(ws.pageIndexFile(id, parent), data); err != nil {
			return "", nil, err
		}
		node = current
		if node.Type == NodeTypeDocument {
			node.Title = canonical.title
		}
		node.Content, node.Revision = canonical.content, revision
		node.Created, node.Modified = canonical.created, canonical.modified
		node.Icon, node.Cover = canonical.icon, canonical.cover
		node.Changes = NodeChanges{Body: previousBody != canonical.content || previousPageTitle != canonical.title, Title: previousTitle != node.Title}
		ws.links.update(id, node.Content)
		return "update: page " + id.String(), []string{ws.gitPath(parent, id, "index.md")}, nil
	})
	return node, err
}

// deletePage deletes a node and its subtree without committing. It returns
// the removed regular files so the commit stages every deletion: a table-only
// node has no index.md, and descendants and assets live below the node.
func (ws *WorkspaceFileStore) deletePage(id ksid.ID) (_ []string, err error) {
	if id.IsZero() {
		return nil, ErrNodeNotFound // No node with ID 0 exists
	}

	parentID := ws.getParent(id)
	dir := ws.pageDir(id, parentID)
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNodeNotFound
		}
		return nil, fmt.Errorf("inspect page before deletion: %w", err)
	}
	var files []string
	if err := filepath.WalkDir(dir, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Staging files are never tracked, so staging their removal would fail.
		if !entry.IsDir() && !strings.HasPrefix(entry.Name(), storage.AtomicFilePrefix) {
			rel, err := filepath.Rel(ws.wsDir, p)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list page before deletion: %w", err)
	}
	// A removal that fails part way has freed some bytes too.
	defer func() { err = errors.Join(err, ws.remeasure()) }()
	if err := utils.RetryInUse(func() error { return os.RemoveAll(dir) }); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNodeNotFound
		}
		return nil, fmt.Errorf("failed to delete page: %w", err)
	}
	ws.deleteFromCache(id)
	return files, nil
}

// iterPagesRecursive recursively yields pages from a directory and its subdirectories.
func (ws *WorkspaceFileStore) iterPagesRecursive(dir string, parentID ksid.ID, yield func(*Node) bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id, err := ksid.Parse(entry.Name())
		if err != nil {
			continue
		}
		if _, err := os.Stat(ws.pageIndexFile(id, parentID)); err == nil {
			if node, err := ws.ReadPage(id); err == nil {
				if !yield(node) {
					return
				}
			}
		}
		// Recursively yield children
		ws.iterPagesRecursive(filepath.Join(dir, entry.Name()), id, yield)
	}
}

// readNodeFromPath reads a node and its canonical page from node directory dir.
func (ws *WorkspaceFileStore) readNodeFromPath(dir string, id, parentID ksid.ID) (*Node, *page, error) {
	node := &Node{ID: id, ParentID: parentID, Type: NodeTypeDocument}
	var p *page
	indexData, err := os.ReadFile(filepath.Join(dir, "index.md")) //nolint:gosec // G304: dir is constructed from validated ids
	if err == nil {
		p = ParseMarkdown(indexData)
		node.Title = p.title
		node.Content = p.content
		node.Created = p.created
		node.Modified = p.modified
		node.Icon = p.icon
		node.Cover = p.cover
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("failed to read page: %w", err)
	}
	switch t, err := ws.readTable(dir, id, p != nil, 0); {
	case err == nil:
		t.apply(node)
	case !errors.Is(err, ErrTableNotFound):
		return nil, nil, err
	case p == nil:
		return nil, nil, ErrNodeNotFound
	}
	return node, p, nil
}

// readTable reads the table part of the node directory dir, page telling
// whether it holds index.md, and returns ErrTableNotFound when classifyNode
// finds no table.
// metadata.json owns the properties and views, and the title when non-empty,
// so a views-only file keeps the page title. Without metadata.json properties,
// missing or null, as the Notion importer writes tables, the properties come
// from the data.jsonl schema header, which admission also counts as the table's
// columns. A table without a page or a metadata.json title takes the title the
// import manifest recorded; persisting the table writes it to metadata.json.
// A positive limit bounds the metadata.json read, as snapshot and summary
// readers require; zero reads it whole, as node, table and deletion readers
// always have, because no writer bounds it. The schema header is always read
// whole: the importer bounds its columns, not its size, so one select with
// many options can exceed any metadata bound.
//
// TODO: an imported table whose data.jsonl header exceeds
// MaxSnapshotMetadataBytes breaks summaries once the app edits it: the edit
// writes the header's properties into metadata.json (marshalTableMetadata), and
// the bounded read here then fails with "table metadata exceeds snapshot limit".
// readSummary returns that error, so ReadPageSnapshot and the node listings,
// including the Go Mode node listing, fail for the table and for every page
// that holds it. Confirmed by reading the code; no test reproduces it. Either
// bound metadata.json at its writers, which rejects input v1 accepts and so
// needs a v2 route, or let summaries degrade past the bound.
func (ws *WorkspaceFileStore) readTable(dir string, id ksid.ID, page bool, limit int64) (*tableContent, error) {
	t := &tableContent{hybrid: page}
	f, err := os.Open(filepath.Join(dir, "metadata.json")) //nolint:gosec // G304: dir is constructed from validated ids
	hasMetadata := err == nil
	switch {
	case hasMetadata:
		var src io.Reader = f
		if limit > 0 {
			src = io.LimitReader(f, limit+1)
		}
		data, e := io.ReadAll(src)
		if e := errors.Join(e, f.Close()); e != nil {
			return nil, e
		}
		if limit > 0 && int64(len(data)) > limit {
			return nil, errors.New("table metadata exceeds snapshot limit")
		}
		var m contentv1.Table
		if e := json.Unmarshal(data, &m); e != nil {
			return nil, fmt.Errorf("failed to parse table metadata: %w", e)
		}
		if e := checkTableMetadataVersion(m.Version); e != nil {
			return nil, e
		}
		t.created, t.modified = m.Created, m.Modified
		t.properties, t.views = m.Properties, m.Views
		t.title, t.titled = m.Title, m.Title != ""
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	case page:
		return nil, ErrTableNotFound
	}
	if t.properties == nil {
		h, err := jsonldb.ReadSchemaHeader(filepath.Join(dir, "data.jsonl"))
		switch {
		case err == nil:
			if len(h.Properties) > 0 {
				if err := json.Unmarshal(h.Properties, &t.properties); err != nil {
					return nil, fmt.Errorf("decode table header properties: %w", err)
				}
			}
		case !errors.Is(err, fs.ErrNotExist):
			return nil, err
		case !hasMetadata:
			return nil, ErrTableNotFound
		}
	}
	if !t.titled && !page {
		t.title, t.titled = ws.importedTitle(id), true
	}
	if t.revision, err = tableSchemaRevision(t.properties); err != nil {
		return nil, err
	}
	return t, nil
}

// Helper functions

// ParseMarkdown parses a markdown file with optional YAML front matter.
func ParseMarkdown(data []byte) *page {
	content := string(data)
	var title, icon, cover string
	var created, modified apidto.Time

	if strings.HasPrefix(content, "---") {
		parts := strings.SplitN(content, "\n---", 2)
		if len(parts) == 2 {
			frontMatter := parts[0][4:]
			content = strings.TrimLeft(parts[1], "\n")
			for line := range strings.SplitSeq(frontMatter, "\n") {
				switch {
				case strings.HasPrefix(line, "title:"):
					title = strings.TrimSpace(strings.TrimPrefix(line, "title:"))
				case strings.HasPrefix(line, "created:"):
					dateStr := strings.TrimSpace(strings.TrimPrefix(line, "created:"))
					if t, err := time.Parse(time.RFC3339, dateStr); err == nil {
						created = apidto.FromTime(t)
					}
				case strings.HasPrefix(line, "modified:"):
					dateStr := strings.TrimSpace(strings.TrimPrefix(line, "modified:"))
					if t, err := time.Parse(time.RFC3339, dateStr); err == nil {
						modified = apidto.FromTime(t)
					}
				case strings.HasPrefix(line, "icon:"):
					icon = strings.TrimSpace(strings.TrimPrefix(line, "icon:"))
				case strings.HasPrefix(line, "cover:"):
					cover = strings.TrimSpace(strings.TrimPrefix(line, "cover:"))
				}
			}
		}
	}

	if created.IsZero() {
		created = apidto.Now()
	}
	if modified.IsZero() {
		modified = apidto.Now()
	}

	return &page{
		title:    title,
		content:  content,
		created:  created,
		modified: modified,
		icon:     icon,
		cover:    cover,
	}
}

func formatMarkdownFile(p *page) []byte {
	var buf bytes.Buffer
	buf.WriteString("---")
	buf.WriteString("\ntitle: " + p.title + "\n")
	buf.WriteString("created: " + p.created.AsTime().Format(time.RFC3339) + "\n")
	buf.WriteString("modified: " + p.modified.AsTime().Format(time.RFC3339) + "\n")
	if len(p.tags) > 0 {
		buf.WriteString("tags: [" + strings.Join(p.tags, ", ") + "]\n")
	}
	if p.icon != "" {
		buf.WriteString("icon: " + p.icon + "\n")
	}
	if p.cover != "" {
		buf.WriteString("cover: " + p.cover + "\n")
	}
	buf.WriteString("---")
	buf.WriteString("\n\n")
	buf.WriteString(p.content)
	return buf.Bytes()
}

// ExtractLinkedNodeIDs extracts all node IDs from relative path links in markdown content.
// Matches links like [text](../nodeID/index.md) and extracts the nodeID from the directory name.
func ExtractLinkedNodeIDs(content string) []ksid.ID {
	matches := relativeLinkRe.FindAllStringSubmatch(content, -1)
	seen := make(map[string]struct{})
	var ids []ksid.ID

	for _, match := range matches {
		if len(match) < 3 {
			continue
		}
		href := match[2]
		if strings.HasPrefix(href, "/") || strings.HasPrefix(href, "http") {
			continue
		}
		nodeIDStr := filepath.Base(filepath.Dir(href))
		if _, ok := seen[nodeIDStr]; ok {
			continue
		}
		seen[nodeIDStr] = struct{}{}
		id, err := ksid.Parse(nodeIDStr)
		if err == nil && !id.IsZero() {
			ids = append(ids, id)
		}
	}
	return ids
}

// importedTitle returns the title that the Notion import manifest, nodes.jsonl
// at the workspace root, records for table id, or "" without one. The importer
// stores no other copy of a table title. A title is presentation only: a
// missing, unreadable or malformed manifest, an overlong line, or a malformed or
// partial line yields no title for the affected entries and never fails a read.
// Each manifest change is parsed and its failures logged once; the result stays
// cached until the file's identity, size or modification time changes.
//
// TODO: imported table icons and covers are hidden. Mapper.MapDatabaseIconCover
// downloads them, so they are stored and charged, but only nodes.jsonl records
// them; this reads only titles, and metadata.json (contentv1.Table) has no icon
// or cover field. Persist them where readTable reads them, or read them here.
func (ws *WorkspaceFileStore) importedTitle(id ksid.ID) string {
	manifest := filepath.Join(ws.wsDir, "nodes.jsonl")
	st, err := os.Stat(manifest)
	ws.titlesMu.Lock()
	defer ws.titlesMu.Unlock()
	c := &ws.importTitles
	switch {
	case errors.Is(err, fs.ErrNotExist):
		*c = importTitles{}
	case err != nil:
		if c.failure != err.Error() {
			slog.Warn("Import manifest unavailable; imported tables show no title", "err", err)
		}
		*c = importTitles{failure: err.Error()}
	case c.info == nil || !os.SameFile(c.info, st) || c.info.Size() != st.Size() || !c.info.ModTime().Equal(st.ModTime()):
		titles, bad, err := readManifestTitles(manifest)
		if err != nil || bad > 0 {
			slog.Warn("Import manifest partly unreadable; affected tables show no title", "path", manifest, "skipped_lines", bad, "err", err)
		}
		*c = importTitles{info: st, titles: titles}
	}
	return c.titles[id]
}

// writeTable writes table metadata without committing.
func (ws *WorkspaceFileStore) writeTable(node *Node, isNew bool) error {
	tables, err := ws.checkTableShape(node.ID, node.Properties)
	if err != nil {
		return err
	}
	parentID := node.ParentID
	metadataFile := ws.tableMetadataFile(node.ID, parentID)

	now := apidto.Now()
	var created contentv1.Timestamp
	if isNew {
		created = contentv1.NewTimestamp(now)
	} else if oldData, err := os.ReadFile(metadataFile); err == nil { //nolint:gosec // G304: metadataFile is constructed from validated id
		// A rewrite keeps the table's creation time.
		var old contentv1.Table
		if err := json.Unmarshal(oldData, &old); err == nil {
			created = old.Created
		}
	}
	data, err := marshalTableMetadata(node.Title, created, now, node.Properties, node.Views)
	if err != nil {
		return err
	}

	if err := ws.admitFile(metadataFile, int64(len(data)), tables); err != nil {
		return err
	}

	if err := os.MkdirAll(ws.pageDir(node.ID, parentID), 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for user data directories
		return fmt.Errorf("failed to create directory: %w", err)
	}

	if err := storage.WriteFile(metadataFile, data); err != nil {
		return fmt.Errorf("failed to write metadata: %w", err)
	}
	return nil
}

// appendRecord appends a record to a table without committing.
func (ws *WorkspaceFileStore) appendRecord(tableID, tableParentID ksid.ID, record *contentv1.DataRecord) error {
	recordsFile := ws.tableRecordsFile(tableID, tableParentID)

	// A direct append can introduce the first JSONL table into an existing
	// page directory. The storage boundary must charge that table slot too.
	tables := 0
	if _, err := os.Stat(recordsFile); errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Stat(ws.tableMetadataFile(tableID, tableParentID)); errors.Is(err, fs.ErrNotExist) {
			tables = 1
		} else if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	table, err := jsonldb.NewTable[*contentv1.DataRecord](recordsFile, nil)
	if err != nil {
		return fmt.Errorf("failed to open table: %w", err)
	}
	if table.Len() >= ws.quotas.MaxRecordsPerTable {
		return &QuotaError{Scope: QuotaScopeWorkspace, Resource: "records per table", Limit: int64(ws.quotas.MaxRecordsPerTable)}
	}

	line, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := ws.admitGrowth(0, tables, int64(len(line))); err != nil {
		return err
	}
	if err := table.Append(record); err != nil {
		return fmt.Errorf("failed to append record: %w", err)
	}
	return nil
}

// saveAsset streams an asset without committing.
func (ws *WorkspaceFileStore) saveAsset(nodeID, parentID ksid.ID, assetName string, data io.Reader, size int64) (*Asset, error) {
	if size < 0 {
		return nil, errors.New("negative asset size")
	}
	filePath, err := ws.assetPath(nodeID, parentID, assetName)
	if err != nil {
		return nil, err
	}
	old, err := fileBytes(filePath)
	if err != nil {
		return nil, err
	}
	if err := quotaGrowth("asset bytes", old, size, ws.quotas.MaxAssetSizeBytes); err != nil {
		return nil, err
	}
	if err := ws.admitFile(filePath, size, 0); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for user data directories
		return nil, fmt.Errorf("failed to create directory: %w", err)
	}

	if err := storage.WriteFileReader(filePath, data, size); err != nil {
		return nil, fmt.Errorf("failed to write asset: %w", err)
	}

	info, err := os.Stat(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to stat asset: %w", err)
	}

	return &Asset{
		ID:       assetName,
		Name:     assetName,
		MimeType: AssetMIMEType(assetName),
		Size:     info.Size(),
		Created:  apidto.FromTime(info.ModTime()),
		Path:     filePath,
	}, nil
}

// deleteAsset deletes an asset without committing.
func (ws *WorkspaceFileStore) deleteAsset(nodeID, parentID ksid.ID, assetName string) error {
	filePath, err := ws.assetPath(nodeID, parentID, assetName)
	if err != nil {
		return err
	}
	if err := os.Remove(filePath); err != nil {
		if os.IsNotExist(err) {
			return errAssetNotFound
		}
		return fmt.Errorf("failed to delete asset: %w", err)
	}
	return ws.remeasure()
}

// createNode creates a new node without committing.
// If parentID is zero, the node is created at the root level.
// Otherwise, it is created under the parent directory.
func (ws *WorkspaceFileStore) createNode(title string, nodeType NodeType, parentID ksid.ID) (*Node, []string, error) {
	id := ksid.NewID()
	now := apidto.Now()

	node := &Node{
		ID:       id,
		ParentID: parentID,
		Title:    title,
		Type:     nodeType,
		Created:  now,
		Modified: now,
	}

	// Calculate total storage needed before writing
	var totalSize int64
	var pageData []byte
	var metadataData []byte
	pages, tables := 0, 0

	if nodeType == NodeTypeDocument || nodeType == NodeTypeHybrid {
		pages = 1
		p := &page{
			title:    title,
			content:  "",
			created:  now,
			modified: now,
		}
		pageData = formatMarkdownFile(p)
		totalSize += int64(len(pageData))
	}

	if nodeType == NodeTypeTable || nodeType == NodeTypeHybrid {
		tables = 1
		var err error
		metadataData, err = marshalTableMetadata(title, contentv1.NewTimestamp(now), now, nil, nil)
		if err != nil {
			return nil, nil, err
		}
		totalSize += int64(len(metadataData))
	}

	// Admit the whole node before writing any files.
	if err := ws.admitGrowth(pages, tables, totalSize); err != nil {
		return nil, nil, err
	}

	var files []string

	if nodeType == NodeTypeDocument || nodeType == NodeTypeHybrid {
		if err := os.MkdirAll(ws.pageDir(id, parentID), 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for user data directories
			return nil, nil, fmt.Errorf("failed to create directory: %w", err)
		}

		if err := storage.WriteFile(ws.pageIndexFile(id, parentID), pageData); err != nil {
			return nil, nil, fmt.Errorf("failed to write page: %w", err)
		}
		files = append(files, ws.gitPath(parentID, id, "index.md"))
	}

	if nodeType == NodeTypeTable || nodeType == NodeTypeHybrid {
		if err := os.MkdirAll(ws.pageDir(id, parentID), 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for user data directories
			return nil, nil, fmt.Errorf("failed to create directory: %w", err)
		}

		if err := storage.WriteFile(ws.tableMetadataFile(id, parentID), metadataData); err != nil {
			return nil, nil, fmt.Errorf("failed to write metadata: %w", err)
		}
		files = append(files, ws.gitPath(parentID, id, "metadata.json"))
	}

	ws.setParent(id, parentID)

	return node, files, nil
}

func (ws *WorkspaceFileStore) listNodeSummaries(ctx context.Context, parent *ksid.ID, after ksid.ID, limit int) (out NodeSummaryPage, err error) {
	if limit < 1 || limit > 100 {
		return out, errors.New("invalid node page size")
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	ws.mu.RLock()
	ready := ws.indexReady
	ws.mu.RUnlock()
	if !ready {
		if err := ws.scanIndex(ctx.Err); err != nil {
			return out, err
		}
	}
	ws.mu.RLock()
	ids := ws.nodeIDs
	if parent != nil {
		ids = ws.childIDs[*parent]
	}
	out.Total = len(ids)
	at, _ := slices.BinarySearch(ids, after)
	for at < len(ids) && ids[at] <= after {
		at++
	}
	selected := slices.Clone(ids[at:min(at+limit, len(ids))])
	more := at+len(selected) < len(ids)
	ws.mu.RUnlock()
	out.Nodes = make([]*Node, 0, len(selected))
	for _, id := range selected {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		n, e := ws.readNodeSummary(ctx, id, MaxSnapshotMetadataBytes)
		if errors.Is(e, ErrNodeNotFound) {
			// Its content vanished or became unsafe since discovery.
			ws.hideNode(id)
			continue
		}
		if e != nil {
			return out, fmt.Errorf("read node %s summary: %w", id, e)
		}
		out.Nodes = append(out.Nodes, n)
	}
	if more && len(selected) > 0 {
		out.Next = selected[len(selected)-1]
	}
	return out, nil
}

// readNodeSummary reads an indexed node's summary; limit bounds its table
// files as readTable defines.
func (ws *WorkspaceFileStore) readNodeSummary(ctx context.Context, id ksid.ID, limit int64) (*Node, error) {
	p, dir, err := ws.indexedNodePath(ctx, id)
	if err != nil {
		return nil, err
	}
	n, _, err := ws.readSummary(ctx, dir, id, p, limit)
	return n, err
}

func (ws *WorkspaceFileStore) readSummary(ctx context.Context, dir string, id, parent ksid.ID, limit int64) (node *Node, header *page, resultErr error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	n := &Node{ID: id, ParentID: parent, Type: NodeTypeDocument}
	var p *page
	f, err := os.Open(filepath.Join(dir, "index.md")) //nolint:gosec // G304: dir is constructed from validated ids
	if err == nil {
		p, _, _, err = pageHeader(ctx, f)
		err = errors.Join(err, f.Close())
		if err != nil {
			return nil, nil, err
		}
		n.Title = p.title
		n.Created = p.created
		n.Modified = p.modified
		n.Icon = p.icon
		n.Cover = p.cover
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	switch t, err := ws.readTable(dir, id, p != nil, limit); {
	case err == nil:
		t.apply(n)
	case !errors.Is(err, ErrTableNotFound):
		return nil, nil, err
	case p == nil:
		return nil, nil, ErrNodeNotFound
	}
	ws.mu.RLock()
	n.HasChildren = len(ws.childIDs[id]) > 0
	ws.mu.RUnlock()
	return n, p, nil
}

func (ws *WorkspaceFileStore) rebuildIndexLocked() {
	ws.nodeIDs = make([]ksid.ID, 0, len(ws.discoverable))
	ws.childIDs = make(map[ksid.ID][]ksid.ID)
	for id := range ws.discoverable {
		p := ws.indexParents[id]
		ws.nodeIDs = append(ws.nodeIDs, id)
		ws.childIDs[p] = append(ws.childIDs[p], id)
	}
	slices.Sort(ws.nodeIDs)
	for _, ids := range ws.childIDs {
		slices.Sort(ids)
	}
	ws.indexReady = true
}

func (ws *WorkspaceFileStore) setIndexParentLocked(id, parent ksid.ID) {
	ws.cache[id] = parent
	if !ws.indexReady {
		return
	}
	old, ok := ws.indexParents[id]
	ws.indexParents[id] = parent
	ws.discoverable[id] = struct{}{}
	if ok {
		ws.pathChildren[old] = removeID(ws.pathChildren[old], id)
		ws.childIDs[old] = removeID(ws.childIDs[old], id)
	}
	ws.pathChildren[parent] = insertID(ws.pathChildren[parent], id)
	ws.nodeIDs = insertID(ws.nodeIDs, id)
	ws.childIDs[parent] = insertID(ws.childIDs[parent], id)
}

// hideNode keeps directory ancestry while withdrawing its missing content.
func (ws *WorkspaceFileStore) hideNode(id ksid.ID) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if !ws.indexReady {
		return
	}
	delete(ws.discoverable, id)
	ws.nodeIDs = removeID(ws.nodeIDs, id)
	p := ws.indexParents[id]
	ws.childIDs[p] = removeID(ws.childIDs[p], id)
}

func (ws *WorkspaceFileStore) deleteIndexSubtreeLocked(id ksid.ID) {
	if !ws.indexReady {
		children := make(map[ksid.ID][]ksid.ID)
		for child, p := range ws.cache {
			children[p] = append(children[p], child)
		}
		pending := []ksid.ID{id}
		for len(pending) > 0 {
			at := len(pending) - 1
			node := pending[at]
			pending = pending[:at]
			pending = append(pending, children[node]...)
			delete(ws.cache, node)
		}
		return
	}
	for len(ws.pathChildren[id]) > 0 {
		ws.deleteIndexSubtreeLocked(ws.pathChildren[id][0])
	}
	p := ws.indexParents[id]
	delete(ws.cache, id)
	delete(ws.indexParents, id)
	delete(ws.discoverable, id)
	delete(ws.pathChildren, id)
	ws.pathChildren[p] = removeID(ws.pathChildren[p], id)
	delete(ws.childIDs, id)
	ws.childIDs[p] = removeID(ws.childIDs[p], id)
	ws.nodeIDs = removeID(ws.nodeIDs, id)
}

// indexedNodePath resolves exclusively through published ancestry while the
// caller holds the repository read transaction. Legacy misses cannot change it.
func (ws *WorkspaceFileStore) indexedNodePath(ctx context.Context, id ksid.ID) (parent ksid.ID, dir string, err error) {
	ws.mu.RLock()
	ready := ws.indexReady
	ws.mu.RUnlock()
	if !ready {
		if err := ws.scanIndex(ctx.Err); err != nil {
			return 0, "", err
		}
	}
	ws.mu.RLock()
	p, found := ws.indexParents[id]
	if !found {
		ws.mu.RUnlock()
		return 0, "", ErrNodeNotFound
	}
	var parts []string
	for node := id; node != 0; node = ws.indexParents[node] {
		parts = append(parts, node.String())
	}
	ws.mu.RUnlock()
	slices.Reverse(parts)
	return p, filepath.Join(ws.wsDir, filepath.Join(parts...)), nil
}

// scanUsage measures the content of the workspace directory dir. A missing
// dir holds nothing, and an entry removed during the scan is not counted;
// any other error fails the scan. Windows refuses to list a directory that
// another process is deleting, so such a scan starts over.
func scanUsage(dir string) (out workspaceUsage, err error) {
	err = utils.RetryInUse(func() (err error) {
		out, err = scanUsageOnce(dir)
		return err
	})
	return out, err
}

func scanUsageOnce(dir string) (out workspaceUsage, err error) {
	tables := make(map[string]struct{})
	err = filepath.WalkDir(dir, func(p string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			if p == dir {
				return filepath.SkipAll
			}
			return nil
		}
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if usageSkips(rel, entry.IsDir()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// Only regular files are content; links and special files are skipped.
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		out.bytes += info.Size()
		switch nodeFile(rel) {
		case "index.md":
			out.pages++
		case "metadata.json", "data.jsonl":
			tables[path.Dir(rel)] = struct{}{}
		}
		return nil
	})
	out.tables = len(tables)
	return out, err
}

// checkTableShape checks the column ceiling and reports the tables that
// writing the metadata of id creates, for the caller's admission.
func (ws *WorkspaceFileStore) checkTableShape(id ksid.ID, properties []contentv1.Property) (tables int, err error) {
	before := 0
	old, err := ws.ReadTable(id)
	if err == nil {
		before = len(old.Properties)
	} else if !errors.Is(err, ErrTableNotFound) {
		return 0, err
	}
	if err := quotaGrowth("columns per table", int64(before), int64(len(properties)), int64(ws.quotas.MaxColumnsPerTable)); err != nil {
		return 0, err
	}
	if errors.Is(err, ErrTableNotFound) {
		if _, err := os.Stat(ws.tableRecordsFile(id, ws.getParent(id))); errors.Is(err, fs.ErrNotExist) {
			return 1, nil
		} else if err != nil {
			return 0, err
		}
	}
	return 0, nil
}

// assetPath resolves the asset name of node nodeID. The root node has no
// assets.
func (ws *WorkspaceFileStore) assetPath(nodeID, parentID ksid.ID, name string) (string, error) {
	if nodeID.IsZero() {
		return "", ErrNodeNotFound
	}
	if !isAssetName(name) {
		return "", errors.New("invalid asset name")
	}
	return filepath.Join(ws.pageDir(nodeID, parentID), name), nil
}

// ConflictError reports a pull whose merge conflicted. It names the existing
// pages and tables that hold a conflicting file and wraps the error with the
// *[git.ConflictError].
type ConflictError struct {
	// Nodes are the pages and tables, in the order of their first conflicting
	// file.
	Nodes []ConflictNode
	// Files are the conflicting files that belong to no existing node.
	Files []string
	Err   error
}

// Error describes the conflict.
func (e *ConflictError) Error() string { return e.Err.Error() }

// Unwrap returns the pull's error.
func (e *ConflictError) Unwrap() error { return e.Err }

// ConflictNode is a page or table that holds a conflicting file.
type ConflictNode struct {
	ID    ksid.ID
	Title string
}

// isAssetName reports whether name can name an asset: one path element inside
// a node directory that is not node content, Git metadata or a temporary file.
func isAssetName(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.Base(name) == name && !strings.ContainsAny(name, "/\\") &&
		name != "index.md" && name != "metadata.json" && name != "data.jsonl" && name != ".git" &&
		!strings.HasPrefix(name, storage.AtomicFilePrefix) && !strings.HasPrefix(name, ".jsonldb-")
}

// classifyNode classifies a node directory by the content files it holds:
// index.md makes a page and metadata.json a table, both a hybrid. data.jsonl
// alone also makes a table: the Notion importer stores a database without views
// that way, and admission charges it the table allocation that metadata.json
// later shares. Beside index.md, data.jsonl without metadata.json leaves a
// document. It returns "" for a directory that holds no node.
//
// TODO: the table predicate is not shared. index.md plus data.jsonl without
// metadata.json classifies as a document here, yet appendRecord charges it a
// table slot and the usage scan (nodeFile in workspace_quota.go) counts its
// bytes: a hidden, charged table. appendRecord appends to a plain page
// directory; only NodeHandler.CreateRecord's prior ReadTable keeps the HTTP
// route from reaching it. Reject that append in the store, and make
// classifyNode the one predicate that imports, usage scans and table-shape
// checks call.
func classifyNode(page, metadata, records bool) NodeType {
	switch {
	case page && metadata:
		return NodeTypeHybrid
	case page:
		return NodeTypeDocument
	case metadata || records:
		return NodeTypeTable
	}
	return ""
}

// tableContent is the table part of a node directory.
type tableContent struct {
	// created and modified are metadata.json's; nil without one.
	created, modified contentv1.Timestamp
	properties        []contentv1.Property
	views             []contentv1.View
	revision          string
	title             string
	// titled reports that title names the table rather than leaving its page's.
	titled bool
	// hybrid reports that the directory also holds a page.
	hybrid bool
}

// apply sets the table part of n, which already holds its page part, if any.
func (t *tableContent) apply(n *Node) {
	n.Type = NodeTypeTable
	if t.hybrid {
		n.Type = NodeTypeHybrid
	}
	if t.titled {
		n.Title = t.title
	}
	n.Properties, n.Views, n.SchemaRevision = t.properties, t.views, t.revision
}
