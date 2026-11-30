// Handles user management endpoints.

package handlers

import (
	"context"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
)

// UserHandler handles user management requests.
type UserHandler struct {
	Svc *Services
}

// ListUsers returns all users in the organization.
func (h *UserHandler) ListUsers(ctx context.Context, orgID ksid.ID, _ *identityv1.User, _ *dto.ListUsersRequest) (*dto.ListUsersResponse, error) {
	// Filter by organization membership and convert to response
	var users []dto.UserResponse
	for user := range h.Svc.User.Iter(0) {
		uwm, err := getUserWithMemberships(h.Svc.User, h.Svc.OrgMembership, h.Svc.WSMembership, h.Svc.Organization, h.Svc.Workspace, user.ID)
		if err != nil {
			continue
		}
		for _, m := range uwm.OrgMemberships {
			if m.OrganizationID == orgID {
				users = append(users, *userWithMembershipsToResponse(uwm))
				break
			}
		}
	}

	return &dto.ListUsersResponse{Users: users}, nil
}

// UpdateOrgMemberRole updates a user's organization role.
func (h *UserHandler) UpdateOrgMemberRole(ctx context.Context, orgID ksid.ID, _ *identityv1.User, req *dto.UpdateOrgMemberRoleRequest) (*dto.UserResponse, error) {
	if req.UserID.IsZero() || req.Role == "" {
		return nil, dto.MissingField("user_id or role")
	}

	// Update or create org membership
	m, err := h.Svc.OrgMembership.Get(req.UserID, orgID)
	if err != nil {
		if _, err = h.Svc.OrgMembership.Create(req.UserID, orgID, orgRoleToEntity(req.Role)); err != nil {
			return nil, dto.InternalWithError("Failed to create org membership", err)
		}
	} else {
		newRole := orgRoleToEntity(req.Role)
		if _, err = h.Svc.OrgMembership.Modify(m.ID, func(m *identityv1.OrganizationMembership) error {
			m.Role = newRole
			return nil
		}); err != nil {
			return nil, dto.InternalWithError("Failed to update org member role", err)
		}
	}

	uwm, err := getUserWithMemberships(h.Svc.User, h.Svc.OrgMembership, h.Svc.WSMembership, h.Svc.Organization, h.Svc.Workspace, req.UserID)
	if err != nil {
		return nil, dto.InternalWithError("Failed to get user", err)
	}
	return userWithMembershipsToResponse(uwm), nil
}

// RemoveOrgMember removes a user from an organization and cascades to remove
// all their workspace memberships within the organization.
func (h *UserHandler) RemoveOrgMember(ctx context.Context, orgID ksid.ID, user *identityv1.User, req *dto.RemoveOrgMemberRequest) (*dto.OkResponse, error) {
	if req.UserID == user.ID {
		return nil, dto.Forbidden("cannot remove yourself")
	}

	m, err := h.Svc.OrgMembership.Get(req.UserID, orgID)
	if err != nil {
		return nil, dto.NotFound("membership not found")
	}

	// Prevent removing the last owner.
	if m.Role == identityv1.OrgRoleOwner {
		ownerCount := 0
		for om := range h.Svc.OrgMembership.IterByOrg(orgID) {
			if om.Role == identityv1.OrgRoleOwner {
				ownerCount++
			}
		}
		if ownerCount <= 1 {
			return nil, dto.Forbidden("cannot remove the last owner")
		}
	}

	if err := h.Svc.OrgMembership.Delete(m.ID); err != nil {
		return nil, dto.InternalWithError("Failed to delete org membership", err)
	}
	if err := h.Svc.WSMembership.DeleteByUserInOrg(req.UserID, orgID); err != nil {
		return nil, dto.InternalWithError("Failed to cascade workspace memberships", err)
	}

	// Notify the removed user.
	org, _ := h.Svc.Organization.Get(orgID)
	orgName := ""
	if org != nil {
		orgName = org.Name
	}
	h.Svc.Emit(ctx, nil, req.UserID, identityv1.NotifMemberRemoved,
		"You were removed from "+orgName, "", orgID.String(), user.ID)

	return &dto.OkResponse{Ok: true}, nil
}

