// Defines API request payloads and validation logic.

package dto

import (
	"encoding/hex"
	"net/mail"
	"strconv"
	"strings"
	"unicode"

	"github.com/maruel/ksid"
)

const (
	// DefaultPageLimit is the default number of items returned per page.
	DefaultPageLimit = 50
	// MaxPageLimit is the maximum number of items allowed per page.
	MaxPageLimit = 1000
	// MaxVersionsLimit is the maximum number of version history entries.
	MaxVersionsLimit = 1000
)

// validatePagination checks offset/limit bounds and applies defaults.
func validatePagination(offset, limit *int, defaultLimit, maxLimit int) error {
	if *offset < 0 {
		return InvalidField("offset", "must be >= 0")
	}
	if *limit < 0 {
		return InvalidField("limit", "must be >= 0")
	}
	if *limit == 0 {
		*limit = defaultLimit
	} else if *limit > maxLimit {
		*limit = maxLimit
	}
	return nil
}

// validateEmail checks if the email has valid format.
func validateEmail(email string) error {
	if email == "" {
		return MissingField("email")
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return InvalidField("email", "invalid email format")
	}
	return nil
}

// validateFilters validates a slice of filters recursively.
func validateFilters(filters []Filter) error {
	seen := make(map[string]struct{})
	for i, f := range filters {
		if err := validateFilter(&f, i); err != nil {
			return err
		}
		// Check for duplicate properties at the same level
		if f.Property != "" {
			if _, ok := seen[f.Property]; ok {
				return InvalidField("filters", "duplicate property: "+f.Property)
			}
			seen[f.Property] = struct{}{}
		}
	}
	return nil
}

// validateFilter validates a single filter and its nested filters.
func validateFilter(f *Filter, index int) error {
	// A filter must have either a property+operator or nested And/Or conditions
	hasLeaf := f.Property != "" || f.Operator != ""
	hasNested := len(f.And) > 0 || len(f.Or) > 0

	if hasLeaf {
		if f.Property == "" {
			return InvalidField("filters", "filter at index "+strconv.Itoa(index)+" has operator but no property")
		}
		if f.Operator == "" {
			return InvalidField("filters", "filter at index "+strconv.Itoa(index)+" has property but no operator")
		}
		if err := f.Operator.Validate(); err != nil {
			return InvalidField("filters["+strconv.Itoa(index)+"].operator", err.Error())
		}
	}

	// Validate nested filters
	if err := validateFilters(f.And); err != nil {
		return err
	}
	if err := validateFilters(f.Or); err != nil {
		return err
	}

	// Must have at least one condition
	if !hasLeaf && !hasNested {
		return InvalidField("filters", "filter at index "+strconv.Itoa(index)+" has no condition")
	}

	return nil
}

// validateSorts validates a slice of sorts.
func validateSorts(sorts []Sort) error {
	seen := make(map[string]struct{})
	for i, s := range sorts {
		if s.Property == "" {
			return InvalidField("sorts", "sort at index "+strconv.Itoa(i)+" missing property")
		}
		if s.Direction != SortAsc && s.Direction != SortDesc {
			return InvalidField("sorts", "sort at index "+strconv.Itoa(i)+" has invalid direction: "+string(s.Direction))
		}
		if _, ok := seen[s.Property]; ok {
			return InvalidField("sorts", "duplicate property: "+s.Property)
		}
		seen[s.Property] = struct{}{}
	}
	return nil
}

// validatePassword checks password meets requirements.
// Requires 8-1024 characters with at least one letter and one digit.
func validatePassword(password string) error {
	if password == "" {
		return MissingField("password")
	}
	if len(password) < 8 {
		return InvalidField("password", "must be at least 8 characters")
	}
	if len(password) > 1024 {
		return InvalidField("password", "must be at most 1024 characters")
	}
	var hasLetter, hasDigit bool
	for _, r := range password {
		if unicode.IsLetter(r) {
			hasLetter = true
		}
		if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return InvalidField("password", "must contain at least one letter and one digit")
	}
	return nil
}

// --- Auth ---

// LoginRequest is a request to log in.
type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// Validate validates the login request fields.
func (r *LoginRequest) Validate() error {
	if err := validateEmail(r.Email); err != nil {
		return err
	}
	if r.Password == "" {
		return MissingField("password")
	}
	return nil
}

// RegisterRequest is a request to register a new user.
type RegisterRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Name     string `json:"name"`
}

// Validate validates the register request fields.
func (r *RegisterRequest) Validate() error {
	if err := validateEmail(r.Email); err != nil {
		return err
	}
	if err := validatePassword(r.Password); err != nil {
		return err
	}
	if r.Name == "" {
		return MissingField("name")
	}
	return nil
}

// GetMeRequest is a request to get current user info.
type GetMeRequest struct{}

// Validate is a no-op for GetMeRequest.
func (r *GetMeRequest) Validate() error {
	return nil
}

// GetSessionRequest is a request to read the browser's session, if any.
type GetSessionRequest struct{}

// Validate is a no-op for GetSessionRequest.
func (r *GetSessionRequest) Validate() error {
	return nil
}

// --- Node Content (Page) ---

// CreatePageRequest is a request to create a page under a parent node.
// The parent ID is in the path ({id}); use "0" for root.
type CreatePageRequest struct {
	WsID              ksid.ID `path:"wsID" json:"-"`
	ParentID          ksid.ID `path:"id" json:"-"` // Parent node ID; 0 = root
	Title             string  `json:"title"`
	Content           string  `json:"content,omitempty"`
	EnsureRootIfEmpty bool    `json:"ensure_root_if_empty,omitzero"`
}

// Validate validates the create page request fields.
func (r *CreatePageRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ParentID can be zero (root)
	if r.EnsureRootIfEmpty && !r.ParentID.IsZero() {
		return InvalidField("ensure_root_if_empty", "requires a root parent")
	}
	if r.Title == "" {
		return MissingField("title")
	}
	return nil
}

// GetPageRequest is a request to get a page's content.
type GetPageRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
	ID   ksid.ID `path:"id" json:"-"`
}

// Validate validates the get page request fields.
func (r *GetPageRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ID can be zero (root)
	return nil
}

