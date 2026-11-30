// Storage schema specification for the device-login audit log.

package v2

import (
	"reflect"

	"github.com/maruel/apisdkgen/apispec"
)

// Storage is the schema specification of device-login-audit.jsonl; each JSON
// Lines row is a DeviceLoginAudit.
//
// Immutable.
var Storage = apispec.Storage{
	Format: apispec.JSON,
	Types:  []reflect.Type{reflect.TypeFor[DeviceLoginAudit]()},
}
