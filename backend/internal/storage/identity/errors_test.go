// Shares count-limit fixtures: reopenable identity tables and quota error matching.

package identity

import (
	"errors"
	"path/filepath"
	"testing"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"golang.org/x/crypto/bcrypt"
)

// identityTables are the counted tables of one data directory.
type identityTables struct {
	users      *UserService
	orgs       *OrganizationService
	workspaces *WorkspaceService
	orgMembers *OrganizationMembershipService
	wsMembers  *WorkspaceMembershipService
}

// openIdentityTables loads the counted tables in dir, as a server start does.
func openIdentityTables(t *testing.T, dir string) *identityTables {
	users, err := NewUserService(filepath.Join(dir, "users.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	users.SetBcryptCostForTesting(bcrypt.MinCost)
	orgs, err := NewOrganizationService(filepath.Join(dir, "organizations.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	workspaces, err := NewWorkspaceService(filepath.Join(dir, "workspaces.jsonl"), orgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	orgMembers, err := NewOrganizationMembershipService(filepath.Join(dir, "org_memberships.jsonl"), users, orgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	wsMembers, err := NewWorkspaceMembershipService(filepath.Join(dir, "ws_memberships.jsonl"), workspaces, orgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &identityTables{users: users, orgs: orgs, workspaces: workspaces, orgMembers: orgMembers, wsMembers: wsMembers}
}

// user creates a user without a server limit.
func (it *identityTables) user(t *testing.T, email string) *identityv1.User {
	u, err := it.users.Create(email, "password", email, 0)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// org creates an organization without a server limit, then applies edit to
// its quotas.
func (it *identityTables) org(t *testing.T, edit func(*identityv1.OrganizationQuotas)) *identityv1.Organization {
	org, err := it.orgs.Create(t.Context(), "Org", "owner@example.com", 0)
	if err != nil {
		t.Fatal(err)
	}
	if org, err = it.orgs.Modify(org.ID, func(o *identityv1.Organization) error { edit(&o.Quotas); return nil }); err != nil {
		t.Fatal(err)
	}
	return org
}

// isQuota reports whether err is the count rejection want.
func isQuota(err error, want QuotaError) bool {
	got, ok := errors.AsType[*QuotaError](err)
	return ok && *got == want
}