// UpdateVoiceFocusRequest publishes a validated selection for one conversation.
type UpdateVoiceFocusRequest struct {
	WsID    ksid.ID `path:"wsID" json:"-"`
	Session string  `json:"openai/session"`
	NodeID  ksid.ID `json:"nodeId"`
	Version uint64  `json:"version"`
	// BrowserSelection reserves focus for the validated screen selection.
	BrowserSelection bool `json:"browserSelection,omitzero"`
	// Release clears this publisher's focus and relinquishes screen ownership.
	Release bool `json:"release,omitzero"`
}

// Validate checks the conversation identity and workspace scope.
func (r *UpdateVoiceFocusRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.Session == "" || strings.TrimSpace(r.Session) != r.Session || len(r.Session) > 256 {
		return InvalidField("openai/session", "must contain 1 to 256 bytes")
	}
	if r.Release && (!r.NodeID.IsZero() || r.BrowserSelection) {
		return InvalidField("release", "requires an empty node and no browser selection")
	}
	return nil
}

// UpdatePageRequest is a request to update a page's content.
type UpdatePageRequest struct {
	ExpectedRevision string  `json:"expected_revision"`
	WsID             ksid.ID `path:"wsID" json:"-"`
	ID               ksid.ID `path:"id" json:"-"`
	Title            string  `json:"title"`
	Content          string  `json:"content"`
}

// Validate validates the update page request fields.
func (r *UpdatePageRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ID can be zero (root)
	if r.Title == "" {
		return MissingField("title")
	}
	return validateRevision(r.ExpectedRevision)
}

// AppendPageRequest appends markdown against a previously read content revision.
type AppendPageRequest struct {
	WsID             ksid.ID `path:"wsID" json:"-"`
	ID               ksid.ID `path:"id" json:"-"`
	Content          string  `json:"content"`
	ExpectedRevision string  `json:"expected_revision"`
}

// Validate validates the append request.
func (r *AppendPageRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if strings.TrimSpace(r.Content) == "" {
		return MissingField("content")
	}
	return validateRevision(r.ExpectedRevision)
}

func validateRevision(revision string) error {
	return validateNamedRevision("expected_revision", revision)
}

func validateNamedRevision(name, revision string) error {
	if revision == "" {
		return MissingField(name)
	}
	if len(revision) != 64 {
		return InvalidField(name, "must be a SHA256 revision")
	}
	if _, err := hex.DecodeString(revision); err != nil {
		return InvalidField(name, "must be a SHA256 revision")
	}
	return nil
}

// UpdatePageFrontmatterRequest is a request to update a page's icon and cover image.
// Pass an empty string to clear a field.
type UpdatePageFrontmatterRequest struct {
	WsID  ksid.ID `path:"wsID" json:"-"`
	ID    ksid.ID `path:"id" json:"-"`
	Icon  string  `json:"icon"`
	Cover string  `json:"cover"`
}

// Validate validates the update page frontmatter request fields.
func (r *UpdatePageFrontmatterRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	return nil
}

// DeletePageRequest is a request to delete a page from a node.
// This removes the index.md but keeps the node directory if table data exists.
type DeletePageRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
	ID   ksid.ID `path:"id" json:"-"`
}

// Validate validates the delete page request fields.
func (r *DeletePageRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.ID.IsZero() {
		return InvalidField("id", "cannot delete root page")
	}
	return nil
}

// DeleteNodeRequest is a request to delete a node.
type DeleteNodeRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
	ID   ksid.ID `path:"id" json:"-"`
}

// Validate validates the delete node request fields.
func (r *DeleteNodeRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.ID.IsZero() {
		return InvalidField("id", "cannot delete root node")
	}
	return nil
}

// ListNodeVersionsRequest is a request to list node version history.
type ListNodeVersionsRequest struct {
	WsID  ksid.ID `path:"wsID" json:"-"`
	ID    ksid.ID `path:"id" json:"-"` // Node ID; 0 = root
	Limit int     `query:"limit"`      // Max commits to return (1-1000, default 1000).
}

// Validate validates the list node versions request fields.
func (r *ListNodeVersionsRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ID can be zero (root)
	if r.Limit < 0 {
		return InvalidField("limit", "must be >= 0")
	}
	if r.Limit == 0 || r.Limit > MaxVersionsLimit {
		r.Limit = MaxVersionsLimit
	}
	return nil
}

// GetNodeVersionRequest is a request to get a specific node version.
type GetNodeVersionRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
	ID   ksid.ID `path:"id" json:"-"` // Node ID; 0 = root
	Hash string  `path:"hash" json:"-"`
}

// Validate validates the get node version request fields.
func (r *GetNodeVersionRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ID can be zero (root)
	if r.Hash == "" {
		return MissingField("hash")
	}
	return nil
}

// --- Tables ---

// GetTableRequest is a request to get a table.
// Now used for /nodes/{id}/table endpoint.
type GetTableRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
	ID   ksid.ID `path:"id" json:"-"`
}

// Validate validates the get table request fields.
func (r *GetTableRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ID can be zero (root)
	return nil
}

// CreateTableRequest is a request to create a table under a parent node.
// The parent ID is in the path ({id}); use "0" for root.
type CreateTableRequest struct {
	WsID       ksid.ID    `path:"wsID" json:"-"`
	ParentID   ksid.ID    `path:"id" json:"-"` // Parent node ID; 0 = root
	Title      string     `json:"title"`
	Properties []Property `json:"properties"`
}

// Validate validates the create table request fields.
func (r *CreateTableRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ParentID can be zero (root)
	if r.Title == "" {
		return MissingField("title")
	}
	return nil
}

// UpdateTableRequest is a request to update a table.
// Now used for /nodes/{id}/table endpoint.
type UpdateTableRequest struct {
	WsID                   ksid.ID    `path:"wsID" json:"-"`
	ID                     ksid.ID    `path:"id" json:"-"`
	Title                  string     `json:"title"`
	Properties             []Property `json:"properties"`
	ExpectedTitle          string     `json:"expected_title"`
	ExpectedSchemaRevision string     `json:"expected_schema_revision"`
}

// Validate validates the update table request fields.
func (r *UpdateTableRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ID can be zero (root)
	if r.Title == "" {
		return MissingField("title")
	}
	return validateNamedRevision("expected_schema_revision", r.ExpectedSchemaRevision)
}

// DeleteTableRequest is a request to delete a table from a node.
// This removes the metadata.json and data.jsonl but keeps the node directory if page exists.
type DeleteTableRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
	ID   ksid.ID `path:"id" json:"-"`
}

