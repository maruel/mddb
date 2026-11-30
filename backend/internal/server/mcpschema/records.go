// Defines bounded record/query snapshots shared by MCP tools and data resources.

package mcpschema

import "time"

// ReadRecordInput selects actual table data rather than the node's schema.
type ReadRecordInput struct {
	NodeID   string `json:"nodeId"`
	RecordID string `json:"recordId"`
}

// QueryRecordsInput selects one bounded window, optionally using a saved view's
// filters and ordering. Windows are independently current, not a frozen table.
type QueryRecordsInput struct {
	NodeID string `json:"nodeId"`
	ViewID string `json:"viewId,omitempty"`
	Offset int    `json:"offset,omitzero"`
	Limit  int    `json:"limit,omitzero"`
}

// RecordsSnapshot is the canonical data projection for record/query tools and
// resources. Revision hashes this window, including ordering and continuation;
// it is independent of the table node's title/body CAS revision. NextURI means
// further rows exist; omission from a window never proves deletion.
type RecordsSnapshot struct {
	URI      string   `json:"uri"`
	Revision string   `json:"revision"`
	Records  []Record `json:"records"`
	NextURI  string   `json:"nextURI,omitempty"`
}

// Record is one table record in a tool result or data resource. Its times are
// RFC 3339 text, which the model reads directly.
type Record struct {
	Revision string         `json:"revision" jsonschema:"description=Canonical record revision"`
	ID       string         `json:"id" jsonschema:"description=Unique record identifier"`
	Data     map[string]any `json:"data" jsonschema:"description=Record field values keyed by property name"`
	Created  time.Time      `json:"created" jsonschema:"description=Record creation time"`
	Modified time.Time      `json:"modified" jsonschema:"description=Last modification time"`
}
