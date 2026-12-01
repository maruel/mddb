// Persisted organization membership rows and organization roles.

package v1

import (
	"github.com/maruel/apisdkgen/apitime"
	"github.com/maruel/ksid"
)

// OrganizationRole defines the role of a user within an organization.
type OrganizationRole string

// IsValid returns true if the role is a valid organization role.
func (r OrganizationRole) IsValid() bool {
	switch r {
	case OrgRoleOwner, OrgRoleAdmin, OrgRoleMember, OrgRoleGuest:
		return true
	}
	return false
}

const (
	// OrgRoleOwner has full control including billing.
	OrgRoleOwner OrganizationRole = "org:owner"
	// OrgRoleAdmin can manage workspaces and members.
	OrgRoleAdmin OrganizationRole = "org:admin"
	// OrgRoleMember can only access granted workspaces.
	OrgRoleMember OrganizationRole = "org:member"
	// OrgRoleGuest joined through a workspace invitation from outside the
	// organization. It accesses only granted workspaces, at most as an editor,
	// and counts against MaxGuestsPerOrg instead of MaxMembersPerOrg.
	OrgRoleGuest OrganizationRole = "org:guest"
)

// OrganizationMembership represents a user's relationship with an organization.
type OrganizationMembership struct {
	ID             ksid.ID          `json:"id" jsonschema:"description=Unique membership identifier"`
	UserID         ksid.ID          `json:"user_id" jsonschema:"description=User ID this membership belongs to"`
	OrganizationID ksid.ID          `json:"organization_id" jsonschema:"description=Organization ID the user is a member of"`
	Role           OrganizationRole `json:"role" jsonschema:"description=User role within the organization (owner/admin/member/guest)"`
	Created        apitime.Time     `json:"created" jsonschema:"description=Membership creation timestamp"`
	// RoleSince is when Role last changed. It is zero until the first change,
	// and rows written before the field existed never hold it: for both, Role
	// dates from Created.
	RoleSince apitime.Time `json:"role_since,omitzero"`
}

// Clone returns a copy of the OrganizationMembership.
func (m *OrganizationMembership) Clone() *OrganizationMembership {
	c := *m
	return &c
}

// GetID returns the OrganizationMembership's ID.
func (m *OrganizationMembership) GetID() ksid.ID {
	return m.ID
}

// Validate checks that the OrganizationMembership is valid.
func (m *OrganizationMembership) Validate() error {
	if m.ID.IsZero() {
		return ErrIDRequired
	}
	if m.UserID.IsZero() {
		return ErrUserIDEmpty
	}
	if m.OrganizationID.IsZero() {
		return ErrOrgIDEmpty
	}
	if !m.Role.IsValid() {
		return ErrInvalidOrgRole
	}
	return nil
}
