// Storage schema specification for the Notion import state.

package v1

import (
	"reflect"

	"github.com/maruel/apisdkgen/apispec"
	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
)

// Storage is the schema specification of notion_id_mapping.json, the
// nodes.jsonl rows, and the views-only metadata.json files.
//
// Immutable.
var Storage = apispec.Storage{
	Format: apispec.JSON,
	Types: []reflect.Type{
		reflect.TypeFor[IDMapping](),
		reflect.TypeFor[NodeEntry](),
		reflect.TypeFor[TableMetadata](),
	},
	SpecialTypes: []apispec.SpecialType{contentv1.AnySchema, storagev1.IDSchema, storagev1.TimeSchema},
}
