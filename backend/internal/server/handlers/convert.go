// Provides helper functions to convert between domain entities and DTOs.

package handlers

import (
	"net/url"
	"strings"

	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/storage/content"
	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
)

// GitAuthor returns the [git.Author] for a user.
func GitAuthor(u *identityv1.User) git.Author {
	return git.Author{Name: u.Name, Email: identity.PreferredEmail(u)}
}

// --- Entity to DTO conversions ---

func userToResponse(u *identityv1.User) *dto.UserResponse {
	identities := make([]dto.OAuthIdentity, len(u.OAuthIdentities))
	for i := range u.OAuthIdentities {
		identities[i] = oauthIdentityToDTO(&u.OAuthIdentities[i])
	}
	return &dto.UserResponse{
		ID:              u.ID,
		Email:           u.Email,
		EmailVerified:   u.EmailVerified,
		Name:            u.Name,
		IsGlobalAdmin:   u.IsGlobalAdmin,
		OAuthIdentities: identities,
		Settings:        userSettingsToDTO(u.Settings),
		Created:         u.Created,
		Modified:        u.Modified,
	}
}

// TODO: orgMembershipToResponse has no caller; orgMembershipWithNameToResponse
// builds every OrgMembershipResponse. Delete it with its nolint suppression, or
// use it once a route returns a membership without its organization name.
//
//nolint:unused // Reserved for future use
func orgMembershipToResponse(m *identityv1.OrganizationMembership) *dto.OrgMembershipResponse {
	return &dto.OrgMembershipResponse{
		ID:             m.ID,
		UserID:         m.UserID,
		OrganizationID: m.OrganizationID,
		Role:           dto.OrganizationRole(m.Role),
		Created:        m.Created,
	}
}

func wsMembershipToResponse(m *identityv1.WorkspaceMembership) *dto.WSMembershipResponse {
	return &dto.WSMembershipResponse{
		ID:          m.ID,
		UserID:      m.UserID,
		WorkspaceID: m.WorkspaceID,
		Role:        dto.WorkspaceRole(m.Role),
		Settings:    wsMembershipSettingsToDTO(m.Settings),
		Created:     m.Created,
	}
}

func orgInvitationToResponse(i *identityv1.OrganizationInvitation, baseURL string) *dto.OrgInvitationResponse {
	return &dto.OrgInvitationResponse{
		ID:             i.ID,
		InviteURL:      strings.TrimRight(baseURL, "/") + "/accept-invitation/org?token=" + url.QueryEscape(i.Token),
		Email:          i.Email,
		OrganizationID: i.OrganizationID,
		Role:           dto.OrganizationRole(i.Role),
		InvitedBy:      i.InvitedBy,
		ExpiresAt:      i.ExpiresAt,
		Created:        i.Created,
	}
}

func wsInvitationToResponse(i *identityv1.WorkspaceInvitation, baseURL string) *dto.WSInvitationResponse {
	return &dto.WSInvitationResponse{
		ID:          i.ID,
		InviteURL:   strings.TrimRight(baseURL, "/") + "/accept-invitation/ws?token=" + url.QueryEscape(i.Token),
		Email:       i.Email,
		WorkspaceID: i.WorkspaceID,
		Role:        dto.WorkspaceRole(i.Role),
		InvitedBy:   i.InvitedBy,
		ExpiresAt:   i.ExpiresAt,
		Created:     i.Created,
	}
}

func organizationToResponse(o *identityv1.Organization, memberCount, guestCount, workspaceCount int, serverLimits storagev1.ResourceQuotas) *dto.OrganizationResponse {
	return &dto.OrganizationResponse{
		ID:                   o.ID,
		Name:                 o.Name,
		BillingEmail:         o.BillingEmail,
		Quotas:               organizationQuotasToDTO(&o.Quotas),
		Settings:             organizationSettingsToDTO(o.Settings),
		MemberCount:          memberCount,
		GuestCount:           guestCount,
		WorkspaceCount:       workspaceCount,
		Created:              o.Created,
		ServerResourceLimits: resourceQuotasToDTO(serverLimits),
	}
}

