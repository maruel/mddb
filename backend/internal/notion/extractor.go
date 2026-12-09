// Orchestrates extraction of Notion workspace data.

package notion

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/storage/content"
)

// ExtractOptions defines options for extraction.
type ExtractOptions struct {
	// Filter what to extract
	DatabaseIDs []string // specific databases, empty = all
	PageIDs     []string // specific pages, empty = all

	// Behavior
	IncludeContent bool // fetch page content (blocks)
	MaxDepth       int  // max nesting depth (0 = unlimited)

	// View manifest for importing views
	Manifest *ViewManifest
}

// Extractor orchestrates the extraction of Notion data.
type Extractor struct {
	client   *Client
	mapper   *Mapper
	writer   *Writer
	progress ProgressReporter
	assets   *AssetDownloader
	imported map[string]struct{} // Track already-imported Notion IDs
}

// NewExtractor creates a new extractor.
func NewExtractor(client *Client, writer *Writer, progress ProgressReporter) *Extractor {
	if progress == nil {
		progress = &NullProgress{}
	}
	return &Extractor{
		client:   client,
		mapper:   NewMapper(),
		writer:   writer,
		progress: progress,
	}
}

// Extract performs the full extraction based on options.
//
// An import is a batch of units, each published whole or not at all: a page or
// database node with its records and its downloaded assets, which are staged
// just before the node is written. A hosted writer's workspace admission
// defines them; see [content.WorkspaceFileStore.ImportNode]. Every failed unit
// counts in Errors. A quota rejection or cancellation ends the batch: later
// units would face the same exhausted ceiling or stopped owner, and continuing
// could publish an arbitrary subset of them. Other failures let it continue.
// The returned stats always count the units retained so far, including when
// Extract returns an error, so callers can report an interrupted import
// accurately. The ID mapping is saved after any discovered batch ends.
func (e *Extractor) Extract(ctx context.Context, opts ExtractOptions) (*ExtractStats, error) {
	startTime := time.Now()
	stats := &ExtractStats{}

	// Ensure workspace directory exists
	if err := e.writer.EnsureWorkspace(); err != nil {
		return stats, fmt.Errorf("failed to create workspace: %w", err)
	}

	// Load existing ID mapping for incremental imports
	existingIDs, err := e.writer.LoadIDMapping()
	if err != nil {
		e.progress.OnWarning(fmt.Sprintf("Failed to load ID mapping, starting fresh: %v", err))
		existingIDs = make(map[string]ksid.ID)
	}
	if len(existingIDs) > 0 {
		e.progress.OnProgress(0, fmt.Sprintf("Loaded %d existing ID mappings", len(existingIDs)))
		e.mapper = NewMapperWithIDs(existingIDs)
	}
	// Units of minted IDs skip the store's search for an existing node.
	e.writer.minted = e.mapper.Minted

	// Clear nodes manifest for fresh import (IDs are preserved via mapping)
	if err := e.writer.ClearNodesManifest(); err != nil {
		e.progress.OnWarning(fmt.Sprintf("Failed to clear nodes manifest: %v", err))
	}

	// Create asset downloader and import tracker
	e.assets = NewAssetDownloader(e.writer)
	e.imported = make(map[string]struct{})

	// Discover content
	databases, pages, err := e.discoverContent(ctx, opts)
	if err != nil {
		stats.Duration = time.Since(startTime)
		return stats, fmt.Errorf("failed to discover content: %w", err)
	}

	err = e.extractAll(ctx, opts, databases, pages, stats)
	stats.Assets = e.assets.Downloaded

	// Save ID mapping for future incremental imports, including after a
	// stopped batch: retained nodes keep their IDs on a rerun.
	if err := e.writer.SaveIDMapping(e.mapper.NotionToMddb); err != nil {
		e.progress.OnWarning(fmt.Sprintf("Failed to save ID mapping: %v", err))
	}

	stats.Duration = time.Since(startTime)
	if err != nil {
		return stats, err
	}
	e.progress.OnComplete(*stats)
	return stats, nil
}

// DryRun discovers content without extracting it.
func (e *Extractor) DryRun(ctx context.Context, opts ExtractOptions) (*DryRunResult, error) {
	databases, pages, err := e.discoverContent(ctx, opts)
	if err != nil {
		return nil, err
	}

	result := &DryRunResult{}

	for i := range databases {
		result.Databases = append(result.Databases, DryRunItem{
			ID:    databases[i].ID,
			Title: richTextToPlain(databases[i].Title),
			Type:  "database",
		})
	}

	for i := range pages {
		result.Pages = append(result.Pages, DryRunItem{
			ID:    pages[i].ID,
			Title: extractPageTitle(&pages[i]),
			Type:  "page",
		})
	}

	return result, nil
}

