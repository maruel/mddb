// Manages user memberships within organizations, checking organization member and per-user organization limits.

package identity

import (
	"errors"
	"iter"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/jsonldb"
)

// OrganizationMembershipService handles user-organization relationships.
type OrganizationMembershipService struct {
	table       *jsonldb.Table[*identityv1.OrganizationMembership]
	byUserID    *jsonldb.Index[ksid.ID, *identityv1.OrganizationMembership]
	byOrgID     *jsonldb.Index[ksid.ID, *identityv1.OrganizationMembership]
	byUserOrg   *jsonldb.UniqueIndex[userOrgKey, *identityv1.OrganizationMembership]
	userService *UserService
	orgService  *OrganizationService
}

// NewOrganizationMembershipService creates a new organization membership service.
//
//nolint:dupl // Organization and workspace memberships are parallel types over separate tables.
func NewOrganizationMembershipService(tablePath string, userService *UserService, orgService *OrganizationService, onPersist func()) (*OrganizationMembershipService, error) {
	table, err := jsonldb.NewTable[*identityv1.OrganizationMembership](tablePath, onPersist)
	if err != nil {
		return nil, err
	}
	byUserID := jsonldb.NewIndex(table, func(m *identityv1.OrganizationMembership) ksid.ID { return m.UserID })
	byOrgID := jsonldb.NewIndex(table, func(m *identityv1.OrganizationMembership) ksid.ID { return m.OrganizationID })
	byUserOrg := jsonldb.NewUniqueIndex(table, func(m *identityv1.OrganizationMembership) userOrgKey {
		return userOrgKey{UserID: m.UserID, OrgID: m.OrganizationID}
	})
	return &OrganizationMembershipService{
		table:       table,
		byUserID:    byUserID,
		byOrgID:     byOrgID,
		byUserOrg:   byUserOrg,
		userService: userService,
		orgService:  orgService,
	}, nil
}

// Create adds a user to an organization while the user belongs to fewer than
// their MaxOrganizations organizations and the organization has room for the
// role: fewer than MaxGuestsPerOrg guests for a guest, fewer than
// MaxMembersPerOrg other members otherwise. The checks and the append are not
// atomic: concurrent creates for one user and organization can write
// duplicate rows.
func (s *OrganizationMembershipService) Create(userID, orgID ksid.ID, role identityv1.OrganizationRole) (*identityv1.OrganizationMembership, error) {
	if userID.IsZero() {
		return nil, identityv1.ErrUserIDEmpty
	}
	if orgID.IsZero() {
		return nil, identityv1.ErrOrgIDEmpty
	}
	if !role.IsValid() {
		return nil, identityv1.ErrInvalidOrgRole
	}
	if s.findByUserAndOrg(userID, orgID) != nil {
		return nil, errOrgMembershipExists
	}
	user, err := s.userService.Get(userID)
	if err != nil {
		return nil, err
	}
	if s.CountUserMemberships(userID) >= user.Quotas.MaxOrganizations {
		return nil, &QuotaError{Resource: QuotaResourceOrganizationsPerUser, Limit: user.Quotas.MaxOrganizations}
	}
	if err := s.checkRoom(orgID, role); err != nil {
		return nil, err
	}

	membership := &identityv1.OrganizationMembership{
		ID:             ksid.NewID(),
		UserID:         userID,
		OrganizationID: orgID,
		Role:           role,
		Created:        apidto.Now(),
	}
	if err := s.table.Append(membership); err != nil {
		return nil, err
	}
	return membership, nil
}

// Get retrieves a specific user-org relationship.
func (s *OrganizationMembershipService) Get(userID, orgID ksid.ID) (*identityv1.OrganizationMembership, error) {
	m := s.findByUserAndOrg(userID, orgID)
	if m == nil {
		return nil, errOrgMembershipNotFound
	}
	return m, nil
}

// GetByID retrieves a membership by its ID.
func (s *OrganizationMembershipService) GetByID(id ksid.ID) (*identityv1.OrganizationMembership, error) {
	m := s.table.Get(id)
	if m == nil {
		return nil, errOrgMembershipNotFound
	}
	return m, nil
}

