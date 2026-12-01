// Handles view operations.

package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"net/http"

	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/storage/content"
)

// ViewHandler handles view requests.
type ViewHandler struct {
	Svc *Services
	Cfg *Config
}

// CreateView creates a new view for a table.
func (h *ViewHandler) CreateView(ctx context.Context, wsID ksid.ID, user *identityv1.User, req *dto.CreateViewRequest) (*dto.CreateViewResponse, error) {
	ws, err := h.Svc.FileStore.GetWorkspaceStore(ctx, wsID)
	if err != nil {
		return nil, dto.InternalWithError("Failed to get workspace", err)
	}

	viewID := ksid.NewID()
	view := contentv1.View{
		ID:   viewID,
		Name: req.Name,
		Type: contentv1.ViewType(req.Type),
	}

	node, err := ws.MutateTable(ctx, req.NodeID, GitAuthor(user), func(node *content.Node) error {
		node.Views = append(node.Views, view)
		node.Modified = apidto.Now()
		return nil
	})
	if err != nil {
		if errors.Is(err, content.ErrTableNotFound) {
			return nil, dto.NotFound("table")
		}
		return nil, dto.InternalWithError("Failed to save view", err)
	}
	h.Svc.PublishNodeEvent(ctx, wsID, dto.EventTableUpdated, node, user.ID)
	return &dto.CreateViewResponse{View: viewToDTO(&node.Views[len(node.Views)-1])}, nil
}

// UpdateView updates an existing view.
func (h *ViewHandler) UpdateView(ctx context.Context, wsID ksid.ID, user *identityv1.User, req *dto.UpdateViewRequest) (*dto.UpdateViewResponse, error) {
	ws, err := h.Svc.FileStore.GetWorkspaceStore(ctx, wsID)
	if err != nil {
		return nil, dto.InternalWithError("Failed to get workspace", err)
	}

	node, err := ws.MutateTable(ctx, req.NodeID, GitAuthor(user), func(node *content.Node) error {
		for i := range node.Views {
			if node.Views[i].ID != req.ViewID {
				continue
			}
			if err := checkViewRevision(&node.Views[i], req.ExpectedRevision); err != nil {
				return err
			}
			// Update fields if present
			if req.Name != "" {
				node.Views[i].Name = req.Name
			}
			if req.Type != "" {
				node.Views[i].Type = contentv1.ViewType(req.Type)
			}
			// For slices, we assume the client sends the full new state if they are non-nil
			if req.Columns != nil {
				node.Views[i].Columns = viewColumnsToEntity(req.Columns)
			}
			if req.Filters != nil {
				node.Views[i].Filters = filtersToEntity(req.Filters)
			}
			if req.Sorts != nil {
				node.Views[i].Sorts = sortsToEntity(req.Sorts)
			}
			if req.Groups != nil {
				node.Views[i].Groups = groupsToEntity(req.Groups)
			}
			node.Modified = apidto.Now()
			return nil
		}
		return dto.NotFound("view")
	})
	if err != nil {
		if errors.Is(err, content.ErrTableNotFound) {
			return nil, dto.NotFound("table")
		}
		if apiErr, ok := errors.AsType[*dto.Error](err); ok {
			return nil, apiErr
		}
		return nil, dto.InternalWithError("Failed to update view", err)
	}
	h.Svc.PublishNodeEvent(ctx, wsID, dto.EventTableUpdated, node, user.ID)
	for i := range node.Views {
		if node.Views[i].ID == req.ViewID {
			return &dto.UpdateViewResponse{View: viewToDTO(&node.Views[i])}, nil
		}
	}
	return nil, dto.NotFound("view")
}

// DeleteView deletes a view.
func (h *ViewHandler) DeleteView(ctx context.Context, wsID ksid.ID, user *identityv1.User, req *dto.DeleteViewRequest) (*dto.OkResponse, error) {
	ws, err := h.Svc.FileStore.GetWorkspaceStore(ctx, wsID)
	if err != nil {
		return nil, dto.InternalWithError("Failed to get workspace", err)
	}

	node, err := ws.MutateTable(ctx, req.NodeID, GitAuthor(user), func(node *content.Node) error {
		newViews := make([]contentv1.View, 0, len(node.Views))
		found := false
		for i := range node.Views {
			if node.Views[i].ID == req.ViewID {
				if err := checkViewRevision(&node.Views[i], req.ExpectedRevision); err != nil {
					return err
				}
				found = true
				continue
			}
			newViews = append(newViews, node.Views[i])
		}

		if !found {
			return dto.NotFound("view")
		}

		node.Views = newViews
		node.Modified = apidto.Now()

		return nil
	})
	if err != nil {
		if errors.Is(err, content.ErrTableNotFound) {
			return nil, dto.NotFound("table")
		}
		if apiErr, ok := errors.AsType[*dto.Error](err); ok {
			return nil, apiErr
		}
		return nil, dto.InternalWithError("Failed to delete view", err)
	}
	h.Svc.PublishNodeEvent(ctx, wsID, dto.EventTableUpdated, node, user.ID)
	return &dto.OkResponse{Ok: true}, nil
}

