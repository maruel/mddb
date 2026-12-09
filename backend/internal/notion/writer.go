// Writes extracted Notion nodes and their assets through hosted workspace admission or standalone exports.

package notion

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sync"

	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"

	notionv1 "github.com/maruel/mddb/backend/internal/notion/data/v1"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/jsonldb"
	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/content"
)

// Writer writes extracted data to mddb storage format.
type Writer struct {
	OutputDir   string
	WorkspaceID string

	store func(context.Context) (*content.WorkspaceFileStore, error)
	// minted reports node IDs that no stored node can have; see
	// content.ImportedNode.New. Nil treats every ID as possibly stored.
	minted func(ksid.ID) bool

	mu sync.Mutex // Serializes nodes.jsonl appends.
}

// NewWriter creates an import writer. App hosts supply the hosted workspace's
// current store, whose admission governs every node and its assets; nil selects
// a standalone CLI export without a running repository or service quotas.
func NewWriter(outputDir, workspaceID string, store func(context.Context) (*content.WorkspaceFileStore, error)) *Writer {
	return &Writer{
		OutputDir:   outputDir,
		WorkspaceID: workspaceID,
		store:       store,
	}
}

// EnsureWorkspace creates the workspace directory if it doesn't exist.
func (w *Writer) EnsureWorkspace() error {
	return os.MkdirAll(w.workspacePath(), 0o755) //nolint:gosec // G301: 0o755 is intentional for data directories
}

// WriteNode writes one node unit: index.md for documents and hybrids;
// metadata.json for views and data.jsonl, whose header holds the properties,
// for tables and hybrids; and the node's staged assets. A hosted unit fits
// workspace admission whole or publishes nothing. The caller keeps ownership of
// the staged assets and discards any this call did not publish.
func (w *Writer) WriteNode(ctx context.Context, node *content.Node, markdownContent string, records []*contentv1.DataRecord, assets []*content.ImportedAsset) error {
	// TODO: a re-import loses table titles. [Extractor.Extract] calls
	// ClearNodesManifest before discovery, so a failed discovery leaves imported
	// tables without the title that WorkspaceFileStore.importedTitle reads from
	// nodes.jsonl. A table with views gets a views-only metadata.json here, which
	// drops a title renamed in the app and reverts it to the Notion title. A table
	// without views keeps the app's metadata.json, whose properties then shadow
	// the new data.jsonl header (readTable). Confirmed by reading the code. Clear
	// the manifest only after discovery succeeds, and merge the app's title and
	// properties into the unit instead of replacing or keeping metadata.json whole.
	if err := ctx.Err(); err != nil {
		return err
	}
	unit := &content.ImportedNode{ID: node.ID, New: w.isMinted(node.ID), Assets: assets}
	if node.Type == content.NodeTypeDocument || node.Type == content.NodeTypeHybrid {
		unit.Page = fmt.Appendf(nil, "---\ntitle: %q\n---\n\n%s", node.Title, markdownContent)
	}
	if node.Type == content.NodeTypeTable || node.Type == content.NodeTypeHybrid {
		if len(node.Views) > 0 {
			data, err := json.Marshal(notionv1.TableMetadata{Views: node.Views}, jsontext.WithIndent("  "), json.Deterministic(true))
			if err != nil {
				return fmt.Errorf("failed to marshal metadata: %w", err)
			}
			unit.Metadata = data
		}
		unit.Table = &content.ImportedTable{Records: records}
		if len(node.Properties) > 0 {
			data, err := json.Marshal(node.Properties)
			if err != nil {
				return fmt.Errorf("failed to marshal properties: %w", err)
			}
			unit.Table.Properties = data
		}
	}
	if w.store != nil {
		ws, err := w.store(ctx)
		if err != nil {
			return err
		}
		return ws.ImportNode(ctx, unit)
	}
	return w.writeStandalone(unit)
}

// StageAsset streams one downloaded asset into private staging for its node's
// unit, bounded by the hosted workspace's asset ceiling. The caller passes it to
// WriteNode and must Discard it unless WriteNode publishes it.
func (w *Writer) StageAsset(ctx context.Context, nodeID ksid.ID, name string, data io.Reader) (*content.ImportedAsset, error) {
	if w.store != nil {
		ws, err := w.store(ctx)
		if err != nil {
			return nil, err
		}
		return ws.StageAsset(ctx, nodeID, w.isMinted(nodeID), name, data)
	}
	staged, err := storage.StageFile(w.workspacePath(), data, math.MaxInt64)
	if err != nil {
		return nil, fmt.Errorf("failed to write file: %w", err)
	}
	return &content.ImportedAsset{Name: name, File: staged}, nil
}