// Validate validates the delete table request fields.
func (r *DeleteTableRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.ID.IsZero() {
		return InvalidField("id", "cannot delete root table")
	}
	return nil
}

// CreateViewRequest is a request to create a new view for a table.
type CreateViewRequest struct {
	WsID   ksid.ID  `path:"wsID" json:"-"`
	NodeID ksid.ID  `path:"id" json:"-"`
	Name   string   `json:"name"`
	Type   ViewType `json:"type"`
}

// Validate validates the create view request fields.
func (r *CreateViewRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.NodeID.IsZero() {
		return MissingField("id")
	}
	if r.Name == "" {
		return MissingField("name")
	}
	if r.Type == "" {
		return MissingField("type")
	}
	if err := r.Type.Validate(); err != nil {
		return InvalidField("type", err.Error())
	}
	return nil
}

// UpdateViewRequest is a request to update an existing view.
type UpdateViewRequest struct {
	ExpectedRevision string       `json:"expected_revision"`
	WsID             ksid.ID      `path:"wsID" json:"-"`
	NodeID           ksid.ID      `path:"id" json:"-"`
	ViewID           ksid.ID      `path:"viewID" json:"-"`
	Name             string       `json:"name,omitempty"`
	Type             ViewType     `json:"type,omitempty"`
	Columns          []ViewColumn `json:"columns,omitempty"`
	Filters          []Filter     `json:"filters,omitempty"`
	Sorts            []Sort       `json:"sorts,omitempty"`
	Groups           []Group      `json:"groups,omitempty"`
}

// Validate validates the update view request fields.
func (r *UpdateViewRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.NodeID.IsZero() {
		return MissingField("id")
	}
	if r.ViewID.IsZero() {
		return MissingField("viewID")
	}
	if r.Type != "" {
		if err := r.Type.Validate(); err != nil {
			return InvalidField("type", err.Error())
		}
	}
	if err := validateFilters(r.Filters); err != nil {
		return err
	}
	if err := validateSorts(r.Sorts); err != nil {
		return err
	}
	return nil
}

// DeleteViewRequest is a request to delete a view.
type DeleteViewRequest struct {
	ExpectedRevision string  `json:"expected_revision"`
	WsID             ksid.ID `path:"wsID" json:"-"`
	NodeID           ksid.ID `path:"id" json:"-"`
	ViewID           ksid.ID `path:"viewID" json:"-"`
}

// Validate validates the delete view request fields.
func (r *DeleteViewRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.NodeID.IsZero() {
		return MissingField("id")
	}
	if r.ViewID.IsZero() {
		return MissingField("viewID")
	}
	return nil
}

// ListRecordsRequest is a request to list records in a table.
// Now used for /nodes/{id}/table/records endpoint.
type ListRecordsRequest struct {
	WsID    ksid.ID `path:"wsID" json:"-"`
	ID      ksid.ID `path:"id" json:"-"` // Node ID; 0 = root
	ViewID  ksid.ID `query:"view_id"`    // Optional: apply saved view configuration
	Filters string  `query:"filters"`    // Optional: JSON-encoded ad-hoc filters
	Sorts   string  `query:"sorts"`      // Optional: JSON-encoded ad-hoc sorts
	Offset  int     `query:"offset"`
	Limit   int     `query:"limit"`
}

// Validate validates the list records request fields.
func (r *ListRecordsRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ID can be zero (root)
	if err := validatePagination(&r.Offset, &r.Limit, DefaultPageLimit, MaxPageLimit); err != nil {
		return err
	}
	return nil
}

// CreateRecordRequest is a request to create a record.
// Now used for /nodes/{id}/table/records/create endpoint.
type CreateRecordRequest struct {
	WsID ksid.ID        `path:"wsID" json:"-"`
	ID   ksid.ID        `path:"id" json:"-"` // Node ID; 0 = root
	Data map[string]any `json:"data"`
}

// Validate validates the create record request fields.
func (r *CreateRecordRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ID can be zero (root)
	return nil
}

// UpdateRecordRequest is a request to update a record.
// Now used for /nodes/{id}/table/records/{rid} endpoint.
type UpdateRecordRequest struct {
	WsID                   ksid.ID        `path:"wsID" json:"-"`
	ID                     ksid.ID        `path:"id" json:"-"` // Node ID; 0 = root
	RID                    ksid.ID        `path:"rid" json:"-"`
	Data                   map[string]any `json:"data"`
	ExpectedRevision       string         `json:"expected_revision"`
	ExpectedSchemaRevision string         `json:"expected_schema_revision"`
}

// Validate validates the update record request fields.
func (r *UpdateRecordRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ID can be zero (root)
	if r.RID.IsZero() {
		return MissingField("rid")
	}
	if err := validateRevision(r.ExpectedRevision); err != nil {
		return err
	}
	return validateNamedRevision("expected_schema_revision", r.ExpectedSchemaRevision)
}

// GetRecordRequest is a request to get a record.
// Now used for /nodes/{id}/table/records/{rid} endpoint.
type GetRecordRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
	ID   ksid.ID `path:"id" json:"-"` // Node ID; 0 = root
	RID  ksid.ID `path:"rid" json:"-"`
}

// Validate validates the get record request fields.
func (r *GetRecordRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ID can be zero (root)
	if r.RID.IsZero() {
		return MissingField("rid")
	}
	return nil
}

// DeleteRecordRequest is a request to delete a record.
// Now used for /nodes/{id}/table/records/{rid}/delete endpoint.
type DeleteRecordRequest struct {
	ExpectedRevision string  `json:"expected_revision"`
	WsID             ksid.ID `path:"wsID" json:"-"`
	ID               ksid.ID `path:"id" json:"-"` // Node ID; 0 = root
	RID              ksid.ID `path:"rid" json:"-"`
}

// Validate validates the delete record request fields.
func (r *DeleteRecordRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ID can be zero (root)
	if r.RID.IsZero() {
		return MissingField("rid")
	}
	return validateRevision(r.ExpectedRevision)
}

// --- Nodes ---

// ListNodesRequest is a request to list nodes.
type ListNodesRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
}

// Validate validates the list nodes request fields.
func (r *ListNodesRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	return nil
}

