// Defines versioned, scope-bound MCP list, content, and glasses continuation payloads.

package mcpschema

import "github.com/maruel/ksid"

// Cursor binds a continuation to its original query and canonical content.
type Cursor struct {
	Version   int     `json:"v"`
	Workspace ksid.ID `json:"workspace"`
	Kind      string  `json:"kind"`
	Parent    ksid.ID `json:"parent,omitempty"`
	Last      ksid.ID `json:"last,omitempty"`
	Limit     int     `json:"limit"`
	Node      ksid.ID `json:"node,omitempty"`
	Revision  string  `json:"revision,omitempty"`
	Offset    int64   `json:"offset,omitempty"`
}

// GlassesPosition identifies a section in a page snapshot. The server checks
// it against the request's conversation and authorized workspace on each input.
type GlassesPosition struct {
	Workspace ksid.ID `json:"workspace"`
	Node      ksid.ID `json:"node"`
	Revision  string  `json:"revision"`
	// Conversation holds the original call's session. Base64 bounds its wire
	// size independently of JSON escaping.
	Conversation []byte `json:"conversation,omitempty"`
	Section      int    `json:"section"`
}