// ClearNodesManifest removes the nodes.jsonl file to prepare for a fresh import.
// Call this at the start of an import to avoid duplicate entries.
func (w *Writer) ClearNodesManifest() error {
	path := filepath.Join(w.workspacePath(), "nodes.jsonl")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove nodes.jsonl: %w", err)
	}
	return nil
}

// WriteNodeEntry appends a node entry to the manifest file (nodes.jsonl).
func (w *Writer) WriteNodeEntry(node *content.Node) (rerr error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	path := filepath.Join(w.workspacePath(), "nodes.jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) //nolint:gosec // G304: path is constructed from validated input
	if err != nil {
		return fmt.Errorf("failed to open nodes.jsonl: %w", err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && rerr == nil {
			rerr = fmt.Errorf("failed to close nodes.jsonl: %w", cerr)
		}
	}()

	entry := notionv1.NodeEntry{
		ID:       node.ID,
		ParentID: node.ParentID,
		Title:    node.Title,
		Type:     string(node.Type),
		Icon:     node.Icon,
		Cover:    node.Cover,
		Created:  node.Created,
		Modified: node.Modified,
	}

	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("failed to marshal node entry: %w", err)
	}

	if _, err := f.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("failed to write node entry: %w", err)
	}

	return nil
}

// LoadIDMapping loads the ID mapping from disk if it exists.
// Returns an empty map if the file doesn't exist.
func (w *Writer) LoadIDMapping() (map[string]ksid.ID, error) {
	path := w.idMappingPath()
	data, err := os.ReadFile(path) //nolint:gosec // G304: path is constructed from validated input
	if err != nil {
		if os.IsNotExist(err) {
			return make(map[string]ksid.ID), nil
		}
		return nil, fmt.Errorf("failed to read ID mapping: %w", err)
	}

	var mapping notionv1.IDMapping
	if err := json.Unmarshal(data, &mapping); err != nil {
		return nil, fmt.Errorf("failed to parse ID mapping: %w", err)
	}
	if mapping.Version != notionv1.IDMappingVersion {
		return nil, fmt.Errorf("unsupported ID mapping version %d", mapping.Version)
	}

	return mapping.IDs, nil
}

// SaveIDMapping saves the ID mapping to disk.
func (w *Writer) SaveIDMapping(ids map[string]ksid.ID) error {
	mapping := notionv1.IDMapping{
		Version: notionv1.IDMappingVersion,
		IDs:     ids,
	}

	data, err := json.Marshal(mapping, jsontext.WithIndent("  "), json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("failed to marshal ID mapping: %w", err)
	}

	if err := storage.WriteFile(w.idMappingPath(), data); err != nil {
		return fmt.Errorf("failed to write ID mapping: %w", err)
	}

	return nil
}

// workspacePath returns the path to the workspace directory.
func (w *Writer) workspacePath() string {
	return filepath.Join(w.OutputDir, w.WorkspaceID)
}

// nodePath returns the path to a node's directory.
func (w *Writer) nodePath(nodeID ksid.ID) string {
	return filepath.Join(w.workspacePath(), nodeID.String())
}

func (w *Writer) writeStandalone(unit *content.ImportedNode) error {
	nodeDir := w.nodePath(unit.ID)
	if err := os.MkdirAll(nodeDir, 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for data directories
		return fmt.Errorf("failed to create node directory: %w", err)
	}
	if unit.Table != nil {
		table, err := jsonldb.NewTable[*contentv1.DataRecord](filepath.Join(nodeDir, "data.jsonl"), nil)
		if err != nil {
			return fmt.Errorf("failed to create table: %w", err)
		}
		if err := table.Replace(unit.Table.Properties, unit.Table.Records); err != nil {
			return fmt.Errorf("failed to write records: %w", err)
		}
	}
	if unit.Page != nil {
		if err := storage.WriteFile(filepath.Join(nodeDir, "index.md"), unit.Page); err != nil {
			return err
		}
	}
	if unit.Metadata != nil {
		if err := storage.WriteFile(filepath.Join(nodeDir, "metadata.json"), unit.Metadata); err != nil {
			return err
		}
	}
	for _, a := range unit.Assets {
		if err := a.File.Publish(filepath.Join(nodeDir, a.Name)); err != nil {
			return fmt.Errorf("failed to write asset %s: %w", a.Name, err)
		}
	}
	return nil
}

func (w *Writer) isMinted(id ksid.ID) bool {
	return w.minted != nil && w.minted(id)
}

// idMappingPath returns the path to the ID mapping file.
func (w *Writer) idMappingPath() string {
	return filepath.Join(w.workspacePath(), "notion_id_mapping.json")
}
