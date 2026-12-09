// Tests for workspace membership.

package identity

import (
	"errors"
	"path/filepath"
	"testing"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/ksid"
	"golang.org/x/crypto/bcrypt"
)

//nolint:dupl // Organization and workspace memberships are parallel types; each has its own concrete tests.
func TestOrganizationMembership(t *testing.T) {
	t.Parallel()

	t.Run("Validate", func(t *testing.T) {
		t.Parallel()

		t.Run("valid", func(t *testing.T) {
			t.Parallel()

			valid := &identityv1.OrganizationMembership{
				ID:             ksid.ID(1),
				UserID:         ksid.ID(100),
				OrganizationID: ksid.ID(200),
				Role:           identityv1.OrgRoleAdmin,
			}
			if err := valid.Validate(); err != nil {
				t.Errorf("Expected valid membership, got error: %v", err)
			}
		})

		t.Run("zero ID", func(t *testing.T) {
			t.Parallel()

			zeroID := &identityv1.OrganizationMembership{
				ID:             ksid.ID(0),
				UserID:         ksid.ID(100),
				OrganizationID: ksid.ID(200),
				Role:           identityv1.OrgRoleAdmin,
			}
			if err := zeroID.Validate(); err == nil {
				t.Error("Expected error for zero ID")
			}
		})

		t.Run("zero UserID", func(t *testing.T) {
			t.Parallel()

			zeroUser := &identityv1.OrganizationMembership{
				ID:             ksid.ID(1),
				UserID:         ksid.ID(0),
				OrganizationID: ksid.ID(200),
				Role:           identityv1.OrgRoleAdmin,
			}
			if err := zeroUser.Validate(); err == nil {
				t.Error("Expected error for zero UserID")
			}
		})

		t.Run("zero OrganizationID", func(t *testing.T) {
			t.Parallel()

			zeroOrg := &identityv1.OrganizationMembership{
				ID:             ksid.ID(1),
				UserID:         ksid.ID(100),
				OrganizationID: ksid.ID(0),
				Role:           identityv1.OrgRoleAdmin,
			}
			if err := zeroOrg.Validate(); err == nil {
				t.Error("Expected error for zero OrganizationID")
			}
		})

		t.Run("invalid role", func(t *testing.T) {
			t.Parallel()

			invalidRole := &identityv1.OrganizationMembership{
				ID:             ksid.ID(1),
				UserID:         ksid.ID(100),
				OrganizationID: ksid.ID(200),
				Role:           "invalid",
			}
			if err := invalidRole.Validate(); err == nil {
				t.Error("Expected error for invalid role")
			}
		})
	})

	t.Run("Clone", func(t *testing.T) {
		t.Parallel()

		original := &identityv1.OrganizationMembership{
			ID:             ksid.ID(1),
			UserID:         ksid.ID(100),
			OrganizationID: ksid.ID(200),
			Role:           identityv1.OrgRoleOwner,
		}

		clone := original.Clone()

		if clone.ID != original.ID {
			t.Error("Clone ID should match")
		}
		if clone.UserID != original.UserID {
			t.Error("Clone UserID should match")
		}

		clone.Role = identityv1.OrgRoleMember
		if original.Role == identityv1.OrgRoleMember {
			t.Error("Clone should be independent of original")
		}
	})

	t.Run("GetID", func(t *testing.T) {
		t.Parallel()

		m := &identityv1.OrganizationMembership{ID: ksid.ID(42)}
		if m.GetID() != ksid.ID(42) {
			t.Errorf("GetID() = %v, want %v", m.GetID(), ksid.ID(42))
		}
	})
}

func TestOrganizationRole(t *testing.T) {
	t.Parallel()

	t.Run("IsValid", func(t *testing.T) {
		t.Parallel()

		if !identityv1.OrgRoleOwner.IsValid() {
			t.Error("OrgRoleOwner should be valid")
		}
		if !identityv1.OrgRoleAdmin.IsValid() {
			t.Error("OrgRoleAdmin should be valid")
		}
		if !identityv1.OrgRoleMember.IsValid() {
			t.Error("OrgRoleMember should be valid")
		}
		if !identityv1.OrgRoleGuest.IsValid() {
			t.Error("OrgRoleGuest should be valid")
		}
		if identityv1.OrganizationRole("invalid").IsValid() {
			t.Error("invalid role should not be valid")
		}
	})
}