// --- DTO Conversions ---

func viewsToDTO(views []contentv1.View) []dto.View {
	if views == nil {
		return nil
	}
	result := make([]dto.View, len(views))
	for i := range views {
		result[i] = viewToDTO(&views[i])
	}
	return result
}

func viewToDTO(v *contentv1.View) dto.View {
	return dto.View{
		Revision: viewRevision(v),
		ID:       v.ID,
		Name:     v.Name,
		Type:     dto.ViewType(v.Type),
		Default:  v.Default,
		Columns:  viewColumnsToDTO(v.Columns),
		Filters:  filtersToDTO(v.Filters),
		Sorts:    sortsToDTO(v.Sorts),
		Groups:   groupsToDTO(v.Groups),
	}
}

// viewRevision hashes the JSON representation read from table metadata. Sorted
// keys of filter values keep the revision stable.
func viewRevision(v *contentv1.View) string {
	data, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		panic(err)
	} // Views read from JSON contain only JSON values.
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func checkViewRevision(v *contentv1.View, expected string) error {
	current := viewRevision(v)
	if expected == "" || expected != current {
		return &dto.Error{Status: http.StatusConflict, Code: dto.ErrorCodeConflict, Message: "View changed; read the current view before writing again", Details: map[string]any{"recovery": "read_current", "current_revision": current}}
	}
	return nil
}

func viewColumnsToDTO(cols []contentv1.ViewColumn) []dto.ViewColumn {
	if cols == nil {
		return nil
	}
	result := make([]dto.ViewColumn, len(cols))
	for i, c := range cols {
		result[i] = dto.ViewColumn{
			Property: c.Property,
			Width:    c.Width,
			Visible:  c.Visible,
		}
	}
	return result
}

func filtersToDTO(filters []contentv1.Filter) []dto.Filter {
	if filters == nil {
		return nil
	}
	result := make([]dto.Filter, len(filters))
	for i, f := range filters {
		result[i] = filterToDTO(&f)
	}
	return result
}

func filterToDTO(f *contentv1.Filter) dto.Filter {
	return dto.Filter{
		Property: f.Property,
		Operator: dto.FilterOp(f.Operator),
		Value:    f.Value,
		And:      filtersToDTO(f.And),
		Or:       filtersToDTO(f.Or),
	}
}

func sortsToDTO(sorts []contentv1.Sort) []dto.Sort {
	if sorts == nil {
		return nil
	}
	result := make([]dto.Sort, len(sorts))
	for i, s := range sorts {
		result[i] = dto.Sort{
			Property:  s.Property,
			Direction: dto.SortDir(s.Direction),
		}
	}
	return result
}

func groupsToDTO(groups []contentv1.Group) []dto.Group {
	if groups == nil {
		return nil
	}
	result := make([]dto.Group, len(groups))
	for i, g := range groups {
		result[i] = dto.Group{
			Property: g.Property,
			Hidden:   g.Hidden,
		}
	}
	return result
}

// --- Entity Conversions ---

func viewColumnsToEntity(cols []dto.ViewColumn) []contentv1.ViewColumn {
	if cols == nil {
		return nil
	}
	result := make([]contentv1.ViewColumn, len(cols))
	for i, c := range cols {
		result[i] = contentv1.ViewColumn{
			Property: c.Property,
			Width:    c.Width,
			Visible:  c.Visible,
		}
	}
	return result
}

func filtersToEntity(filters []dto.Filter) []contentv1.Filter {
	if filters == nil {
		return nil
	}
	result := make([]contentv1.Filter, len(filters))
	for i, f := range filters {
		result[i] = filterToEntity(&f)
	}
	return result
}

func filterToEntity(f *dto.Filter) contentv1.Filter {
	return contentv1.Filter{
		Property: f.Property,
		Operator: contentv1.FilterOp(f.Operator),
		Value:    f.Value,
		And:      filtersToEntity(f.And),
		Or:       filtersToEntity(f.Or),
	}
}

