// Selects the e2e behavior: the fake providers, the email outbox, and the raised limits.

//go:build e2e

package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/maruel/mddb/backend/internal/email"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
)

// e2eBuild reports whether this binary was built with the e2e build tag. It
// selects the fake OAuth providers, the email outbox, the raised server user
// quota, the 10000x rate-limit multiplier, and minimum bcrypt cost.
const e2eBuild = true

// outboxName is the file in the data directory that receives every message;
// e2e/helpers.ts reads it.
const outboxName = "outbox.jsonl"

// newEmailSender returns an [outbox] in dataDir whatever the SMTP settings, so
// an e2e server never sends email and still issues verification links.
func newEmailSender(ctx context.Context, _ storagev1.SMTPConfig, dataDir string) email.Sender {
	o := &outbox{path: filepath.Join(dataDir, outboxName)}
	slog.InfoContext(ctx, "Email outbox configured", "path", o.path)
	return o
}

// outboxMessage is one line of the outbox.
type outboxMessage struct {
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Body    string   `json:"body"`
}

// outbox is an [email.Sender] that appends each message as one JSON line. A
// single append write keeps concurrent messages whole; a reader skips a last
// line without its newline, which is still being written.
type outbox struct {
	path string
}

// Send appends the message to the outbox.
func (o *outbox) Send(_ context.Context, to []string, subject, body string) error {
	b, err := json.Marshal(&outboxMessage{To: to, Subject: subject, Body: body})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(o.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}
