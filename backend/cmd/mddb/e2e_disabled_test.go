// Verifies a production build keeps production limits, SMTP email, no fakes, and the quota.

//go:build !e2e

package main

import (
	"testing"

	"github.com/maruel/mddb/backend/internal/email"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"

	"github.com/maruel/mddb/backend/internal/server/ratetier"
	"github.com/maruel/mddb/backend/internal/storage"
)

func TestProductionRateLimits(t *testing.T) {
	t.Parallel()

	if e2eBuild {
		t.Error("a production build must not select the e2e behavior")
	}
	if got := ratetier.NewLimiters(storage.DefaultRateLimits(), e2eBuild).Auth.Limiter.Allow("k").Limit; got != 5 {
		t.Errorf("got auth rate %d, want the production 5", got)
	}
}

func TestResolveConfigFakeOAuth(t *testing.T) {
	t.Parallel()

	tc := defaultConfig()
	got, err := resolveConfig(&tc, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got.TestOAuth {
		t.Error("a production build must not select the fake OAuth providers")
	}
	if got.OAuth != (oauthCredentialsSet{}) {
		t.Errorf("a production build must not fill fake credentials: %+v", got.OAuth)
	}
}

func TestDefaultServerQuotas(t *testing.T) {
	t.Parallel()

	if got := storage.DefaultServerQuotas(e2eBuild).MaxUsers; got != 50 {
		t.Errorf("got max users %d, want 50", got)
	}
}

func TestNewEmailSender(t *testing.T) {
	t.Parallel()

	t.Run("unconfigured SMTP sends nothing", func(t *testing.T) {
		t.Parallel()

		if s := newEmailSender(t.Context(), storagev1.SMTPConfig{}, t.TempDir()); s != nil {
			t.Errorf("got %#v, want no sender", s)
		}
	})

	t.Run("configured SMTP sends over SMTP", func(t *testing.T) {
		t.Parallel()

		c := storagev1.SMTPConfig{Host: "smtp.example.com", Port: 587, From: "mddb@example.com"}
		s, ok := newEmailSender(t.Context(), c, t.TempDir()).(*email.SMTP)
		if !ok || s.Config != c {
			t.Errorf("got %#v, want SMTP with %+v", s, c)
		}
	})
}