// TODO: the response carries the workspace's quotas and parent limits but not
// its usage; only global administrators see page counts and storage, in
// AdminWorkspaceDetail. Clients learn how close a workspace is to a limit only
// from a QUOTA_EXCEEDED refusal. Add the current usage as an optional field.
func workspaceToResponse(w *identityv1.Workspace, memberCount int, parentLimits storagev1.ResourceQuotas) *dto.WorkspaceResponse {
	resp := &dto.WorkspaceResponse{
		ID:                   w.ID,
		OrganizationID:       w.OrganizationID,
		Name:                 w.Name,
		Quotas:               workspaceQuotasToDTO(w.Quotas),
		Settings:             workspaceSettingsToDTO(w.Settings),
		MemberCount:          memberCount,
		Created:              w.Created,
		ParentResourceLimits: resourceQuotasToDTO(parentLimits),
	}
	if !w.GitRemote.IsZero() {
		resp.GitRemote = gitRemoteToResponse(w.ID, &w.GitRemote)
	}
	return resp
}

func gitRemoteToResponse(wsID ksid.ID, g *identityv1.GitRemote) *dto.GitRemoteResponse {
	return &dto.GitRemoteResponse{
		WorkspaceID:     wsID,
		URL:             g.URL,
		Type:            g.Type,
		AuthType:        g.AuthType,
		InstallationID:  g.InstallationID,
		RepoOwner:       g.RepoOwner,
		RepoName:        g.RepoName,
		Branch:          g.Branch,
		SyncStatus:      g.SyncStatus,
		LastSyncFailure: syncFailureToResponse(&g.LastSyncFailure),
		Created:         g.Created,
		LastSync:        g.LastSync,
	}
}

func nodeToResponse(n *content.Node) *dto.NodeResponse {
	// Derive HasPage/HasTable from Type
	hasPage := n.Type == content.NodeTypeDocument || n.Type == content.NodeTypeHybrid
	hasTable := n.Type == content.NodeTypeTable || n.Type == content.NodeTypeHybrid

	resp := &dto.NodeResponse{
		Revision:       n.Revision,
		SchemaRevision: n.SchemaRevision,
		ID:             n.ID,
		ParentID:       n.ParentID,
		Title:          n.Title,
		Content:        n.Content,
		Properties:     propertiesToDTO(n.Properties),
		Views:          viewsToDTO(n.Views),
		Created:        n.Created,
		Modified:       n.Modified,
		Tags:           n.Tags,
		FaviconURL:     n.FaviconURL,
		Icon:           n.Icon,
		Cover:          n.Cover,
		HasPage:        hasPage,
		HasTable:       hasTable,
		HasChildren:    n.HasChildren,
	}
	if len(n.Children) > 0 {
		resp.Children = make([]dto.NodeResponse, 0, len(n.Children))
		for _, child := range n.Children {
			if child != nil {
				resp.Children = append(resp.Children, *nodeToResponse(child))
			}
		}
	}
	return resp
}

func dataRecordToResponse(r *contentv1.DataRecord) (*dto.DataRecordResponse, error) {
	revision, err := content.RecordRevision(r)
	if err != nil {
		return nil, err
	}
	return &dto.DataRecordResponse{
		Revision: revision,
		ID:       r.ID,
		Data:     r.Data,
		Created:  r.Created,
		Modified: r.Modified,
	}, nil
}

func commitsToDTO(commits []*git.Commit) []dto.Commit {
	result := make([]dto.Commit, len(commits))
	for i, c := range commits {
		result[i] = dto.Commit{
			Hash:        c.Hash,
			Message:     c.Message,
			AuthorName:  c.Author,
			AuthorEmail: c.AuthorEmail,
			Timestamp:   apidto.FromTime(c.CommitDate),
		}
	}
	return result
}