// IterByUser iterates over all org memberships for a user. O(1) via index.
func (s *OrganizationMembershipService) IterByUser(userID ksid.ID) iter.Seq[*identityv1.OrganizationMembership] {
	return s.byUserID.Iter(userID)
}

// IterByOrg iterates over all memberships in an organization. O(1) via index.
func (s *OrganizationMembershipService) IterByOrg(orgID ksid.ID) iter.Seq[*identityv1.OrganizationMembership] {
	return s.byOrgID.Iter(orgID)
}

// CountUserMemberships returns the number of organizations a user belongs to.
func (s *OrganizationMembershipService) CountUserMemberships(userID ksid.ID) int {
	count := 0
	for range s.byUserID.Iter(userID) {
		count++
	}
	return count
}

// CountOrgMembers returns the number of guests and of other members in an
// organization.
func (s *OrganizationMembershipService) CountOrgMembers(orgID ksid.ID) (members, guests int) {
	for m := range s.byOrgID.Iter(orgID) {
		if m.Role == identityv1.OrgRoleGuest {
			guests++
		} else {
			members++
		}
	}
	return members, guests
}

// SetRole changes a membership's role. Turning a guest into a member, or a
// member into a guest, needs room under the new kind's limit, as Create does.
func (s *OrganizationMembershipService) SetRole(id ksid.ID, role identityv1.OrganizationRole) (*identityv1.OrganizationMembership, error) {
	m, err := s.GetByID(id)
	if err != nil {
		return nil, err
	}
	if (m.Role == identityv1.OrgRoleGuest) != (role == identityv1.OrgRoleGuest) {
		if err := s.checkRoom(m.OrganizationID, role); err != nil {
			return nil, err
		}
	}
	return s.table.Modify(id, func(m *identityv1.OrganizationMembership) error {
		if m.Role != role {
			m.Role = role
			m.RoleVersion++
		}
		return nil
	})
}

// Delete removes a membership.
func (s *OrganizationMembershipService) Delete(id ksid.ID) error {
	if id.IsZero() {
		return errOrgMembershipNotFound
	}
	if s.table.Get(id) == nil {
		return errOrgMembershipNotFound
	}
	if _, err := s.table.Delete(id); err != nil {
		return err
	}
	return nil
}

// CountOwners returns the number of owners of an organization, which must
// keep one.
func (s *OrganizationMembershipService) CountOwners(orgID ksid.ID) int {
	count := 0
	for m := range s.byOrgID.Iter(orgID) {
		if m.Role == identityv1.OrgRoleOwner {
			count++
		}
	}
	return count
}

// findByUserAndOrg finds a membership by user and organization IDs. O(1) via index.
func (s *OrganizationMembershipService) findByUserAndOrg(userID, orgID ksid.ID) *identityv1.OrganizationMembership {
	return s.byUserOrg.Get(userOrgKey{UserID: userID, OrgID: orgID})
}

// checkRoom refuses a membership with the role once the organization reaches
// the limit of the role's kind: guests or other members.
func (s *OrganizationMembershipService) checkRoom(orgID ksid.ID, role identityv1.OrganizationRole) error {
	org, err := s.orgService.Get(orgID)
	if err != nil {
		return err
	}
	members, guests := s.CountOrgMembers(orgID)
	if role == identityv1.OrgRoleGuest {
		if guests >= org.Quotas.MaxGuestsPerOrg {
			return &QuotaError{Resource: QuotaResourceGuestsPerOrg, Limit: org.Quotas.MaxGuestsPerOrg}
		}
	} else if members >= org.Quotas.MaxMembersPerOrg {
		return &QuotaError{Resource: QuotaResourceMembersPerOrg, Limit: org.Quotas.MaxMembersPerOrg}
	}
	return nil
}

//

var (
	errOrgMembershipExists   = errors.New("organization membership already exists")
	errOrgMembershipNotFound = errors.New("organization membership not found")
)
