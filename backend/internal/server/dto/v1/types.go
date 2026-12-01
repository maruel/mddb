// Defines shared data types and enums for the API.

package dto

import (
	"errors"

	"github.com/maruel/apisdkgen/apitime"
	"github.com/maruel/ksid"
)

// PropertyType represents the type of a table property.
type PropertyType string

const (
	// Primitive types.

	// PropertyTypeText stores plain text values.
	PropertyTypeText PropertyType = "text"
	// PropertyTypeNumber stores numeric values (integer or float).
	PropertyTypeNumber PropertyType = "number"
	// PropertyTypeCheckbox stores boolean values.
	PropertyTypeCheckbox PropertyType = "checkbox"
	// PropertyTypeDate stores ISO8601 date strings.
	PropertyTypeDate PropertyType = "date"

	// Enumerated types (with predefined options).

	// PropertyTypeSelect stores a single selection from predefined options.
	PropertyTypeSelect PropertyType = "select"
	// PropertyTypeMultiSelect stores multiple selections from predefined options.
	PropertyTypeMultiSelect PropertyType = "multi_select"

	// Reference types.

	// PropertyTypeUser stores a reference to a workspace member by user ID.
	PropertyTypeUser PropertyType = "user"

	// Validated text types.

	// PropertyTypeURL stores URLs with validation.
	PropertyTypeURL PropertyType = "url"
	// PropertyTypeEmail stores email addresses with validation.
	PropertyTypeEmail PropertyType = "email"
	// PropertyTypePhone stores phone numbers with validation.
	PropertyTypePhone PropertyType = "phone"
)

// SelectOption represents an option for select/multi_select properties.
type SelectOption struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// Property represents a table column with its configuration.
type Property struct {
	Name     string       `json:"name"`
	Type     PropertyType `json:"type"`
	Required bool         `json:"required,omitzero"`

	// Options contains the allowed values for select and multi_select properties.
	// Each option has an ID (used in storage), name (display), and optional color.
	Options []SelectOption `json:"options,omitempty"`
}

// OrganizationRole defines the role of a user within an organization.
type OrganizationRole string

const (
	// OrgRoleOwner has full control including billing.
	OrgRoleOwner OrganizationRole = "org:owner"
	// OrgRoleAdmin can manage workspaces and members.
	OrgRoleAdmin OrganizationRole = "org:admin"
	// OrgRoleMember can only access granted workspaces.
	OrgRoleMember OrganizationRole = "org:member"
	// OrgRoleGuest joined through a workspace invitation from outside the
	// organization. It accesses only granted workspaces, at most as an editor.
	OrgRoleGuest OrganizationRole = "org:guest"
)

// WorkspaceRole defines the permissions for a user within a workspace.
type WorkspaceRole string

const (
	// WSRoleAdmin has full workspace control.
	WSRoleAdmin WorkspaceRole = "ws:admin"
	// WSRoleEditor can create and modify content.
	WSRoleEditor WorkspaceRole = "ws:editor"
	// WSRoleViewer can only read content.
	WSRoleViewer WorkspaceRole = "ws:viewer"
)

// UserSettings represents global user preferences.
type UserSettings struct {
	Theme                string   `json:"theme" jsonschema:"description=UI theme preference (light/dark/system)"`
	Language             string   `json:"language" jsonschema:"description=Preferred language code (en/fr/etc)"`
	LastActiveWorkspaces []string `json:"last_active_workspaces,omitempty" jsonschema:"description=Recently used workspace IDs in LRU order (most recent first)"`
}

// OAuthProvider represents a supported OAuth2 provider.
type OAuthProvider string

const (
	// OAuthProviderGoogle represents Google OAuth.
	OAuthProviderGoogle OAuthProvider = "google"
	// OAuthProviderMicrosoft represents Microsoft OAuth.
	OAuthProviderMicrosoft OAuthProvider = "microsoft"
	// OAuthProviderGitHub represents GitHub OAuth.
	OAuthProviderGitHub OAuthProvider = "github"
)

