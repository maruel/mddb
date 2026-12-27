// Tests the workspace membership service.

package identity

import (
	"path/filepath"
	"testing"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
	"golang.org/x/crypto/bcrypt"
)

func TestWorkspaceMembershipService(t *testing.T) {
	t.Parallel()

	// Create services needed for membership service
	tempDir := t.TempDir()
	userService, err := NewUserService(filepath.Join(tempDir, "users.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	userService.SetBcryptCostForTesting(bcrypt.MinCost)
	orgService, err := NewOrganizationService(filepath.Join(tempDir, "orgs.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	wsService, err := NewWorkspaceService(filepath.Join(tempDir, "workspaces.jsonl"), orgService, nil)
	if err != nil {
		t.Fatal(err)
	}
	service, err := NewWorkspaceMembershipService(filepath.Join(tempDir, "ws_memberships.jsonl"), wsService, orgService, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Create test users and orgs
	user, err := userService.Create("test@example.com", "password", "Test User", 0)
	if err != nil {
		t.Fatal(err)
	}
	org1, err := orgService.Create(t.Context(), "Org 1", "org1@example.com", 0)
	if err != nil {
		t.Fatal(err)
	}
	org2, err := orgService.Create(t.Context(), "Org 2", "org2@example.com", 0)
	if err != nil {
		t.Fatal(err)
	}

	// Create workspaces in each org
	ws1, err := wsService.Create(t.Context(), org1.ID, "Workspace 1", 0)
	if err != nil {
		t.Fatal(err)
	}
	ws2, err := wsService.Create(t.Context(), org1.ID, "Workspace 2", 0)
	if err != nil {
		t.Fatal(err)
	}
	ws3, err := wsService.Create(t.Context(), org2.ID, "Workspace 3", 0)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("DeleteByUserInOrg", func(t *testing.T) {
		t.Parallel()

		// Create memberships for user in all workspaces
		mem1, err := service.Create(user.ID, ws1.ID, identityv1.WSRoleEditor)
		if err != nil {
			t.Fatalf("Failed to create membership 1: %v", err)
		}
		mem2, err := service.Create(user.ID, ws2.ID, identityv1.WSRoleViewer)
		if err != nil {
			t.Fatalf("Failed to create membership 2: %v", err)
		}
		mem3, err := service.Create(user.ID, ws3.ID, identityv1.WSRoleAdmin)
		if err != nil {
			t.Fatalf("Failed to create membership 3: %v", err)
		}

		// Verify user has 3 memberships
		count := 0
		for range service.IterByUser(user.ID) {
			count++
		}
		if count != 3 {
			t.Errorf("Expected 3 memberships, got %d", count)
		}

		// Delete memberships for user in org1
		if err := service.DeleteByUserInOrg(user.ID, org1.ID); err != nil {
			t.Fatalf("DeleteByUserInOrg failed: %v", err)
		}

		// Verify memberships in org1 are deleted
		if _, err := service.GetByID(mem1.ID); err == nil {
			t.Error("Expected membership 1 to be deleted")
		}
		if _, err := service.GetByID(mem2.ID); err == nil {
			t.Error("Expected membership 2 to be deleted")
		}

		// Verify membership in org2 still exists
		if _, err := service.GetByID(mem3.ID); err != nil {
			t.Error("Expected membership 3 to still exist")
		}

		// Verify user now has 1 membership
		count = 0
		for range service.IterByUser(user.ID) {
			count++
		}
		if count != 1 {
			t.Errorf("Expected 1 membership remaining, got %d", count)
		}
	})
	t.Run("Create/limit", func(t *testing.T) {
		t.Parallel()

		t.Run("removal releases, restart recounts, limit changes apply", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			it := openIdentityTables(t, dir)
			org := it.org(t, func(q *identityv1.OrganizationQuotas) { q.MaxMembersPerWorkspace = 1 })
			ws, err := it.workspaces.Create(t.Context(), org.ID, "Workspace", 0)
			if err != nil {
				t.Fatal(err)
			}
			a, b := it.user(t, "a@example.com"), it.user(t, "b@example.com")
			m, err := it.wsMembers.Create(a.ID, ws.ID, identityv1.WSRoleAdmin)
			if err != nil {
				t.Fatal(err)
			}
			full := QuotaError{Resource: QuotaResourceMembersPerWorkspace, Limit: 1}
			if _, err := it.wsMembers.Create(b.ID, ws.ID, identityv1.WSRoleViewer); !isQuota(err, full) {
				t.Fatalf("full workspace: %v", err)
			}
			if err := it.wsMembers.Delete(m.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := it.wsMembers.Create(b.ID, ws.ID, identityv1.WSRoleViewer); err != nil {
				t.Fatalf("after removal: %v", err)
			}
			it = openIdentityTables(t, dir)
			if _, err := it.wsMembers.Create(a.ID, ws.ID, identityv1.WSRoleAdmin); !isQuota(err, full) {
				t.Fatalf("after restart: %v", err)
			}
			if _, err := it.orgs.Modify(org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxMembersPerWorkspace = 2; return nil }); err != nil {
				t.Fatal(err)
			}
			if _, err := it.wsMembers.Create(a.ID, ws.ID, identityv1.WSRoleAdmin); err != nil {
				t.Fatalf("raised limit: %v", err)
			}
		})
	})
}
