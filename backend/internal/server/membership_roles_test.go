// Tests that role changes apply only to existing members, keep an organization owner, and bound guests.

package server

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/maruel/ksid"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

func TestMembershipRoles(t *testing.T) {
	t.Parallel()
	t.Run("a role change does not add a member", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner, outsider := e.user(t, "owner@example.com"), e.user(t, "outsider@example.com")
		ownerToken := e.token(t, owner)
		org := e.org(t, owner, func(*identityv1.OrganizationQuotas) {})
		var ws dto.WorkspaceResponse
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "W"}, &ws, ownerToken); status != http.StatusOK {
			t.Fatalf("create workspace: %d", status)
		}
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/users/role", dto.UpdateOrgMemberRoleRequest{UserID: outsider.ID, Role: dto.OrgRoleMember}, nil, ownerToken); status != http.StatusNotFound {
			t.Fatalf("organization role for an outsider: %d", status)
		}
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.ID.String()+"/users/role", dto.UpdateWSMemberRoleRequest{UserID: outsider.ID, Role: dto.WSRoleEditor}, nil, ownerToken); status != http.StatusNotFound {
			t.Fatalf("workspace role for an outsider: %d", status)
		}
		if _, err := e.orgMemService.Get(outsider.ID, org.ID); err == nil {
			t.Fatal("organization role change added a member")
		}
		if _, err := e.wsMemService.Get(outsider.ID, ws.ID); err == nil {
			t.Fatal("workspace role change added a member")
		}
	})
	t.Run("the last owner keeps the role", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner, other := e.user(t, "owner@example.com"), e.user(t, "other@example.com")
		ownerToken := e.token(t, owner)
		org := e.org(t, owner, func(*identityv1.OrganizationQuotas) {})
		if _, err := e.orgMemService.Create(other.ID, org.ID, identityv1.OrgRoleAdmin); err != nil {
			t.Fatal(err)
		}
		demote := dto.UpdateOrgMemberRoleRequest{UserID: owner.ID, Role: dto.OrgRoleAdmin}
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/users/role", demote, nil, ownerToken); status != http.StatusForbidden {
			t.Fatalf("demotion of the last owner: %d", status)
		}
		promote := dto.UpdateOrgMemberRoleRequest{UserID: other.ID, Role: dto.OrgRoleOwner}
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/users/role", promote, nil, ownerToken); status != http.StatusOK {
			t.Fatalf("promotion to owner: %d", status)
		}
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/users/role", demote, nil, ownerToken); status != http.StatusOK {
			t.Fatalf("demotion of one of two owners: %d", status)
		}
	})
	t.Run("only an owner grants or changes the owner role", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner, admin := e.user(t, "owner@example.com"), e.user(t, "orgadmin@example.com")
		org := e.org(t, owner, func(*identityv1.OrganizationQuotas) {})
		if _, err := e.orgMemService.Create(admin.ID, org.ID, identityv1.OrgRoleAdmin); err != nil {
			t.Fatal(err)
		}
		adminToken := e.token(t, admin)
		base := "/api/mddb/v1/organizations/" + org.ID.String()
		for _, c := range []struct {
			name, path string
			body       any
		}{
			{"raise itself", "/users/role", dto.UpdateOrgMemberRoleRequest{UserID: admin.ID, Role: dto.OrgRoleOwner}},
			{"demote the owner", "/users/role", dto.UpdateOrgMemberRoleRequest{UserID: owner.ID, Role: dto.OrgRoleMember}},
			{"remove the owner", "/users/remove", dto.RemoveOrgMemberRequest{UserID: owner.ID}},
			{"invite an owner", "/invitations", dto.CreateOrgInvitationRequest{Role: dto.OrgRoleOwner}},
		} {
			if status := e.doJSON(t, http.MethodPost, base+c.path, c.body, nil, adminToken); status != http.StatusForbidden {
				t.Errorf("an administrator could %s: %d", c.name, status)
			}
		}
		if m, err := e.orgMemService.Get(owner.ID, org.ID); err != nil || m.Role != identityv1.OrgRoleOwner {
			t.Fatalf("owner membership changed: %+v %v", m, err)
		}
		if status := e.doJSON(t, http.MethodPost, base+"/invitations", dto.CreateOrgInvitationRequest{Role: dto.OrgRoleOwner}, nil, e.token(t, owner)); status != http.StatusOK {
			t.Fatalf("owner invitation by an owner: %d", status)
		}
	})
	t.Run("a workspace invitation makes an outsider a guest", func(t *testing.T) {
		t.Parallel()
		g := newGuestFixture(t)
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", g.e.wsInvite(t, g.ws, dto.WSRoleAdmin, g.ownerToken), nil, g.outsiderToken); status != http.StatusForbidden {
			t.Fatalf("outsider accepted an administrator invitation: %d", status)
		}
		if _, err := g.e.orgMemService.Get(g.outsider.ID, g.org.ID); err == nil {
			t.Fatal("refused invitation added a membership")
		}
		g.e.joinWorkspace(t, g.ws, dto.WSRoleEditor, g.ownerToken, g.outsiderToken)
		if m, err := g.e.orgMemService.Get(g.outsider.ID, g.org.ID); err != nil || m.Role != identityv1.OrgRoleGuest {
			t.Fatalf("outsider membership: %+v %v", m, err)
		}
		// A guest sees its workspace, not the organization.
		if status := g.e.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+g.ws.String()+"/members", nil, nil, g.outsiderToken); status != http.StatusOK {
			t.Fatalf("guest reads its workspace: %d", status)
		}
		if status := g.e.doJSON(t, http.MethodGet, "/api/mddb/v1/organizations/"+g.org.ID.String(), nil, nil, g.outsiderToken); status != http.StatusForbidden {
			t.Fatalf("guest reads the organization: %d", status)
		}
		var org dto.OrganizationResponse
		if status := g.e.doJSON(t, http.MethodGet, "/api/mddb/v1/organizations/"+g.org.ID.String(), nil, &org, g.ownerToken); status != http.StatusOK || org.MemberCount != 1 || org.GuestCount != 1 {
			t.Fatalf("organization counts: %d %d members %d guests", status, org.MemberCount, org.GuestCount)
		}
		var users dto.ListUsersResponse
		if status := g.e.doJSON(t, http.MethodGet, "/api/mddb/v1/organizations/"+g.org.ID.String()+"/users", nil, &users, g.ownerToken); status != http.StatusOK || len(users.Users) != 2 {
			t.Fatalf("list organization members: %d %d", status, len(users.Users))
		}
		for _, u := range users.Users {
			if want := map[bool]dto.OrganizationRole{true: dto.OrgRoleGuest, false: dto.OrgRoleOwner}[u.ID == g.outsider.ID]; u.OrgRole != want {
				t.Errorf("%s organization role = %q, want %q", u.Email, u.OrgRole, want)
			}
		}
		var members dto.ListWorkspaceMembersResponse
		if status := g.e.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+g.ws.String()+"/members", nil, &members, g.ownerToken); status != http.StatusOK {
			t.Fatalf("list members: %d", status)
		}
		for _, m := range members.Members {
			if m.Guest != (m.ID == g.outsider.ID) {
				t.Errorf("member %s guest = %t", m.Email, m.Guest)
			}
		}
		// An existing guest gains no administrator role by invitation or role change.
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", g.e.wsInvite(t, g.ws2, dto.WSRoleAdmin, g.ownerToken), nil, g.outsiderToken); status != http.StatusForbidden {
			t.Fatalf("guest accepted an administrator invitation: %d", status)
		}
		promote := dto.UpdateWSMemberRoleRequest{UserID: g.outsider.ID, Role: dto.WSRoleAdmin}
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+g.ws.String()+"/users/role", promote, nil, g.ownerToken); status != http.StatusForbidden {
			t.Fatalf("guest made workspace administrator: %d", status)
		}
		// Once a member, the same person can administer the workspace and
		// cannot return to guest while it does.
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+g.org.ID.String()+"/users/role", dto.UpdateOrgMemberRoleRequest{UserID: g.outsider.ID, Role: dto.OrgRoleMember}, nil, g.ownerToken); status != http.StatusOK {
			t.Fatalf("guest promoted to member: %d", status)
		}
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+g.ws.String()+"/users/role", promote, nil, g.ownerToken); status != http.StatusOK {
			t.Fatalf("member made workspace administrator: %d", status)
		}
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+g.org.ID.String()+"/users/role", dto.UpdateOrgMemberRoleRequest{UserID: g.outsider.ID, Role: dto.OrgRoleGuest}, nil, g.ownerToken); status != http.StatusForbidden {
			t.Fatalf("workspace administrator made guest: %d", status)
		}
	})
	t.Run("guest seats bound outsiders", func(t *testing.T) {
		t.Parallel()
		g := newGuestFixture(t)
		if _, err := g.e.orgService.Modify(g.org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxGuestsPerOrg = 0; return nil }); err != nil {
			t.Fatal(err)
		}
		var failure dto.ErrorResponse
		status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", g.e.wsInvite(t, g.ws, dto.WSRoleViewer, g.ownerToken), &failure, g.outsiderToken)
		refusedCount(t, "guest in an organization without guest seats", status, &failure, identity.QuotaResourceGuestsPerOrg, 0)
	})
	t.Run("an organization can reserve guest invitations to its administrators", func(t *testing.T) {
		t.Parallel()
		g := newGuestFixture(t)
		insider := g.e.user(t, "insider@example.com")
		insiderToken := g.e.token(t, insider)
		if _, err := g.e.orgMemService.Create(insider.ID, g.org.ID, identityv1.OrgRoleMember); err != nil {
			t.Fatal(err)
		}
		g.e.joinWorkspace(t, g.ws, dto.WSRoleAdmin, g.ownerToken, insiderToken)
		var org dto.OrganizationResponse
		if status := g.e.doJSON(t, http.MethodGet, "/api/mddb/v1/organizations/"+g.org.ID.String(), nil, &org, g.ownerToken); status != http.StatusOK {
			t.Fatalf("get organization: %d", status)
		}
		org.Settings.GuestInvitesByOrgAdminsOnly = true
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+g.org.ID.String()+"/settings", dto.UpdateOrgPreferencesRequest{Settings: &org.Settings}, nil, g.ownerToken); status != http.StatusOK {
			t.Fatalf("restrict guest invitations: %d", status)
		}
		fromInsider := g.e.wsInvite(t, g.ws, dto.WSRoleEditor, insiderToken)
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", fromInsider, nil, g.outsiderToken); status != http.StatusForbidden {
			t.Fatalf("workspace administrator brought in a guest: %d", status)
		}
		// An existing guest is still an outsider: the workspace administrator
		// cannot add it to another workspace either.
		guest := g.e.user(t, "guest@example.com")
		guestToken := g.e.token(t, guest)
		g.e.joinWorkspace(t, g.ws2, dto.WSRoleViewer, g.ownerToken, guestToken)
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", g.e.wsInvite(t, g.ws, dto.WSRoleEditor, insiderToken), nil, guestToken); status != http.StatusForbidden {
			t.Fatalf("workspace administrator added a guest to another workspace: %d", status)
		}
		// The policy limits guests only: a member still joins through the
		// workspace administrator's invitation.
		member := g.e.user(t, "member@example.com")
		if _, err := g.e.orgMemService.Create(member.ID, g.org.ID, identityv1.OrgRoleMember); err != nil {
			t.Fatal(err)
		}
		g.e.joinWorkspace(t, g.ws, dto.WSRoleEditor, insiderToken, g.e.token(t, member))
		other := g.e.user(t, "other@example.com")
		g.e.joinWorkspace(t, g.ws, dto.WSRoleEditor, g.ownerToken, g.e.token(t, other))
	})
	t.Run("an organization invitation makes a guest a member", func(t *testing.T) {
		t.Parallel()
		g := newGuestFixture(t)
		g.e.joinWorkspace(t, g.ws, dto.WSRoleViewer, g.ownerToken, g.outsiderToken)
		var inv dto.OrgInvitationResponse
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+g.org.ID.String()+"/invitations", dto.CreateOrgInvitationRequest{Role: dto.OrgRoleMember}, &inv, g.ownerToken); status != http.StatusOK {
			t.Fatalf("create invitation: %d", status)
		}
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/org/accept", dto.AcceptInvitationRequest{Token: inviteToken(t, inv.InviteURL)}, nil, g.outsiderToken); status != http.StatusOK {
			t.Fatalf("accept: %d", status)
		}
		if m, err := g.e.orgMemService.Get(g.outsider.ID, g.org.ID); err != nil || m.Role != identityv1.OrgRoleMember {
			t.Fatalf("membership after the organization invitation: %+v %v", m, err)
		}
	})
	t.Run("organization administrators learn that a guest joined a workspace", func(t *testing.T) {
		t.Parallel()
		g := newGuestFixture(t)
		notifications, err := identity.NewNotificationService(filepath.Join(t.TempDir(), "notifications.jsonl"), nil)
		if err != nil {
			t.Fatal(err)
		}
		g.e.services.Notification = notifications
		admin, member := g.e.user(t, "orgadmin@example.com"), g.e.user(t, "member@example.com")
		if _, err := g.e.orgMemService.Create(admin.ID, g.org.ID, identityv1.OrgRoleAdmin); err != nil {
			t.Fatal(err)
		}
		if _, err := g.e.orgMemService.Create(member.ID, g.org.ID, identityv1.OrgRoleMember); err != nil {
			t.Fatal(err)
		}
		// joined returns the titles of the join notifications a user received.
		joined := func(u ksid.ID) []string {
			var titles []string
			for _, n := range notifications.ListByUser(u, 0, 0, false) {
				if n.Type == identityv1.NotifMemberJoined {
					titles = append(titles, n.Title)
				}
			}
			return titles
		}
		// A member joining reaches only the workspace's administrators.
		g.e.joinWorkspace(t, g.ws, dto.WSRoleEditor, g.ownerToken, g.e.token(t, member))
		if got := joined(admin.ID); len(got) != 0 {
			t.Fatalf("organization administrator notified of a member: %q", got)
		}
		// A guest refused on the workspace limit keeps its guest membership;
		// the retry that completes the grant reports the join.
		if _, err := g.e.orgService.Modify(g.org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxMembersPerWorkspace = 2; return nil }); err != nil {
			t.Fatal(err)
		}
		accept := g.e.wsInvite(t, g.ws, dto.WSRoleViewer, g.ownerToken)
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", accept, nil, g.outsiderToken); status != http.StatusTooManyRequests {
			t.Fatalf("guest over the workspace limit: %d", status)
		}
		if _, err := g.e.orgMemService.Get(g.outsider.ID, g.org.ID); err != nil {
			t.Fatalf("partial grant lost its guest membership: %v", err)
		}
		if _, err := g.e.orgService.Modify(g.org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxMembersPerWorkspace = 10; return nil }); err != nil {
			t.Fatal(err)
		}
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", accept, nil, g.outsiderToken); status != http.StatusOK {
			t.Fatalf("retry: %d", status)
		}
		// The owner administers the workspace explicitly and the organization
		// administrator implicitly; each hears once.
		want := g.outsider.Name + " joined W as a guest"
		if got := joined(admin.ID); len(got) != 1 || got[0] != want {
			t.Errorf("organization administrator join notifications: %q, want one %q", got, want)
		}
		if got := joined(g.owner.ID); len(got) != 2 || got[0] != want {
			t.Errorf("owner join notifications: %q, want %q, then the member's", got, want)
		}
		if got := joined(member.ID); len(got) != 0 {
			t.Errorf("organization member notified: %q", got)
		}
	})
}

// guestFixture is an organization owner with two workspaces and an account
// outside the organization.
type guestFixture struct {
	e                         *countEnv
	org                       *identityv1.Organization
	ws, ws2                   ksid.ID
	ownerToken, outsiderToken string
	owner, outsider           *identityv1.User
}

func newGuestFixture(t *testing.T) *guestFixture {
	e := setupCountEnv(t)
	owner := e.user(t, "owner@example.com")
	g := &guestFixture{e: e, ownerToken: e.token(t, owner), owner: owner, outsider: e.user(t, "outsider@example.com")}
	g.outsiderToken = e.token(t, g.outsider)
	g.org = e.org(t, owner, func(*identityv1.OrganizationQuotas) {})
	for _, id := range []*ksid.ID{&g.ws, &g.ws2} {
		var ws dto.WorkspaceResponse
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+g.org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "W"}, &ws, g.ownerToken); status != http.StatusOK {
			t.Fatalf("create workspace: %d", status)
		}
		*id = ws.ID
	}
	return g
}