// OAuthIdentity represents a link between a local user and an OAuth2 provider.
type OAuthIdentity struct {
	Provider   OAuthProvider `json:"provider" jsonschema:"description=OAuth provider name (google/microsoft/github)"`
	ProviderID string        `json:"provider_id" jsonschema:"description=User ID at the OAuth provider"`
	Email      string        `json:"email" jsonschema:"description=Email address from OAuth provider"`
	AvatarURL  string        `json:"avatar_url,omitempty" jsonschema:"description=Profile picture URL from OAuth provider"`
	LastLogin  apitime.Time  `json:"last_login" jsonschema:"description=Last login Unix timestamp via this provider"`
}

// WorkspaceMembershipSettings represents user preferences within a specific workspace.
type WorkspaceMembershipSettings struct {
	Notifications bool `json:"notifications" jsonschema:"description=Whether notifications are enabled"`
}

// ResourceQuotas defines per-workspace content limits shared by server, org, and workspace layers.
// At org and workspace layers: -1 means "inherit from parent", 0 means "disabled", positive means a limit.
// At server layer all fields must be strictly positive.
type ResourceQuotas struct {
	MaxPages              int   `json:"max_pages" jsonschema:"description=Maximum pages per workspace (-1=inherit, 0=disabled, positive=limit)"`
	MaxStorageBytes       int64 `json:"max_storage_bytes" jsonschema:"description=Maximum storage per workspace in bytes (-1=inherit, 0=disabled, positive=limit)"`
	MaxRecordsPerTable    int   `json:"max_records_per_table" jsonschema:"description=Maximum records per table (-1=inherit, 0=disabled, positive=limit)"`
	MaxAssetSizeBytes     int64 `json:"max_asset_size_bytes" jsonschema:"description=Maximum single asset file size in bytes (-1=inherit, 0=disabled, positive=limit)"`
	MaxTablesPerWorkspace int   `json:"max_tables_per_workspace" jsonschema:"description=Maximum tables per workspace (-1=inherit, 0=disabled, positive=limit)"`
	MaxColumnsPerTable    int   `json:"max_columns_per_table" jsonschema:"description=Maximum columns per table (-1=inherit, 0=disabled, positive=limit)"`
}

// Validate checks that all resource quota values are valid for org/workspace layers.
// -1 (inherit), 0 (disabled), and positive values are accepted. Values below -1 are invalid.
// The prefix is prepended to field names in error messages (e.g., "quotas").
func (q *ResourceQuotas) Validate(prefix string) error {
	if prefix != "" {
		prefix += "."
	}
	if q.MaxPages < -1 {
		return InvalidField(prefix+"max_pages", "must be -1 (inherit), 0 (disabled), or positive")
	}
	if q.MaxStorageBytes < -1 {
		return InvalidField(prefix+"max_storage_bytes", "must be -1 (inherit), 0 (disabled), or positive")
	}
	if q.MaxRecordsPerTable < -1 {
		return InvalidField(prefix+"max_records_per_table", "must be -1 (inherit), 0 (disabled), or positive")
	}
	if q.MaxAssetSizeBytes < -1 {
		return InvalidField(prefix+"max_asset_size_bytes", "must be -1 (inherit), 0 (disabled), or positive")
	}
	if q.MaxTablesPerWorkspace < -1 {
		return InvalidField(prefix+"max_tables_per_workspace", "must be -1 (inherit), 0 (disabled), or positive")
	}
	if q.MaxColumnsPerTable < -1 {
		return InvalidField(prefix+"max_columns_per_table", "must be -1 (inherit), 0 (disabled), or positive")
	}
	return nil
}

// OrganizationQuotas defines limits for an organization.
type OrganizationQuotas struct {
	ResourceQuotas

	MaxWorkspacesPerOrg    int   `json:"max_workspaces_per_org" jsonschema:"description=Maximum number of workspaces in this org"`
	MaxMembersPerOrg       int   `json:"max_members_per_org" jsonschema:"description=Maximum members at org level, excluding guests"`
	MaxGuestsPerOrg        int   `json:"max_guests_per_org,omitzero" jsonschema:"description=Maximum guests at org level; 0 or omitted admits none"`
	MaxMembersPerWorkspace int   `json:"max_members_per_workspace" jsonschema:"description=Maximum members per workspace"`
	MaxTotalStorageBytes   int64 `json:"max_total_storage_bytes" jsonschema:"description=Total storage across all workspaces in bytes"`
}