// UpdateWSMemberRole updates a user's workspace role.
//
// TODO: it creates a membership for any user ID, including a user outside the
// workspace's organization. EffectiveWorkspaceRole refuses such a user, so the
// membership grants no access, but WorkspaceMembershipService.Create still
// counts it against MaxMembersPerWorkspace. Refuse a user without an
// organization membership, here or in Create.
func (h *UserHandler) UpdateWSMemberRole(ctx context.Context, wsID ksid.ID, _ *identityv1.User, req *dto.UpdateWSMemberRoleRequest) (*dto.UserResponse, error) {
	if req.UserID.IsZero() || req.Role == "" {
		return nil, dto.MissingField("user_id or role")
	}

	// Update or create workspace membership
	m, err := h.Svc.WSMembership.Get(req.UserID, wsID)
	if err != nil {
		if _, err = h.Svc.WSMembership.Create(req.UserID, wsID, wsRoleToEntity(req.Role)); err != nil {
			return nil, dto.InternalWithError("Failed to create workspace membership", err)
		}
	} else {
		newRole := wsRoleToEntity(req.Role)
		if _, err = h.Svc.WSMembership.Modify(m.ID, func(m *identityv1.WorkspaceMembership) error {
			m.Role = newRole
			return nil
		}); err != nil {
			return nil, dto.InternalWithError("Failed to update workspace member role", err)
		}
	}

	uwm, err := getUserWithMemberships(h.Svc.User, h.Svc.OrgMembership, h.Svc.WSMembership, h.Svc.Organization, h.Svc.Workspace, req.UserID)
	if err != nil {
		return nil, dto.InternalWithError("Failed to get user", err)
	}
	return userWithMembershipsToResponse(uwm), nil
}

// ListWorkspaceMembers returns the current members of a workspace.
// Used by user-type table columns to populate the member picker.
func (h *UserHandler) ListWorkspaceMembers(_ context.Context, wsID ksid.ID, _ *identityv1.User, _ *dto.ListWorkspaceMembersRequest) (*dto.ListWorkspaceMembersResponse, error) {
	var members []dto.WorkspaceMemberResponse
	for m := range h.Svc.WSMembership.IterByWorkspace(wsID) {
		u, err := h.Svc.User.Get(m.UserID)
		if err != nil {
			continue
		}
		members = append(members, dto.WorkspaceMemberResponse{
			Role:      dto.WorkspaceRole(m.Role),
			ID:        u.ID,
			Name:      u.Name,
			Email:     u.Email,
			AvatarURL: bestAvatarURL(u),
		})
	}
	return &dto.ListWorkspaceMembersResponse{Members: members}, nil
}

// ResolveUsers resolves a list of user IDs to display info, marking removed members as ghosts.
// Used by user-type table columns to display values for users no longer in the workspace.
func (h *UserHandler) ResolveUsers(_ context.Context, wsID ksid.ID, _ *identityv1.User, req *dto.ResolveUsersRequest) (*dto.ResolveUsersResponse, error) {
	// Build set of current workspace member IDs for ghost detection.
	memberSet := make(map[string]struct{})
	for m := range h.Svc.WSMembership.IterByWorkspace(wsID) {
		memberSet[m.UserID.String()] = struct{}{}
	}

	users := make([]dto.ResolvedUser, 0, len(req.IDs))
	for _, rawID := range req.IDs {
		id, err := ksid.Parse(rawID)
		if err != nil {
			// Not a valid ID; skip.
			continue
		}
		u, err := h.Svc.User.Get(id)
		if err != nil {
			// User account deleted entirely; skip.
			continue
		}
		_, isMember := memberSet[rawID]
		users = append(users, dto.ResolvedUser{
			ID:        u.ID,
			Name:      u.Name,
			Email:     u.Email,
			AvatarURL: bestAvatarURL(u),
			IsGhost:   !isMember,
		})
	}
	return &dto.ResolveUsersResponse{Users: users}, nil
}

// UpdateUserSettings updates user global settings.
func (h *UserHandler) UpdateUserSettings(ctx context.Context, user *identityv1.User, req *dto.UpdateUserSettingsRequest) (*dto.UserResponse, error) {
	_, err := h.Svc.User.Modify(user.ID, func(u *identityv1.User) error {
		u.Settings = userSettingsToEntity(req.Settings, u.Settings)
		return nil
	})
	if err != nil {
		return nil, dto.InternalWithError("Failed to update settings", err)
	}
	uwm, err := getUserWithMemberships(h.Svc.User, h.Svc.OrgMembership, h.Svc.WSMembership, h.Svc.Organization, h.Svc.Workspace, user.ID)
	if err != nil {
		return nil, dto.InternalWithError("Failed to get user", err)
	}
	response := userWithMembershipsToResponse(uwm)
	response.SessionID = reqctx.SessionID(ctx)
	return response, nil
}

// bestAvatarURL returns the first non-empty avatar URL from a user's OAuth identities.
func bestAvatarURL(u *identityv1.User) string {
	for i := range u.OAuthIdentities {
		if u.OAuthIdentities[i].AvatarURL != "" {
			return u.OAuthIdentities[i].AvatarURL
		}
	}
	return ""
}
