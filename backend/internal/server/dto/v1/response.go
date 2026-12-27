// Defines API response payloads.

package dto

import (
	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
)

// --- Common Responses ---

// UpdateVoiceFocusResponse returns the current publication lease.
type UpdateVoiceFocusResponse struct {
	Version uint64 `json:"version"`
	Applied bool   `json:"applied"`
}

// OkResponse is a simple success response.
type OkResponse struct {
	Ok bool `json:"ok"`
}

// --- Auth Responses ---

// AuthResponse is a response containing authentication token and user info.
// Used by API login and registration endpoints.
type AuthResponse struct {
	Token string        `json:"token"`
	User  *UserResponse `json:"user"`
}

// ProvidersResponse is a response containing the list of configured OAuth providers.
type ProvidersResponse struct {
	Providers []OAuthProvider `json:"providers"`
}

// --- Session Responses ---

// SessionResponse is the API representation of a session.
type SessionResponse struct {
	ExpiresAt   apidto.Time `json:"expires_at"`
	ID          ksid.ID     `json:"id" jsonschema:"description=Unique session identifier"`
	DeviceInfo  string      `json:"device_info" jsonschema:"description=Browser/OS info"`
	IPAddress   string      `json:"ip_address" jsonschema:"description=IP address"`
	CountryCode string      `json:"country_code,omitempty" jsonschema:"description=ISO 3166-1 alpha-2 country code at login"`
	Created     apidto.Time `json:"created" jsonschema:"description=Session creation Unix timestamp"`
	LastUsed    apidto.Time `json:"last_used" jsonschema:"description=Last activity Unix timestamp"`
	IsCurrent   bool        `json:"is_current" jsonschema:"description=Whether this is the current session"`
}

// ListSessionsResponse is a response containing user's sessions.
type ListSessionsResponse struct {
	Sessions []SessionResponse `json:"sessions"`
}

// RevokeAllSessionsResponse is a response from revoking all sessions.
type RevokeAllSessionsResponse struct {
	RevokedCount int `json:"revoked_count" jsonschema:"description=Number of sessions revoked"`
}

// --- Node Content Responses ---

// ListNodeVersionsResponse is a response containing node version history.
type ListNodeVersionsResponse struct {
	History []Commit `json:"history"`
}

// GetNodeVersionResponse is a response containing node content at a version.
type GetNodeVersionResponse struct {
	Content string `json:"content"`
}

// --- Table Responses ---

// UpdateTableResponse is a response from updating a table.
type UpdateTableResponse struct {
	ID             ksid.ID    `json:"id"`
	Title          string     `json:"title"`
	Properties     []Property `json:"properties"`
	Views          []View     `json:"views"`
	SchemaRevision string     `json:"schema_revision"`
}

// CreateViewResponse is a response from creating a view.
type CreateViewResponse struct {
	View View `json:"view"`
}

// UpdateViewResponse is a response from updating a view.
type UpdateViewResponse struct {
	View View `json:"view"`
}

// ListRecordsResponse is a response containing a list of records.
type ListRecordsResponse struct {
	Records []DataRecordResponse `json:"records"`
}

// CreateRecordResponse is a response from creating a record.
type CreateRecordResponse struct {
	ID       ksid.ID `json:"id"`
	Revision string  `json:"revision"`
}

// UpdateRecordResponse is a response from updating a record.
type UpdateRecordResponse struct {
	Record DataRecordResponse `json:"record"`
}

// GetRecordResponse is a response containing a record.
type GetRecordResponse struct {
	Revision string         `json:"revision"`
	ID       ksid.ID        `json:"id"`
	Data     map[string]any `json:"data"`
	Created  apidto.Time    `json:"created"`
	Modified apidto.Time    `json:"modified"`
}

// --- Node Responses ---

// --- Asset Responses ---

// ListNodeAssetsResponse is a response containing a list of assets.
type ListNodeAssetsResponse struct {
	Assets []AssetSummary `json:"assets"`
}

// AssetSummary is a brief representation of an asset for list responses.
type AssetSummary struct {
	ID       string      `json:"id"`
	Name     string      `json:"name"`
	Size     int64       `json:"size"`
	MimeType string      `json:"mime_type"`
	Created  apidto.Time `json:"created"`
	URL      string      `json:"url"`
}

// UploadNodeAssetResponse is a response from uploading an asset.
type UploadNodeAssetResponse struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	MimeType string `json:"mime_type"`
	URL      string `json:"url"`
}

