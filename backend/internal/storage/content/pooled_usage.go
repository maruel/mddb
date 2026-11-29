// Sums the last measured usage of workspaces for their organization and server storage ceilings.

package content

import (
	"errors"
	"fmt"
	"io/fs"
	"sync"

	"github.com/maruel/ksid"

	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

// storagePool holds the last measured usage of every workspace: the one
// authority for the organization and server storage that workspaces pool.
// FileStoreService owns it; every store of a workspace, including replaced
// ones, records in it.
//
// NewFileStoreService measures every workspace, and a workspace never
// measured holds nothing. A workspace is measured again by each of its
// growth checks and deletions, and after a pull or a write that failed part
// way. Other workspaces miss its growing writes until then. There are no
// reservations: concurrent writers in different workspaces may each pass and
// together overshoot a pool by their combined size. Ceilings are read from
// the published organization row and server settings at each check.
//
// Storage that cannot be read is fatal: a failed startup measurement fails
// NewFileStoreService, and a failed later measurement calls shutdown, so the
// pool only ever holds successful measurements. One unreadable entry in any
// workspace therefore stops the server for every tenant, and a restart fails,
// until an operator fixes it.
type storagePool struct {
	orgSvc   *identity.OrganizationService
	settings *storage.ServerSettings
	shutdown func(error) // Stops the server gracefully. Immutable.

	mu         sync.Mutex
	workspaces map[ksid.ID]pooledWorkspace
}

func newStoragePool(orgs *identity.OrganizationService, settings *storage.ServerSettings, shutdown func(error)) *storagePool {
	return &storagePool{orgSvc: orgs, settings: settings, shutdown: shutdown, workspaces: make(map[ksid.ID]pooledWorkspace)}
}

// measure scans the content of workspace ws of organization org, stored in
// dir, and records the result; a missing workspace directory holds nothing.
// A failure, named with the workspace and dir, records nothing. The caller
// holds the workspace's mutation gate, or no store can reach it yet.
func (p *storagePool) measure(ws, org ksid.ID, dir string) (workspaceUsage, error) {
	u, err := scanUsage(dir)
	if errors.Is(err, fs.ErrNotExist) {
		u, err = workspaceUsage{}, nil
	}
	if err != nil {
		return workspaceUsage{}, fmt.Errorf("measure workspace %s at %s: %w", ws, dir, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.workspaces[ws] = pooledWorkspace{org: org, usage: u}
	return u, nil
}

// admit refuses size incoming bytes in organization org when they would take
// the organization's or the server's summed usage beyond its ceiling.
func (p *storagePool) admit(org ksid.ID, size int64) error {
	o, err := p.orgSvc.Get(org)
	if err != nil {
		return err
	}
	orgLimit := o.Quotas.MaxTotalStorageBytes
	serverLimit := p.settings.Snapshot().Quotas.MaxTotalStorageBytes
	p.mu.Lock()
	defer p.mu.Unlock()
	var inOrg, all int64
	for _, w := range p.workspaces {
		all += w.usage.bytes
		if w.org == org {
			inOrg += w.usage.bytes
		}
	}
	if inOrg+size > orgLimit {
		return &QuotaError{Scope: QuotaScopeOrganization, Resource: "organization storage", Limit: orgLimit}
	}
	if serverLimit > 0 && all+size > serverLimit {
		return &QuotaError{Scope: QuotaScopeServer, Resource: "total storage", Limit: serverLimit}
	}
	return nil
}

// total reports the summed bytes of every workspace's last measurement.
func (p *storagePool) total() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	var bytes int64
	for _, w := range p.workspaces {
		bytes += w.usage.bytes
	}
	return bytes
}

// remove forgets a discarded workspace.
func (p *storagePool) remove(ws ksid.ID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.workspaces, ws)
}

// pooledWorkspace is one workspace's last measurement.
type pooledWorkspace struct {
	org   ksid.ID
	usage workspaceUsage
}
