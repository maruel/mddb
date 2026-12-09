// Tests hosted Notion import admission, discoverable retained progress, and parity with standalone exports.

package notion

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

//nolint:paralleltest // newFakeNotion replaces http.DefaultTransport for the whole process.
func TestExtractor(t *testing.T) {
	t.Run("Extract", func(t *testing.T) {
		t.Run("hosted units match a standalone export", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api := newFakeNotion(t)
				exportDir := t.TempDir()
				standalone, err := NewExtractor(api.client(), NewWriter(exportDir, "export", nil), nil).Extract(t.Context(), ExtractOptions{IncludeContent: true})
				if err != nil {
					t.Fatal(err)
				}
				want := ExtractStats{Databases: 2, Records: 2, Pages: 2, Assets: 6}
				if got := retained(standalone); got != want {
					t.Fatalf("standalone stats %+v, want %+v", got, want)
				}
				// Reusing the export's ID mapping makes both outputs comparable.
				svc, _, wsID := hostedWorkspace(t, nil)
				hostedDir := filepath.Join(svc.RootDir(), wsID.String())
				exported := filepath.Join(exportDir, "export")
				mapping, err := os.ReadFile(filepath.Join(exported, "notion_id_mapping.json")) //nolint:gosec // G304: test-owned path.
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(hostedDir, "notion_id_mapping.json"), mapping, 0o600); err != nil {
					t.Fatal(err)
				}
				hosted, err := NewExtractor(api.client(), hostedWriter(svc, wsID), nil).Extract(t.Context(), ExtractOptions{IncludeContent: true})
				if err != nil {
					t.Fatal(err)
				}
				if got := retained(hosted); got != want {
					t.Fatalf("hosted stats %+v, want %+v", got, want)
				}
				files := 0
				err = filepath.WalkDir(exported, func(path string, entry fs.DirEntry, err error) error {
					if err != nil || entry.IsDir() {
						return err
					}
					rel, err := filepath.Rel(exported, path)
					if err != nil {
						return err
					}
					a, err := os.ReadFile(path) //nolint:gosec // G304: test-owned path.
					if err != nil {
						return err
					}
					b, err := os.ReadFile(filepath.Join(hostedDir, rel)) //nolint:gosec // G304: test-owned path.
					if err != nil {
						return err
					}
					if filepath.Base(rel) == "data.jsonl" {
						a, b = sortedColumns(t, a), sortedColumns(t, b)
					}
					if !bytes.Equal(a, b) {
						t.Errorf("%s differs:\nstandalone %q\nhosted     %q", rel, a, b)
					}
					files++
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				// Two pages, two databases, six assets, and the two import manifests.
				if files != 12 {
					t.Errorf("compared %d exported files", files)
				}
				checkRetained(t, svc, wsID, want)
			})
		})
		t.Run("a database without views is listed, edited and deleted over quota", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api := newFakeNotion(t)
				svc, workspaces, wsID := hostedWorkspace(t, nil)
				if _, err := NewExtractor(api.client(), hostedWriter(svc, wsID), nil).Extract(t.Context(), ExtractOptions{IncludeContent: true}); err != nil {
					t.Fatal(err)
				}
				// runImport retires the workspace indexes after the import.
				svc.InvalidateWorkspaceStore(wsID)
				store, err := svc.GetWorkspaceStore(t.Context(), wsID)
				if err != nil {
					t.Fatal(err)
				}
				// The sidebar lists the workspace root's children.
				tasks := findChild(t, store, "Tasks")
				if tasks == nil || tasks.Type != content.NodeTypeTable || len(tasks.Properties) != 3 {
					t.Fatalf("imported database %+v", tasks)
				}
				if _, err := os.Stat(filepath.Join(svc.RootDir(), wsID.String(), tasks.ID.String(), "metadata.json")); !os.IsNotExist(err) {
					t.Fatalf("a database without views stored metadata.json: %v", err)
				}
				rows, err := store.ReadRecordsPage(tasks.ID, 0, 10)
				if err != nil || len(rows) != 2 {
					t.Fatalf("records %+v (%v)", rows, err)
				}
				revision, err := content.RecordRevision(rows[0])
				if err != nil {
					t.Fatal(err)
				}
				if _, err := store.ReplaceRecord(t.Context(), tasks.ID, rows[0].ID, map[string]any{"Name": "Renamed"}, revision, tasks.SchemaRevision, git.Author{}); err != nil {
					t.Fatal(err)
				}
				if rows, err := store.ReadRecordsPage(tasks.ID, 0, 1); err != nil || rows[0].Data["Name"] != "Renamed" {
					t.Fatalf("updated record %+v (%v)", rows, err)
				}
				_, before, err := store.GetWorkspaceUsage()
				if err != nil {
					t.Fatal(err)
				}
				var tableBytes int64
				err = filepath.WalkDir(filepath.Join(svc.RootDir(), wsID.String(), tasks.ID.String()), func(_ string, entry fs.DirEntry, err error) error {
					if err != nil || entry.IsDir() {
						return err
					}
					info, err := entry.Info()
					tableBytes += info.Size()
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := workspaces.Modify(wsID, func(w *identityv1.Workspace) error { w.Quotas.MaxStorageBytes = 0; return nil }); err != nil {
					t.Fatal(err)
				}
				svc.InvalidateWorkspaceStore(wsID)
				if store, err = svc.GetWorkspaceStore(t.Context(), wsID); err != nil {
					t.Fatal(err)
				}
				if _, err := store.CreatePageUnderParent(t.Context(), 0, "Growth", "", git.Author{}); quotaResource(err) != "storage bytes" {
					t.Fatalf("growth over quota: %v", err)
				}
				if _, err := store.DeletePage(t.Context(), tasks.ID, git.Author{}); err != nil {
					t.Fatalf("delete over quota: %v", err)
				}
				if _, after, err := store.GetWorkspaceUsage(); err != nil || after != before-tableBytes {
					t.Fatalf("usage %d after deleting %d of %d bytes (%v)", after, tableBytes, before, err)
				}
				if findChild(t, store, "Tasks") != nil {
					t.Fatal("deleted database still listed")
				}
			})
		})
		t.Run("a quota rejection ends the batch with retained progress", func(t *testing.T) {
			for name, tc := range map[string]struct {
				limit    func(*storagev1.ResourceQuotas)
				resource string
				want     ExtractStats
				// staged is the rejected unit's asset that was downloaded, then discarded.
				staged string
			}{
				"page with an image":      {func(q *storagev1.ResourceQuotas) { q.MaxPages = 1 }, "pages", ExtractStats{Databases: 2, Records: 2, Pages: 1, Assets: 5, Errors: 1}, "/p2/photo.png"},
				"database with an icon":   {func(q *storagev1.ResourceQuotas) { q.MaxTablesPerWorkspace = 1 }, "tables per workspace", ExtractStats{Databases: 1, Records: 2, Assets: 3, Errors: 1}, "/db2/icon.png"},
				"record with a file":      {func(q *storagev1.ResourceQuotas) { q.MaxRecordsPerTable = 1 }, "records per table", ExtractStats{Errors: 1}, "/db1/row1.pdf"},
				"schema with a cover":     {func(q *storagev1.ResourceQuotas) { q.MaxColumnsPerTable = 1 }, "columns per table", ExtractStats{Errors: 1}, "/db1/cover.png"},
				"oversized database icon": {func(q *storagev1.ResourceQuotas) { q.MaxAssetSizeBytes = int64(len(fakeAsset)) - 1 }, "asset bytes", ExtractStats{Errors: 1}, "/db1/icon.png"},
			} {
				t.Run(name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						api := newFakeNotion(t)
						svc, _, wsID := hostedWorkspace(t, tc.limit)
						stats, err := NewExtractor(api.client(), hostedWriter(svc, wsID), nil).Extract(t.Context(), ExtractOptions{IncludeContent: true})
						if q, ok := errors.AsType[*content.QuotaError](err); !ok || q.Resource != tc.resource {
							t.Fatalf("Extract error %v, want %s quota", err, tc.resource)
						}
						if got := retained(stats); got != tc.want {
							t.Fatalf("retained %+v, want %+v", got, tc.want)
						}
						if api.requests[tc.staged] != 1 {
							t.Errorf("rejected unit's asset %s fetched %d times", tc.staged, api.requests[tc.staged])
						}
						// Later units are not even downloaded.
						if tc.resource != "pages" && api.requests["/v1/blocks/page2/children"] != 0 {
							t.Error("batch continued after a rejected unit")
						}
						if tc.want.Databases == 0 && api.requests["/db2/icon.png"] != 0 {
							t.Error("a later database's icon was downloaded before its unit")
						}
						checkRetained(t, svc, wsID, tc.want)
					})
				})
			}
		})
		t.Run("failed child units count and the batch continues", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api := newFakeNotion(t)
				api.blocks["page2"] = []Block{
					{Object: "block", ID: "child1", Type: "child_page", ChildPage: &ChildPageBlock{Title: "Gone"}},
					{Object: "block", ID: "child2", Type: "child_database", ChildDatabase: &ChildDatabaseBlock{Title: "Gone"}},
				}
				svc, _, wsID := hostedWorkspace(t, nil)
				stats, err := NewExtractor(api.client(), hostedWriter(svc, wsID), nil).Extract(t.Context(), ExtractOptions{IncludeContent: true})
				if err != nil {
					t.Fatal(err)
				}
				want := ExtractStats{Databases: 2, Records: 2, Pages: 2, Assets: 5, Errors: 2}
				if got := retained(stats); got != want {
					t.Fatalf("retained %+v, want %+v", got, want)
				}
				checkRetained(t, svc, wsID, want)
			})
		})
		t.Run("cancellation releases the unit's staging and keeps retained units", func(t *testing.T) {
			for name, tc := range map[string]struct {
				// eof completes the download, leaving the asset staged.
				eof bool
				// stage is the step that observed the cancellation.
				stage string
			}{
				"while downloading":           {false, "page page1: "},
				"between staging and writing": {true, "page page1: failed to write node: "},
			} {
				t.Run(name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						api := newFakeNotion(t)
						ctx, cancel := context.WithCancel(t.Context())
						t.Cleanup(cancel)
						api.assets["/p1/photo.png"] = func() io.Reader {
							data := fakeAsset
							if !tc.eof {
								data = data[:4]
							}
							return &interruptedBody{data: data, cancel: cancel, eof: tc.eof}
						}
						svc, _, wsID := hostedWorkspace(t, nil)
						stats, err := NewExtractor(api.client(), hostedWriter(svc, wsID), nil).Extract(ctx, ExtractOptions{IncludeContent: true})
						if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.stage) {
							t.Fatalf("Extract error %v, want cancellation at %q", err, tc.stage)
						}
						want := ExtractStats{Databases: 2, Records: 2, Assets: 4, Errors: 1}
						if got := retained(stats); got != want {
							t.Fatalf("retained %+v, want %+v", got, want)
						}
						checkRetained(t, svc, wsID, want)
					})
				})
			}
		})
	})
}