// DryRunJSON returns the dry run result as JSON.
func (e *Extractor) DryRunJSON(ctx context.Context, opts ExtractOptions) (string, error) {
	result, err := e.DryRun(ctx, opts)
	if err != nil {
		return "", err
	}

	data, err := json.Marshal(result, jsontext.WithIndent("  "))
	if err != nil {
		return "", err
	}

	return string(data), nil
}

// extractAll publishes discovered databases, then pages, counting retained
// units in stats. It returns only an error that ends the batch.
func (e *Extractor) extractAll(ctx context.Context, opts ExtractOptions, databases []*Database, pages []Page, stats *ExtractStats) error {
	total := len(databases) + len(pages)
	e.progress.OnStart(total)

	// Phase 0: Pre-assign mddb IDs to all items for parent resolution
	for i := range databases {
		e.mapper.AssignNodeID(databases[i].ID)
	}
	for i := range pages {
		e.mapper.AssignNodeID(pages[i].ID)
	}

	// Phase 1: Fetch all database rows and map databases
	dbDataList := make([]*databaseData, 0, len(databases))
	for i := range databases {
		node, err := e.mapper.MapDatabase(databases[i])
		if err != nil {
			if err := e.fail(ctx, stats, fmt.Errorf("database %s: failed to map: %w", databases[i].ID, err)); err != nil {
				return err
			}
			continue
		}

		rows, err := e.client.QueryDatabaseAll(ctx, databases[i].ID, nil)
		if err != nil {
			if err := e.fail(ctx, stats, fmt.Errorf("database %s: failed to query: %w", databases[i].ID, err)); err != nil {
				return err
			}
			continue
		}

		// Pre-assign mddb IDs to all rows
		for j := range rows {
			e.mapper.AssignRecordID(rows[j].ID)
		}

		dbDataList = append(dbDataList, &databaseData{
			db:   databases[i],
			node: node,
			rows: rows,
		})
	}

	// Phase 2: Map and write all database records
	current := 0
	for _, data := range dbDataList {
		current++
		e.progress.OnProgress(current, "Database: "+richTextToPlain(data.db.Title))

		// Mark as imported to prevent duplicate extraction from child blocks
		e.imported[data.db.ID] = struct{}{}

		// Apply views from manifest
		if opts.Manifest != nil {
			data.node.Views = opts.Manifest.ToContentViews(data.db.ID)
		}

		// Resolve relation target IDs in schema
		e.mapper.ResolveRelations(data.node)

		if err := e.writeDatabase(ctx, data.db, data.node, data.rows, stats); err != nil {
			return err
		}
	}

	// Phase 3: Extract standalone pages
	for i := range pages {
		current++
		title := extractPageTitle(&pages[i])
		e.progress.OnProgress(current, "Page: "+title)

		if err := e.extractPage(ctx, &pages[i], opts, stats); err != nil {
			return err
		}
	}
	return nil
}

// fail reports and counts one unit failure, returning it when it ends the batch.
func (e *Extractor) fail(ctx context.Context, stats *ExtractStats, err error) error {
	e.progress.OnError(err)
	stats.Errors++
	if stopsImport(ctx, err) {
		return err
	}
	return nil
}

// stopsImport reports whether err must end the import batch.
func stopsImport(ctx context.Context, err error) bool {
	_, quota := errors.AsType[*content.QuotaError](err)
	return quota || ctx.Err() != nil
}

// writeDatabase stages a database's icon, cover, and record assets, then writes
// the node with every record and asset as one unit. A failure counts in stats;
// it returns only an error that ends the batch.
func (e *Extractor) writeDatabase(ctx context.Context, db *Database, node *content.Node, rows []Page, stats *ExtractStats) (err error) {
	defer func() { err = errors.Join(err, e.release(ctx, stats, node.ID)) }()
	e.mapper.MapDatabaseIconCover(ctx, node, db, e.assets)
	e.mapper.SetAssetContext(e.assets, node.ID)
	var records []*contentv1.DataRecord
	for i := range rows {
		record, err := e.mapper.MapDatabasePage(ctx, &rows[i], db.Properties)
		if err != nil {
			e.progress.OnWarning(fmt.Sprintf("Failed to map row %s: %v", rows[i].ID, err))
			continue
		}
		records = append(records, record)
	}
	if err := e.assets.Err(); err != nil {
		return e.fail(ctx, stats, fmt.Errorf("database %s: %w", db.ID, err))
	}
	if err := e.writer.WriteNode(ctx, node, "", records, e.assets.Staged(node.ID)); err != nil {
		return e.fail(ctx, stats, fmt.Errorf("database %s: failed to write node: %w", db.ID, err))
	}
	e.assets.Published(node.ID)
	stats.Databases++
	stats.Records += len(records)
	if err := e.writer.WriteNodeEntry(node); err != nil {
		return e.fail(ctx, stats, fmt.Errorf("database %s: failed to write manifest: %w", db.ID, err))
	}
	return nil
}