func searchResultToDTO(r *content.SearchResult) dto.SearchResult {
	return dto.SearchResult{
		Type:     r.Type,
		NodeID:   r.NodeID.String(),
		RecordID: r.RecordID.String(),
		Title:    r.Title,
		Snippet:  r.Snippet,
		Score:    r.Score,
		Matches:  r.Matches,
		Modified: r.Modified,
	}
}

func searchResultsToDTO(results []content.SearchResult) []dto.SearchResult {
	dtoResults := make([]dto.SearchResult, len(results))
	for i := range results {
		dtoResults[i] = searchResultToDTO(&results[i])
	}
	return dtoResults
}

// --- Nested type conversions (entity -> dto) ---

func propertyToDTO(p *contentv1.Property) dto.Property {
	options := make([]dto.SelectOption, len(p.Options))
	for i, o := range p.Options {
		options[i] = dto.SelectOption{
			ID:    o.ID,
			Name:  o.Name,
			Color: o.Color,
		}
	}
	return dto.Property{
		Name:     p.Name,
		Type:     dto.PropertyType(p.Type),
		Required: p.Required,
		Options:  options,
	}
}

func propertiesToDTO(props []contentv1.Property) []dto.Property {
	if props == nil {
		return nil
	}
	result := make([]dto.Property, len(props))
	for i := range props {
		result[i] = propertyToDTO(&props[i])
	}
	return result
}

func userSettingsToDTO(s identityv1.UserSettings) dto.UserSettings {
	wsIDs := make([]string, len(s.LastActiveWorkspaces))
	for i, id := range s.LastActiveWorkspaces {
		wsIDs[i] = id.String()
	}
	return dto.UserSettings{
		Theme:                s.Theme,
		Language:             s.Language,
		LastActiveWorkspaces: wsIDs,
	}
}

func oauthIdentityToDTO(o *identityv1.OAuthIdentity) dto.OAuthIdentity {
	return dto.OAuthIdentity{
		Provider:   dto.OAuthProvider(o.Provider),
		ProviderID: o.ProviderID,
		Email:      o.Email,
		AvatarURL:  o.AvatarURL,
		LastLogin:  o.LastLogin,
	}
}

func wsMembershipSettingsToDTO(s identityv1.WorkspaceMembershipSettings) dto.WorkspaceMembershipSettings {
	return dto.WorkspaceMembershipSettings{
		Notifications: s.Notifications,
	}
}

func resourceQuotasToDTO(q storagev1.ResourceQuotas) dto.ResourceQuotas {
	return dto.ResourceQuotas{
		MaxPages:              q.MaxPages,
		MaxStorageBytes:       q.MaxStorageBytes,
		MaxRecordsPerTable:    q.MaxRecordsPerTable,
		MaxAssetSizeBytes:     q.MaxAssetSizeBytes,
		MaxTablesPerWorkspace: q.MaxTablesPerWorkspace,
		MaxColumnsPerTable:    q.MaxColumnsPerTable,
	}
}

func organizationQuotasToDTO(q *identityv1.OrganizationQuotas) dto.OrganizationQuotas {
	return dto.OrganizationQuotas{
		ResourceQuotas:         resourceQuotasToDTO(q.ResourceQuotas),
		MaxWorkspacesPerOrg:    q.MaxWorkspacesPerOrg,
		MaxMembersPerOrg:       q.MaxMembersPerOrg,
		MaxGuestsPerOrg:        q.MaxGuestsPerOrg,
		MaxMembersPerWorkspace: q.MaxMembersPerWorkspace,
		MaxTotalStorageBytes:   q.MaxTotalStorageBytes,
	}
}

func workspaceQuotasToDTO(q storagev1.ResourceQuotas) dto.ResourceQuotas {
	return resourceQuotasToDTO(q)
}

func organizationSettingsToDTO(s identityv1.OrganizationSettings) dto.OrganizationSettings {
	return dto.OrganizationSettings{
		DefaultWorkspaceQuotas:      workspaceQuotasToDTO(s.DefaultWorkspaceQuotas),
		GuestInvitesByOrgAdminsOnly: s.GuestInvitesByOrgAdminsOnly,
	}
}

