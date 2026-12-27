// Storage schema specification for the identity JSONL tables.

package v1

import (
	"reflect"

	"github.com/maruel/apisdkgen/apispec"
	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
)

// Storage is the schema specification of the identity JSONL tables; each row
// after the jsonldb header is one of Types.
//
// Immutable.
var Storage = apispec.Storage{
	Format: apispec.JSON,
	Types: []reflect.Type{
		reflect.TypeFor[EmailVerification](),
		reflect.TypeFor[Notification](),
		reflect.TypeFor[Organization](),
		reflect.TypeFor[OrganizationInvitation](),
		reflect.TypeFor[OrganizationMembership](),
		reflect.TypeFor[PushSubscription](),
		reflect.TypeFor[Session](),
		reflect.TypeFor[StoredUser](),
		reflect.TypeFor[Workspace](),
		reflect.TypeFor[WorkspaceInvitation](),
		reflect.TypeFor[WorkspaceMembership](),
	},
	SpecialTypes: []apispec.SpecialType{contentv1.AnySchema, storagev1.IDSchema},
}