// release discards the node's unpublished asset staging, counting a failure.
func (e *Extractor) release(ctx context.Context, stats *ExtractStats, nodeID ksid.ID) error {
	if err := e.assets.Release(nodeID); err != nil {
		return e.fail(ctx, stats, fmt.Errorf("node %s: failed to discard staged assets: %w", nodeID, err))
	}
	return nil
}

// discoverContent finds all databases and pages to extract.
func (e *Extractor) discoverContent(ctx context.Context, opts ExtractOptions) ([]*Database, []Page, error) {
	var databases []*Database
	var pages []Page

	// If specific IDs provided, fetch those directly
	if len(opts.DatabaseIDs) > 0 {
		for _, id := range opts.DatabaseIDs {
			db, err := e.client.GetDatabase(ctx, id)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to get database %s: %w", id, err)
			}
			databases = append(databases, db)
		}
	}

	if len(opts.PageIDs) > 0 {
		for _, id := range opts.PageIDs {
			page, err := e.client.GetPage(ctx, id)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to get page %s: %w", id, err)
			}
			pages = append(pages, *page)
		}
	}

	// If no specific IDs, search for all
	if len(opts.DatabaseIDs) == 0 && len(opts.PageIDs) == 0 {
		// Search for databases
		dbResults, err := e.client.SearchAll(ctx, "", &SearchFilter{
			Value:    "database",
			Property: "object",
		})
		if err != nil {
			return nil, nil, fmt.Errorf("failed to search databases: %w", err)
		}

		for i := range dbResults {
			if dbResults[i].Object == "database" {
				db, err := e.client.GetDatabase(ctx, dbResults[i].ID)
				if err != nil {
					e.progress.OnWarning(fmt.Sprintf("Failed to get database %s: %v", dbResults[i].ID, err))
					continue
				}
				databases = append(databases, db)
			}
		}

		// Search for pages (only standalone pages, not database rows)
		pageResults, err := e.client.SearchAll(ctx, "", &SearchFilter{
			Value:    "page",
			Property: "object",
		})
		if err != nil {
			return nil, nil, fmt.Errorf("failed to search pages: %w", err)
		}

		for i := range pageResults {
			if pageResults[i].Object == "page" {
				// Skip pages that are database rows
				if pageResults[i].Parent.Type == "database_id" {
					continue
				}

				page, err := e.client.GetPage(ctx, pageResults[i].ID)
				if err != nil {
					e.progress.OnWarning(fmt.Sprintf("Failed to get page %s: %v", pageResults[i].ID, err))
					continue
				}
				pages = append(pages, *page)
			}
		}
	}

	return databases, pages, nil
}

// extractPage stages a standalone page's icon, cover, and content assets,
// writes them with the page as one unit, then extracts its children. Every
// unit failure counts in stats; it returns only an error that ends the batch.
func (e *Extractor) extractPage(ctx context.Context, page *Page, opts ExtractOptions, stats *ExtractStats) error {
	// Skip if already imported
	if _, ok := e.imported[page.ID]; ok {
		return nil
	}
	e.imported[page.ID] = struct{}{}

	// Map page to node
	node, err := e.mapper.MapPage(page)
	if err != nil {
		return e.fail(ctx, stats, fmt.Errorf("page %s: failed to map page: %w", page.ID, err))
	}
	childRefs, err := e.writePage(ctx, page, node, opts, stats)
	if err != nil {
		return err
	}

	// Import child pages and databases
	for _, ref := range childRefs {
		switch ref.Type {
		case "page":
			childPage, err := e.client.GetPage(ctx, ref.ID)
			if err != nil {
				if err := e.fail(ctx, stats, fmt.Errorf("child page %s: failed to get: %w", ref.ID, err)); err != nil {
					return err
				}
				continue
			}
			if err := e.extractPage(ctx, childPage, opts, stats); err != nil {
				return err
			}
		case "database":
			db, err := e.client.GetDatabase(ctx, ref.ID)
			if err != nil {
				if err := e.fail(ctx, stats, fmt.Errorf("child database %s: failed to get: %w", ref.ID, err)); err != nil {
					return err
				}
				continue
			}
			if err := e.extractDatabase(ctx, db, opts, stats); err != nil {
				return err
			}
		}
	}
	return nil
}