func workspaceSettingsToDTO(s identityv1.WorkspaceSettings) dto.WorkspaceSettings {
	return dto.WorkspaceSettings{
		AllowedDomains: s.AllowedDomains,
		PublicAccess:   s.PublicAccess,
		GitAutoPush:    s.GitAutoPush,
	}
}

// --- DTO to Entity conversions (for requests) ---

func propertyToEntity(p dto.Property) contentv1.Property {
	options := make([]contentv1.SelectOption, len(p.Options))
	for i, o := range p.Options {
		options[i] = contentv1.SelectOption{
			ID:    o.ID,
			Name:  o.Name,
			Color: o.Color,
		}
	}
	return contentv1.Property{
		Name:     p.Name,
		Type:     contentv1.PropertyType(p.Type),
		Required: p.Required,
		Options:  options,
	}
}

func propertiesToEntity(props []dto.Property) []contentv1.Property {
	if props == nil {
		return nil
	}
	result := make([]contentv1.Property, len(props))
	for i, p := range props {
		result[i] = propertyToEntity(p)
	}
	return result
}

func orgRoleToEntity(r dto.OrganizationRole) identityv1.OrganizationRole {
	return identityv1.OrganizationRole(r)
}

func wsRoleToEntity(r dto.WorkspaceRole) identityv1.WorkspaceRole {
	return identityv1.WorkspaceRole(r)
}

func wsMembershipSettingsToEntity(s dto.WorkspaceMembershipSettings) identityv1.WorkspaceMembershipSettings {
	return identityv1.WorkspaceMembershipSettings{
		Notifications: s.Notifications,
	}
}

// userSettingsToEntity converts DTO user settings to entity.
// prev is used to preserve fields not exposed in the DTO (e.g. NotificationPrefs).
func userSettingsToEntity(s dto.UserSettings, prev identityv1.UserSettings) identityv1.UserSettings {
	wsIDs := make([]ksid.ID, 0, len(s.LastActiveWorkspaces))
	for _, idStr := range s.LastActiveWorkspaces {
		if id, err := ksid.Parse(idStr); err == nil && !id.IsZero() {
			wsIDs = append(wsIDs, id)
		}
	}
	return identityv1.UserSettings{
		Theme:                s.Theme,
		Language:             s.Language,
		LastActiveWorkspaces: wsIDs,
		NotificationPrefs:    prev.NotificationPrefs,
	}
}

func organizationSettingsToEntity(s dto.OrganizationSettings) identityv1.OrganizationSettings {
	return identityv1.OrganizationSettings{
		DefaultWorkspaceQuotas:      workspaceQuotasToEntity(s.DefaultWorkspaceQuotas),
		GuestInvitesByOrgAdminsOnly: s.GuestInvitesByOrgAdminsOnly,
	}
}

func resourceQuotasToEntity(q dto.ResourceQuotas) storagev1.ResourceQuotas {
	return storagev1.ResourceQuotas{
		MaxPages:              q.MaxPages,
		MaxStorageBytes:       q.MaxStorageBytes,
		MaxRecordsPerTable:    q.MaxRecordsPerTable,
		MaxAssetSizeBytes:     q.MaxAssetSizeBytes,
		MaxTablesPerWorkspace: q.MaxTablesPerWorkspace,
		MaxColumnsPerTable:    q.MaxColumnsPerTable,
	}
}

func organizationQuotasToEntity(q *dto.OrganizationQuotas) identityv1.OrganizationQuotas {
	return identityv1.OrganizationQuotas{
		ResourceQuotas:         resourceQuotasToEntity(q.ResourceQuotas),
		MaxWorkspacesPerOrg:    q.MaxWorkspacesPerOrg,
		MaxMembersPerOrg:       q.MaxMembersPerOrg,
		MaxGuestsPerOrg:        q.MaxGuestsPerOrg,
		MaxMembersPerWorkspace: q.MaxMembersPerWorkspace,
		MaxTotalStorageBytes:   q.MaxTotalStorageBytes,
	}
}

