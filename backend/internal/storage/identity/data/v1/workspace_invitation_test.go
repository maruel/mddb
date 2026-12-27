// Tests workspace invitation rows.

package v1

import (
	"testing"

	"github.com/maruel/ksid"
)

func TestWorkspaceInvitation(t *testing.T) {
	t.Parallel()

	t.Run("Validate", func(t *testing.T) {
		t.Parallel()

		t.Run("valid", func(t *testing.T) {
			t.Parallel()

			valid := &WorkspaceInvitation{
				ID:          ksid.ID(1),
				Email:       "test@example.com",
				WorkspaceID: ksid.ID(100),
				Role:        WSRoleEditor,
				Token:       "token123",
			}
			if err := valid.Validate(); err != nil {
				t.Errorf("Expected valid invitation, got error: %v", err)
			}
		})

		t.Run("zero ID", func(t *testing.T) {
			t.Parallel()

			zeroID := &WorkspaceInvitation{
				ID:          ksid.ID(0),
				Email:       "test@example.com",
				WorkspaceID: ksid.ID(100),
				Role:        WSRoleEditor,
				Token:       "token123",
			}
			if err := zeroID.Validate(); err == nil {
				t.Error("Expected error for zero ID")
			}
		})

		t.Run("empty email", func(t *testing.T) {
			t.Parallel()

			emptyEmail := &WorkspaceInvitation{
				ID:          ksid.ID(1),
				Email:       "",
				WorkspaceID: ksid.ID(100),
				Role:        WSRoleEditor,
				Token:       "token123",
			}
			if err := emptyEmail.Validate(); err != nil {
				t.Fatalf("bearer invitation rejected: %v", err)
			}
		})

		t.Run("zero workspace ID", func(t *testing.T) {
			t.Parallel()

			zeroWS := &WorkspaceInvitation{
				ID:          ksid.ID(1),
				Email:       "test@example.com",
				WorkspaceID: ksid.ID(0),
				Role:        WSRoleEditor,
				Token:       "token123",
			}
			if err := zeroWS.Validate(); err == nil {
				t.Error("Expected error for zero workspace ID")
			}
		})

		t.Run("empty token", func(t *testing.T) {
			t.Parallel()

			emptyToken := &WorkspaceInvitation{
				ID:          ksid.ID(1),
				Email:       "test@example.com",
				WorkspaceID: ksid.ID(100),
				Role:        WSRoleEditor,
				Token:       "",
			}
			if err := emptyToken.Validate(); err == nil {
				t.Error("Expected error for empty token")
			}
		})
	})

	t.Run("Clone", func(t *testing.T) {
		t.Parallel()

		original := &WorkspaceInvitation{
			ID:          ksid.ID(1),
			Email:       "test@example.com",
			WorkspaceID: ksid.ID(100),
			Role:        WSRoleAdmin,
			Token:       "token123",
		}

		clone := original.Clone()

		if clone.ID != original.ID {
			t.Error("Clone ID should match")
		}
		if clone.Email != original.Email {
			t.Error("Clone Email should match")
		}

		clone.Email = "modified@example.com"
		if original.Email == "modified@example.com" {
			t.Error("Clone should be independent of original")
		}
	})

	t.Run("GetID", func(t *testing.T) {
		t.Parallel()

		inv := &WorkspaceInvitation{ID: ksid.ID(42)}
		if inv.GetID() != ksid.ID(42) {
			t.Errorf("GetID() = %v, want %v", inv.GetID(), ksid.ID(42))
		}
	})
}