// GetNodeTitlesRequest is a request to get titles for multiple nodes.
type GetNodeTitlesRequest struct {
	WsID ksid.ID     `path:"wsID" json:"-"`
	IDs  ksid.IDList `query:"ids"` // Comma-separated node IDs
}

// Validate validates the get node titles request fields.
func (r *GetNodeTitlesRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if len(r.IDs) == 0 {
		return MissingField("ids")
	}
	return nil
}

// GetNodeRequest is a request to get a node.
type GetNodeRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
	ID   ksid.ID `path:"id" json:"-"`
}

// Validate validates the get node request fields.
func (r *GetNodeRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ID can be zero (root node)
	return nil
}

// ListNodeChildrenRequest is a request to list children of a node.
type ListNodeChildrenRequest struct {
	WsID     ksid.ID `path:"wsID" json:"-"`
	ParentID ksid.ID `path:"id" json:"-"` // Parent node ID; 0 = root
}

// Validate validates the list children request fields.
func (r *ListNodeChildrenRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// ParentID can be zero (list root children)
	return nil
}

// MoveNodeRequest is a request to move a node to a new parent.
type MoveNodeRequest struct {
	WsID        ksid.ID `path:"wsID" json:"-"`
	ID          ksid.ID `path:"id" json:"-"`
	NewParentID ksid.ID `json:"new_parent_id"` // New parent node ID; 0 = root
}

// Validate validates the move node request fields.
func (r *MoveNodeRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.ID.IsZero() {
		return InvalidField("id", "cannot move root node")
	}
	return nil
}

// --- Assets ---

// ListNodeAssetsRequest is a request to list assets in a node.
type ListNodeAssetsRequest struct {
	WsID   ksid.ID `path:"wsID" json:"-"`
	NodeID ksid.ID `path:"id" json:"-"` // Node ID; node 0 has no assets
}

// Validate validates the list node assets request fields.
func (r *ListNodeAssetsRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// NodeID can be zero; the root node has no assets.
	return nil
}

// UploadNodeAssetRequest is a request to upload an asset to a node.
type UploadNodeAssetRequest struct {
	WsID   ksid.ID `path:"wsID" json:"-"`
	NodeID ksid.ID `path:"id" json:"-"` // Node ID; node 0 has no assets
}

// Validate validates the upload node asset request fields.
func (r *UploadNodeAssetRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// NodeID can be zero; the root node has no assets.
	return nil
}

// DeleteNodeAssetRequest is a request to delete an asset from a node.
type DeleteNodeAssetRequest struct {
	WsID      ksid.ID `path:"wsID" json:"-"`
	NodeID    ksid.ID `path:"id" json:"-"` // Node ID; node 0 has no assets
	AssetName string  `path:"name" json:"-"`
}

// Validate validates the delete node asset request fields.
func (r *DeleteNodeAssetRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// NodeID can be zero; the root node has no assets.
	if r.AssetName == "" {
		return MissingField("assetName")
	}
	return nil
}

// ServeAssetRequest is a request to serve an asset file directly.
type ServeAssetRequest struct {
	WsID      ksid.ID `path:"wsID" json:"-"`
	NodeID    ksid.ID `path:"id" json:"-"` // Node ID; node 0 has no assets
	AssetName string  `path:"name" json:"-"`
}

// Validate validates the serve asset request fields.
func (r *ServeAssetRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// NodeID can be zero; the root node has no assets.
	if r.AssetName == "" {
		return MissingField("assetName")
	}
	return nil
}

// --- Search ---

// SearchRequest is a request to search pages and tables.
type SearchRequest struct {
	WsID        ksid.ID `path:"wsID" json:"-"`
	Query       string  `json:"query"`
	Limit       int     `json:"limit,omitzero"`
	MatchTitle  bool    `json:"match_title,omitzero"`
	MatchBody   bool    `json:"match_body,omitzero"`
	MatchFields bool    `json:"match_fields,omitzero"`
}

// Validate validates the search request fields.
func (r *SearchRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.Query == "" {
		return MissingField("query")
	}
	if r.Limit < 0 {
		return InvalidField("limit", "must be >= 0")
	}
	if r.Limit == 0 {
		r.Limit = DefaultPageLimit
	} else if r.Limit > MaxPageLimit {
		r.Limit = MaxPageLimit
	}
	return nil
}

// --- Invitations ---

// CreateOrgInvitationRequest is a request to create an organization invitation.
type CreateOrgInvitationRequest struct {
	OrgID  ksid.ID          `path:"orgID" json:"-"`
	Email  string           `json:"email,omitempty" jsonschema:"description=Optional verified recipient address; empty creates a bearer link"`
	Role   OrganizationRole `json:"role"`
	Locale string           `json:"locale,omitempty"` // Optional: language for invitation email (en, fr, de, es)
}

// Validate validates the create organization invitation request fields.
func (r *CreateOrgInvitationRequest) Validate() error {
	if r.OrgID.IsZero() {
		return MissingField("orgID")
	}
	if r.Email != "" {
		if err := validateEmail(r.Email); err != nil {
			return err
		}
	}
	switch r.Role {
	case OrgRoleOwner, OrgRoleAdmin, OrgRoleMember:
	default:
		return InvalidField("role", "invalid invitation role")
	}
	return nil
}

// CreateWSInvitationRequest is a request to create a workspace invitation.
type CreateWSInvitationRequest struct {
	WsID   ksid.ID       `path:"wsID" json:"-"`
	Email  string        `json:"email,omitempty" jsonschema:"description=Optional verified recipient address; empty creates a bearer link"`
	Role   WorkspaceRole `json:"role"`
	Locale string        `json:"locale,omitempty"` // Optional: language for invitation email (en, fr, de, es)
}

// Validate validates the create workspace invitation request fields.
func (r *CreateWSInvitationRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.Email != "" {
		if err := validateEmail(r.Email); err != nil {
			return err
		}
	}
	switch r.Role {
	case WSRoleAdmin, WSRoleEditor, WSRoleViewer:
	default:
		return InvalidField("role", "invalid invitation role")
	}
	return nil
}

// ListOrgInvitationsRequest is a request to list invitations for an organization.
type ListOrgInvitationsRequest struct {
	OrgID ksid.ID `path:"orgID" json:"-"`
}

// Validate validates the list org invitations request fields.
func (r *ListOrgInvitationsRequest) Validate() error {
	if r.OrgID.IsZero() {
		return MissingField("orgID")
	}
	return nil
}

