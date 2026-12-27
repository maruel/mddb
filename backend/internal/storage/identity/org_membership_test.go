// Tests the organization membership service.

package identity

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/maruel/ksid"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
	"golang.org/x/crypto/bcrypt"
)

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
