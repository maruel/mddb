// Storage schema specification for table metadata.json files and data.jsonl rows.

package v1

import (
	"reflect"

	"github.com/maruel/apisdkgen/apispec"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
)

// Storage is the schema specification of metadata.json, a Table, and of the
// data.jsonl rows, each a DataRecord after the jsonldb header.
//
// Immutable.
var Storage = apispec.Storage{
	Format:       apispec.JSON,
	Types:        []reflect.Type{reflect.TypeFor[Table](), reflect.TypeFor[DataRecord]()},
	SpecialTypes: []apispec.SpecialType{AnySchema, RecordDataSchema, TimestampSchema, storagev1.IDSchema, storagev1.TimeSchema},
}

// AnySchema is the storage schema entry of the arbitrary JSON values in view
// filters and groups.
//
// Immutable.
var AnySchema = apispec.SpecialType{Type: reflect.TypeFor[any](), JSONSchema: `{}`}