// OrganizationSettings represents organization-wide settings.
type OrganizationSettings struct {
	DefaultWorkspaceQuotas      ResourceQuotas `json:"default_workspace_quotas" jsonschema:"description=Default quotas for new workspaces"`
	GuestInvitesByOrgAdminsOnly bool           `json:"guest_invites_by_org_admins_only,omitzero" jsonschema:"description=Only organization administrators invite guests; otherwise workspace administrators can"`
}

// WorkspaceSettings represents workspace-wide settings.
type WorkspaceSettings struct {
	AllowedDomains []string `json:"allowed_domains,omitempty" jsonschema:"description=Additional email domain restrictions"`
	PublicAccess   bool     `json:"public_access" jsonschema:"description=Whether content is publicly accessible"`
	GitAutoPush    bool     `json:"git_auto_push" jsonschema:"description=Automatically push changes to remote"`
}

// Commit represents a commit in git history.
type Commit struct {
	Hash        string       `json:"hash"`
	Message     string       `json:"message"`
	AuthorName  string       `json:"author_name"`
	AuthorEmail string       `json:"author_email"`
	Timestamp   apitime.Time `json:"timestamp"`
}

// SearchResult represents a single search result.
type SearchResult struct {
	Type     string            `json:"type"` // "page" or "record"
	NodeID   string            `json:"node_id"`
	RecordID string            `json:"record_id,omitempty"`
	Title    string            `json:"title"`
	Snippet  string            `json:"snippet"`
	Score    float64           `json:"score"`
	Matches  map[string]string `json:"matches"`
	Modified apitime.Time      `json:"modified"`
}

// --- View Types ---

// View represents a saved table view configuration.
type View struct {
	Revision string       `json:"revision" jsonschema:"description=Canonical view revision"`
	ID       ksid.ID      `json:"id" jsonschema:"description=Unique view identifier"`
	Name     string       `json:"name" jsonschema:"description=View display name"`
	Type     ViewType     `json:"type" jsonschema:"description=View layout type (table/board/gallery/list/calendar)"`
	Default  bool         `json:"default,omitzero" jsonschema:"description=Whether this is the default view"`
	Columns  []ViewColumn `json:"columns,omitempty" jsonschema:"description=Column visibility and ordering"`
	Filters  []Filter     `json:"filters,omitempty" jsonschema:"description=Filter conditions"`
	Sorts    []Sort       `json:"sorts,omitempty" jsonschema:"description=Sort order"`
	Groups   []Group      `json:"groups,omitempty" jsonschema:"description=Grouping configuration"`
}

// ViewType defines the layout type for a view.
type ViewType string

// Validate returns an error if the view type is not a known valid value.
func (v ViewType) Validate() error {
	switch v {
	case ViewTypeTable, ViewTypeBoard, ViewTypeGallery, ViewTypeList, ViewTypeCalendar:
		return nil
	}
	return errors.New("must be one of: table, board, gallery, list, calendar")
}

const (
	// ViewTypeTable displays records in a spreadsheet-like table.
	ViewTypeTable ViewType = "table"
	// ViewTypeBoard displays records in a kanban board grouped by a property.
	ViewTypeBoard ViewType = "board"
	// ViewTypeGallery displays records as cards in a grid.
	ViewTypeGallery ViewType = "gallery"
	// ViewTypeList displays records in a simple list.
	ViewTypeList ViewType = "list"
	// ViewTypeCalendar displays records on a calendar by date property.
	ViewTypeCalendar ViewType = "calendar"
)

// ViewColumn defines the visibility and width of a property column.
type ViewColumn struct {
	Property string `json:"property" jsonschema:"description=Property name to display"`
	Width    int    `json:"width,omitzero" jsonschema:"description=Column width in pixels"`
	Visible  bool   `json:"visible" jsonschema:"description=Whether the column is visible"`
}

// Filter defines a condition for filtering records.
type Filter struct {
	Property string   `json:"property,omitempty" jsonschema:"description=Property name to filter on"`
	Operator FilterOp `json:"operator,omitempty" jsonschema:"description=Filter operator"`
	Value    any      `json:"value,omitzero" jsonschema:"description=Value to compare against"`
	And      []Filter `json:"and,omitempty" jsonschema:"description=All conditions must match (AND)"`
	Or       []Filter `json:"or,omitempty" jsonschema:"description=Any condition must match (OR)"`
}