// ServeAssetResponse wraps the binary asset data.
type ServeAssetResponse struct {
	Data     string `json:"data"`
	MimeType string `json:"mime_type"`
}

// --- Search Responses ---

// SearchResponse is the response to a search request.
type SearchResponse struct {
	Results []SearchResult `json:"results"`
}

// --- Invitation Responses ---

// ListOrgInvitationsResponse is a response containing a list of organization invitations.
type ListOrgInvitationsResponse struct {
	Invitations []OrgInvitationResponse `json:"invitations"`
}

// ListWSInvitationsResponse is a response containing a list of workspace invitations.
type ListWSInvitationsResponse struct {
	Invitations []WSInvitationResponse `json:"invitations"`
}

// --- Membership Responses ---

// WorkspaceMemberResponse is a compact user representation for workspace member listings.
// Used by the user column type to populate the picker and display names.
type WorkspaceMemberResponse struct {
	Role      WorkspaceRole `json:"role" jsonschema:"description=Role in the listed workspace"`
	ID        ksid.ID       `json:"id" jsonschema:"description=User identifier"`
	Name      string        `json:"name" jsonschema:"description=Display name"`
	Email     string        `json:"email" jsonschema:"description=Email address"`
	AvatarURL string        `json:"avatar_url,omitempty" jsonschema:"description=Profile picture URL from OAuth provider"`
	Guest     bool          `json:"guest,omitzero" jsonschema:"description=Joined from outside the organization; cannot be a workspace administrator"`
}

// ListWorkspaceMembersResponse is a response containing current workspace members.
type ListWorkspaceMembersResponse struct {
	Members []WorkspaceMemberResponse `json:"members" jsonschema:"description=Current workspace members"`
}

// ResolvedUser represents a resolved user reference from a user-type column value.
// IsGhost is true when the user ID is valid but the user is no longer a member.
type ResolvedUser struct {
	ID        ksid.ID `json:"id" jsonschema:"description=User identifier"`
	Name      string  `json:"name" jsonschema:"description=Display name"`
	Email     string  `json:"email" jsonschema:"description=Email address"`
	AvatarURL string  `json:"avatar_url,omitempty" jsonschema:"description=Profile picture URL from OAuth provider"`
	IsGhost   bool    `json:"is_ghost,omitzero" jsonschema:"description=True if user is no longer a workspace member"`
}

// ResolveUsersResponse is a response containing resolved user details.
type ResolveUsersResponse struct {
	Users []ResolvedUser `json:"users" jsonschema:"description=Resolved user details indexed by user ID"`
}

// SessionUserResponse reports the account of the request's session.
type SessionUserResponse struct {
	User *UserResponse `json:"user" jsonschema:"description=Signed-in account, or null without a valid session"`
}

// SwitchWorkspaceResponse is a response from switching workspace.
type SwitchWorkspaceResponse struct {
	User *UserResponse `json:"user"`
}

// --- Git Remote Responses ---

// --- Email Change Responses ---

// ChangeEmailResponse is a response from changing email.
type ChangeEmailResponse struct {
	Ok            bool   `json:"ok"`
	EmailVerified bool   `json:"email_verified"`
	Message       string `json:"message,omitempty"`
}

// --- Email Verification Responses ---

