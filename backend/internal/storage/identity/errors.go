// Defines sentinel errors and count-limit rejections for identity operations.

package identity

import (
	"errors"
	"fmt"

	"github.com/maruel/ksid"
)

// Shared error constants for identity services.
var (
	errUserNotFound = errors.New("user not found")
)

// QuotaResource names the count that a QuotaError refused. Its value is the
// "resource" detail of the QUOTA_EXCEEDED wire error.
type QuotaResource string

// Count resources that QuotaError names.
const (
	QuotaResourceGuestsPerOrg         QuotaResource = "guests per org"
	QuotaResourceMembersPerOrg        QuotaResource = "members per org"
	QuotaResourceMembersPerWorkspace  QuotaResource = "members per workspace"
	QuotaResourceOrganizations        QuotaResource = "organizations"
	QuotaResourceOrganizationsPerUser QuotaResource = "organizations per user"
	QuotaResourceUsers                QuotaResource = "users"
	QuotaResourceWorkspaces           QuotaResource = "workspaces"
	QuotaResourceWorkspacesPerOrg     QuotaResource = "workspaces per org"
)

// QuotaError reports the count limit that refused an allocation.
//
// Each counted table checks its limit in its own Create, then appends the new
// row. The check and the append are not atomic: concurrent creates may each
// see the last free slot, so a count may exceed its limit by one per racing
// create. The count is the table itself: deleting a row releases its slot and
// a restart recounts the loaded rows. An append that persisted its row but
// failed to close the file fails its Create yet keeps the row, so the row
// counts and a retry sees it. Limits are read at each check; lowering
// one keeps existing rows and refuses new ones. Administrators are checked like
// every other caller.
type QuotaError struct {
	// Resource is the refused count.
	Resource QuotaResource
	// Limit is the count that the covered rows already reach.
	Limit int
}

// Error names the exhausted resource and its limit.
func (e *QuotaError) Error() string {
	return fmt.Sprintf("%s quota exceeded (limit %d)", e.Resource, e.Limit)
}

// userOrgKey is a composite key for user+organization lookups.
type userOrgKey struct {
	UserID ksid.ID
	OrgID  ksid.ID
}