// FilterOp defines the comparison operator for a filter.
type FilterOp string

// Validate returns an error if the filter operator is not a known valid value.
func (f FilterOp) Validate() error {
	switch f {
	case FilterOpEquals, FilterOpNotEquals, FilterOpContains, FilterOpNotContains,
		FilterOpStartsWith, FilterOpEndsWith, FilterOpGreaterThan, FilterOpLessThan,
		FilterOpGreaterEqual, FilterOpLessEqual, FilterOpIsEmpty, FilterOpIsNotEmpty:
		return nil
	}
	return errors.New("invalid operator: " + string(f))
}

const (
	// FilterOpEquals matches if value equals the filter value.
	FilterOpEquals FilterOp = "equals"
	// FilterOpNotEquals matches if value does not equal the filter value.
	FilterOpNotEquals FilterOp = "not_equals"
	// FilterOpContains matches if value contains the filter value (text).
	FilterOpContains FilterOp = "contains"
	// FilterOpNotContains matches if value does not contain the filter value.
	FilterOpNotContains FilterOp = "not_contains"
	// FilterOpStartsWith matches if value starts with the filter value.
	FilterOpStartsWith FilterOp = "starts_with"
	// FilterOpEndsWith matches if value ends with the filter value.
	FilterOpEndsWith FilterOp = "ends_with"
	// FilterOpGreaterThan matches if value is greater than the filter value.
	FilterOpGreaterThan FilterOp = "gt"
	// FilterOpLessThan matches if value is less than the filter value.
	FilterOpLessThan FilterOp = "lt"
	// FilterOpGreaterEqual matches if value is greater than or equal to the filter value.
	FilterOpGreaterEqual FilterOp = "gte"
	// FilterOpLessEqual matches if value is less than or equal to the filter value.
	FilterOpLessEqual FilterOp = "lte"
	// FilterOpIsEmpty matches if value is empty/null.
	FilterOpIsEmpty FilterOp = "is_empty"
	// FilterOpIsNotEmpty matches if value is not empty/null.
	FilterOpIsNotEmpty FilterOp = "is_not_empty"
)

// Sort defines the sort order for a property.
type Sort struct {
	Property  string  `json:"property" jsonschema:"description=Property name to sort by"`
	Direction SortDir `json:"direction" jsonschema:"description=Sort direction (asc/desc)"`
}

// SortDir defines the sort direction.
type SortDir string

const (
	// SortAsc sorts in ascending order (A-Z, 0-9, oldest-newest).
	SortAsc SortDir = "asc"
	// SortDesc sorts in descending order (Z-A, 9-0, newest-oldest).
	SortDesc SortDir = "desc"
)

// Group defines how to group records by a property.
type Group struct {
	Property string `json:"property" jsonschema:"description=Property name to group by"`
	Hidden   []any  `json:"hidden,omitempty" jsonschema:"description=Group values to hide"`
}

// --- SSE Event Types ---

// EventType identifies the kind of workspace event sent via SSE.
type EventType string

const (
	// EventNodeCreated is sent when a new node (page or table) is created.
	EventNodeCreated EventType = "node_created"
	// EventNodeUpdated is sent when a node's content or title changes.
	EventNodeUpdated EventType = "node_updated"
	// EventNodeDeleted is sent when a node is removed.
	EventNodeDeleted EventType = "node_deleted"
	// EventNodeMoved is sent when a node is moved to a new parent.
	EventNodeMoved EventType = "node_moved"
	// EventRecordsChanged is sent when a table record is created, updated, or deleted.
	EventRecordsChanged EventType = "records_changed"
	// EventTableUpdated is sent when a table schema or view changes.
	EventTableUpdated EventType = "table_updated"
	// EventResync requires an authorized refresh after an event delivery gap.
	EventResync EventType = "resync"
)

// EventAspect identifies a changed projection independently of canonical CAS.
type EventAspect string