// ChildRef represents a reference to a child page or database found in block content.
type ChildRef struct {
	ID    string
	Type  string // "page" or "database"
	Title string
}

// collectChildRefs extracts child page and database references from blocks.
func collectChildRefs(blocks []Block) []ChildRef {
	var refs []ChildRef
	for i := range blocks {
		block := &blocks[i]
		switch block.Type {
		case "child_page":
			if block.ChildPage != nil {
				refs = append(refs, ChildRef{
					ID:    block.ID,
					Type:  "page",
					Title: block.ChildPage.Title,
				})
			}
		case "child_database":
			if block.ChildDatabase != nil {
				refs = append(refs, ChildRef{
					ID:    block.ID,
					Type:  "database",
					Title: block.ChildDatabase.Title,
				})
			}
		}
		// Recurse into children
		if len(block.Children) > 0 {
			refs = append(refs, collectChildRefs(block.Children)...)
		}
	}
	return refs
}

// DryRunResult contains items that would be extracted during a dry run.
type DryRunResult struct {
	Databases []DryRunItem `json:"databases"`
	Pages     []DryRunItem `json:"pages"`
}

// DryRunItem represents an item that would be extracted.
type DryRunItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

// writePage writes one page unit and returns its child references. A failure
// counts in stats; it returns only an error that ends the batch.
func (e *Extractor) writePage(ctx context.Context, page *Page, node *content.Node, opts ExtractOptions, stats *ExtractStats) (childRefs []ChildRef, err error) {
	defer func() { err = errors.Join(err, e.release(ctx, stats, node.ID)) }()
	e.mapper.MapPageIconCover(ctx, node, page, e.assets)

	// Get page content if requested
	var markdown string
	if opts.IncludeContent {
		blocks, err := e.client.GetBlockChildrenRecursive(ctx, page.ID, opts.MaxDepth)
		if err != nil {
			if ctx.Err() != nil {
				return nil, e.fail(ctx, stats, fmt.Errorf("page %s: %w", page.ID, err))
			}
			e.progress.OnWarning(fmt.Sprintf("Failed to get blocks for %s: %v", page.ID, err))
		} else {
			// Collect child page/database references
			childRefs = collectChildRefs(blocks)

			// Pre-assign IDs to children so we can link to them
			for _, ref := range childRefs {
				e.mapper.AssignNodeID(ref.ID)
			}

			// Use markdown converter with asset downloading and child links
			converter := NewMarkdownConverterWithLinks(e.assets, node.ID, e.mapper)
			markdown = converter.Convert(ctx, blocks)
		}
	}
	if err := e.assets.Err(); err != nil {
		return nil, e.fail(ctx, stats, fmt.Errorf("page %s: %w", page.ID, err))
	}
	if err := e.writer.WriteNode(ctx, node, markdown, nil, e.assets.Staged(node.ID)); err != nil {
		return nil, e.fail(ctx, stats, fmt.Errorf("page %s: failed to write node: %w", page.ID, err))
	}
	e.assets.Published(node.ID)
	stats.Pages++
	if err := e.writer.WriteNodeEntry(node); err != nil {
		if err := e.fail(ctx, stats, fmt.Errorf("page %s: failed to write manifest: %w", page.ID, err)); err != nil {
			return nil, err
		}
	}
	return childRefs, nil
}

// extractDatabase extracts a single database and its records. A failure
// counts in stats; it returns only an error that ends the batch.
func (e *Extractor) extractDatabase(ctx context.Context, db *Database, opts ExtractOptions, stats *ExtractStats) error {
	// Skip if already imported
	if _, ok := e.imported[db.ID]; ok {
		return nil
	}
	e.imported[db.ID] = struct{}{}

	node, err := e.mapper.MapDatabase(db)
	if err != nil {
		return e.fail(ctx, stats, fmt.Errorf("database %s: failed to map: %w", db.ID, err))
	}

	// Clear pending relations for this database
	e.mapper.ClearPendingRelations()

	rows, err := e.client.QueryDatabaseAll(ctx, db.ID, nil)
	if err != nil {
		return e.fail(ctx, stats, fmt.Errorf("database %s: failed to query: %w", db.ID, err))
	}

	// Pre-assign mddb IDs to all rows
	for i := range rows {
		e.mapper.AssignRecordID(rows[i].ID)
	}

	// Apply views from manifest
	if opts.Manifest != nil {
		node.Views = opts.Manifest.ToContentViews(db.ID)
	}

	// Resolve relation target IDs in schema
	e.mapper.ResolveRelations(node)

	return e.writeDatabase(ctx, db, node, rows, stats)
}

// databaseData holds fetched data for a database during extraction.
type databaseData struct {
	db   *Database
	node *content.Node
	rows []Page
}