// SendVerificationEmailResponse is a response from sending a verification email.
type SendVerificationEmailResponse struct {
	Ok      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

// --- OAuth Linking Responses ---

// LinkOAuthAccountResponse is a response from initiating OAuth linking.
type LinkOAuthAccountResponse struct {
	RedirectURL string `json:"redirect_url"`
}

// --- Health Responses ---

// HealthResponse is a response from a health check.
type HealthResponse struct {
	Status    string `json:"status"`
	Version   string `json:"version"`
	GoVersion string `json:"go_version"`
	Revision  string `json:"revision"`
	Dirty     bool   `json:"dirty"`
}

// --- User Responses ---

// ListUsersResponse is a response containing a list of users.
type ListUsersResponse struct {
	Users []UserResponse `json:"users"`
}

// --- API Response Types ---

// UserResponse is the API representation of a user.
type UserResponse struct {
	// SessionID identifies the current session when returning the authenticated caller; it is not a credential.
	SessionID       ksid.ID         `json:"session_id,omitzero"`
	ID              ksid.ID         `json:"id" jsonschema:"description=Unique user identifier"`
	Email           string          `json:"email" jsonschema:"description=User email address"`
	EmailVerified   bool            `json:"email_verified,omitzero" jsonschema:"description=Whether the email has been verified"`
	Name            string          `json:"name" jsonschema:"description=User display name"`
	IsGlobalAdmin   bool            `json:"is_global_admin,omitzero" jsonschema:"description=Whether user has server-wide administrative access"`
	HasPassword     bool            `json:"has_password,omitzero" jsonschema:"description=Whether user has a password set"`
	OAuthIdentities []OAuthIdentity `json:"oauth_identities,omitempty" jsonschema:"description=Linked OAuth provider accounts"`
	Settings        UserSettings    `json:"settings" jsonschema:"description=Global user preferences"`
	Created         apidto.Time     `json:"created" jsonschema:"description=Account creation Unix timestamp"`
	Modified        apidto.Time     `json:"modified" jsonschema:"description=Last modification Unix timestamp"`

	// Current context
	OrganizationID ksid.ID          `json:"organization_id,omitzero" jsonschema:"description=Active organization ID"`
	OrgRole        OrganizationRole `json:"org_role,omitempty" jsonschema:"description=Role in the active organization; in an organization member list, role in that organization"`
	WorkspaceID    ksid.ID          `json:"workspace_id,omitzero" jsonschema:"description=Active workspace ID"`
	WorkspaceName  string           `json:"workspace_name,omitempty" jsonschema:"description=Active workspace name"`
	WorkspaceRole  WorkspaceRole    `json:"workspace_role,omitempty" jsonschema:"description=Role in active workspace"`

	// All memberships
	Organizations []OrgMembershipResponse `json:"organizations,omitempty" jsonschema:"description=Organization memberships"`
	Workspaces    []WSMembershipResponse  `json:"workspaces,omitempty" jsonschema:"description=Workspace memberships"`
}

// OrgMembershipResponse is the API representation of an organization membership.
type OrgMembershipResponse struct {
	ID               ksid.ID          `json:"id" jsonschema:"description=Unique membership identifier"`
	UserID           ksid.ID          `json:"user_id" jsonschema:"description=User ID this membership belongs to"`
	OrganizationID   ksid.ID          `json:"organization_id" jsonschema:"description=Organization ID the user is a member of"`
	OrganizationName string           `json:"organization_name,omitempty" jsonschema:"description=Organization name"`
	Role             OrganizationRole `json:"role" jsonschema:"description=User role within the organization"`
	Created          apidto.Time      `json:"created" jsonschema:"description=Membership creation Unix timestamp"`
}

// WSMembershipResponse is the API representation of a workspace membership.
type WSMembershipResponse struct {
	ID             ksid.ID                     `json:"id" jsonschema:"description=Unique membership identifier"`
	UserID         ksid.ID                     `json:"user_id" jsonschema:"description=User ID this membership belongs to"`
	WorkspaceID    ksid.ID                     `json:"workspace_id" jsonschema:"description=Workspace ID the user is a member of"`
	WorkspaceName  string                      `json:"workspace_name,omitempty" jsonschema:"description=Workspace name"`
	OrganizationID ksid.ID                     `json:"organization_id" jsonschema:"description=Parent organization ID"`
	Role           WorkspaceRole               `json:"role" jsonschema:"description=User role within the workspace"`
	Settings       WorkspaceMembershipSettings `json:"settings" jsonschema:"description=User preferences within this workspace"`
	Created        apidto.Time                 `json:"created" jsonschema:"description=Membership creation Unix timestamp"`
}

// OrgInvitationResponse is the API representation of an organization invitation with an administrator-copyable link.
type OrgInvitationResponse struct {
	ID             ksid.ID          `json:"id" jsonschema:"description=Unique invitation identifier"`
	Email          string           `json:"email" jsonschema:"description=Email address of the invitee"`
	OrganizationID ksid.ID          `json:"organization_id" jsonschema:"description=Organization the user is invited to"`
	Role           OrganizationRole `json:"role" jsonschema:"description=Role assigned upon acceptance"`
	InvitedBy      ksid.ID          `json:"invited_by" jsonschema:"description=User ID who created the invitation"`
	ExpiresAt      apidto.Time      `json:"expires_at" jsonschema:"description=Invitation expiration Unix timestamp"`
	Created        apidto.Time      `json:"created" jsonschema:"description=Invitation creation Unix timestamp"`
	InviteURL      string           `json:"invite_url" jsonschema:"description=Copyable single-claim invitation link"`
}

// WSInvitationResponse is the API representation of a workspace invitation with an administrator-copyable link.
type WSInvitationResponse struct {
	ID          ksid.ID       `json:"id" jsonschema:"description=Unique invitation identifier"`
	Email       string        `json:"email" jsonschema:"description=Email address of the invitee"`
	WorkspaceID ksid.ID       `json:"workspace_id" jsonschema:"description=Workspace the user is invited to"`
	Role        WorkspaceRole `json:"role" jsonschema:"description=Role assigned upon acceptance"`
	InvitedBy   ksid.ID       `json:"invited_by" jsonschema:"description=User ID who created the invitation"`
	ExpiresAt   apidto.Time   `json:"expires_at" jsonschema:"description=Invitation expiration Unix timestamp"`
	Created     apidto.Time   `json:"created" jsonschema:"description=Invitation creation Unix timestamp"`
	InviteURL   string        `json:"invite_url" jsonschema:"description=Copyable single-claim invitation link"`
}

// OrganizationResponse is the API representation of an organization.
type OrganizationResponse struct {
	ID             ksid.ID              `json:"id" jsonschema:"description=Unique organization identifier"`
	Name           string               `json:"name" jsonschema:"description=Display name of the organization"`
	BillingEmail   string               `json:"billing_email,omitempty" jsonschema:"description=Primary billing contact (owner only)"`
	Quotas         OrganizationQuotas   `json:"quotas" jsonschema:"description=Resource limits for the organization"`
	Settings       OrganizationSettings `json:"settings" jsonschema:"description=Organization-wide configuration"`
	MemberCount    int                  `json:"member_count" jsonschema:"description=Number of members, excluding guests"`
	GuestCount     int                  `json:"guest_count" jsonschema:"description=Number of guests"`
	WorkspaceCount int                  `json:"workspace_count" jsonschema:"description=Number of workspaces"`
	Created        apidto.Time          `json:"created" jsonschema:"description=Organization creation Unix timestamp"`

	// ServerResourceLimits shows the server-imposed upper bound for each resource quota.
	// The organization's resource quotas cannot exceed these server-level limits.
	ServerResourceLimits ResourceQuotas `json:"server_resource_limits" jsonschema:"description=Server-imposed upper bounds for resource quotas"`
}

// WorkspaceResponse is the API representation of a workspace.
type WorkspaceResponse struct {
	ID             ksid.ID            `json:"id" jsonschema:"description=Unique workspace identifier"`
	OrganizationID ksid.ID            `json:"organization_id" jsonschema:"description=Parent organization ID"`
	Name           string             `json:"name" jsonschema:"description=Display name of the workspace"`
	Quotas         ResourceQuotas     `json:"quotas" jsonschema:"description=Resource limits for the workspace"`
	Settings       WorkspaceSettings  `json:"settings" jsonschema:"description=Workspace-wide configuration"`
	GitRemote      *GitRemoteResponse `json:"git_remote,omitempty" jsonschema:"description=Git remote configuration"`
	MemberCount    int                `json:"member_count" jsonschema:"description=Number of members"`
	Created        apidto.Time        `json:"created" jsonschema:"description=Workspace creation Unix timestamp"`

	// ParentResourceLimits shows the effective upper bound imposed by the server and organization.
	// The workspace's resource quotas cannot exceed these combined limits.
	// For each resource, it is the lower of the server and organization values; 0 admits no growth.
	ParentResourceLimits ResourceQuotas `json:"parent_resource_limits" jsonschema:"description=Effective upper bounds from server and organization layers (0=no growth)"`
}

// GitRemoteResponse is the API representation of a git remote.
type GitRemoteResponse struct {
	WorkspaceID     ksid.ID      `json:"workspace_id" jsonschema:"description=Workspace this remote belongs to"`
	URL             string       `json:"url" jsonschema:"description=Git repository URL"`
	Type            string       `json:"type" jsonschema:"description=Remote type (github/gitlab/custom)"`
	AuthType        string       `json:"auth_type" jsonschema:"description=Authentication method (token/ssh/github_app)"`
	InstallationID  int64        `json:"installation_id,omitzero" jsonschema:"description=GitHub App installation ID"`
	RepoOwner       string       `json:"repo_owner,omitempty" jsonschema:"description=Repository owner"`
	RepoName        string       `json:"repo_name,omitempty" jsonschema:"description=Repository name"`
	Branch          string       `json:"branch,omitempty" jsonschema:"description=Branch to sync"`
	SyncStatus      string       `json:"sync_status,omitempty" jsonschema:"description=Current sync status (idle/syncing/error/conflict)"`
	LastSyncFailure *SyncFailure `json:"last_sync_failure,omitempty" jsonschema:"description=Cause of the last failed sync"`
	Created         apidto.Time  `json:"created" jsonschema:"description=Remote creation Unix timestamp"`
	LastSync        apidto.Time  `json:"last_sync,omitzero" jsonschema:"description=Last synchronization Unix timestamp"`
}

// GitHubAppRepoResponse represents a GitHub repository from App installation.
type GitHubAppRepoResponse struct {
	FullName string `json:"full_name" jsonschema:"description=Full repository name (owner/repo)"`
	Owner    string `json:"owner" jsonschema:"description=Repository owner"`
	Name     string `json:"name" jsonschema:"description=Repository name"`
	Private  bool   `json:"private" jsonschema:"description=Whether the repository is private"`
	HTMLURL  string `json:"html_url" jsonschema:"description=URL to the repository on GitHub"`
}

// ListGitHubAppReposResponse is a response containing GitHub App repos.
type ListGitHubAppReposResponse struct {
	Repos []GitHubAppRepoResponse `json:"repos" jsonschema:"description=Available repositories"`
}

// GitSyncStatusResponse is a response containing sync status.
type GitSyncStatusResponse struct {
	SyncStatus      string       `json:"sync_status" jsonschema:"description=Current sync status (idle/syncing/error/conflict)"`
	LastSync        apidto.Time  `json:"last_sync,omitzero" jsonschema:"description=Last synchronization Unix timestamp"`
	LastSyncFailure *SyncFailure `json:"last_sync_failure,omitempty" jsonschema:"description=Cause of the last failed sync"`
}

// SyncFailure is the cause of a workspace's last failed Git sync. Code and
// Details explain it as an [Error] does; Output is diagnostics only.
type SyncFailure struct {
	Operation string         `json:"operation" jsonschema:"description=Failed sync operation (push/pull)"`
	Code      ErrorCode      `json:"code" jsonschema:"description=Error code that explains the failure"`
	Details   map[string]any `json:"details,omitempty" jsonschema:"description=Code-specific details, such as the quota resource and limit"`
	Output    string         `json:"output,omitempty" jsonschema:"description=Untranslated Git output of a remote or conflict failure"`
}

// GitHubAppInstallationResponse represents a GitHub App installation.
type GitHubAppInstallationResponse struct {
	ID      int64  `json:"id" jsonschema:"description=Installation ID"`
	Account string `json:"account" jsonschema:"description=GitHub account (user or org) name"`
}

// ListGitHubAppInstallationsResponse is a response containing GitHub App installations.
type ListGitHubAppInstallationsResponse struct {
	Installations []GitHubAppInstallationResponse `json:"installations" jsonschema:"description=Available installations"`
}

// GitHubAppAvailableResponse indicates whether GitHub App is configured.
type GitHubAppAvailableResponse struct {
	Available bool `json:"available" jsonschema:"description=Whether GitHub App is configured on the server"`
}

// NodeResponse is the API representation of a node.
type NodeResponse struct {
	Revision       string            `json:"revision,omitempty" jsonschema:"description=Canonical page content revision"`
	SchemaRevision string            `json:"schema_revision,omitempty" jsonschema:"description=Canonical table schema revision"`
	ID             ksid.ID           `json:"id" jsonschema:"description=Unique node identifier"`
	ParentID       ksid.ID           `json:"parent_id,omitzero" jsonschema:"description=Parent node ID for hierarchical structure"`
	Title          string            `json:"title" jsonschema:"description=Node title"`
	Content        string            `json:"content,omitempty" jsonschema:"description=Markdown content (Page part)"`
	Properties     []Property        `json:"properties,omitempty" jsonschema:"description=Schema (Table part)"`
	Views          []View            `json:"views,omitempty" jsonschema:"description=Saved view configurations (Table part)"`
	Created        apidto.Time       `json:"created" jsonschema:"description=Node creation Unix timestamp"`
	Modified       apidto.Time       `json:"modified" jsonschema:"description=Last modification Unix timestamp"`
	Tags           []string          `json:"tags,omitempty" jsonschema:"description=Node tags"`
	FaviconURL     string            `json:"favicon_url,omitempty" jsonschema:"description=Favicon URL"`
	Icon           string            `json:"icon,omitempty" jsonschema:"description=Page icon: emoji character or MDI icon name"`
	Cover          string            `json:"cover,omitempty" jsonschema:"description=Cover image asset filename"`
	HasPage        bool              `json:"has_page" jsonschema:"description=Whether node has page content (index.md exists)"`
	HasTable       bool              `json:"has_table" jsonschema:"description=Whether node has table content (metadata.json or a data.jsonl without index.md exists)"`
	HasChildren    bool              `json:"has_children,omitzero" jsonschema:"description=Whether node has child nodes"`
	Children       []NodeResponse    `json:"children,omitempty" jsonschema:"description=Nested nodes"`
	AssetURLs      map[string]string `json:"asset_urls,omitempty" jsonschema:"description=Map of asset filename to signed URL"`
	Backlinks      []BacklinkInfo    `json:"backlinks,omitempty" jsonschema:"description=Pages that link to this page"`
}

// GetPageResponse is a response containing page content.
type GetPageResponse struct {
	Revision string      `json:"revision" jsonschema:"description=Canonical page content revision"`
	ID       ksid.ID     `json:"id" jsonschema:"description=Node identifier"`
	Title    string      `json:"title" jsonschema:"description=Page title"`
	Content  string      `json:"content" jsonschema:"description=Markdown content"`
	Created  apidto.Time `json:"created" jsonschema:"description=Page creation Unix timestamp"`
	Modified apidto.Time `json:"modified" jsonschema:"description=Last modification Unix timestamp"`
}

// CreatePageResponse is a response from creating a page.
type CreatePageResponse struct {
	ID ksid.ID `json:"id" jsonschema:"description=New node identifier"`
}

// UpdatePageResponse is a response from updating a page.
type UpdatePageResponse struct {
	Node NodeResponse `json:"node" jsonschema:"description=Saved canonical snapshot captured inside the write transaction"`
}

// UpdatePageFrontmatterResponse is a response from updating a page's icon and cover.
type UpdatePageFrontmatterResponse struct {
	ID       ksid.ID     `json:"id" jsonschema:"description=Node identifier"`
	Modified apidto.Time `json:"modified" jsonschema:"description=Node revision after the update"`
}

// GetTableSchemaResponse is a response containing table schema.
type GetTableSchemaResponse struct {
	SchemaRevision string      `json:"schema_revision" jsonschema:"description=Revision of the table schema"`
	ID             ksid.ID     `json:"id" jsonschema:"description=Node identifier"`
	Title          string      `json:"title" jsonschema:"description=Table title"`
	Properties     []Property  `json:"properties" jsonschema:"description=Table schema"`
	Views          []View      `json:"views,omitempty" jsonschema:"description=Saved view configurations"`
	Created        apidto.Time `json:"created" jsonschema:"description=Table creation Unix timestamp"`
	Modified       apidto.Time `json:"modified" jsonschema:"description=Last modification Unix timestamp"`
}

// CreateTableUnderParentResponse is a response from creating a table under a parent.
type CreateTableUnderParentResponse struct {
	ID ksid.ID `json:"id" jsonschema:"description=New node identifier"`
}

// ListNodeChildrenResponse is a response containing children of a node.
type ListNodeChildrenResponse struct {
	Nodes []NodeResponse `json:"nodes" jsonschema:"description=Child nodes"`
}

// GetNodeTitlesResponse is a response containing a map of node IDs to titles.
type GetNodeTitlesResponse struct {
	Titles map[ksid.ID]string `json:"titles" jsonschema:"description=Map of node ID to title"`
}

// BacklinkInfo represents a page that links to this page.
type BacklinkInfo struct {
	NodeID ksid.ID `json:"node_id" jsonschema:"description=ID of the linking page"`
	Title  string  `json:"title" jsonschema:"description=Title of the linking page"`
}

// DataRecordResponse is the API representation of a data record.
type DataRecordResponse struct {
	Revision string         `json:"revision" jsonschema:"description=Canonical record revision"`
	ID       ksid.ID        `json:"id" jsonschema:"description=Unique record identifier"`
	Data     map[string]any `json:"data" jsonschema:"description=Record field values keyed by property name"`
	Created  apidto.Time    `json:"created" jsonschema:"description=Record creation Unix timestamp"`
	Modified apidto.Time    `json:"modified" jsonschema:"description=Last modification Unix timestamp"`
}

// --- Global Admin Responses ---

// AdminServerDetail contains server-wide dashboard data.
type AdminServerDetail struct {
	UserCount          int                 `json:"user_count" jsonschema:"description=Total number of users"`
	OrgCount           int                 `json:"org_count" jsonschema:"description=Total number of organizations"`
	WorkspaceCount     int                 `json:"workspace_count" jsonschema:"description=Total number of workspaces"`
	TotalStorage       int64               `json:"total_storage" jsonschema:"description=Total storage usage in bytes: every file in the data directory outside Git directories"`
	ActiveSessions     int                 `json:"active_sessions" jsonschema:"description=Number of active sessions"`
	Organizations      []AdminOrgDetail    `json:"organizations" jsonschema:"description=Organizations with workspace details"`
	RequestMetrics     AdminRequestMetrics `json:"request_metrics" jsonschema:"description=Request throughput metrics"`
	PooledStorageBytes int64               `json:"pooled_storage_bytes" jsonschema:"description=Logical workspace bytes that the server storage limit admits growth against"`
	DataDirectoryBytes int64               `json:"data_directory_bytes" jsonschema:"description=Raw size of the data directory, including Git history and staging"`
}

// AdminOrgDetail contains organization details for the admin dashboard.
type AdminOrgDetail struct {
	ID             ksid.ID                `json:"id" jsonschema:"description=Organization identifier"`
	Name           string                 `json:"name" jsonschema:"description=Organization name"`
	MemberCount    int                    `json:"member_count" jsonschema:"description=Number of members, excluding guests"`
	GuestCount     int                    `json:"guest_count" jsonschema:"description=Number of guests"`
	WorkspaceCount int                    `json:"workspace_count" jsonschema:"description=Number of workspaces"`
	Created        apidto.Time            `json:"created" jsonschema:"description=Creation timestamp"`
	Workspaces     []AdminWorkspaceDetail `json:"workspaces" jsonschema:"description=Workspace details"`
}

// AdminWorkspaceDetail contains workspace details for the admin dashboard.
type AdminWorkspaceDetail struct {
	ID           ksid.ID     `json:"id" jsonschema:"description=Workspace identifier"`
	OrgID        ksid.ID     `json:"org_id" jsonschema:"description=Parent organization ID"`
	Name         string      `json:"name" jsonschema:"description=Workspace name"`
	MemberCount  int         `json:"member_count" jsonschema:"description=Number of members"`
	PageCount    int         `json:"page_count" jsonschema:"description=Number of pages"`
	StorageBytes int64       `json:"storage_bytes" jsonschema:"description=Storage usage in bytes"`
	GitCommits   int         `json:"git_commits" jsonschema:"description=Number of git commits"`
	Created      apidto.Time `json:"created" jsonschema:"description=Creation timestamp"`
}

// AdminRequestMetrics contains request throughput metrics.
type AdminRequestMetrics struct {
	ServerStartTime apidto.Time     `json:"server_start_time" jsonschema:"description=Server start time"`
	Uptime          apidto.Duration `json:"uptime" jsonschema:"description=Server uptime"`
	AuthCount       int64           `json:"auth_count" jsonschema:"description=Total auth requests"`
	WriteCount      int64           `json:"write_count" jsonschema:"description=Total write requests"`
	ReadAuthCount   int64           `json:"read_auth_count" jsonschema:"description=Total authenticated read requests"`
	ReadUnauthCount int64           `json:"read_unauth_count" jsonschema:"description=Total unauthenticated read requests"`
}

// --- Notion Import Responses ---

// NotionImportResponse is a response from starting a Notion import.
type NotionImportResponse struct {
	WorkspaceID   ksid.ID `json:"workspace_id" jsonschema:"description=ID of the created workspace"`
	WorkspaceName string  `json:"workspace_name" jsonschema:"description=Name of the created workspace"`
	Status        string  `json:"status" jsonschema:"description=Import status (running)"`
}

// NotionImportStatusResponse is a response containing import status.
type NotionImportStatusResponse struct {
	Status    string          `json:"status" jsonschema:"description=Import status: idle, running, completed, failed, cancelled"`
	Progress  int             `json:"progress" jsonschema:"description=Number of items processed so far"`
	Total     int             `json:"total" jsonschema:"description=Total number of items to process"`
	Message   string          `json:"message,omitempty" jsonschema:"description=Current progress message or error"`
	Pages     int             `json:"pages,omitzero" jsonschema:"description=Number of pages imported"`
	Databases int             `json:"databases,omitzero" jsonschema:"description=Number of databases imported"`
	Records   int             `json:"records,omitzero" jsonschema:"description=Number of records imported"`
	Assets    int             `json:"assets,omitzero" jsonschema:"description=Number of assets imported"`
	Errors    int             `json:"errors,omitzero" jsonschema:"description=Number of errors encountered"`
	Duration  apidto.Duration `json:"duration,omitzero" jsonschema:"description=Import duration"`
}

// --- Server Config Responses ---

// SMTPConfigResponse contains SMTP configuration for the response (password masked).
type SMTPConfigResponse struct {
	Host     string `json:"host" jsonschema:"description=SMTP server hostname"`
	Port     int32  `json:"port" jsonschema:"description=SMTP server port"`
	Username string `json:"username" jsonschema:"description=SMTP username"`
	From     string `json:"from" jsonschema:"description=Sender email address"`
}

// QuotasConfigResponse contains quota configuration for the response.
type QuotasConfigResponse struct {
	ResourceQuotas

	MaxRequestBodyBytes   int64 `json:"max_request_body_bytes" jsonschema:"description=Maximum HTTP request body size in bytes"`
	MaxSessionsPerUser    int   `json:"max_sessions_per_user" jsonschema:"description=Maximum active sessions per user"`
	MaxOrganizations      int   `json:"max_organizations" jsonschema:"description=Maximum total organizations"`
	MaxWorkspaces         int   `json:"max_workspaces" jsonschema:"description=Maximum total workspaces"`
	MaxUsers              int   `json:"max_users" jsonschema:"description=Maximum total users"`
	MaxTotalStorageBytes  int64 `json:"max_total_storage_bytes" jsonschema:"description=Maximum total storage in bytes"`
	MaxEgressBandwidthBps int64 `json:"max_egress_bandwidth_bps" jsonschema:"description=Maximum egress bandwidth in bytes per second (0=unlimited)"`
}

// RateLimitsConfigResponse contains rate limit configuration for the response.
type RateLimitsConfigResponse struct {
	AuthRatePerMin       int `json:"auth_rate_per_min" jsonschema:"description=Auth requests per minute (0=unlimited)"`
	WriteRatePerMin      int `json:"write_rate_per_min" jsonschema:"description=Write requests per minute (0=unlimited)"`
	ReadAuthRatePerMin   int `json:"read_auth_rate_per_min" jsonschema:"description=Authenticated read requests per minute (0=unlimited)"`
	ReadUnauthRatePerMin int `json:"read_unauth_rate_per_min" jsonschema:"description=Unauthenticated read requests per minute (0=unlimited)"`
}

// ServerConfigResponse is a response containing server configuration.
type ServerConfigResponse struct {
	SMTP       SMTPConfigResponse       `json:"smtp" jsonschema:"description=SMTP configuration (password masked)"`
	Quotas     QuotasConfigResponse     `json:"quotas" jsonschema:"description=Server quotas"`
	RateLimits RateLimitsConfigResponse `json:"rate_limits" jsonschema:"description=Rate limiting configuration"`
}

// --- Notification Responses ---

// ListNotificationsResponse is a response containing paginated notifications.
type ListNotificationsResponse struct {
	Notifications []NotificationDTO `json:"notifications"`
	Total         int               `json:"total"`
	UnreadCount   int               `json:"unread_count"`
}

// UnreadCountResponse returns the unread notification count.
type UnreadCountResponse struct {
	Count int `json:"count"`
}

// VAPIDKeyResponse returns the server's VAPID public key.
type VAPIDKeyResponse struct {
	PublicKey string `json:"public_key"`
}

// OrgInvitationInfoResponse describes a token-selected organization grant.
type OrgInvitationInfoResponse struct {
	Email            string           `json:"email" jsonschema:"description=Required verified recipient; empty permits any authenticated claimant"`
	Role             OrganizationRole `json:"role"`
	OrganizationID   ksid.ID          `json:"organization_id"`
	OrganizationName string           `json:"organization_name"`
	ExpiresAt        apidto.Time      `json:"expires_at"`
}

// WSInvitationInfoResponse describes a token-selected workspace grant.
type WSInvitationInfoResponse struct {
	Email            string        `json:"email" jsonschema:"description=Required verified recipient; empty permits any authenticated claimant"`
	Role             WorkspaceRole `json:"role"`
	OrganizationID   ksid.ID       `json:"organization_id"`
	OrganizationName string        `json:"organization_name"`
	WorkspaceID      ksid.ID       `json:"workspace_id"`
	WorkspaceName    string        `json:"workspace_name"`
	ExpiresAt        apidto.Time   `json:"expires_at"`
}
