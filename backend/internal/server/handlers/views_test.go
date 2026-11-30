// Tests for table views API handlers.

package handlers

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

func setupTestServices(t *testing.T) (*Services, ksid.ID) {
	dir, err := os.MkdirTemp("", "mddb-views-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("Failed to remove temp dir: %v", err)
		}
	})

	if err := ksid.InitIDSlice(0, 1); err != nil {
		t.Fatal(err)
	}

	orgSvc, err := identity.NewOrganizationService(filepath.Join(dir, "orgs.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	wsSvc, err := identity.NewWorkspaceService(filepath.Join(dir, "workspaces.jsonl"), orgSvc, nil)
	if err != nil {
		t.Fatal(err)
	}

	gitMgr := git.NewManager(dir, "test", "test@test.com")
	quotas := storage.DefaultResourceQuotas()
	fileStore, err := content.NewFileStoreService(dir, gitMgr, wsSvc, orgSvc, storage.NewServerSettings(&storagev1.ServerConfig{Quotas: storagev1.ServerQuotas{ResourceQuotas: quotas}}), func(err error) { t.Errorf("server shutdown: %v", err) })
	if err != nil {
		t.Fatal(err)
	}

	svc := &Services{
		Organization: orgSvc,
		Workspace:    wsSvc,
		FileStore:    fileStore,
	}

	ctx := t.Context()

	org, err := orgSvc.Create(ctx, "Test Org", "billing@example.com", 0)
	if err != nil {
		t.Fatal(err)
	}

	ws, err := wsSvc.Create(ctx, org.ID, "Test Workspace", 0)
	if err != nil {
		t.Fatal(err)
	}

	if err := fileStore.InitWorkspace(ctx, ws.ID); err != nil {
		t.Fatal(err)
	}

	return svc, ws.ID
}

func TestViewHandler(t *testing.T) {
	t.Run("CreateView", func(t *testing.T) {
		t.Run("validation", func(t *testing.T) {
			t.Run("invalid view type", func(t *testing.T) {
				req := &dto.CreateViewRequest{
					WsID:   ksid.NewID(),
					NodeID: ksid.NewID(),
					Name:   "Test View",
					Type:   "invalid_type",
				}
				if err := req.Validate(); err == nil {
					t.Error("Expected validation error for invalid view type")
				}
			})

			t.Run("valid view type", func(t *testing.T) {
				req := &dto.CreateViewRequest{
					WsID:   ksid.NewID(),
					NodeID: ksid.NewID(),
					Name:   "Test View",
					Type:   dto.ViewTypeTable,
				}
				if err := req.Validate(); err != nil {
					t.Errorf("Unexpected validation error: %v", err)
				}
			})
		})

		t.Run("valid", func(t *testing.T) {
			svc, wsID := setupTestServices(t)
			ctx := t.Context()
			user := &identityv1.User{Name: "Test User", Email: "test@example.com"}
			nodeID := createTestTable(t, svc, wsID)
			vh := &ViewHandler{Svc: svc}

			reqCreate := &dto.CreateViewRequest{
				WsID:   wsID,
				NodeID: nodeID,
				Name:   "My View",
				Type:   dto.ViewTypeTable,
			}
			respCreate, err := vh.CreateView(ctx, wsID, user, reqCreate)
			if err != nil {
				t.Fatalf("CreateView failed: %v", err)
			}
			if respCreate.View.ID.IsZero() {
				t.Fatal("CreateView returned zero ID")
			}

			ws, err := svc.FileStore.GetWorkspaceStore(ctx, wsID)
			if err != nil {
				t.Fatalf("GetWorkspaceStore failed: %v", err)
			}
			node, err := ws.ReadTable(nodeID)
			if err != nil {
				t.Fatalf("ReadTable failed: %v", err)
			}
			if len(node.Views) != 1 {
				t.Errorf("Expected 1 view, got %d", len(node.Views))
			}
			if node.Views[0].ID != respCreate.View.ID {
				t.Errorf("Expected view ID %v, got %v", respCreate.View.ID, node.Views[0].ID)
			}
		})
	})

	t.Run("UpdateView", func(t *testing.T) {
		svc, wsID := setupTestServices(t)
		ctx := t.Context()
		user := &identityv1.User{Name: "Test User", Email: "test@example.com"}
		nodeID := createTestTable(t, svc, wsID)
		vh := &ViewHandler{Svc: svc}

		respCreate, err := vh.CreateView(ctx, wsID, user, &dto.CreateViewRequest{
			WsID:   wsID,
			NodeID: nodeID,
			Name:   "My View",
			Type:   dto.ViewTypeTable,
		})
		if err != nil {
			t.Fatalf("CreateView failed: %v", err)
		}

		reqUpdate := &dto.UpdateViewRequest{
			WsID:             wsID,
			NodeID:           nodeID,
			ViewID:           respCreate.View.ID,
			ExpectedRevision: respCreate.View.Revision,
			Name:             "Updated View",
			Filters: []dto.Filter{
				{Property: "Age", Operator: dto.FilterOpGreaterThan, Value: float64(18)},
			},
		}
		if _, err := vh.UpdateView(ctx, wsID, user, reqUpdate); err != nil {
			t.Fatalf("UpdateView failed: %v", err)
		}

		ws, err := svc.FileStore.GetWorkspaceStore(ctx, wsID)
		if err != nil {
			t.Fatalf("GetWorkspaceStore failed: %v", err)
		}
		node, err := ws.ReadTable(nodeID)
		if err != nil {
			t.Fatalf("ReadTable failed: %v", err)
		}
		if node.Views[0].Name != "Updated View" {
			t.Errorf("Expected name 'Updated View', got %q", node.Views[0].Name)
		}
		if len(node.Views[0].Filters) != 1 {
			t.Errorf("Expected 1 filter, got %d", len(node.Views[0].Filters))
		}
	})

	t.Run("DeleteView", func(t *testing.T) {
		svc, wsID := setupTestServices(t)
		ctx := t.Context()
		user := &identityv1.User{Name: "Test User", Email: "test@example.com"}
		nodeID := createTestTable(t, svc, wsID)
		vh := &ViewHandler{Svc: svc}

		respCreate, err := vh.CreateView(ctx, wsID, user, &dto.CreateViewRequest{
			WsID:   wsID,
			NodeID: nodeID,
			Name:   "My View",
			Type:   dto.ViewTypeTable,
		})
		if err != nil {
			t.Fatalf("CreateView failed: %v", err)
		}

		reqDelete := &dto.DeleteViewRequest{
			WsID:             wsID,
			NodeID:           nodeID,
			ViewID:           respCreate.View.ID,
			ExpectedRevision: respCreate.View.Revision,
		}
		if _, err := vh.DeleteView(ctx, wsID, user, reqDelete); err != nil {
			t.Fatalf("DeleteView failed: %v", err)
		}

		ws, err := svc.FileStore.GetWorkspaceStore(ctx, wsID)
		if err != nil {
			t.Fatalf("GetWorkspaceStore failed: %v", err)
		}
		node, err := ws.ReadTable(nodeID)
		if err != nil {
			t.Fatalf("ReadTable failed: %v", err)
		}
		if len(node.Views) != 0 {
			t.Errorf("Expected 0 views, got %d", len(node.Views))
		}
	})
	t.Run("RevisionConflict", func(t *testing.T) {
		svc, wsID := setupTestServices(t)
		ctx := t.Context()
		user := &identityv1.User{Name: "Test User", Email: "test@example.com"}
		nodeID := createTestTable(t, svc, wsID)
		h := &ViewHandler{Svc: svc}
		first, err := h.CreateView(ctx, wsID, user, &dto.CreateViewRequest{WsID: wsID, NodeID: nodeID, Name: "First", Type: dto.ViewTypeTable})
		if err != nil {
			t.Fatal(err)
		}
		second, err := h.CreateView(ctx, wsID, user, &dto.CreateViewRequest{WsID: wsID, NodeID: nodeID, Name: "Second", Type: dto.ViewTypeTable})
		if err != nil {
			t.Fatal(err)
		}
		updated, err := h.UpdateView(ctx, wsID, user, &dto.UpdateViewRequest{WsID: wsID, NodeID: nodeID, ViewID: first.View.ID, ExpectedRevision: first.View.Revision, Name: "Changed", Filters: []dto.Filter{{Property: "Age", Operator: dto.FilterOpGreaterThan, Value: 18}}})
		if err != nil {
			t.Fatal(err)
		}
		if updated.View.Revision == first.View.Revision {
			t.Fatal("revision did not change")
		}
		if _, err := h.UpdateView(ctx, wsID, user, &dto.UpdateViewRequest{WsID: wsID, NodeID: nodeID, ViewID: first.View.ID, ExpectedRevision: first.View.Revision, Name: "Stale"}); err == nil {
			t.Fatal("stale update succeeded")
		}
		if _, err := h.DeleteView(ctx, wsID, user, &dto.DeleteViewRequest{WsID: wsID, NodeID: nodeID, ViewID: first.View.ID, ExpectedRevision: first.View.Revision}); err == nil {
			t.Fatal("stale delete succeeded")
		}
		if _, err := h.UpdateView(ctx, wsID, user, &dto.UpdateViewRequest{WsID: wsID, NodeID: nodeID, ViewID: second.View.ID, ExpectedRevision: second.View.Revision, Name: "Independent"}); err != nil {
			t.Fatal(err)
		}
		// The returned revision must match a fresh read after JSON normalization.
		if _, err := h.UpdateView(ctx, wsID, user, &dto.UpdateViewRequest{WsID: wsID, NodeID: nodeID, ViewID: first.View.ID, ExpectedRevision: updated.View.Revision, Name: "Again"}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("FilterAndSort", func(t *testing.T) {
		t.Parallel()
		svc, wsID := setupTestServices(t)
		ctx := t.Context()
		user := &identityv1.User{Name: "Test User", Email: "test@example.com"}
		nh := &NodeHandler{Svc: svc}
		vh := &ViewHandler{Svc: svc}
		tbl, err := nh.CreateTable(ctx, wsID, user, &dto.CreateTableRequest{
			WsID:     wsID,
			ParentID: 0,
			Title:    "People",
			Properties: []dto.Property{
				{Name: "Name", Type: dto.PropertyTypeText},
				{Name: "Age", Type: dto.PropertyTypeNumber},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, rec := range []map[string]any{
			{"Name": "Charlie", "Age": 30},
			{"Name": "Alice", "Age": 25},
			{"Name": "Bob", "Age": 10},
			{"Name": "Diana", "Age": 25},
		} {
			if _, err := nh.CreateRecord(ctx, wsID, user, &dto.CreateRecordRequest{WsID: wsID, ID: tbl.ID, Data: rec}); err != nil {
				t.Fatal(err)
			}
		}
		names := func(req *dto.ListRecordsRequest) []string {
			req.WsID, req.ID, req.Limit = wsID, tbl.ID, 100
			resp, err := nh.ListRecords(ctx, wsID, user, req)
			if err != nil {
				t.Fatal(err)
			}
			out := make([]string, len(resp.Records))
			for i, r := range resp.Records {
				out[i], _ = r.Data["Name"].(string)
			}
			return out
		}
		// Persisted view filter + sort
		view, err := vh.CreateView(ctx, wsID, user, &dto.CreateViewRequest{WsID: wsID, NodeID: tbl.ID, Name: "Adults", Type: dto.ViewTypeTable})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := vh.UpdateView(ctx, wsID, user, &dto.UpdateViewRequest{
			WsID:             wsID,
			NodeID:           tbl.ID,
			ViewID:           view.View.ID,
			ExpectedRevision: view.View.Revision,
			Filters:          []dto.Filter{{Property: "Age", Operator: dto.FilterOpGreaterThan, Value: 18}},
			Sorts:            []dto.Sort{{Property: "Name", Direction: dto.SortAsc}},
		}); err != nil {
			t.Fatal(err)
		}
		if got, want := names(&dto.ListRecordsRequest{ViewID: view.View.ID}), []string{"Alice", "Charlie", "Diana"}; !slices.Equal(got, want) {
			t.Errorf("view filter+sort = %v, want %v", got, want)
		}
		// Ad-hoc filter
		if got, want := names(&dto.ListRecordsRequest{Filters: `[{"property":"Age","operator":"lt","value":15}]`}), []string{"Bob"}; !slices.Equal(got, want) {
			t.Errorf("ad-hoc filter = %v, want %v", got, want)
		}
		// Compound sort (Age asc, Name asc)
		if got, want := names(&dto.ListRecordsRequest{Sorts: `[{"property":"Age","direction":"asc"},{"property":"Name","direction":"asc"}]`}), []string{"Bob", "Alice", "Diana", "Charlie"}; !slices.Equal(got, want) {
			t.Errorf("compound sort = %v, want %v", got, want)
		}
		// Combined ad-hoc filter + desc sort
		if got, want := names(&dto.ListRecordsRequest{
			Filters: `[{"property":"Age","operator":"gte","value":20}]`,
			Sorts:   `[{"property":"Name","direction":"desc"}]`,
		}), []string{"Diana", "Charlie", "Alice"}; !slices.Equal(got, want) {
			t.Errorf("combined filter+sort = %v, want %v", got, want)
		}
	})
}
