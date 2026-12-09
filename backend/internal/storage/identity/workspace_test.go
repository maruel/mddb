// Tests workspace count limits at server and organization scope across deletion, restart, and limit changes.

package identity

import (
	"errors"
	"testing"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/ksid"
)

func TestWorkspaceService(t *testing.T) {
	t.Parallel()

	t.Run("Create/limit", func(t *testing.T) {
		t.Parallel()

		t.Run("deletion releases, restart recounts, limit changes apply", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			it := openIdentityTables(t, dir)
			org := it.org(t, func(q *identityv1.OrganizationQuotas) { q.MaxWorkspacesPerOrg = 1 })
			ws, err := it.workspaces.Create(t.Context(), org.ID, "Workspace", 0)
			if err != nil {
				t.Fatal(err)
			}
			full := QuotaError{Resource: QuotaResourceWorkspacesPerOrg, Limit: 1}
			if err := it.workspaces.Admit(org.ID, 0); !isQuota(err, full) {
				t.Fatalf("Admit: %v", err)
			}
			if err := it.workspaces.Delete(ws.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := it.workspaces.Create(t.Context(), org.ID, "Workspace", 0); err != nil {
				t.Fatalf("after deletion: %v", err)
			}
			it = openIdentityTables(t, dir)
			if _, err := it.workspaces.Create(t.Context(), org.ID, "Workspace", 0); !isQuota(err, full) {
				t.Fatalf("after restart: %v", err)
			}
			if _, err := it.orgs.Modify(org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxWorkspacesPerOrg = 2; return nil }); err != nil {
				t.Fatal(err)
			}
			if _, err := it.workspaces.Create(t.Context(), org.ID, "Workspace", 0); err != nil {
				t.Fatalf("raised organization limit: %v", err)
			}
			server := QuotaError{Resource: QuotaResourceWorkspaces, Limit: 2}
			if _, err := it.workspaces.Create(t.Context(), org.ID, "Workspace", 2); !isQuota(err, server) {
				t.Fatalf("server limit checked first: %v", err)
			}
		})
		t.Run("unknown organization", func(t *testing.T) {
			t.Parallel()

			it := openIdentityTables(t, t.TempDir())
			if _, err := it.workspaces.Create(t.Context(), ksid.NewID(), "Orphan", 0); !errors.Is(err, errOrgNotFound) {
				t.Fatalf("unknown organization: %v", err)
			}
		})
	})
}
