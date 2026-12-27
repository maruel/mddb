// Email: localized verification and invitation messages sent through a Sender such as SMTP with STARTTLS

// Package email composes localized messages and sends them through a [Sender],
// such as [SMTP].
package email

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
)

// Sender delivers one composed plain-text message to its recipients.
type Sender interface {
	Send(ctx context.Context, to []string, subject, body string) error
}

// Service composes localized messages and delivers them through its [Sender].
type Service struct {
	Sender Sender
}

// SendVerification sends an email verification email with a magic link.
func (s *Service) SendVerification(ctx context.Context, to, name, verifyURL string, locale Locale) error {
	subject, body := VerificationEmail(locale, name, verifyURL)
	return s.Sender.Send(ctx, []string{to}, subject, body)
}

// SendOrgInvitation sends an organization invitation email.
func (s *Service) SendOrgInvitation(ctx context.Context, to, orgName, inviterName, role, acceptURL string, locale Locale) error {
	subject, body := OrgInvitationEmail(locale, orgName, inviterName, role, acceptURL)
	return s.Sender.Send(ctx, []string{to}, subject, body)
}

// SendWSInvitation sends a workspace invitation email.
func (s *Service) SendWSInvitation(ctx context.Context, to, wsName, orgName, inviterName, role, acceptURL string, locale Locale) error {
	subject, body := WSInvitationEmail(locale, wsName, orgName, inviterName, role, acceptURL)
	return s.Sender.Send(ctx, []string{to}, subject, body)
}

// SMTP is a [Sender] that delivers through an SMTP server with STARTTLS and
// PLAIN authentication.
type SMTP struct {
	Config storagev1.SMTPConfig
}

// Send delivers the message through one SMTP session.
func (s *SMTP) Send(ctx context.Context, to []string, subject, body string) error {
	addr := net.JoinHostPort(s.Config.Host, strconv.Itoa(int(s.Config.Port)))

	// Connect with timeout
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}

	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	client, err := smtp.NewClient(conn, s.Config.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp client: %w", err)
	}
	defer func() {
		if err := client.Quit(); err != nil {
			slog.WarnContext(ctx, "SMTP quit failed", "err", err)
		}
	}()

	// STARTTLS
	tlsConfig := &tls.Config{
		ServerName: s.Config.Host,
		MinVersion: tls.VersionTLS12,
	}
	if err := client.StartTLS(tlsConfig); err != nil {
		return fmt.Errorf("starttls: %w", err)
	}

	// Auth
	auth := smtp.PlainAuth("", s.Config.Username, s.Config.Password, s.Config.Host)
	if err := client.Auth(auth); err != nil {
		return fmt.Errorf("auth: %w", err)
	}

	// Set sender
	if err := client.Mail(s.Config.From); err != nil {
		return fmt.Errorf("mail from: %w", err)
	}

	// Set recipients
	for _, rcpt := range to {
		if err := client.Rcpt(rcpt); err != nil {
			return fmt.Errorf("rcpt to %s: %w", rcpt, err)
		}
	}

	// Send message
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}

	msg := buildMessage(s.Config.From, to, subject, body)
	if _, err := w.Write([]byte(msg)); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("close: %w", err)
	}

	slog.InfoContext(ctx, "Email sent", "to", to, "subject", subject)
	return nil
}

func buildMessage(from string, to []string, subject, body string) string {
	var sb strings.Builder
	sb.WriteString("From: ")
	sb.WriteString(from)
	sb.WriteString("\r\n")
	sb.WriteString("To: ")
	sb.WriteString(strings.Join(to, ", "))
	sb.WriteString("\r\n")
	sb.WriteString("Subject: ")
	sb.WriteString(subject)
	sb.WriteString("\r\n")
	sb.WriteString("MIME-Version: 1.0\r\n")
	sb.WriteString("Content-Type: text/plain; charset=\"utf-8\"\r\n")
	sb.WriteString("\r\n")
	sb.WriteString(body)
	return sb.String()
}