// ListWSInvitationsRequest is a request to list invitations for a workspace.
type ListWSInvitationsRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
}

// Validate validates the list workspace invitations request fields.
func (r *ListWSInvitationsRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	return nil
}

// AcceptInvitationRequest claims a grant for the authenticated account.
// Recipient-bound invitations additionally require a matching verified address.
// Invitation tokens never authenticate a user or issue a session.
type AcceptInvitationRequest struct {
	Token string `json:"token"`
}

// Validate validates the accept invitation request fields.
func (r *AcceptInvitationRequest) Validate() error {
	if r.Token == "" {
		return MissingField("token")
	}
	return nil
}

// --- Memberships ---

// SwitchWorkspaceRequest is a request to switch active workspace.
type SwitchWorkspaceRequest struct {
	WsID ksid.ID `json:"ws_id"`
}

// Validate validates the switch workspace request fields.
func (r *SwitchWorkspaceRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("ws_id")
	}
	return nil
}

// UpdateWSMembershipSettingsRequest is a request to update user preferences within a workspace.
type UpdateWSMembershipSettingsRequest struct {
	WsID     ksid.ID                     `path:"wsID" json:"-"`
	Settings WorkspaceMembershipSettings `json:"settings"`
}

// Validate validates the update workspace membership settings request fields.
func (r *UpdateWSMembershipSettingsRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	return nil
}

// --- Organizations ---

// UpdateOrgPreferencesRequest is a request to update organization-wide preferences.
type UpdateOrgPreferencesRequest struct {
	OrgID    ksid.ID               `path:"orgID" json:"-"`
	Settings *OrganizationSettings `json:"settings,omitempty"`
	Quotas   *OrganizationQuotas   `json:"quotas,omitempty"`
}

// Validate validates the update org preferences request fields.
func (r *UpdateOrgPreferencesRequest) Validate() error {
	if r.OrgID.IsZero() {
		return MissingField("orgID")
	}
	if r.Quotas != nil {
		if err := r.Quotas.Validate("quotas"); err != nil {
			return err
		}
		if r.Quotas.MaxWorkspacesPerOrg <= 0 {
			return InvalidField("quotas.max_workspaces_per_org", "must be positive")
		}
		if r.Quotas.MaxMembersPerOrg <= 0 {
			return InvalidField("quotas.max_members_per_org", "must be positive")
		}
		if r.Quotas.MaxGuestsPerOrg < 0 {
			return InvalidField("quotas.max_guests_per_org", "must not be negative")
		}
		if r.Quotas.MaxMembersPerWorkspace <= 0 {
			return InvalidField("quotas.max_members_per_workspace", "must be positive")
		}
		if r.Quotas.MaxTotalStorageBytes <= 0 {
			return InvalidField("quotas.max_total_storage_bytes", "must be positive")
		}
	}
	return nil
}

// GetOrganizationRequest is a request to get organization details.
type GetOrganizationRequest struct {
	OrgID ksid.ID `path:"orgID" json:"-"`
}

// Validate validates the get organization request fields.
func (r *GetOrganizationRequest) Validate() error {
	if r.OrgID.IsZero() {
		return MissingField("orgID")
	}
	return nil
}

// UpdateOrganizationRequest is a request to update organization details.
type UpdateOrganizationRequest struct {
	OrgID ksid.ID `path:"orgID" json:"-"`
	Name  string  `json:"name,omitempty"`
}

// Validate validates the update organization request fields.
func (r *UpdateOrganizationRequest) Validate() error {
	if r.OrgID.IsZero() {
		return MissingField("orgID")
	}
	if r.Name == "" {
		return MissingField("name")
	}
	return nil
}

// CreateOrganizationRequest is a request to create a new organization.
type CreateOrganizationRequest struct {
	Name        string `json:"name"`
	EnsureFirst bool   `json:"ensure_first,omitzero"`
}

// Validate validates the create organization request fields.
func (r *CreateOrganizationRequest) Validate() error {
	if r.Name == "" {
		return MissingField("name")
	}
	return nil
}

// CreateWorkspaceRequest is a request to create a new workspace within an organization.
type CreateWorkspaceRequest struct {
	OrgID       ksid.ID `path:"orgID" json:"-"`
	Name        string  `json:"name"`
	EnsureFirst bool    `json:"ensure_first,omitzero"`
}

// Validate validates the create workspace request fields.
func (r *CreateWorkspaceRequest) Validate() error {
	if r.OrgID.IsZero() {
		return MissingField("orgID")
	}
	if r.Name == "" {
		return MissingField("name")
	}
	return nil
}

// GetWorkspaceRequest is a request to get workspace details.
type GetWorkspaceRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
}

// Validate validates the get workspace request fields.
func (r *GetWorkspaceRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	return nil
}

// UpdateWorkspaceRequest is a request to update workspace details.
type UpdateWorkspaceRequest struct {
	WsID     ksid.ID            `path:"wsID" json:"-"`
	Name     string             `json:"name,omitempty"`
	Quotas   *ResourceQuotas    `json:"quotas,omitempty"`
	Settings *WorkspaceSettings `json:"settings,omitempty"`
}

// Validate validates the update workspace request fields.
func (r *UpdateWorkspaceRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	// At least one field must be set
	if r.Name == "" && r.Quotas == nil && r.Settings == nil {
		return MissingField("name, quotas, or settings")
	}
	if r.Quotas != nil {
		if err := r.Quotas.Validate("quotas"); err != nil {
			return err
		}
	}

	return nil
}

// --- Git Remotes ---

// GetGitRemoteRequest is a request to get the git remote for a workspace.
type GetGitRemoteRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
}

// Validate validates the get git remote request fields.
func (r *GetGitRemoteRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	return nil
}

// UpdateGitRemoteRequest is a request to set (create or update) the git remote for a workspace.
type UpdateGitRemoteRequest struct {
	WsID     ksid.ID `path:"wsID" json:"-"`
	URL      string  `json:"url"`
	Type     string  `json:"type"`      // github, gitlab, custom
	AuthType string  `json:"auth_type"` // token, ssh
	Token    string  `json:"token,omitempty"`
}

