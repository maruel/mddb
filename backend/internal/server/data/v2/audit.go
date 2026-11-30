// Persisted device-login audit records in device-login-audit.jsonl.

// Package v2 defines version 2 of the files the server writes beside its configuration.
package v2

import (
	"github.com/gomodedev/gomode/devicelogin"
	"github.com/maruel/apisdkgen/apitime"
)

// DeviceLoginAudit is one device-login-audit.jsonl line: a pairing request and the
// approver decision. Nothing reads the file, so it has no version marker and
// keeps the rows earlier releases wrote with RFC 3339 times.
type DeviceLoginAudit struct {
	RequestID   string                `json:"request_id"`
	SessionID   string                `json:"session_id,omitempty"`
	Kind        devicelogin.AuditKind `json:"kind"`
	Subject     string                `json:"subject"`
	Approved    bool                  `json:"approved"`
	IP          string                `json:"ip"`
	UserAgent   string                `json:"user_agent"`
	RequestedAt apitime.Time          `json:"requested_at"`
	DecidedAt   apitime.Time          `json:"decided_at"`
}
