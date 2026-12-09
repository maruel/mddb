// Downloads and stores assets from Notion (images, files, etc).

package notion

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/storage/content"
)

// AssetDownloader downloads Notion-hosted assets into private staging. Each
// node's staged assets join that node's unit: Staged hands them to the writer,
// Published records the ones it stored, and Release discards the rest.
type AssetDownloader struct {
	Downloaded int
	Skipped    int
	Errors     int

	client *http.Client
	writer *Writer
	mu     sync.Mutex
	// downloaded maps a published asset's URL to its local path.
	downloaded map[string]string
	// pending holds the staged, unpublished assets of each node.
	pending map[ksid.ID][]pendingAsset
	// stop is the first failure that must end the import.
	stop error
}

// NewAssetDownloader creates a downloader that stages assets through writer.
func NewAssetDownloader(writer *Writer) *AssetDownloader {
	return &AssetDownloader{
		client: &http.Client{
			Timeout: 60 * time.Second,
		},
		writer:     writer,
		downloaded: make(map[string]string),
		pending:    make(map[ksid.ID][]pendingAsset),
	}
}

// Err returns the first asset failure that must end the import: a workspace
// quota rejection or the import's cancellation. Later downloads return it
// without fetching.
func (d *AssetDownloader) Err() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stop
}

// Staged returns the node's staged assets for its unit.
func (d *AssetDownloader) Staged(nodeID ksid.ID) []*content.ImportedAsset {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]*content.ImportedAsset, len(d.pending[nodeID]))
	for i, p := range d.pending[nodeID] {
		out[i] = p.asset
	}
	return out
}

// Published records that the node's unit stored its staged assets.
func (d *AssetDownloader) Published(nodeID ksid.ID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, p := range d.pending[nodeID] {
		d.downloaded[p.url] = p.asset.Name
		d.Downloaded++
	}
	delete(d.pending, nodeID)
}

// Release discards the node's unpublished staging.
func (d *AssetDownloader) Release(nodeID ksid.ID) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var err error
	for _, p := range d.pending[nodeID] {
		err = errors.Join(err, p.asset.File.Discard())
	}
	delete(d.pending, nodeID)
	return err
}

// DownloadAsset stages an asset from URL for the node's unit and returns its
// local path. Returns the original URL if it is external (not a Notion-hosted file).
// The asset is stored in {nodeDir}/{hash}-{filename}.
func (d *AssetDownloader) DownloadAsset(ctx context.Context, nodeID ksid.ID, assetURL string) (string, error) {
	if assetURL == "" {
		return "", nil
	}

	// Skip external URLs (not Notion-hosted)
	if !isNotionAssetURL(assetURL) {
		d.Skipped++
		return assetURL, nil // Return original URL for external assets
	}

	d.mu.Lock()
	localPath, ok := d.downloaded[assetURL]
	for _, p := range d.pending[nodeID] {
		if p.url == assetURL {
			localPath, ok = p.asset.Name, true
		}
	}
	stop := d.stop
	d.mu.Unlock()
	if ok {
		return localPath, nil
	}
	if stop != nil {
		return "", stop
	}

	// Parse URL to get filename
	parsed, err := url.Parse(assetURL)
	if err != nil {
		d.Errors++
		return "", fmt.Errorf("invalid URL: %w", err)
	}

	// Generate unique filename: hash prefix + original filename. path.Base
	// drops slashes; a backslash is a separator on Windows, so replace it.
	filename := strings.ReplaceAll(path.Base(parsed.Path), "\\", "_")
	if filename == "" || filename == "/" || filename == "." {
		filename = "asset"
	}

	// Remove query parameters from filename
	if idx := strings.Index(filename, "?"); idx > 0 {
		filename = filename[:idx]
	}

	// Create hash prefix from URL for uniqueness
	hash := sha256.Sum256([]byte(assetURL))
	hashPrefix := hex.EncodeToString(hash[:8])
	uniqueFilename := hashPrefix + "-" + filename

	asset, err := d.download(ctx, nodeID, assetURL, uniqueFilename)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.Errors++
		if stopsImport(ctx, err) && d.stop == nil {
			d.stop = err
		}
		return "", err
	}
	// Markdown links the file relative to index.md in the same directory.
	d.pending[nodeID] = append(d.pending[nodeID], pendingAsset{url: assetURL, asset: asset})
	return uniqueFilename, nil
}

// ProcessIcon downloads an icon if it's a file and returns the result.
// Returns the emoji string for emoji icons, or local path for file-based icons.
func (d *AssetDownloader) ProcessIcon(ctx context.Context, nodeID ksid.ID, icon *Icon) (string, error) {
	if icon == nil {
		return "", nil
	}

	switch icon.Type {
	case "emoji":
		return icon.Emoji, nil
	case "file":
		if icon.File != nil {
			return d.DownloadAsset(ctx, nodeID, icon.File.URL)
		}
	case "external":
		if icon.External != nil {
			return d.DownloadAsset(ctx, nodeID, icon.External.URL)
		}
	}
	return "", nil
}

// isNotionAssetURL checks if a URL is a Notion-hosted asset that needs downloading.
// Notion-hosted files have expiring URLs from specific domains.
func isNotionAssetURL(assetURL string) bool {
	parsed, err := url.Parse(assetURL)
	if err != nil {
		return false
	}

	host := strings.ToLower(parsed.Host)

	// Notion-hosted asset domains
	notionDomains := []string{
		"s3.us-west-2.amazonaws.com",
		"prod-files-secure.s3.us-west-2.amazonaws.com",
		"secure.notion-static.com",
		"www.notion.so",
	}

	for _, domain := range notionDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}

	return false
}

// ProcessCover downloads a cover image and returns the local path.
func (d *AssetDownloader) ProcessCover(ctx context.Context, nodeID ksid.ID, cover *File) (string, error) {
	if cover == nil {
		return "", nil
	}
	return d.DownloadAsset(ctx, nodeID, cover.URL)
}

// download streams one asset into private staging.
func (d *AssetDownloader) download(ctx context.Context, nodeID ksid.ID, assetURL, name string) (*content.ImportedAsset, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download failed: status %d", resp.StatusCode)
	}
	asset, err := d.writer.StageAsset(ctx, nodeID, name, resp.Body)
	if err != nil {
		return nil, fmt.Errorf("asset %s: %w", name, err)
	}
	return asset, nil
}

type pendingAsset struct {
	url   string
	asset *content.ImportedAsset
}