// Validate validates the set git remote request fields.
func (r *UpdateGitRemoteRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.URL == "" {
		return MissingField("url")
	}
	if r.Type == "" {
		return MissingField("type")
	}
	if r.AuthType == "" {
		return MissingField("auth_type")
	}
	return nil
}

// DeleteGitRequest is a request to delete the git remote for a workspace.
type DeleteGitRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
}

// Validate validates the delete git remote request fields.
func (r *DeleteGitRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	return nil
}

// PushGitRequest is a request to push to the git remote.
type PushGitRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
}

// Validate validates the push git remote request fields.
func (r *PushGitRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	return nil
}

// PullGitRequest is a request to pull from the git remote.
type PullGitRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
}

// Validate validates the pull git remote request fields.
func (r *PullGitRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	return nil
}

// GetSyncStatusRequest is a request to get the sync status for a workspace.
type GetSyncStatusRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
}

// Validate validates the get sync status request fields.
func (r *GetSyncStatusRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	return nil
}

// SetupGitHubAppRemoteRequest is a request to configure a GitHub App-based remote.
type SetupGitHubAppRemoteRequest struct {
	WsID           ksid.ID `path:"wsID" json:"-"`
	InstallationID int64   `json:"installation_id"`
	RepoOwner      string  `json:"repo_owner"`
	RepoName       string  `json:"repo_name"`
	Branch         string  `json:"branch"`
}

// Validate validates the setup GitHub App remote request fields.
func (r *SetupGitHubAppRemoteRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.InstallationID == 0 {
		return MissingField("installation_id")
	}
	if r.RepoOwner == "" {
		return MissingField("repo_owner")
	}
	if r.RepoName == "" {
		return MissingField("repo_name")
	}
	if r.Branch == "" {
		r.Branch = "main"
	}
	return nil
}

// ListGitHubAppReposRequest is a request to list repos for a GitHub App installation.
type ListGitHubAppReposRequest struct {
	InstallationID int64 `json:"installation_id"`
}

// Validate validates the list GitHub App repos request fields.
func (r *ListGitHubAppReposRequest) Validate() error {
	if r.InstallationID == 0 {
		return MissingField("installation_id")
	}
	return nil
}

// ListGitHubAppInstallationsRequest is a request to list GitHub App installations.
type ListGitHubAppInstallationsRequest struct{}

// Validate is a no-op for ListGitHubAppInstallationsRequest.
func (r *ListGitHubAppInstallationsRequest) Validate() error {
	return nil
}

// GitHubAppAvailableRequest is a request to check if GitHub App is configured.
type GitHubAppAvailableRequest struct{}

// Validate is a no-op for GitHubAppAvailableRequest.
func (r *GitHubAppAvailableRequest) Validate() error {
	return nil
}

// --- Email Change ---

// ChangeEmailRequest is a request to change the user's email address.
type ChangeEmailRequest struct {
	NewEmail string `json:"new_email"`
	Password string `json:"password"` // Required for security verification
}

// Validate validates the change email request fields.
func (r *ChangeEmailRequest) Validate() error {
	if err := validateEmail(r.NewEmail); err != nil {
		return InvalidField("new_email", "invalid email format")
	}
	if r.Password == "" {
		return MissingField("password")
	}
	return nil
}

// --- Email Verification ---

// SendVerificationEmailRequest is a request to send a verification email.
type SendVerificationEmailRequest struct{}

// Validate is a no-op for SendVerificationEmailRequest.
func (r *SendVerificationEmailRequest) Validate() error {
	return nil
}

// VerifyEmailRequest is a request to verify an email via magic link token.
type VerifyEmailRequest struct {
	Token string `query:"token" json:"-"`
}

// Validate validates the verify email request fields.
func (r *VerifyEmailRequest) Validate() error {
	if r.Token == "" {
		return MissingField("token")
	}
	return nil
}

// --- OAuth Linking ---

// LinkOAuthAccountRequest is a request to initiate linking an OAuth provider.
type LinkOAuthAccountRequest struct {
	Provider OAuthProvider `json:"provider"`
	Next     string        `json:"next,omitempty" jsonschema:"description=Optional invitation return path after authenticated provider linking"`
}

// Validate validates the link OAuth account request fields.
func (r *LinkOAuthAccountRequest) Validate() error {
	if r.Provider == "" {
		return MissingField("provider")
	}
	return nil
}

// UnlinkOAuthAccountRequest is a request to unlink an OAuth provider.
type UnlinkOAuthAccountRequest struct {
	Provider OAuthProvider `json:"provider"`
}

// Validate validates the unlink OAuth account request fields.
func (r *UnlinkOAuthAccountRequest) Validate() error {
	if r.Provider == "" {
		return MissingField("provider")
	}
	return nil
}

// SetPasswordRequest is a request to set or change the user's password.
type SetPasswordRequest struct {
	CurrentPassword string `json:"current_password,omitempty"` // Required if user has a password
	NewPassword     string `json:"new_password"`
}

// Validate validates the set password request fields.
func (r *SetPasswordRequest) Validate() error {
	return validatePassword(r.NewPassword)
}

// --- Health ---

// HealthRequest is a request to check system health.
type HealthRequest struct{}

// Validate is a no-op for HealthRequest.
func (r *HealthRequest) Validate() error {
	return nil
}

// --- OAuth Providers ---

// ProvidersRequest is a request to list configured OAuth providers.
type ProvidersRequest struct{}

// Validate is a no-op for ProvidersRequest.
func (r *ProvidersRequest) Validate() error {
	return nil
}

// --- Sessions ---

// LogoutRequest is a request to logout (revoke current session).
type LogoutRequest struct{}

// Validate is a no-op for LogoutRequest.
func (r *LogoutRequest) Validate() error {
	return nil
}

// ListSessionsRequest is a request to list user's active sessions.
type ListSessionsRequest struct{}

// Validate is a no-op for ListSessionsRequest.
func (r *ListSessionsRequest) Validate() error {
	return nil
}

// RevokeSessionRequest is a request to revoke a specific session.
type RevokeSessionRequest struct {
	SessionID ksid.ID `json:"session_id"`
}

// Validate validates the revoke session request fields.
func (r *RevokeSessionRequest) Validate() error {
	if r.SessionID.IsZero() {
		return MissingField("session_id")
	}
	return nil
}

// RevokeAllSessionsRequest is a request to revoke all sessions (logout everywhere).
type RevokeAllSessionsRequest struct{}