//nolint:dupl // Organization and workspace memberships are parallel types; each has its own concrete tests.
func TestWorkspaceMembership(t *testing.T) {
	t.Parallel()

	t.Run("Validate", func(t *testing.T) {
		t.Parallel()

		t.Run("valid", func(t *testing.T) {
			t.Parallel()

			valid := &identityv1.WorkspaceMembership{
				ID:          ksid.ID(1),
				UserID:      ksid.ID(100),
				WorkspaceID: ksid.ID(200),
				Role:        identityv1.WSRoleEditor,
			}
			if err := valid.Validate(); err != nil {
				t.Errorf("Expected valid membership, got error: %v", err)
			}
		})

		t.Run("zero ID", func(t *testing.T) {
			t.Parallel()

			zeroID := &identityv1.WorkspaceMembership{
				ID:          ksid.ID(0),
				UserID:      ksid.ID(100),
				WorkspaceID: ksid.ID(200),
				Role:        identityv1.WSRoleEditor,
			}
			if err := zeroID.Validate(); err == nil {
				t.Error("Expected error for zero ID")
			}
		})

		t.Run("zero UserID", func(t *testing.T) {
			t.Parallel()

			zeroUser := &identityv1.WorkspaceMembership{
				ID:          ksid.ID(1),
				UserID:      ksid.ID(0),
				WorkspaceID: ksid.ID(200),
				Role:        identityv1.WSRoleEditor,
			}
			if err := zeroUser.Validate(); err == nil {
				t.Error("Expected error for zero UserID")
			}
		})

		t.Run("zero WorkspaceID", func(t *testing.T) {
			t.Parallel()

			zeroWS := &identityv1.WorkspaceMembership{
				ID:          ksid.ID(1),
				UserID:      ksid.ID(100),
				WorkspaceID: ksid.ID(0),
				Role:        identityv1.WSRoleEditor,
			}
			if err := zeroWS.Validate(); err == nil {
				t.Error("Expected error for zero WorkspaceID")
			}
		})

		t.Run("invalid role", func(t *testing.T) {
			t.Parallel()

			invalidRole := &identityv1.WorkspaceMembership{
				ID:          ksid.ID(1),
				UserID:      ksid.ID(100),
				WorkspaceID: ksid.ID(200),
				Role:        "invalid",
			}
			if err := invalidRole.Validate(); err == nil {
				t.Error("Expected error for invalid role")
			}
		})
	})

	t.Run("Clone", func(t *testing.T) {
		t.Parallel()

		original := &identityv1.WorkspaceMembership{
			ID:          ksid.ID(1),
			UserID:      ksid.ID(100),
			WorkspaceID: ksid.ID(200),
			Role:        identityv1.WSRoleAdmin,
		}

		clone := original.Clone()

		if clone.ID != original.ID {
			t.Error("Clone ID should match")
		}
		if clone.UserID != original.UserID {
			t.Error("Clone UserID should match")
		}

		clone.Role = identityv1.WSRoleViewer
		if original.Role == identityv1.WSRoleViewer {
			t.Error("Clone should be independent of original")
		}
	})

	t.Run("GetID", func(t *testing.T) {
		t.Parallel()

		m := &identityv1.WorkspaceMembership{ID: ksid.ID(42)}
		if m.GetID() != ksid.ID(42) {
			t.Errorf("GetID() = %v, want %v", m.GetID(), ksid.ID(42))
		}
	})
}

func TestWorkspaceRole(t *testing.T) {
	t.Parallel()

	t.Run("IsValid", func(t *testing.T) {
		t.Parallel()

		if !identityv1.WSRoleAdmin.IsValid() {
			t.Error("WSRoleAdmin should be valid")
		}
		if !identityv1.WSRoleEditor.IsValid() {
			t.Error("WSRoleEditor should be valid")
		}
		if !identityv1.WSRoleViewer.IsValid() {
			t.Error("WSRoleViewer should be valid")
		}
		if identityv1.WorkspaceRole("invalid").IsValid() {
			t.Error("invalid role should not be valid")
		}
	})

	t.Run("CanEdit", func(t *testing.T) {
		t.Parallel()

		if !identityv1.WSRoleAdmin.CanEdit() {
			t.Error("Admin should be able to edit")
		}
		if !identityv1.WSRoleEditor.CanEdit() {
			t.Error("Editor should be able to edit")
		}
		if identityv1.WSRoleViewer.CanEdit() {
			t.Error("Viewer should not be able to edit")
		}
	})
}

