// Keeps the e2e behavior out of a production binary and sends email over SMTP.

//go:build !e2e

package main

import (
	"context"
	"log/slog"

	"github.com/maruel/mddb/backend/internal/email"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
)

// e2eBuild is always false: a production binary must not fake the OAuth
// providers, raise the server user quota, or multiply the rate limits.
const e2eBuild = false

// newEmailSender returns an SMTP sender for c, or nil when SMTP is not
// configured.
func newEmailSender(ctx context.Context, c storagev1.SMTPConfig, _ string) email.Sender {
	if c.IsZero() {
		return nil
	}
	slog.InfoContext(ctx, "SMTP configured", "host", c.Host, "port", c.Port)
	return &email.SMTP{Config: c}
}