// fakeAsset is every downloaded file's default content.
var fakeAsset = []byte("\x89PNG\r\n\x1a\nimported image")

// fakeNotion serves, from the default HTTP transport, a workspace with two
// databases and two pages. Every node holds Notion-hosted assets: database
// icons and a cover, a record's file property, and one image per page.
type fakeNotion struct {
	requests map[string]int
	// assets overrides the body of a downloaded asset path.
	assets map[string]func() io.Reader
	// blocks overrides a page's children.
	blocks map[string][]Block
}

func newFakeNotion(t *testing.T) *fakeNotion {
	f := &fakeNotion{requests: map[string]int{}, assets: map[string]func() io.Reader{}, blocks: map[string][]Block{}}
	previous := http.DefaultTransport
	http.DefaultTransport = f
	t.Cleanup(func() { http.DefaultTransport = previous })
	return f
}

func (f *fakeNotion) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	f.requests[r.URL.Path]++
	if r.URL.Host == "secure.notion-static.com" {
		var body io.Reader = bytes.NewReader(fakeAsset)
		if override := f.assets[r.URL.Path]; override != nil {
			body = override()
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body), Request: r}, nil
	}
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	title := func(s string) []RichText {
		return []RichText{{Type: "text", PlainText: s, Text: &TextContent{Content: s}}}
	}
	asset := func(path string) *File { return &File{URL: "https://secure.notion-static.com" + path} }
	page := func(id, parent, name string) Page {
		p := Page{Object: "page", ID: id, CreatedTime: created, LastEditedTime: created, Parent: Parent{Type: "workspace", Workspace: true}, Properties: map[string]PropertyValue{"Name": {ID: "title", Type: "title", Title: title(name)}}}
		if parent != "" {
			p.Parent = Parent{Type: "database_id", DatabaseID: parent}
		}
		return p
	}
	image := func(id, path string) Block {
		return Block{Object: "block", ID: id, Type: "image", Image: &MediaBlock{Type: "file", File: asset(path)}}
	}
	var body any
	if id, ok := strings.CutPrefix(r.URL.Path, "/v1/blocks/"); ok {
		if blocks, ok := f.blocks[strings.TrimSuffix(id, "/children")]; ok {
			body = PaginatedResponse[Block]{Object: "list", Results: blocks}
		}
	}
	switch path := r.URL.Path; {
	case body != nil:
	case path == "/v1/search":
		var req SearchRequest
		if err := json.UnmarshalRead(r.Body, &req); err != nil {
			return nil, err
		}
		results := []SearchResult{{Object: "database", ID: "db1"}, {Object: "database", ID: "db2"}}
		if req.Filter.Value == "page" {
			results = []SearchResult{{Object: "page", ID: "page1", Parent: Parent{Type: "workspace"}}, {Object: "page", ID: "page2", Parent: Parent{Type: "workspace"}}, {Object: "page", ID: "row1", Parent: Parent{Type: "database_id"}}}
		}
		body = PaginatedResponse[SearchResult]{Object: "list", Results: results}
	case path == "/v1/databases/db1":
		body = Database{Object: "database", ID: "db1", CreatedTime: created, LastEditedTime: created, Title: title("Tasks"), Parent: Parent{Type: "workspace", Workspace: true},
			Icon: &Icon{Type: "file", File: asset("/db1/icon.png")}, Cover: asset("/db1/cover.png"),
			Properties: map[string]DBProperty{
				"Name":  {ID: "title", Name: "Name", Type: "title", Title: &struct{}{}},
				"Notes": {ID: "notes", Name: "Notes", Type: "rich_text", RichText: &struct{}{}},
				"Files": {ID: "files", Name: "Files", Type: "files", Files: &struct{}{}},
			}}
	case path == "/v1/databases/db2":
		body = Database{Object: "database", ID: "db2", CreatedTime: created, LastEditedTime: created, Title: title("Empty"), Parent: Parent{Type: "workspace", Workspace: true},
			Icon:       &Icon{Type: "file", File: asset("/db2/icon.png")},
			Properties: map[string]DBProperty{"Name": {ID: "title", Name: "Name", Type: "title", Title: &struct{}{}}}}
	case path == "/v1/databases/db1/query":
		row1 := page("row1", "db1", "Alpha")
		row1.Properties["Files"] = PropertyValue{ID: "files", Type: "files", Files: []FileValue{{Name: "row1.pdf", Type: "file", File: asset("/db1/row1.pdf")}}}
		body = PaginatedResponse[Page]{Object: "list", Results: []Page{row1, page("row2", "db1", "Beta")}}
	case path == "/v1/databases/db2/query":
		body = PaginatedResponse[Page]{Object: "list"}
	case path == "/v1/pages/page1":
		body = page("page1", "", "One")
	case path == "/v1/pages/page2":
		body = page("page2", "", "Two")
	case path == "/v1/blocks/page1/children":
		body = PaginatedResponse[Block]{Object: "list", Results: []Block{
			{Object: "block", ID: "b1", Type: "paragraph", Paragraph: &ParagraphBlock{RichText: title("hello")}},
			image("b2", "/p1/photo.png"),
		}}
	case path == "/v1/blocks/page2/children":
		body = PaginatedResponse[Block]{Object: "list", Results: []Block{image("b3", "/p2/photo.png")}}
	default:
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{"object":"error"}`)), Request: r}, nil
	}
	rec := httptest.NewRecorder()
	if err := json.MarshalWrite(rec, body); err != nil {
		return nil, err
	}
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}

func (f *fakeNotion) client() *Client { return NewClient("token") }

// interruptedBody cancels the import after delivering data. Without eof the
// download fails; with eof it completes, leaving the asset staged.
type interruptedBody struct {
	data   []byte
	cancel context.CancelFunc
	eof    bool
}

func (b *interruptedBody) Read(p []byte) (int, error) {
	if len(b.data) == 0 {
		b.cancel()
		if b.eof {
			return 0, io.EOF
		}
		return 0, context.Canceled
	}
	n := copy(p, b.data)
	b.data = b.data[n:]
	return n, nil
}

// hostedWorkspace initializes a hosted workspace whose quotas limit adjusts.
func hostedWorkspace(t *testing.T, limit func(*storagev1.ResourceQuotas)) (*content.FileStoreService, *identity.WorkspaceService, ksid.ID) {
	dir := t.TempDir()
	orgs, err := identity.NewOrganizationService(filepath.Join(dir, "organizations.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	workspaces, err := identity.NewWorkspaceService(filepath.Join(dir, "workspaces.jsonl"), orgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	org, err := orgs.Create(t.Context(), "Org", "owner@example.com", 0)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.Create(t.Context(), org.ID, "Imported", 0)
	if err != nil {
		t.Fatal(err)
	}
	if limit != nil {
		if _, err := workspaces.Modify(ws.ID, func(w *identityv1.Workspace) error { limit(&w.Quotas); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	settings := storage.NewServerSettings(&storagev1.ServerConfig{Quotas: storagev1.ServerQuotas{ResourceQuotas: storage.DefaultResourceQuotas()}})
	svc, err := content.NewFileStoreService(dir, git.NewManager(dir, "Test", "test@example.com"), workspaces, orgs, settings, func(err error) { t.Errorf("server shutdown: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.InitWorkspace(t.Context(), ws.ID); err != nil {
		t.Fatal(err)
	}
	return svc, workspaces, ws.ID
}

func hostedWriter(svc *content.FileStoreService, wsID ksid.ID) *Writer {
	return NewWriter(svc.RootDir(), wsID.String(), func(ctx context.Context) (*content.WorkspaceFileStore, error) {
		return svc.GetWorkspaceStore(ctx, wsID)
	})
}

// retained drops the stats fields that are not unit counts.
func retained(s *ExtractStats) ExtractStats {
	out := *s
	out.Duration = 0
	return out
}

// checkRetained compares the workspace's stored units and usage with reported
// progress. Every node directory must hold its unit's page or table, so no
// asset survives without its node, and no private staging may remain.
func checkRetained(t *testing.T, svc *content.FileStoreService, wsID ksid.ID, want ExtractStats) {
	dir := filepath.Join(svc.RootDir(), wsID.String())
	units := map[ksid.ID]content.NodeType{}
	var pages, tables, assets int
	var stored int64
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if strings.HasPrefix(name, storage.AtomicFilePrefix) || strings.HasPrefix(name, ".jsonldb-") {
			t.Errorf("retained staging %s", path)
		}
		if !entry.IsDir() || filepath.Dir(path) != dir {
			if entry.IsDir() && name == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		// InitWorkspace creates the empty "pages" directory, whose name parses as
		// an ID.
		if !isNodeDir(name) {
			return nil
		}
		files, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		unit, page := false, false
		for _, f := range files {
			info, err := f.Info()
			if err != nil {
				return err
			}
			stored += info.Size()
			switch f.Name() {
			case "index.md":
				pages++
				unit, page = true, true
			case "data.jsonl":
				tables++
				unit = true
			case "metadata.json":
				unit = true
			default:
				assets++
			}
		}
		if !unit {
			t.Errorf("orphan node directory %s holds %d files", name, len(files))
		}
		id, err := ksid.Parse(name)
		if err != nil {
			return err
		}
		units[id] = content.NodeTypeTable
		if page {
			units[id] = content.NodeTypeDocument
		}
		return filepath.SkipDir
	})
	if err != nil {
		t.Fatal(err)
	}
	if pages != want.Pages || tables != want.Databases || assets != want.Assets {
		t.Errorf("stored pages=%d tables=%d assets=%d, reported %+v", pages, tables, assets, want)
	}
	// runImport retires the workspace indexes after every outcome.
	svc.InvalidateWorkspaceStore(wsID)
	store, err := svc.GetWorkspaceStore(t.Context(), wsID)
	if err != nil {
		t.Fatal(err)
	}
	if usedPages, used, err := store.GetWorkspaceUsage(); err != nil || usedPages != pages || used != stored {
		t.Errorf("usage pages=%d bytes=%d, retained pages=%d bytes=%d (%v)", usedPages, used, pages, stored, err)
	}
	listed, err := store.ListNodeSummaries(t.Context(), nil, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	discovered := map[ksid.ID]content.NodeType{}
	for _, n := range listed.Nodes {
		discovered[n.ID] = n.Type
		if n.Title == "" {
			t.Errorf("discovered %s %s without its imported title", n.Type, n.ID)
		}
	}
	if !maps.Equal(discovered, units) {
		t.Errorf("discovered %v, retained %v", discovered, units)
	}
}

// quotaResource names the resource a quota error rejects, or "" for another error.
func quotaResource(err error) string {
	if q, ok := errors.AsType[*content.QuotaError](err); ok {
		return q.Resource
	}
	return ""
}

// findChild returns the workspace root child titled title, or nil.
func findChild(t *testing.T, store *content.WorkspaceFileStore, title string) *content.Node {
	children, err := store.ListChildren(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range children {
		if n.Title == title {
			return n
		}
	}
	return nil
}

// isNodeDir reports whether a workspace root directory name is a node ID.
func isNodeDir(name string) bool {
	_, err := ksid.Parse(name)
	return err == nil && name != "pages"
}

// sortedColumns orders a JSONL table header's properties by name. MapDatabase
// keeps Notion's unordered property map iteration order, so two extractions of
// one database differ only in that order.
func sortedColumns(t *testing.T, table []byte) []byte {
	header, rows, _ := bytes.Cut(table, []byte("\n"))
	var h map[string]jsontext.Value
	if err := json.Unmarshal(header, &h); err != nil {
		t.Fatal(err)
	}
	var props []map[string]any
	if err := json.Unmarshal(h["properties"], &props); err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(props, func(a, b map[string]any) int { return strings.Compare(fmt.Sprint(a["name"]), fmt.Sprint(b["name"])) })
	raw, err := json.Marshal(props, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	h["properties"] = raw
	if header, err = json.Marshal(h, json.Deterministic(true)); err != nil {
		t.Fatal(err)
	}
	return append(append(header, '\n'), rows...)
}
