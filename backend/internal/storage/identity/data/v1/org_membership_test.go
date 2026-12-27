// Tests organization membership rows and roles.

package v1

import (
	"testing"

	"github.com/maruel/ksid"
)

func TestOrganizationMembership(t *testing.T) {
	t.Parallel()

	t.Run("Validate", func(t *testing.T) {
		t.Parallel()

		t.Run("valid", func(t *testing.T) {
			t.Parallel()

			valid := &OrganizationMembership{
				ID:             ksid.ID(1),
				UserID:         ksid.ID(100),
				OrganizationID: ksid.ID(200),
				Role:           OrgRoleAdmin,
			}
			if err := valid.Validate(); err != nil {
				t.Errorf("Expected valid membership, got error: %v", err)
			}
		})

		t.Run("zero ID", func(t *testing.T) {
			t.Parallel()

			zeroID := &OrganizationMembership{
				ID:             ksid.ID(0),
				UserID:         ksid.ID(100),
				OrganizationID: ksid.ID(200),
				Role:           OrgRoleAdmin,
			}
			if err := zeroID.Validate(); err == nil {
				t.Error("Expected error for zero ID")
			}
		})

		t.Run("zero UserID", func(t *testing.T) {
			t.Parallel()

			zeroUser := &OrganizationMembership{
				ID:             ksid.ID(1),
				UserID:         ksid.ID(0),
				OrganizationID: ksid.ID(200),
				Role:           OrgRoleAdmin,
			}
			if err := zeroUser.Validate(); err == nil {
				t.Error("Expected error for zero UserID")
			}
		})

		t.Run("zero OrganizationID", func(t *testing.T) {
			t.Parallel()

			zeroOrg := &OrganizationMembership{
				ID:             ksid.ID(1),
				UserID:         ksid.ID(100),
				OrganizationID: ksid.ID(0),
				Role:           OrgRoleAdmin,
			}
			if err := zeroOrg.Validate(); err == nil {
				t.Error("Expected error for zero OrganizationID")
			}
		})

		t.Run("invalid role", func(t *testing.T) {
			t.Parallel()

			invalidRole := &OrganizationMembership{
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

		original := &OrganizationMembership{
			ID:             ksid.ID(1),
			UserID:         ksid.ID(100),
			OrganizationID: ksid.ID(200),
			Role:           OrgRoleOwner,
		}

		clone := original.Clone()

		if clone.ID != original.ID {
			t.Error("Clone ID should match")
		}
		if clone.UserID != original.UserID {
			t.Error("Clone UserID should match")
		}

		clone.Role = OrgRoleMember
		if original.Role == OrgRoleMember {
			t.Error("Clone should be independent of original")
		}
	})

	t.Run("GetID", func(t *testing.T) {
		t.Parallel()

		m := &OrganizationMembership{ID: ksid.ID(42)}
		if m.GetID() != ksid.ID(42) {
			t.Errorf("GetID() = %v, want %v", m.GetID(), ksid.ID(42))
		}
	})
}

func TestOrganizationRole(t *testing.T) {
	t.Parallel()

	t.Run("IsValid", func(t *testing.T) {
		t.Parallel()

		if !OrgRoleOwner.IsValid() {
			t.Error("OrgRoleOwner should be valid")
		}
		if !OrgRoleAdmin.IsValid() {
			t.Error("OrgRoleAdmin should be valid")
		}
		if !OrgRoleMember.IsValid() {
			t.Error("OrgRoleMember should be valid")
		}
		if !OrgRoleGuest.IsValid() {
			t.Error("OrgRoleGuest should be valid")
		}
		if OrganizationRole("invalid").IsValid() {
			t.Error("invalid role should not be valid")
		}
	})
}
