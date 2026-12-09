// Verifies the e2e build selects the fakes, the raised quota, and the limits.

//go:build e2e

package main

import (
	"testing"

	mddbv1 "github.com/maruel/mddb/backend/cmd/mddb/data/v1"

	"github.com/maruel/mddb/backend/internal/server/ratetier"
	"github.com/maruel/mddb/backend/internal/storage"
)

func TestE2ERateLimits(t *testing.T) {
	t.Parallel()

	if !e2eBuild {
		t.Error("an e2e build must select the e2e behavior")
	}
	if got := ratetier.NewLimiters(storage.DefaultRateLimits(), e2eBuild).Auth.Limiter.Allow("k").Limit; got != 50000 {
		t.Errorf("got auth rate %d, want the e2e 50000", got)
	}
}

func TestResolveConfigFakeOAuth(t *testing.T) {
	t.Parallel()

	t.Run("empty credentials become fakes", func(t *testing.T) {
		t.Parallel()

		tc := defaultConfig()
		got, err := resolveConfig(&tc, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if !got.TestOAuth {
			t.Error("an e2e build must select the fake OAuth providers")
		}
		want := oauthCredentialsSet{
			Google:    oauthCredentials{ClientID: "test-google-client-id", ClientSecret: "test-google-client-secret"},
			Microsoft: oauthCredentials{ClientID: "test-ms-client-id", ClientSecret: "test-ms-client-secret"},
			GitHub:    oauthCredentials{ClientID: "test-github-client-id", ClientSecret: "test-github-client-secret"},
		}
		if got.OAuth != want {
			t.Errorf("got %+v, want %+v", got.OAuth, want)
		}
	})

	t.Run("configured credentials win", func(t *testing.T) {
		t.Parallel()

		tc := defaultConfig()
		tc.OAuth.Google = mddbv1.OAuthProvider{ClientID: "google-id", ClientSecret: "google-secret"}
		got, err := resolveConfig(&tc, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if got.OAuth.Google != (oauthCredentials{ClientID: "google-id", ClientSecret: "google-secret"}) {
			t.Errorf("configured credentials must win: %+v", got.OAuth.Google)
		}
		if got.OAuth.Microsoft.ClientID != "test-ms-client-id" || got.OAuth.GitHub.ClientID != "test-github-client-id" {
			t.Errorf("got fake credentials %+v", got.OAuth)
		}
	})
}

func TestDefaultServerQuotas(t *testing.T) {
	t.Parallel()

	if got := storage.DefaultServerQuotas(e2eBuild).MaxUsers; got != 1000 {
		t.Errorf("got max users %d, want 1000", got)
	}
}
