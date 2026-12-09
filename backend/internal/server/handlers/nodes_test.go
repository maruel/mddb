// Tests for node/page API handlers.

package handlers

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"

	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

// testServices creates a Services struct with a FileStore for testing.
func testServices(t *testing.T) (*Services, ksid.ID) {
	tmpDir := t.TempDir()

	gitMgr := git.NewManager(tmpDir, "test", "test@test.com")

	orgService, err := identity.NewOrganizationService(filepath.Join(tmpDir, "organizations.jsonl"), nil)
	if err != nil {
		t.Fatalf("failed to create OrganizationService: %v", err)
	}

	wsService, err := identity.NewWorkspaceService(filepath.Join(tmpDir, "workspaces.jsonl"), orgService, nil)
	if err != nil {
		t.Fatalf("failed to create WorkspaceService: %v", err)
	}

	// Create test org and workspace with high quotas
	org, err := orgService.Create(t.Context(), "Test Organization", "test@test.com", 0)
	if err != nil {
		t.Fatalf("failed to create test organization: %v", err)
	}
	// Use Modify to set quotas, ignoring error as we control inputs
	_, _ = orgService.Modify(org.ID, func(o *identityv1.Organization) error {
		o.Quotas.MaxTotalStorageBytes = 1e18
		return nil
	})

	ws, err := wsService.Create(t.Context(), org.ID, "Test Workspace", 0)
	if err != nil {
		t.Fatalf("failed to create test workspace: %v", err)
	}
	_, _ = wsService.Modify(ws.ID, func(w *identityv1.Workspace) error {
		w.Quotas.MaxStorageBytes = 1e12
		w.Quotas.MaxPages = 1000
		return nil
	})

	serverQuotas := storage.DefaultResourceQuotas()
	fs, err := content.NewFileStoreService(tmpDir, gitMgr, wsService, orgService, storage.NewServerSettings(&storagev1.ServerConfig{Quotas: storagev1.ServerQuotas{ResourceQuotas: serverQuotas}}), func(err error) { t.Errorf("server shutdown: %v", err) })
	if err != nil {
		t.Fatalf("failed to create FileStoreService: %v", err)
	}

	return &Services{FileStore: fs}, ws.ID
}

func createTestTable(t *testing.T, svc *Services, wsID ksid.ID) ksid.ID {
	ctx := t.Context()
	ws, err := svc.FileStore.GetWorkspaceStore(ctx, wsID)
	if err != nil {
		t.Fatal(err)
	}

	author := git.Author{Name: "Test User", Email: "test@example.com"}
	props := []contentv1.Property{
		{Name: "Name", Type: contentv1.PropertyTypeText},
		{Name: "Age", Type: contentv1.PropertyTypeNumber},
	}

	node, err := ws.CreateTableUnderParent(ctx, 0, "Test Table", props, author)
	if err != nil {
		t.Fatal(err)
	}
	return node.ID
}

