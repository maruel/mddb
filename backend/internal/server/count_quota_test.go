// Tests count-limit refusals over HTTP: server and organization limits, released slots, invitation claims, imports, and admin grants.

package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/handlers"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

// countEnv is a test server whose global admin can change server limits.
type countEnv struct {
	*testEnv

	admin string
}

// setupCountEnv starts a server with unlimited request rates, so that only
// count limits refuse requests.
func setupCountEnv(t *testing.T) *countEnv {
	e := &countEnv{testEnv: setupTestEnv(t)}
	e.admin = e.token(t, e.user(t, "admin@example.com"))
	e.setServerQuotas(t, func(*dto.QuotasConfigUpdate) {})
	return e
}

// user creates an account directly; the first one is the global admin.
func (e *countEnv) user(t *testing.T, email string) *identityv1.User {
	u, err := e.userService.Create(email, "password123", email, 0)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// token issues a session for u.
func (e *countEnv) token(t *testing.T, u *identityv1.User) string {
	token, _, err := (&handlers.Config{ServerSettings: e.config.ServerSettings}).IssueToken(e.services.Session, u, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// setServerQuotas applies edit to the published server limits and disables
// request rate limits.
func (e *countEnv) setServerQuotas(t *testing.T, edit func(*dto.QuotasConfigUpdate)) {
	var current dto.ServerConfigResponse
	if status := e.doJSON(t, http.MethodGet, "/api/v1/server/config", nil, &current, e.admin); status != http.StatusOK {
		t.Fatalf("read settings: %d", status)
	}
	data, err := json.Marshal(current.Quotas)
	if err != nil {
		t.Fatal(err)
	}
	var quotas dto.QuotasConfigUpdate
	if err := json.Unmarshal(data, &quotas); err != nil {
		t.Fatal(err)
	}
	edit(&quotas)
	if status := e.doJSON(t, http.MethodPost, "/api/v1/server/config", dto.UpdateServerConfigRequest{Quotas: &quotas, RateLimits: &dto.RateLimitsConfigUpdate{}}, nil, e.admin); status != http.StatusOK {
		t.Fatalf("update settings: %d", status)
	}
}

// org creates an organization owned by owner, then applies edit to its quotas.
func (e *countEnv) org(t *testing.T, owner *identityv1.User, edit func(*identityv1.OrganizationQuotas)) *identityv1.Organization {
	org, err := e.orgService.Create(t.Context(), "Org", owner.Email, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.orgMemService.Create(owner.ID, org.ID, identityv1.OrgRoleOwner); err != nil {
		t.Fatal(err)
	}
	if org, err = e.orgService.Modify(org.ID, func(o *identityv1.Organization) error { edit(&o.Quotas); return nil }); err != nil {
		t.Fatal(err)
	}
	return org
}

// refusedCount fails unless a response is the 429 QUOTA_EXCEEDED that names
// resource and limit.
func refusedCount(t *testing.T, what string, status int, failure *dto.ErrorResponse, resource identity.QuotaResource, limit int) {
	if status != http.StatusTooManyRequests || failure.Error.Code != dto.ErrorCodeQuotaExceeded || failure.Details["resource"] != string(resource) || failure.Details["limit"] != float64(limit) {
		t.Fatalf("%s: %d %+v, want the %s quota of %d", what, status, failure, resource, limit)
	}
}

// inviteToken returns the secret of a copied invitation link.
func inviteToken(t *testing.T, link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Query().Get("token") == "" {
		t.Fatalf("invalid invitation link %q: %v", link, err)
	}
	return u.Query().Get("token")
}

func TestCountQuotas(t *testing.T) {
	t.Parallel()
	t.Run("registration over the user limit", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		limit := e.userService.Count()
		e.setServerQuotas(t, func(q *dto.QuotasConfigUpdate) { q.MaxUsers = limit })
		var failure dto.ErrorResponse
		status := e.doJSON(t, http.MethodPost, "/api/v1/auth/register", dto.RegisterRequest{Email: "new@example.com", Password: "password123", Name: "New"}, &failure, "")
		refusedCount(t, "registration", status, &failure, identity.QuotaResourceUsers, limit)
	})
	t.Run("organization creation over the server limit", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		e.org(t, e.user(t, "owner@example.com"), func(*identityv1.OrganizationQuotas) {})
		limit := e.orgService.Count()
		e.setServerQuotas(t, func(q *dto.QuotasConfigUpdate) { q.MaxOrganizations = limit })
		var failure dto.ErrorResponse
		status := e.doJSON(t, http.MethodPost, "/api/v1/organizations", dto.CreateOrganizationRequest{Name: "New"}, &failure, e.token(t, e.user(t, "new@example.com")))
		refusedCount(t, "organization", status, &failure, identity.QuotaResourceOrganizations, limit)
	})
	t.Run("a creator at their organization limit keeps no organization", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		shared := e.org(t, e.user(t, "owner@example.com"), func(*identityv1.OrganizationQuotas) {})
		u := e.user(t, "member@example.com")
		if _, err := e.userService.Modify(u.ID, func(u *identityv1.User) error { u.Quotas.MaxOrganizations = 1; return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := e.orgMemService.Create(u.ID, shared.ID, identityv1.OrgRoleMember); err != nil {
			t.Fatal(err)
		}
		before := e.orgService.Count()
		var failure dto.ErrorResponse
		status := e.doJSON(t, http.MethodPost, "/api/v1/organizations", dto.CreateOrganizationRequest{Name: "New"}, &failure, e.token(t, u))
		refusedCount(t, "organization", status, &failure, identity.QuotaResourceOrganizationsPerUser, 1)
		if e.orgService.Count() != before {
			t.Fatal("refused creation kept its organization")
		}
	})
	t.Run("workspace creation over the organization limit", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner := e.user(t, "owner@example.com")
		org := e.org(t, owner, func(q *identityv1.OrganizationQuotas) { q.MaxWorkspacesPerOrg = 1 })
		if _, err := e.wsService.Create(t.Context(), org.ID, "First", 0); err != nil {
			t.Fatal(err)
		}
		var failure dto.ErrorResponse
		status := e.doJSON(t, http.MethodPost, "/api/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "New"}, &failure, e.token(t, owner))
		refusedCount(t, "workspace", status, &failure, identity.QuotaResourceWorkspacesPerOrg, 1)
	})
	t.Run("workspace creation over the server limit", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner := e.user(t, "owner@example.com")
		org := e.org(t, owner, func(*identityv1.OrganizationQuotas) {})
		if _, err := e.wsService.Create(t.Context(), org.ID, "First", 0); err != nil {
			t.Fatal(err)
		}
		limit := e.wsService.Count()
		e.setServerQuotas(t, func(q *dto.QuotasConfigUpdate) { q.MaxWorkspaces = limit })
		var failure dto.ErrorResponse
		status := e.doJSON(t, http.MethodPost, "/api/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "New"}, &failure, e.token(t, owner))
		refusedCount(t, "workspace", status, &failure, identity.QuotaResourceWorkspaces, limit)
	})
	t.Run("hosted import refuses a full organization before contacting Notion", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner := e.user(t, "owner@example.com")
		org := e.org(t, owner, func(q *identityv1.OrganizationQuotas) { q.MaxWorkspacesPerOrg = 1 })
		if _, err := e.wsService.Create(t.Context(), org.ID, "Existing", 0); err != nil {
			t.Fatal(err)
		}
		var failure dto.ErrorResponse
		// The token is invalid; contacting Notion would report it instead.
		if status := e.doJSON(t, http.MethodPost, "/api/v1/organizations/"+org.ID.String()+"/notion/import", dto.NotionImportRequest{NotionToken: "invalid"}, &failure, e.token(t, owner)); status != http.StatusTooManyRequests ||
			failure.Details["resource"] != string(identity.QuotaResourceWorkspacesPerOrg) {
			t.Fatalf("import into a full organization: %d %+v", status, failure)
		}
		if e.wsService.CountByOrg(org.ID) != 1 {
			t.Fatal("refused import created a workspace")
		}
	})
	t.Run("an administrator grant does not bypass the member limit", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		admin, err := e.userService.GetByEmail("admin@example.com")
		if err != nil || !admin.IsGlobalAdmin {
			t.Fatalf("global admin: %v", err)
		}
		org := e.org(t, admin, func(q *identityv1.OrganizationQuotas) { q.MaxMembersPerOrg = 1 })
		member := e.user(t, "member@example.com")
		var failure dto.ErrorResponse
		if status := e.doJSON(t, http.MethodPost, "/api/v1/organizations/"+org.ID.String()+"/users/role", dto.UpdateOrgMemberRoleRequest{UserID: member.ID, Role: dto.OrgRoleMember}, &failure, e.admin); status != http.StatusTooManyRequests ||
			failure.Details["resource"] != string(identity.QuotaResourceMembersPerOrg) || failure.Details["limit"] != float64(1) {
			t.Fatalf("administrator grant over the member limit: %d %+v", status, failure)
		}
	})
	t.Run("an invitation claim waits for a released seat", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner, member, recipient, other := e.user(t, "owner@example.com"), e.user(t, "member@example.com"), e.user(t, "recipient@example.com"), e.user(t, "other@example.com")
		ownerToken := e.token(t, owner)
		org := e.org(t, owner, func(q *identityv1.OrganizationQuotas) { q.MaxMembersPerOrg = 2 })
		if _, err := e.orgMemService.Create(member.ID, org.ID, identityv1.OrgRoleMember); err != nil {
			t.Fatal(err)
		}
		var inv dto.OrgInvitationResponse
		if status := e.doJSON(t, http.MethodPost, "/api/v1/organizations/"+org.ID.String()+"/invitations", dto.CreateOrgInvitationRequest{Role: dto.OrgRoleMember}, &inv, ownerToken); status != http.StatusOK {
			t.Fatalf("create invitation: %d", status)
		}
		accept := dto.AcceptInvitationRequest{Token: inviteToken(t, inv.InviteURL)}
		recipientToken := e.token(t, recipient)
		var failure dto.ErrorResponse
		if status := e.doJSON(t, http.MethodPost, "/api/v1/auth/invitations/org/accept", accept, &failure, recipientToken); status != http.StatusTooManyRequests ||
			failure.Details["resource"] != string(identity.QuotaResourceMembersPerOrg) {
			t.Fatalf("claim of a full organization: %d %+v", status, failure)
		}
		// The persisted claim keeps the link for the claimant.
		if status := e.doJSON(t, http.MethodPost, "/api/v1/auth/invitations/org/accept", accept, nil, e.token(t, other)); status != http.StatusConflict {
			t.Fatalf("another account reused the claim: %d", status)
		}
		if status := e.doJSON(t, http.MethodPost, "/api/v1/organizations/"+org.ID.String()+"/users/remove", dto.RemoveOrgMemberRequest{UserID: member.ID}, nil, ownerToken); status != http.StatusOK {
			t.Fatalf("remove member: %d", status)
		}
		if status := e.doJSON(t, http.MethodPost, "/api/v1/auth/invitations/org/accept", accept, nil, recipientToken); status != http.StatusOK {
			t.Fatalf("claim after a released seat: %d", status)
		}
	})
	t.Run("an invitation claim over the workspace seat limit keeps its organization grant", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner := e.user(t, "owner@example.com")
		ownerToken := e.token(t, owner)
		org := e.org(t, owner, func(q *identityv1.OrganizationQuotas) { q.MaxMembersPerWorkspace = 1 })
		ws, err := e.wsService.Create(t.Context(), org.ID, "Shared", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.wsMemService.Create(owner.ID, ws.ID, identityv1.WSRoleAdmin); err != nil {
			t.Fatal(err)
		}
		var inv dto.WSInvitationResponse
		if status := e.doJSON(t, http.MethodPost, "/api/v1/workspaces/"+ws.ID.String()+"/invitations", dto.CreateWSInvitationRequest{Role: dto.WSRoleViewer}, &inv, ownerToken); status != http.StatusOK {
			t.Fatalf("create invitation: %d", status)
		}
		var failure dto.ErrorResponse
		status := e.doJSON(t, http.MethodPost, "/api/v1/auth/invitations/ws/accept", dto.AcceptInvitationRequest{Token: inviteToken(t, inv.InviteURL)}, &failure, e.token(t, e.user(t, "recipient@example.com")))
		refusedCount(t, "claim", status, &failure, identity.QuotaResourceMembersPerWorkspace, 1)
		if failure.Details["organization_membership_present"] != true || failure.Details["workspace_membership_present"] != false {
			t.Fatalf("claim hid its partial grant: %+v", failure)
		}
	})
}