func workspaceQuotasToEntity(q dto.ResourceQuotas) storagev1.ResourceQuotas {
	return resourceQuotasToEntity(q)
}

func workspaceSettingsToEntity(s dto.WorkspaceSettings) identityv1.WorkspaceSettings {
	return identityv1.WorkspaceSettings{
		AllowedDomains: s.AllowedDomains,
		PublicAccess:   s.PublicAccess,
		GitAutoPush:    s.GitAutoPush,
	}
}

// --- User with memberships aggregation ---

// orgMembershipWithName wraps an organization membership with the org name.
type orgMembershipWithName struct {
	*identityv1.OrganizationMembership

	OrganizationName string
}

// wsMembershipWithName wraps a workspace membership with the workspace name and org ID.
type wsMembershipWithName struct {
	*identityv1.WorkspaceMembership

	WorkspaceName  string
	OrganizationID ksid.ID
}

// userWithMemberships wraps a user with their org and workspace memberships.
type userWithMemberships struct {
	User           *identityv1.User
	HasPassword    bool
	OrgMemberships []orgMembershipWithName
	WSMemberships  []wsMembershipWithName
	CurrentOrgID   ksid.ID
	CurrentOrgRole identityv1.OrganizationRole
	CurrentWSID    ksid.ID
	CurrentWSRole  identityv1.WorkspaceRole
}

// getUserWithMemberships fetches a user and their org/workspace memberships with names.
func getUserWithMemberships(
	userService *identity.UserService,
	orgMemService *identity.OrganizationMembershipService,
	wsMemService *identity.WorkspaceMembershipService,
	orgService *identity.OrganizationService,
	wsService *identity.WorkspaceService,
	userID ksid.ID,
) (*userWithMemberships, error) {
	user, err := userService.Get(userID)
	if err != nil {
		return nil, err
	}

	// Check if user has password set
	hasPassword := userService.HasPassword(userID)

	// Get org memberships
	var orgMems []orgMembershipWithName
	for m := range orgMemService.IterByUser(userID) {
		mwon := orgMembershipWithName{OrganizationMembership: m}
		if org, err := orgService.Get(m.OrganizationID); err == nil {
			mwon.OrganizationName = org.Name
		}
		orgMems = append(orgMems, mwon)
	}

	// Get workspace memberships
	var wsMems []wsMembershipWithName
	for m := range wsMemService.IterByUser(userID) {
		mwon := wsMembershipWithName{WorkspaceMembership: m}
		if ws, err := wsService.Get(m.WorkspaceID); err == nil {
			mwon.WorkspaceName = ws.Name
			mwon.OrganizationID = ws.OrganizationID
		}
		wsMems = append(wsMems, mwon)
	}

	return &userWithMemberships{
		User:           user,
		HasPassword:    hasPassword,
		OrgMemberships: orgMems,
		WSMemberships:  wsMems,
	}, nil
}