// Validate is a no-op for RevokeAllSessionsRequest.
func (r *RevokeAllSessionsRequest) Validate() error {
	return nil
}

// --- Users ---

// ListUsersRequest is a request to list users.
type ListUsersRequest struct {
	OrgID ksid.ID `path:"orgID" json:"-"`
}

// Validate validates the list users request fields.
func (r *ListUsersRequest) Validate() error {
	if r.OrgID.IsZero() {
		return MissingField("orgID")
	}
	return nil
}

// UpdateOrgMemberRoleRequest is a request to update a user's organization role.
type UpdateOrgMemberRoleRequest struct {
	OrgID  ksid.ID          `path:"orgID" json:"-"`
	UserID ksid.ID          `json:"user_id"`
	Role   OrganizationRole `json:"role"`
}

// Validate validates the update org member role request fields.
func (r *UpdateOrgMemberRoleRequest) Validate() error {
	if r.OrgID.IsZero() {
		return MissingField("orgID")
	}
	if r.UserID.IsZero() {
		return MissingField("user_id")
	}
	switch r.Role {
	case OrgRoleOwner, OrgRoleAdmin, OrgRoleMember, OrgRoleGuest:
	case "":
		return MissingField("role")
	default:
		return InvalidField("role", "invalid organization role")
	}
	return nil
}

// RemoveOrgMemberRequest is a request to remove a user from an organization.
type RemoveOrgMemberRequest struct {
	OrgID  ksid.ID `path:"orgID" json:"-"`
	UserID ksid.ID `json:"user_id"`
}

// Validate validates the remove org member request fields.
func (r *RemoveOrgMemberRequest) Validate() error {
	if r.OrgID.IsZero() {
		return MissingField("orgID")
	}
	if r.UserID.IsZero() {
		return MissingField("user_id")
	}
	return nil
}

// UpdateWSMemberRoleRequest is a request to update a user's workspace role.
type UpdateWSMemberRoleRequest struct {
	WsID   ksid.ID       `path:"wsID" json:"-"`
	UserID ksid.ID       `json:"user_id"`
	Role   WorkspaceRole `json:"role"`
}

// Validate validates the update workspace member role request fields.
func (r *UpdateWSMemberRoleRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	if r.UserID.IsZero() {
		return MissingField("user_id")
	}
	switch r.Role {
	case WSRoleAdmin, WSRoleEditor, WSRoleViewer:
	case "":
		return MissingField("role")
	default:
		return InvalidField("role", "invalid workspace role")
	}
	return nil
}

// UpdateUserSettingsRequest is a request to update user global settings.
type UpdateUserSettingsRequest struct {
	Settings UserSettings `json:"settings"`
}

// Validate is a no-op for UpdateUserSettingsRequest.
func (r *UpdateUserSettingsRequest) Validate() error {
	return nil
}

// --- Admin ---

// AdminServerDetailRequest is a request to get admin dashboard data.
type AdminServerDetailRequest struct{}

// Validate is a no-op for AdminServerDetailRequest.
func (r *AdminServerDetailRequest) Validate() error {
	return nil
}

// --- Server Config ---

// ServerConfigRequest is a request to get server configuration.
type ServerConfigRequest struct{}

// Validate is a no-op for ServerConfigRequest.
func (r *ServerConfigRequest) Validate() error {
	return nil
}

// SMTPConfigUpdate contains SMTP configuration fields for updates.
type SMTPConfigUpdate struct {
	Host     string `json:"host"`
	Port     int32  `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"` // Empty preserves existing
	From     string `json:"from"`
}

// QuotasConfigUpdate contains quota configuration fields for updates.
type QuotasConfigUpdate struct {
	ResourceQuotas

	MaxRequestBodyBytes   int64 `json:"max_request_body_bytes"`
	MaxSessionsPerUser    int   `json:"max_sessions_per_user"`
	MaxOrganizations      int   `json:"max_organizations"`
	MaxWorkspaces         int   `json:"max_workspaces"`
	MaxUsers              int   `json:"max_users"`
	MaxTotalStorageBytes  int64 `json:"max_total_storage_bytes"`
	MaxEgressBandwidthBps int64 `json:"max_egress_bandwidth_bps"`
}

// RateLimitsConfigUpdate contains rate limit configuration fields for updates.
type RateLimitsConfigUpdate struct {
	AuthRatePerMin       int `json:"auth_rate_per_min"`
	WriteRatePerMin      int `json:"write_rate_per_min"`
	ReadAuthRatePerMin   int `json:"read_auth_rate_per_min"`
	ReadUnauthRatePerMin int `json:"read_unauth_rate_per_min"`
}

// UpdateServerConfigRequest is a request to update server configuration.
type UpdateServerConfigRequest struct {
	SMTP       *SMTPConfigUpdate       `json:"smtp,omitempty"`
	Quotas     *QuotasConfigUpdate     `json:"quotas,omitempty"`
	RateLimits *RateLimitsConfigUpdate `json:"rate_limits,omitempty"`
}

// Validate validates the update server config request fields.
func (r *UpdateServerConfigRequest) Validate() error {
	return nil
}

// --- Notion Import ---

// NotionImportRequest is a request to start a Notion import into a new workspace.
type NotionImportRequest struct {
	OrgID       ksid.ID `path:"orgID" json:"-"`
	NotionToken string  `json:"notion_token"`
}

// Validate validates the notion import request fields.
func (r *NotionImportRequest) Validate() error {
	if r.OrgID.IsZero() {
		return MissingField("orgID")
	}
	// workspace_name is optional - will be derived from Notion API if empty
	if r.NotionToken == "" {
		return MissingField("notion_token")
	}
	return nil
}

// NotionImportStatusRequest is a request to get the status of a Notion import.
type NotionImportStatusRequest struct {
	OrgID      ksid.ID `path:"orgID" json:"-"`
	ImportWsID ksid.ID `path:"importWsID" json:"-"`
}

// Validate validates the notion import status request fields.
func (r *NotionImportStatusRequest) Validate() error {
	if r.OrgID.IsZero() {
		return MissingField("orgID")
	}
	if r.ImportWsID.IsZero() {
		return MissingField("importWsID")
	}
	return nil
}

// NotionImportCancelRequest is a request to cancel a running Notion import.
type NotionImportCancelRequest struct {
	WsID ksid.ID `path:"wsID" json:"-"`
}

