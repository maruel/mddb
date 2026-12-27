// Tests the workspace invitation service.

package identity

import (
	"path/filepath"
	"testing"

	"github.com/maruel/ksid"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
)

//nolint:paralleltest,tparallel // Subtests share one fixture and run as ordered steps.
func TestWorkspaceInvitationService(t *testing.T) {
	t.Parallel()

	t.Run("Accept", func(t *testing.T) {
		testInvitationClaims(t, "ws")
	})

	service, err := NewWorkspaceInvitationService(filepath.Join(t.TempDir(), "ws_invitations.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}

	wsID := ksid.ID(100)
	inviterID := ksid.ID(1)
	email := "invitee@example.com"
	role := identityv1.WSRoleEditor
	var inv, inv2 *identityv1.WorkspaceInvitation

	t.Run("Create", func(t *testing.T) {
		t.Run("valid", func(t *testing.T) {
			var createErr error
			inv, createErr = service.Create(email, wsID, role, inviterID)
			if createErr != nil {
				t.Fatalf("Failed to create invitation: %v", createErr)
			}

			if inv.Email != email {
				t.Errorf("Expected email %s, got %s", email, inv.Email)
			}
			if inv.WorkspaceID != wsID {
				t.Errorf("Expected wsID %v, got %v", wsID, inv.WorkspaceID)
			}
			if inv.Role != role {
				t.Errorf("Expected role %s, got %s", role, inv.Role)
			}
			if inv.Token == "" {
				t.Error("Expected token to be generated")
			}
			if inv.ExpiresAt.IsZero() {
				t.Error("Expected ExpiresAt to be set")
			}
		})

		t.Run("empty email", func(t *testing.T) {
			inv, createErr := service.Create("", wsID, role, inviterID)
			if createErr != nil {
				t.Fatal(createErr)
			}
			if inv.Email != "" {
				t.Fatal("bearer invitation gained a recipient")
			}
			if err := service.Delete(inv.ID); err != nil {
				t.Fatal(err)
			}
		})

		t.Run("zero wsID", func(t *testing.T) {
			_, createErr := service.Create(email, ksid.ID(0), role, inviterID)
			if createErr == nil {
				t.Error("Expected error for zero wsID")
			}
		})

		t.Run("second invitation", func(t *testing.T) {
			var createErr error
			inv2, createErr = service.Create("second@example.com", wsID, identityv1.WSRoleViewer, inviterID)
			if createErr != nil {
				t.Fatalf("Failed to create second invitation: %v", createErr)
			}
		})
	})

	t.Run("GetByToken", func(t *testing.T) {
		t.Run("existing", func(t *testing.T) {
			found, getErr := service.GetByToken(inv.Token)
			if getErr != nil {
				t.Fatalf("Failed to find invitation by token: %v", getErr)
			}
			if found.ID != inv.ID {
				t.Errorf("Expected ID %v, got %v", inv.ID, found.ID)
			}
		})

		t.Run("non-existent", func(t *testing.T) {
			_, getErr := service.GetByToken("nonexistent-token")
			if getErr == nil {
				t.Error("Expected error for non-existent token")
			}
		})
	})

	t.Run("IterByWorkspace", func(t *testing.T) {
		t.Run("by workspace", func(t *testing.T) {
			count := 0
			for range service.IterByWorkspace(wsID) {
				count++
			}
			if count != 2 {
				t.Errorf("Expected 2 invitations, got %d", count)
			}
		})

		t.Run("different workspace", func(t *testing.T) {
			count := 0
			for range service.IterByWorkspace(ksid.ID(999)) {
				count++
			}
			if count != 0 {
				t.Errorf("Expected 0 invitations for different workspace, got %d", count)
			}
		})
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

		t.Run("valid", func(t *testing.T) {
			delErr := service.Delete(inv.ID)
			if delErr != nil {
				t.Fatalf("Failed to delete invitation: %v", delErr)
			}

			_, getErr := service.GetByToken(inv.Token)
			if getErr == nil {
				t.Error("Expected invitation to be deleted")
			}

			// Second invitation should still exist
			found2, getErr := service.GetByToken(inv2.Token)
			if getErr != nil {
				t.Fatalf("Second invitation should still exist: %v", getErr)
			}
			if found2.ID != inv2.ID {
				t.Error("Wrong invitation returned")
			}
		})
	})
}