func sortsToEntity(sorts []dto.Sort) []contentv1.Sort {
	if sorts == nil {
		return nil
	}
	result := make([]contentv1.Sort, len(sorts))
	for i, s := range sorts {
		result[i] = contentv1.Sort{
			Property:  s.Property,
			Direction: contentv1.SortDir(s.Direction),
		}
	}
	return result
}

func groupsToEntity(groups []dto.Group) []contentv1.Group {
	if groups == nil {
		return nil
	}
	result := make([]contentv1.Group, len(groups))
	for i, g := range groups {
		result[i] = contentv1.Group{
			Property: g.Property,
			Hidden:   g.Hidden,
		}
	}
	return result
}

// --- Schema Validation ---

// validateFiltersWithSchema validates filters against the table schema.
func validateFiltersWithSchema(filters []dto.Filter, props []contentv1.Property) error {
	propSet := make(map[string]struct{}, len(props))
	for _, p := range props {
		propSet[p.Name] = struct{}{}
	}
	return validateFiltersRecursive(filters, propSet, 0, nil)
}

// TODO: ListRecords caps ad-hoc filter nesting at depth 10, but nothing caps
// the number of filters per level. Grouping filters without a property skip
// the duplicate check, so the filters query parameter can repeat them up to
// net/http's default 1 MiB header limit, and ListRecords evaluates all of them
// for every record. Saved views skip this function: UpdateViewRequest.Validate
// calls validateFilters in dto/v1/request.go, which caps neither depth nor
// count within MaxRequestBodyBytes. Cap the total filter count and depth in one
// validator for both; refusing input v1 accepts needs a v2 route.
func validateFiltersRecursive(filters []dto.Filter, propSet map[string]struct{}, depth int, seen map[string]struct{}) error {
	if depth > 10 {
		return dto.InvalidField("filters", "nested filters exceed maximum depth")
	}
	if seen == nil {
		seen = make(map[string]struct{})
	}
	for _, f := range filters {
		if err := validateSingleFilter(&f, propSet); err != nil {
			return err
		}
		if f.Property != "" {
			if _, ok := seen[f.Property]; ok {
				return dto.InvalidField("filters", "duplicate property: "+f.Property)
			}
			seen[f.Property] = struct{}{}
		}
		// Nested And/Or get their own seen set (duplicates allowed across branches)
		if err := validateFiltersRecursive(f.And, propSet, depth+1, nil); err != nil {
			return err
		}
		if err := validateFiltersRecursive(f.Or, propSet, depth+1, nil); err != nil {
			return err
		}
	}
	return nil
}

func validateSingleFilter(f *dto.Filter, propSet map[string]struct{}) error {
	// Skip validation for pure grouping filters (only And/Or, no Property)
	if f.Property == "" && f.Operator == "" {
		return nil
	}

	if f.Property != "" {
		if _, ok := propSet[f.Property]; !ok {
			return dto.InvalidField("filters", "unknown property: "+f.Property)
		}
	}
	if f.Operator != "" {
		if err := f.Operator.Validate(); err != nil {
			return dto.InvalidField("operator", err.Error())
		}
	}
	// A leaf filter must have both property and operator
	if (f.Property != "") != (f.Operator != "") {
		if f.Property == "" {
			return dto.InvalidField("filters", "filter has operator but no property")
		}
		return dto.InvalidField("filters", "filter has property but no operator")
	}
	return nil
}

// validateSortsWithSchema validates sorts against the table schema.
func validateSortsWithSchema(sorts []dto.Sort, props []contentv1.Property) error {
	propSet := make(map[string]struct{}, len(props))
	for _, p := range props {
		propSet[p.Name] = struct{}{}
	}
	seen := make(map[string]struct{})
	for _, s := range sorts {
		if s.Property == "" {
			return dto.InvalidField("sorts", "sort missing property")
		}
		if _, ok := propSet[s.Property]; !ok {
			return dto.InvalidField("sorts", "unknown property: "+s.Property)
		}
		if s.Direction != dto.SortAsc && s.Direction != dto.SortDesc {
			return dto.InvalidField("sorts", "invalid direction: "+string(s.Direction))
		}
		if _, ok := seen[s.Property]; ok {
			return dto.InvalidField("sorts", "duplicate property: "+s.Property)
		}
		seen[s.Property] = struct{}{}
	}
	return nil
}