// Validate validates the notion import cancel request fields.
func (r *NotionImportCancelRequest) Validate() error {
	if r.WsID.IsZero() {
		return MissingField("wsID")
	}
	return nil
}

// --- Workspace Event Requests ---

// WorkspaceEventsRequest holds the query of the workspace event stream.
type WorkspaceEventsRequest struct {
	// SessionID, when set, must name the login session of the credential, so a
	// stream never outlives a session change in another tab.
	SessionID ksid.ID `query:"session_id" json:"session_id,omitzero"`
	// Cursor resumes a stream that the client reopens itself after the latest
	// change_id it handled. A Last-Event-ID header, which a native EventSource
	// reconnect sends, overrides it.
	Cursor string `query:"cursor" json:"cursor,omitempty"`
}

// --- Notification Requests ---

// ListNotificationsRequest is a request to list notifications for the authenticated user.
type ListNotificationsRequest struct {
	Limit      int  `query:"limit"`
	Offset     int  `query:"offset"`
	UnreadOnly bool `query:"unread_only"`
}

// Validate validates the list notifications request.
func (r *ListNotificationsRequest) Validate() error {
	if err := validatePagination(&r.Offset, &r.Limit, DefaultPageLimit, MaxPageLimit); err != nil {
		return err
	}
	return nil
}

// GetUnreadCountRequest is a request to get the unread notification count.
type GetUnreadCountRequest struct{}

// Validate validates the get unread count request.
func (r *GetUnreadCountRequest) Validate() error {
	return nil
}

// MarkNotificationReadRequest marks a single notification as read.
type MarkNotificationReadRequest struct {
	ID ksid.ID `path:"id" json:"-"`
}

// Validate validates the mark notification read request.
func (r *MarkNotificationReadRequest) Validate() error {
	if r.ID.IsZero() {
		return MissingField("id")
	}
	return nil
}

// MarkAllNotificationsReadRequest marks all notifications as read.
type MarkAllNotificationsReadRequest struct{}

// Validate validates the mark all read request.
func (r *MarkAllNotificationsReadRequest) Validate() error {
	return nil
}

// DeleteNotificationRequest deletes a single notification.
type DeleteNotificationRequest struct {
	ID ksid.ID `path:"id" json:"-"`
}

// Validate validates the delete notification request.
func (r *DeleteNotificationRequest) Validate() error {
	if r.ID.IsZero() {
		return MissingField("id")
	}
	return nil
}

// GetNotificationPrefsRequest gets notification preferences.
type GetNotificationPrefsRequest struct{}

// Validate validates the get notification prefs request.
func (r *GetNotificationPrefsRequest) Validate() error {
	return nil
}

// UpdateNotificationPrefsRequest updates notification channel preferences.
type UpdateNotificationPrefsRequest struct {
	Overrides map[string]ChannelSetDTO `json:"overrides"`
}

// Validate validates the update notification prefs request.
func (r *UpdateNotificationPrefsRequest) Validate() error {
	return nil
}

// GetVAPIDKeyRequest gets the server's VAPID public key.
type GetVAPIDKeyRequest struct{}

// Validate validates the get VAPID key request.
func (r *GetVAPIDKeyRequest) Validate() error {
	return nil
}

// PushSubscribeRequest saves a push subscription.
type PushSubscribeRequest struct {
	Endpoint string `json:"endpoint"`
	P256dh   string `json:"p256dh"`
	Auth     string `json:"auth"`
}

// Validate validates the push subscribe request.
func (r *PushSubscribeRequest) Validate() error {
	if r.Endpoint == "" {
		return MissingField("endpoint")
	}
	if r.P256dh == "" {
		return MissingField("p256dh")
	}
	if r.Auth == "" {
		return MissingField("auth")
	}
	return nil
}

// PushUnsubscribeRequest removes a push subscription.
type PushUnsubscribeRequest struct {
	Endpoint string `json:"endpoint"`
}

// Validate validates the push unsubscribe request.
func (r *PushUnsubscribeRequest) Validate() error {
	if r.Endpoint == "" {
		return MissingField("endpoint")
	}
	return nil
}

// ListWorkspaceMembersRequest is a request to list workspace members.
type ListWorkspaceMembersRequest struct{}

// Validate validates the list workspace members request.
func (r *ListWorkspaceMembersRequest) Validate() error {
	return nil
}

// ResolveUsersRequest is a request to resolve user IDs to display info.
type ResolveUsersRequest struct {
	IDs []string `json:"ids"`
}

// Validate validates the resolve users request.
func (r *ResolveUsersRequest) Validate() error {
	if len(r.IDs) == 0 {
		return MissingField("ids")
	}
	return nil
}

// OrgInvitationInfoRequest previews a token-selected organization grant without claiming it.
type OrgInvitationInfoRequest struct {
	Token string `query:"token"`
}

// Validate requires a token.
func (r *OrgInvitationInfoRequest) Validate() error {
	if r.Token == "" {
		return MissingField("token")
	}
	return nil
}

// WSInvitationInfoRequest previews a token-selected workspace grant without claiming it.
type WSInvitationInfoRequest struct {
	Token string `query:"token"`
}

// Validate requires a token.
func (r *WSInvitationInfoRequest) Validate() error {
	if r.Token == "" {
		return MissingField("token")
	}
	return nil
}

// DeleteOrgInvitationRequest revokes one organization-scoped invitation.
type DeleteOrgInvitationRequest struct {
	OrgID        ksid.ID `path:"orgID" json:"-"`
	InvitationID ksid.ID `path:"invitationID" json:"-"`
}

// Validate requires scoped invitation IDs.
func (r *DeleteOrgInvitationRequest) Validate() error {
	if r.OrgID.IsZero() || r.InvitationID.IsZero() {
		return MissingField("invitationID or orgID")
	}
	return nil
}

// DeleteWSInvitationRequest revokes one workspace-scoped invitation.
type DeleteWSInvitationRequest struct {
	WsID         ksid.ID `path:"wsID" json:"-"`
	InvitationID ksid.ID `path:"invitationID" json:"-"`
}

// Validate requires scoped invitation IDs.
func (r *DeleteWSInvitationRequest) Validate() error {
	if r.WsID.IsZero() || r.InvitationID.IsZero() {
		return MissingField("invitationID or wsID")
	}
	return nil
}