func TestNodeHandler(t *testing.T) {
	t.Parallel()

	t.Run("GetNodeVersion", func(t *testing.T) {
		t.Parallel()

		t.Run("NestedNode", func(t *testing.T) {
			t.Parallel()

			svc, wsID := testServices(t)
			ctx := t.Context()
			author := git.Author{Name: "Test", Email: "test@test.com"}

			if err := svc.FileStore.InitWorkspace(ctx, wsID); err != nil {
				t.Fatalf("failed to init workspace: %v", err)
			}

			wsStore, err := svc.FileStore.GetWorkspaceStore(ctx, wsID)
			if err != nil {
				t.Fatalf("failed to get workspace store: %v", err)
			}

			// Create parent
			var rootID ksid.ID
			parent, err := wsStore.CreateNode(ctx, "Parent", content.NodeTypeDocument, rootID, author)
			if err != nil {
				t.Fatalf("failed to create parent: %v", err)
			}

			// Create child
			child, err := wsStore.CreatePageUnderParent(ctx, parent.ID, "Child", "child content", author)
			if err != nil {
				t.Fatalf("failed to create child: %v", err)
			}

			// Update child to generate more history
			_, err = wsStore.UpdatePage(ctx, child.ID, "Child Updated", "child content v2", pageRevision(t, ctx, wsStore, child.ID), author)
			if err != nil {
				t.Fatalf("failed to update child: %v", err)
			}

			// Get history to find the latest commit hash
			history, err := wsStore.GetHistory(ctx, child.ID, 1)
			if err != nil {
				t.Fatalf("failed to get history: %v", err)
			}
			if len(history) == 0 {
				t.Fatal("expected history to not be empty")
			}
			latestHash := history[0].Hash

			// Setup Handler
			h := &NodeHandler{
				Svc: svc,
				Cfg: &Config{},
			}

			req := &dto.GetNodeVersionRequest{
				WsID: wsID,
				ID:   child.ID,
				Hash: latestHash,
			}

			resp, err := h.GetNodeVersion(ctx, wsID, nil, req)
			if err != nil {
				t.Fatalf("GetNodeVersion failed: %v", err)
			}

			if resp.Content != "child content v2" {
				t.Errorf("expected content 'child content v2', got %q", resp.Content)
			}
			if strings.Contains(resp.Content, "---") {
				t.Errorf("content should not contain front matter, got %q", resp.Content)
			}
		})
	})

	t.Run("ListRecords", func(t *testing.T) {
		t.Parallel()

		t.Run("validation", func(t *testing.T) {
			t.Parallel()

			svc, wsID := testServices(t)
			ctx := t.Context()
			if err := svc.FileStore.InitWorkspace(ctx, wsID); err != nil {
				t.Fatal(err)
			}
			user := &identityv1.User{Name: "Test User", Email: "test@example.com"}
			nodeID := createTestTable(t, svc, wsID)
			nh := &NodeHandler{Svc: svc}

			t.Run("InvalidViewID", func(t *testing.T) {
				t.Parallel()

				req := &dto.ListRecordsRequest{
					WsID:   wsID,
					ID:     nodeID,
					ViewID: ksid.NewID(),
					Limit:  100,
				}
				_, err := nh.ListRecords(ctx, wsID, user, req)
				if err == nil {
					t.Error("Expected error for non-existent view ID")
				}
			})

			t.Run("MalformedFiltersJSON", func(t *testing.T) {
				t.Parallel()

				req := &dto.ListRecordsRequest{
					WsID:    wsID,
					ID:      nodeID,
					Filters: `{invalid json`,
					Limit:   100,
				}
				_, err := nh.ListRecords(ctx, wsID, user, req)
				if err == nil {
					t.Error("Expected error for malformed filters JSON")
				}
			})

			t.Run("MalformedSortsJSON", func(t *testing.T) {
				t.Parallel()

				req := &dto.ListRecordsRequest{
					WsID:  wsID,
					ID:    nodeID,
					Sorts: `not valid json`,
					Limit: 100,
				}
				_, err := nh.ListRecords(ctx, wsID, user, req)
				if err == nil {
					t.Error("Expected error for malformed sorts JSON")
				}
			})

			t.Run("InvalidFilterOperator", func(t *testing.T) {
				t.Parallel()

				req := &dto.ListRecordsRequest{
					WsID:    wsID,
					ID:      nodeID,
					Filters: `[{"property":"Name","operator":"invalid_op","value":"test"}]`,
					Limit:   100,
				}
				_, err := nh.ListRecords(ctx, wsID, user, req)
				if err == nil {
					t.Error("Expected error for invalid filter operator")
				}
			})

			t.Run("UnknownFilterProperty", func(t *testing.T) {
				t.Parallel()

				req := &dto.ListRecordsRequest{
					WsID:    wsID,
					ID:      nodeID,
					Filters: `[{"property":"NonExistent","operator":"equals","value":"test"}]`,
					Limit:   100,
				}
				_, err := nh.ListRecords(ctx, wsID, user, req)
				if err == nil {
					t.Error("Expected error for unknown filter property")
				}
			})

			t.Run("UnknownSortProperty", func(t *testing.T) {
				t.Parallel()

				req := &dto.ListRecordsRequest{
					WsID:  wsID,
					ID:    nodeID,
					Sorts: `[{"property":"NonExistent","direction":"asc"}]`,
					Limit: 100,
				}
				_, err := nh.ListRecords(ctx, wsID, user, req)
				if err == nil {
					t.Error("Expected error for unknown sort property")
				}
			})

			t.Run("InvalidSortDirection", func(t *testing.T) {
				t.Parallel()

				req := &dto.ListRecordsRequest{
					WsID:  wsID,
					ID:    nodeID,
					Sorts: `[{"property":"Name","direction":"invalid"}]`,
					Limit: 100,
				}
				_, err := nh.ListRecords(ctx, wsID, user, req)
				if err == nil {
					t.Error("Expected error for invalid sort direction")
				}
			})

			t.Run("DuplicateFilterProperty", func(t *testing.T) {
				t.Parallel()

				req := &dto.ListRecordsRequest{
					WsID:    wsID,
					ID:      nodeID,
					Filters: `[{"property":"Name","operator":"equals","value":"a"},{"property":"Name","operator":"contains","value":"b"}]`,
					Limit:   100,
				}
				_, err := nh.ListRecords(ctx, wsID, user, req)
				if err == nil {
					t.Error("Expected error for duplicate filter property")
				}
			})

			t.Run("DuplicateSortProperty", func(t *testing.T) {
				t.Parallel()

				req := &dto.ListRecordsRequest{
					WsID:  wsID,
					ID:    nodeID,
					Sorts: `[{"property":"Name","direction":"asc"},{"property":"Name","direction":"desc"}]`,
					Limit: 100,
				}
				_, err := nh.ListRecords(ctx, wsID, user, req)
				if err == nil {
					t.Error("Expected error for duplicate sort property")
				}
			})
		})
	})
}

func pageRevision(t *testing.T, ctx context.Context, ws *content.WorkspaceFileStore, id ksid.ID) string {
	node, err := ws.ReadNode(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return node.Revision
}