//nolint:paralleltest,tparallel // Subtests share one fixture and run as ordered steps.
func TestOrganizationMembershipService(t *testing.T) {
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
	service, err := NewOrganizationMembershipService(filepath.Join(tempDir, "org_memberships.jsonl"), userService, orgService, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Create test user and org
	user, err := userService.Create("test@example.com", "password", "Test User", 0)
	if err != nil {
		t.Fatal(err)
	}
	org, err := orgService.Create(t.Context(), "Test Org", "test@example.com", 0)
	if err != nil {
		t.Fatal(err)
	}

	var mem *identityv1.OrganizationMembership

	t.Run("Create", func(t *testing.T) {
		t.Run("valid", func(t *testing.T) {
			var createErr error
			mem, createErr = service.Create(user.ID, org.ID, identityv1.OrgRoleOwner)
			if createErr != nil {
				t.Fatalf("Failed to create membership: %v", createErr)
			}

			if mem.UserID != user.ID {
				t.Errorf("Expected UserID %v, got %v", user.ID, mem.UserID)
			}
			if mem.OrganizationID != org.ID {
				t.Errorf("Expected OrganizationID %v, got %v", org.ID, mem.OrganizationID)
			}
			if mem.Role != identityv1.OrgRoleOwner {
				t.Errorf("Expected role %s, got %s", identityv1.OrgRoleOwner, mem.Role)
			}
		})

		t.Run("duplicate", func(t *testing.T) {
			_, createErr := service.Create(user.ID, org.ID, identityv1.OrgRoleAdmin)
			if createErr == nil {
				t.Error("Expected error for duplicate membership")
			}
		})

		t.Run("empty userID", func(t *testing.T) {
			_, createErr := service.Create(ksid.ID(0), org.ID, identityv1.OrgRoleAdmin)
			if createErr == nil {
				t.Error("Expected error for empty userID")
			}
		})

		t.Run("empty orgID", func(t *testing.T) {
			_, createErr := service.Create(user.ID, ksid.ID(0), identityv1.OrgRoleAdmin)
			if createErr == nil {
				t.Error("Expected error for empty orgID")
			}
		})
	})

	t.Run("Get", func(t *testing.T) {
		t.Run("existing", func(t *testing.T) {
			found, getErr := service.Get(user.ID, org.ID)
			if getErr != nil {
				t.Fatalf("Failed to get membership: %v", getErr)
			}
			if found.ID != mem.ID {
				t.Errorf("Expected ID %v, got %v", mem.ID, found.ID)
			}
		})

		t.Run("non-existent", func(t *testing.T) {
			_, getErr := service.Get(ksid.ID(99999), org.ID)
			if getErr == nil {
				t.Error("Expected error for non-existent membership")
			}
		})
	})

	t.Run("IterByUser", func(t *testing.T) {
		count := 0
		for range service.IterByUser(user.ID) {
			count++
		}
		if count != 1 {
			t.Errorf("Expected 1 membership, got %d", count)
		}
	})

	t.Run("IterByOrg", func(t *testing.T) {
		count := 0
		for range service.IterByOrg(org.ID) {
			count++
		}
		if count != 1 {
			t.Errorf("Expected 1 membership, got %d", count)
		}
	})

	t.Run("CountUserMemberships", func(t *testing.T) {
		count := service.CountUserMemberships(user.ID)
		if count != 1 {
			t.Errorf("Expected count 1, got %d", count)
		}
	})

	t.Run("CountOrgMembers", func(t *testing.T) {
		if members, guests := service.CountOrgMembers(org.ID); members != 1 || guests != 0 {
			t.Errorf("CountOrgMembers() = %d, %d; want 1, 0", members, guests)
		}
	})

	t.Run("CountOwners", func(t *testing.T) {
		if n := service.CountOwners(org.ID); n != 1 {
			t.Errorf("CountOwners() = %d, want 1", n)
		}
	})

	t.Run("SetRole", func(t *testing.T) {
		modified, modErr := service.SetRole(mem.ID, identityv1.OrgRoleAdmin)
		if modErr != nil {
			t.Fatalf("Failed to modify membership: %v", modErr)
		}
		if modified.Role != identityv1.OrgRoleAdmin {
			t.Errorf("Expected role %s, got %s", identityv1.OrgRoleAdmin, modified.Role)
		}
		// The role change moves the version; repeating the role keeps it.
		if mem.RoleVersion != 0 || modified.RoleVersion != 1 {
			t.Errorf("RoleVersion %d before change, %d after", mem.RoleVersion, modified.RoleVersion)
		}
		if again, err := service.SetRole(mem.ID, identityv1.OrgRoleAdmin); err != nil || again.RoleVersion != modified.RoleVersion {
			t.Errorf("unchanged role moved RoleVersion to %d: %v", again.RoleVersion, err)
		}
		if _, err := service.SetRole(mem.ID, "org:invalid"); !errors.Is(err, identityv1.ErrInvalidOrgRole) {
			t.Errorf("invalid role: %v", err)
		}
	})

	t.Run("Delete", func(t *testing.T) {
		t.Run("zero ID", func(t *testing.T) {
			delErr := service.Delete(ksid.ID(0))
			if delErr == nil {
				t.Error("Expected error for Delete with zero ID")
			}
		})

		t.Run("non-existent", func(t *testing.T) {
			delErr := service.Delete(ksid.ID(99999))
			if delErr == nil {
				t.Error("Expected error for Delete with non-existent ID")
			}
		})
	})
	t.Run("Create/limit", func(t *testing.T) {
		t.Run("removal releases, restart recounts, limit changes apply", func(t *testing.T) {
			dir := t.TempDir()
			it := openIdentityTables(t, dir)
			org := it.org(t, func(q *identityv1.OrganizationQuotas) { q.MaxMembersPerOrg = 1 })
			a, b := it.user(t, "a@example.com"), it.user(t, "b@example.com")
			m, err := it.orgMembers.Create(a.ID, org.ID, identityv1.OrgRoleOwner)
			if err != nil {
				t.Fatal(err)
			}
			full := QuotaError{Resource: QuotaResourceMembersPerOrg, Limit: 1}
			if _, err := it.orgMembers.Create(b.ID, org.ID, identityv1.OrgRoleMember); !isQuota(err, full) {
				t.Fatalf("full organization: %v", err)
			}
			if err := it.orgMembers.Delete(m.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := it.orgMembers.Create(b.ID, org.ID, identityv1.OrgRoleMember); err != nil {
				t.Fatalf("after removal: %v", err)
			}
			it = openIdentityTables(t, dir)
			if _, err := it.orgMembers.Create(a.ID, org.ID, identityv1.OrgRoleOwner); !isQuota(err, full) {
				t.Fatalf("after restart: %v", err)
			}
			if _, err := it.orgs.Modify(org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxMembersPerOrg = 2; return nil }); err != nil {
				t.Fatal(err)
			}
			if _, err := it.orgMembers.Create(a.ID, org.ID, identityv1.OrgRoleOwner); err != nil {
				t.Fatalf("raised limit: %v", err)
			}
		})
		t.Run("guests and members count against separate limits", func(t *testing.T) {
			it := openIdentityTables(t, t.TempDir())
			org := it.org(t, func(q *identityv1.OrganizationQuotas) { q.MaxMembersPerOrg = 1; q.MaxGuestsPerOrg = 0 })
			owner, guest := it.user(t, "owner@example.com"), it.user(t, "guest@example.com")
			if _, err := it.orgMembers.Create(owner.ID, org.ID, identityv1.OrgRoleOwner); err != nil {
				t.Fatal(err)
			}
			noGuests := QuotaError{Resource: QuotaResourceGuestsPerOrg, Limit: 0}
			if _, err := it.orgMembers.Create(guest.ID, org.ID, identityv1.OrgRoleGuest); !isQuota(err, noGuests) {
				t.Fatalf("guest of an organization without guests: %v", err)
			}
			if _, err := it.orgs.Modify(org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxGuestsPerOrg = 1; return nil }); err != nil {
				t.Fatal(err)
			}
			// The member limit is full; a guest takes a guest seat instead.
			m, err := it.orgMembers.Create(guest.ID, org.ID, identityv1.OrgRoleGuest)
			if err != nil {
				t.Fatalf("guest beside a full member limit: %v", err)
			}
			if _, err := it.orgMembers.SetRole(m.ID, identityv1.OrgRoleMember); !isQuota(err, QuotaError{Resource: QuotaResourceMembersPerOrg, Limit: 1}) {
				t.Fatalf("promotion over the member limit: %v", err)
			}
			if _, err := it.orgs.Modify(org.ID, func(o *identityv1.Organization) error {
				o.Quotas.MaxMembersPerOrg = 2
				o.Quotas.MaxGuestsPerOrg = 0
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if m, err = it.orgMembers.SetRole(m.ID, identityv1.OrgRoleMember); err != nil || m.Role != identityv1.OrgRoleMember {
				t.Fatalf("promotion: %+v %v", m, err)
			}
			if _, err := it.orgMembers.SetRole(m.ID, identityv1.OrgRoleGuest); !isQuota(err, noGuests) {
				t.Fatalf("demotion to guest without guest seats: %v", err)
			}
			if _, err := it.orgMembers.SetRole(m.ID, identityv1.OrgRoleAdmin); err != nil {
				t.Fatalf("change between member roles needs no seat: %v", err)
			}
		})
	})
}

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
