// Tests workspace membership rows and roles.

package v1

import (
	"testing"

	"github.com/maruel/ksid"
)

func TestWorkspaceMembership(t *testing.T) {
	t.Parallel()

	t.Run("Validate", func(t *testing.T) {
		t.Parallel()

		t.Run("valid", func(t *testing.T) {
			t.Parallel()

			valid := &WorkspaceMembership{
				ID:          ksid.ID(1),
				UserID:      ksid.ID(100),
				WorkspaceID: ksid.ID(200),
				Role:        WSRoleEditor,
			}
			if err := valid.Validate(); err != nil {
				t.Errorf("Expected valid membership, got error: %v", err)
			}
		})

		t.Run("zero ID", func(t *testing.T) {
			t.Parallel()

			zeroID := &WorkspaceMembership{
				ID:          ksid.ID(0),
				UserID:      ksid.ID(100),
				WorkspaceID: ksid.ID(200),
				Role:        WSRoleEditor,
			}
			if err := zeroID.Validate(); err == nil {
				t.Error("Expected error for zero ID")
			}
		})

		t.Run("zero UserID", func(t *testing.T) {
			t.Parallel()

			zeroUser := &WorkspaceMembership{
				ID:          ksid.ID(1),
				UserID:      ksid.ID(0),
				WorkspaceID: ksid.ID(200),
				Role:        WSRoleEditor,
			}
			if err := zeroUser.Validate(); err == nil {
				t.Error("Expected error for zero UserID")
			}
		})

		t.Run("zero WorkspaceID", func(t *testing.T) {
			t.Parallel()

			zeroWS := &WorkspaceMembership{
				ID:          ksid.ID(1),
				UserID:      ksid.ID(100),
				WorkspaceID: ksid.ID(0),
				Role:        WSRoleEditor,
			}
			if err := zeroWS.Validate(); err == nil {
				t.Error("Expected error for zero WorkspaceID")
			}
		})

		t.Run("invalid role", func(t *testing.T) {
			t.Parallel()

			invalidRole := &WorkspaceMembership{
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

		original := &WorkspaceMembership{
			ID:          ksid.ID(1),
			UserID:      ksid.ID(100),
			WorkspaceID: ksid.ID(200),
			Role:        WSRoleAdmin,
		}

		clone := original.Clone()

		if clone.ID != original.ID {
			t.Error("Clone ID should match")
		}
		if clone.UserID != original.UserID {
			t.Error("Clone UserID should match")
		}

		clone.Role = WSRoleViewer
		if original.Role == WSRoleViewer {
			t.Error("Clone should be independent of original")
		}
	})

	t.Run("GetID", func(t *testing.T) {
		t.Parallel()

		m := &WorkspaceMembership{ID: ksid.ID(42)}
		if m.GetID() != ksid.ID(42) {
			t.Errorf("GetID() = %v, want %v", m.GetID(), ksid.ID(42))
		}
	})
}

func TestWorkspaceRole(t *testing.T) {
	t.Parallel()

	t.Run("IsValid", func(t *testing.T) {
		t.Parallel()

		if !WSRoleAdmin.IsValid() {
			t.Error("WSRoleAdmin should be valid")
		}
		if !WSRoleEditor.IsValid() {
			t.Error("WSRoleEditor should be valid")
		}
		if !WSRoleViewer.IsValid() {
			t.Error("WSRoleViewer should be valid")
		}
		if WorkspaceRole("invalid").IsValid() {
			t.Error("invalid role should not be valid")
		}
	})

	t.Run("CanEdit", func(t *testing.T) {
		t.Parallel()

		if !WSRoleAdmin.CanEdit() {
			t.Error("Admin should be able to edit")
		}
		if !WSRoleEditor.CanEdit() {
			t.Error("Editor should be able to edit")
		}
		if WSRoleViewer.CanEdit() {
			t.Error("Viewer should not be able to edit")
		}
	})
}
