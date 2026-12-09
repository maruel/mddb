// Storage schema specification for settings.json and the ksid.ID schema shared by persisted formats.

package v1

import (
	"reflect"

	"github.com/maruel/apisdkgen/apispec"
	"github.com/maruel/ksid"
)

// Storage is the schema specification of settings.json.
//
// Immutable.
var Storage = apispec.Storage{
	Format: apispec.JSON,
	Types:  []reflect.Type{reflect.TypeFor[ServerConfig]()},
}

// IDSchema is the storage schema entry of [ksid.ID], which every persisted
// format holds: ksid decodes a base32hex string of at most 13 digits in either
// case, with "" and null as zero.
//
// Immutable.
var IDSchema = apispec.SpecialType{Type: reflect.TypeFor[ksid.ID](), JSONSchema: `{"type":["string","null"],"pattern":"^[0-9A-Va-v]{0,13}$"}`}
