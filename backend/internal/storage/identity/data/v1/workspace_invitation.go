// Persisted workspace invitation rows.

package v1

import (
	"time"

	"github.com/maruel/apisdkgen/apitime"
	"github.com/maruel/ksid"
)

// WorkspaceInvitation represents an invitation for a user to join a workspace.
type WorkspaceInvitation struct {
	ID          ksid.ID       `json:"id" jsonschema:"description=Unique invitation identifier"`
	WorkspaceID ksid.ID       `json:"workspace_id" jsonschema:"description=Workspace the user is invited to"`
	Email       string        `json:"email" jsonschema:"description=Optional verified recipient address; empty permits any authenticated claimant"`
	Role        WorkspaceRole `json:"role" jsonschema:"description=Role assigned upon acceptance"`
	Token       string        `json:"token" jsonschema:"description=Secret token for invitation verification"`
	InvitedBy   ksid.ID       `json:"invited_by" jsonschema:"description=User ID who created the invitation"`
	ExpiresAt   apitime.Time  `json:"expires_at" jsonschema:"description=Invitation expiration timestamp"`
	Created     apitime.Time  `json:"created" jsonschema:"description=Invitation creation timestamp"`
	ClaimedBy   ksid.ID       `json:"claimed_by,omitzero" jsonschema:"description=Account durably bound before membership creation"`
	AcceptedAt  apitime.Time  `json:"accepted_at,omitzero" jsonschema:"description=Completed acceptance time"`
}

// Clone returns a copy of the WorkspaceInvitation.
func (i *WorkspaceInvitation) Clone() *WorkspaceInvitation {
	c := *i
	return &c
}

// GetID returns the WorkspaceInvitation's ID.
func (i *WorkspaceInvitation) GetID() ksid.ID {
	return i.ID
}

// Validate checks that the WorkspaceInvitation is valid.
func (i *WorkspaceInvitation) Validate() error {
	if i.ID.IsZero() {
		return ErrIDRequired
	}
	if i.WorkspaceID.IsZero() {
		return ErrWSIDEmpty
	}
	if !i.Role.IsValid() {
		return ErrInvalidWSRole
	}
	if i.Token == "" {
		return ErrTokenRequired
	}
	return nil
}

// IsExpired returns true if the invitation has expired.
func (i *WorkspaceInvitation) IsExpired() bool {
	return time.Now().After(i.ExpiresAt.AsTime())
}