// populateActiveContext populates organization/workspace context in the UserResponse.
func (uwm *userWithMemberships) populateActiveContext(userResp *dto.UserResponse) {
	// Try workspaces from LRU list in order (most recently used first)
	for _, savedWsID := range uwm.User.Settings.LastActiveWorkspaces {
		for _, ws := range uwm.WSMemberships {
			if ws.WorkspaceID != savedWsID {
				continue
			}
			// Found an accessible workspace from the LRU list
			userResp.WorkspaceID = ws.WorkspaceID
			userResp.WorkspaceName = ws.WorkspaceName
			userResp.WorkspaceRole = dto.WorkspaceRole(ws.Role)
			uwm.CurrentWSID = ws.WorkspaceID
			uwm.CurrentWSRole = ws.Role
			// Set the org context for this workspace
			userResp.OrganizationID = ws.OrganizationID
			uwm.CurrentOrgID = ws.OrganizationID
			// Find org role
			for _, org := range uwm.OrgMemberships {
				if org.OrganizationID == ws.OrganizationID {
					userResp.OrgRole = dto.OrganizationRole(org.Role)
					uwm.CurrentOrgRole = org.Role
					break
				}
			}
			return
		}
	}

	// No saved workspace accessible, fall through to default

	// Default: Set first org as active
	if len(uwm.OrgMemberships) > 0 {
		userResp.OrganizationID = uwm.OrgMemberships[0].OrganizationID
		userResp.OrgRole = dto.OrganizationRole(uwm.OrgMemberships[0].Role)
		uwm.CurrentOrgID = uwm.OrgMemberships[0].OrganizationID
		uwm.CurrentOrgRole = uwm.OrgMemberships[0].Role
	}

	// Set first workspace in that org as active
	for _, ws := range uwm.WSMemberships {
		if ws.OrganizationID != uwm.CurrentOrgID {
			continue
		}
		userResp.WorkspaceID = ws.WorkspaceID
		userResp.WorkspaceName = ws.WorkspaceName
		userResp.WorkspaceRole = dto.WorkspaceRole(ws.Role)
		uwm.CurrentWSID = ws.WorkspaceID
		uwm.CurrentWSRole = ws.Role
		break
	}
}

func orgMembershipWithNameToResponse(m *orgMembershipWithName) dto.OrgMembershipResponse {
	return dto.OrgMembershipResponse{
		ID:               m.ID,
		UserID:           m.UserID,
		OrganizationID:   m.OrganizationID,
		OrganizationName: m.OrganizationName,
		Role:             dto.OrganizationRole(m.Role),
		Created:          m.Created,
	}
}

func wsMembershipWithNameToResponse(m *wsMembershipWithName) dto.WSMembershipResponse {
	return dto.WSMembershipResponse{
		ID:             m.ID,
		UserID:         m.UserID,
		WorkspaceID:    m.WorkspaceID,
		WorkspaceName:  m.WorkspaceName,
		OrganizationID: m.OrganizationID,
		Role:           dto.WorkspaceRole(m.Role),
		Settings:       wsMembershipSettingsToDTO(m.Settings),
		Created:        m.Created,
	}
}

func userWithMembershipsToResponse(uwm *userWithMemberships) *dto.UserResponse {
	resp := userToResponse(uwm.User)
	resp.HasPassword = uwm.HasPassword

	// Add org memberships
	orgMems := make([]dto.OrgMembershipResponse, len(uwm.OrgMemberships))
	for i := range uwm.OrgMemberships {
		orgMems[i] = orgMembershipWithNameToResponse(&uwm.OrgMemberships[i])
	}
	resp.Organizations = orgMems

	// Add workspace memberships
	wsMems := make([]dto.WSMembershipResponse, len(uwm.WSMemberships))
	for i := range uwm.WSMemberships {
		wsMems[i] = wsMembershipWithNameToResponse(&uwm.WSMemberships[i])
	}
	resp.Workspaces = wsMems

	// Add current context
	if !uwm.CurrentOrgID.IsZero() {
		resp.OrganizationID = uwm.CurrentOrgID
		resp.OrgRole = dto.OrganizationRole(uwm.CurrentOrgRole)
	}
	if !uwm.CurrentWSID.IsZero() {
		resp.WorkspaceID = uwm.CurrentWSID
		resp.WorkspaceRole = dto.WorkspaceRole(uwm.CurrentWSRole)
		// Find and set the workspace name from memberships
		for _, wsMem := range uwm.WSMemberships {
			if wsMem.WorkspaceID == uwm.CurrentWSID {
				resp.WorkspaceName = wsMem.WorkspaceName
				break
			}
		}
	}

	return resp
}

// syncFailureToResponse returns the API form of f, or nil when no sync failed.
// A failure recorded as LastSyncError alone has no cause to report.
func syncFailureToResponse(f *identityv1.SyncFailure) *dto.SyncFailure {
	if f.Code == "" {
		return nil
	}
	return &dto.SyncFailure{Operation: f.Operation, Code: dto.ErrorCode(f.Code), Details: f.Details, Output: f.Output}
}
