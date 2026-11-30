// Handles organization management endpoints.

package handlers

import (
	"context"
	"log/slog"
	"time"

	"github.com/maruel/mddb/backend/internal/storage"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
)

// OrganizationHandler handles organization management requests.
type OrganizationHandler struct {
	Svc *Services
	Cfg *Config
}

// GetOrganization retrieves current organization details.
func (h *OrganizationHandler) GetOrganization(ctx context.Context, orgID ksid.ID, _ *identityv1.User, _ *dto.GetOrganizationRequest) (*dto.OrganizationResponse, error) {
	org, err := h.Svc.Organization.Get(orgID)
	if err != nil {
		return nil, err
	}
	memberCount, guestCount := h.Svc.OrgMembership.CountOrgMembers(orgID)
	workspaceCount := h.Svc.Workspace.CountByOrg(orgID)
	return organizationToResponse(org, memberCount, guestCount, workspaceCount, h.Cfg.Snapshot().Quotas.ResourceQuotas), nil
}

// UpdateOrgPreferences updates organization-wide preferences/settings and quotas.
func (h *OrganizationHandler) UpdateOrgPreferences(ctx context.Context, orgID ksid.ID, _ *identityv1.User, req *dto.UpdateOrgPreferencesRequest) (*dto.OrganizationResponse, error) {
	org, err := h.Svc.Organization.Modify(orgID, func(org *identityv1.Organization) error {
		if req.Settings != nil {
			org.Settings = organizationSettingsToEntity(*req.Settings)
		}
		if req.Quotas != nil {
			org.Quotas = organizationQuotasToEntity(req.Quotas)
		}
		return nil
	})
	if err != nil {
		return nil, dto.InternalWithError("Failed to update organization settings", err)
	}

	// Invalidate all workspace stores in this org so effective quotas are recomputed.
	if req.Quotas != nil {
		for ws := range h.Svc.Workspace.IterByOrg(orgID) {
			h.Svc.FileStore.InvalidateWorkspaceStore(ws.ID)
		}
	}

	memberCount, guestCount := h.Svc.OrgMembership.CountOrgMembers(orgID)
	workspaceCount := h.Svc.Workspace.CountByOrg(orgID)
	return organizationToResponse(org, memberCount, guestCount, workspaceCount, h.Cfg.Snapshot().Quotas.ResourceQuotas), nil
}

// UpdateOrganization updates organization details (name).
func (h *OrganizationHandler) UpdateOrganization(ctx context.Context, orgID ksid.ID, _ *identityv1.User, req *dto.UpdateOrganizationRequest) (*dto.OrganizationResponse, error) {
	org, err := h.Svc.Organization.Modify(orgID, func(org *identityv1.Organization) error {
		org.Name = req.Name
		return nil
	})
	if err != nil {
		return nil, dto.InternalWithError("Failed to update organization", err)
	}
	memberCount, guestCount := h.Svc.OrgMembership.CountOrgMembers(orgID)
	workspaceCount := h.Svc.Workspace.CountByOrg(orgID)
	return organizationToResponse(org, memberCount, guestCount, workspaceCount, h.Cfg.Snapshot().Quotas.ResourceQuotas), nil
}

// CreateWorkspace creates a new workspace within an organization.
func (h *OrganizationHandler) CreateWorkspace(ctx context.Context, orgID ksid.ID, user *identityv1.User, req *dto.CreateWorkspaceRequest) (*dto.WorkspaceResponse, error) {
	if req.Name == "" {
		return nil, dto.MissingField("name")
	}
	defer h.Svc.userCreationLocks.lock(user.ID)()
	if req.EnsureFirst {
		for membership := range h.Svc.WSMembership.IterByUser(user.ID) {
			ws, err := h.Svc.Workspace.Get(membership.WorkspaceID)
			if err != nil {
				return nil, dto.InternalWithError("Failed to get existing workspace", err)
			}
			if ws.OrganizationID != orgID {
				continue
			}
			org, err := h.Svc.Organization.Get(orgID)
			if err != nil {
				return nil, dto.InternalWithError("Failed to get organization", err)
			}
			memberCount := h.Svc.WSMembership.CountWSMemberships(ws.ID)
			return workspaceToResponse(ws, memberCount, h.workspaceParentLimits(org)), nil
		}
	}

	ws, err := h.Svc.createWorkspace(ctx, h.Cfg, orgID, user, req.Name)
	if err != nil {
		return nil, err
	}

	// The workspace and membership are saved. Finish their history registration
	// even if this request disconnects; startup calls retain owner cancellation.
	historyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	if err := h.Svc.RootRepo.AddWorkspaceSubmodule(historyCtx, ws.ID.String()); err != nil {
		slog.ErrorContext(ctx, "Failed to add workspace submodule", "wsID", ws.ID, "err", err)
	}

	org, err := h.Svc.Organization.Get(orgID)
	if err != nil {
		return nil, dto.InternalWithError("Failed to get organization", err)
	}
	memberCount := h.Svc.WSMembership.CountWSMemberships(ws.ID)
	return workspaceToResponse(ws, memberCount, h.workspaceParentLimits(org)), nil
}

// GetWorkspace retrieves workspace details.
func (h *OrganizationHandler) GetWorkspace(_ context.Context, wsID ksid.ID, _ *identityv1.User, _ *dto.GetWorkspaceRequest) (*dto.WorkspaceResponse, error) {
	ws, err := h.Svc.Workspace.Get(wsID)
	if err != nil {
		return nil, err
	}
	org, err := h.Svc.Organization.Get(ws.OrganizationID)
	if err != nil {
		return nil, dto.InternalWithError("Failed to get organization", err)
	}
	memberCount := h.Svc.WSMembership.CountWSMemberships(wsID)
	return workspaceToResponse(ws, memberCount, h.workspaceParentLimits(org)), nil
}

// UpdateWorkspace updates workspace details (name, quotas, and/or settings).
func (h *OrganizationHandler) UpdateWorkspace(_ context.Context, wsID ksid.ID, _ *identityv1.User, req *dto.UpdateWorkspaceRequest) (*dto.WorkspaceResponse, error) {
	ws, err := h.Svc.Workspace.Modify(wsID, func(ws *identityv1.Workspace) error {
		if req.Name != "" {
			ws.Name = req.Name
		}
		if req.Quotas != nil {
			ws.Quotas = workspaceQuotasToEntity(*req.Quotas)
		}
		if req.Settings != nil {
			ws.Settings = workspaceSettingsToEntity(*req.Settings)
		}
		return nil
	})
	if err != nil {
		return nil, dto.InternalWithError("Failed to update workspace", err)
	}

	// Invalidate cached workspace store so effective quotas are recomputed.
	if req.Quotas != nil {
		h.Svc.FileStore.InvalidateWorkspaceStore(wsID)
	}

	org, err := h.Svc.Organization.Get(ws.OrganizationID)
	if err != nil {
		return nil, dto.InternalWithError("Failed to get organization", err)
	}

	memberCount := h.Svc.WSMembership.CountWSMemberships(wsID)
	return workspaceToResponse(ws, memberCount, h.workspaceParentLimits(org)), nil
}

// workspaceParentLimits computes the effective resource quota upper bounds
// imposed by the server and organization layers (ignoring the workspace layer).
// This is the ceiling that a workspace's resource quotas cannot exceed.
func (h *OrganizationHandler) workspaceParentLimits(org *identityv1.Organization) storagev1.ResourceQuotas {
	return storage.EffectiveQuotas(h.Cfg.Snapshot().Quotas.ResourceQuotas, org.Quotas.ResourceQuotas, storage.AllInheritResourceQuotas())
}