// Committed projection effects used for selective invalidation.
const (
	EventAspectAssets    EventAspect = "assets"
	EventAspectBody      EventAspect = "body"
	EventAspectCatalog   EventAspect = "catalog"
	EventAspectHierarchy EventAspect = "hierarchy"
	EventAspectMetadata  EventAspect = "metadata"
	EventAspectRecords   EventAspect = "records"
	EventAspectSchema    EventAspect = "schema"
	EventAspectSummary   EventAspect = "summary"
)

// WorkspaceEvent is the unnamed message of the workspace event stream: a
// real-time workspace update.
type WorkspaceEvent struct {
	// SummaryParents identifies at most two listings whose returned child summaries
	// may change HasChildren after a committed hierarchy mutation.
	SummaryParents []ksid.ID `json:"summary_parents,omitempty"`

	// Revision identifies canonical title/body CAS, not full resource freshness.
	Revision string `json:"revision,omitempty"`
	// ChangeID is the opaque stream cursor after this change, not a read
	// snapshot revision. A client that reopens the stream passes the latest one
	// as the cursor query parameter to resume. A delivery gap requires
	// resynchronization.
	ChangeID    string        `json:"change_id,omitempty"`
	Aspects     []EventAspect `json:"aspects,omitempty"`
	ParentID    ksid.ID       `json:"parent_id,omitzero"`
	AffectedIDs []ksid.ID     `json:"affected_ids,omitempty"`
	OldParentID ksid.ID       `json:"old_parent_id,omitzero"`
	Type        EventType     `json:"type"`
	NodeID      ksid.ID       `json:"node_id"`
	RecordID    ksid.ID       `json:"record_id,omitzero"`
	ActorID     ksid.ID       `json:"actor_id"`
	Modified    apitime.Time  `json:"modified"`
	// RequestID correlates a change with an individual HTTP write, not authorization.
	RequestID string `json:"request_id,omitempty"`
}

// ServerEvent is the "server" event that opens every workspace event stream.
type ServerEvent struct {
	// Revision identifies the server binary; a changed value on reconnect means
	// the server was upgraded and the client should reload.
	Revision string `json:"revision"`
	// HeartbeatInterval is the period of the stream's heartbeat events. A
	// client that hears nothing for several periods can replace the stream.
	HeartbeatInterval apitime.Duration `json:"heartbeat_interval"`
	// ChangeID is the opaque cursor the stream starts after. Until a workspace
	// event brings a later one, a reopened stream resumes from it.
	ChangeID string `json:"change_id"`
	// Resumed reports that the stream replays every change after the requested
	// cursor. When false, the client may have missed changes and must refresh
	// its state over REST; a stream opened without a cursor is never resumed.
	Resumed bool `json:"resumed"`
}

// --- Notification Types ---

// NotificationDTO is the API representation of a notification.
type NotificationDTO struct {
	ID         ksid.ID      `json:"id" jsonschema:"description=Unique notification identifier"`
	Type       string       `json:"type" jsonschema:"description=Notification type (org_invite, ws_invite, member_joined, member_removed, page_mention, page_edited)"`
	Title      string       `json:"title" jsonschema:"description=Human-readable summary"`
	Body       string       `json:"body,omitempty" jsonschema:"description=Optional detail text"`
	ResourceID string       `json:"resource_id,omitempty" jsonschema:"description=Related resource identifier"`
	ActorID    ksid.ID      `json:"actor_id,omitzero" jsonschema:"description=User who triggered the notification"`
	ActorName  string       `json:"actor_name,omitempty" jsonschema:"description=Display name of actor"`
	Read       bool         `json:"read" jsonschema:"description=Whether the notification has been read"`
	CreatedAt  apitime.Time `json:"created_at" jsonschema:"description=Creation timestamp"`
}

// ChannelSetDTO indicates which delivery channels are enabled.
type ChannelSetDTO struct {
	Email bool `json:"email" jsonschema:"description=Email delivery enabled"`
	Web   bool `json:"web" jsonschema:"description=Web push delivery enabled"`
}

// NotificationPrefsDTO holds user notification preferences.
type NotificationPrefsDTO struct {
	Defaults  map[string]ChannelSetDTO `json:"defaults" jsonschema:"description=Default channels per notification type"`
	Overrides map[string]ChannelSetDTO `json:"overrides" jsonschema:"description=User overrides per notification type"`
}
