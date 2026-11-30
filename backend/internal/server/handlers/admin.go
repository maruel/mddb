// Handles global system administration endpoints.

package handlers

import (
	"context"
	"time"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/apisdkgen/apitime"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
)

// AdminHandler handles global admin endpoints.
type AdminHandler struct {
	Svc             *Services
	RateLimitCounts func() (auth, write, readAuth, readUnauth int64)
	ServerStartTime func() time.Time
}

// GetServerDetail returns detailed server-wide dashboard data.
func (h *AdminHandler) GetServerDetail(ctx context.Context, _ *identityv1.User, _ *dto.AdminServerDetailRequest) (*dto.AdminServerDetail, error) {
	var userCount, orgCount, wsCount int
	for range h.Svc.User.Iter(0) {
		userCount++
	}

	// Build org/workspace details.
	orgs := make([]dto.AdminOrgDetail, 0)
	for org := range h.Svc.Organization.Iter(0) {
		orgCount++
		memberCount, guestCount := h.Svc.OrgMembership.CountOrgMembers(org.ID)

		workspaces := make([]dto.AdminWorkspaceDetail, 0)
		for ws := range h.Svc.Workspace.IterByOrg(org.ID) {
			wsCount++
			wsMemberCount := h.Svc.WSMembership.CountWSMemberships(ws.ID)

			store, err := h.Svc.FileStore.GetWorkspaceStore(ctx, ws.ID)
			if err != nil {
				return nil, dto.InternalWithError("Failed to open workspace history", err)
			}
			pageCount, storageBytes, _ := store.GetWorkspaceUsage()
			gitCommits, err := store.CommitCount(ctx)
			if err != nil {
				return nil, dto.InternalWithError("Failed to read workspace history", err)
			}

			workspaces = append(workspaces, dto.AdminWorkspaceDetail{
				ID:           ws.ID,
				OrgID:        ws.OrganizationID,
				Name:         ws.Name,
				MemberCount:  wsMemberCount,
				PageCount:    pageCount,
				StorageBytes: storageBytes,
				GitCommits:   gitCommits,
				Created:      ws.Created,
			})
		}

		orgs = append(orgs, dto.AdminOrgDetail{
			ID:             org.ID,
			Name:           org.Name,
			MemberCount:    memberCount,
			GuestCount:     guestCount,
			WorkspaceCount: len(workspaces),
			Created:        org.Created,
			Workspaces:     workspaces,
		})
	}

	dataDir, err := h.Svc.FileStore.DataDirectoryUsage()
	if err != nil {
		return nil, dto.InternalWithError("Failed to read the data directory", err)
	}

	// Active sessions.
	activeSessions := h.Svc.Session.CountActive()

	// Request metrics.
	var metrics dto.AdminRequestMetrics
	if h.RateLimitCounts != nil && h.ServerStartTime != nil {
		startTime := h.ServerStartTime()
		auth, write, readAuth, readUnauth := h.RateLimitCounts()
		metrics = dto.AdminRequestMetrics{
			ServerStartTime: apitime.FromTime(startTime),
			Uptime:          apitime.FromDuration(time.Since(startTime)),
			AuthCount:       auth,
			WriteCount:      write,
			ReadAuthCount:   readAuth,
			ReadUnauthCount: readUnauth,
		}
	}

	return &dto.AdminServerDetail{
		UserCount:      userCount,
		OrgCount:       orgCount,
		WorkspaceCount: wsCount,
		TotalStorage:   dataDir.OutsideGit,
		ActiveSessions: activeSessions,
		Organizations:  orgs,
		RequestMetrics: metrics,

		PooledStorageBytes: h.Svc.FileStore.PooledUsage(),
		DataDirectoryBytes: dataDir.All,
	}, nil
}
