// External voice gateway discovery and narrowly scoped, authenticated authorization.

package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gomodedev/gomode/oauth"
	"github.com/gomodedev/gomode/oauth/oauthserver"
	"github.com/gomodedev/gomode/voicegateway"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/handlers"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
)

// voiceTokenEndpoint issues external gateway authorization. Authenticated
// clients call it with GET (Go Mode Android) or POST (browser) and receive a
// voicev3.ServiceAuthorization: kind "mddb", the instance ID, the issuer
// (server.base_url), and a five-minute token for the signed-in user. The mddb
// login bearer never leaves mddb's origin.
//
// Scoped mode signs an Ed25519 service token; startup logs the public key to
// copy into the gateway's trusted_issuers entry. OAuth mode signs an access
// token with the persistent voice-oauth-key.pem in the config directory and
// publishes /.well-known/oauth-authorization-server and /oauth/jwks for the
// gateway's discovery; the issuer must exactly equal server.base_url.
const voiceTokenEndpoint = "/api/v1/gomode/voice/token" //nolint:gosec // Route, not a credential.

type mddbOAuthTokenIssuer struct {
	issuer string
	tokens *oauthserver.AccessTokenService
}

func (m *mddbOAuthTokenIssuer) IssueNarrowToken(user oauth.User, audience, scope string, ttl time.Duration) (string, error) {
	return m.tokens.IssueAccessTokenTTL(m.issuer, user, audience, scope, "", "", ttl)
}

// ExternalVoiceGateway owns an external gateway's immutable signing configuration.
type ExternalVoiceGateway struct {
	URL        string
	Issuer     string
	InstanceID string

	issuer *voicegateway.TokenIssuer
	tokens *oauthserver.AccessTokenService
}

// NewExternalVoiceGateway validates origins and parses the configured signing key.
func NewExternalVoiceGateway(gateway, issuer, instance string, mode voicegateway.TokenMode, keyPEM []byte) (*ExternalVoiceGateway, error) {
	if err := mode.Validate(); err != nil {
		return nil, err
	}
	if err := voicegateway.ValidateExternalOrigins(gateway, issuer, instance); err != nil {
		return nil, err
	}
	c := &ExternalVoiceGateway{URL: strings.TrimSuffix(gateway, "/"), Issuer: strings.TrimSuffix(issuer, "/"), InstanceID: instance}
	if mode == voicegateway.TokenModeOAuth {
		digest := sha256.Sum256(keyPEM)
		kid := hex.EncodeToString(digest[:16])
		var err error
		c.tokens, err = oauthserver.NewAccessTokenService(keyPEM, kid, 5*time.Minute)
		if err != nil {
			return nil, fmt.Errorf("voice OAuth signing key: %w", err)
		}
		c.issuer, err = voicegateway.NewOAuthTokenIssuer("mddb", instance, c.Issuer, &mddbOAuthTokenIssuer{issuer: c.Issuer, tokens: c.tokens})
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	key, err := voicegateway.ParseScopedSigningKey(keyPEM)
	if err != nil {
		return nil, err
	}
	c.issuer, err = voicegateway.NewScopedTokenIssuer("mddb", instance, c.Issuer, key)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// SigningPublicKey returns the scoped public key for the gateway's trusted issuer.
func (c *ExternalVoiceGateway) SigningPublicKey() (string, error) {
	return c.issuer.SigningPublicKey()
}

func (c *ExternalVoiceGateway) serveToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := reqctx.User(r.Context())
	if u == nil {
		handlers.WriteError(w, r, dto.Unauthorized())
		return
	}
	auth, err := c.issuer.Issue(oauth.User{ID: u.ID.String()})
	if err != nil {
		e := dto.InternalWithError("voice token unavailable", err)
		slog.ErrorContext(r.Context(), "Failed to issue voice token", "err", e, "rid", r.Header.Get("X-Request-ID"))
		handlers.WriteError(w, r, e)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.MarshalWrite(w, auth); err != nil {
		slog.WarnContext(r.Context(), "write voice token", "err", err)
	}
}

func (c *ExternalVoiceGateway) serveMetadata(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.MarshalWrite(w, oauth.AuthorizationServerMetadata{Issuer: c.Issuer, JWKSURI: c.Issuer + "/oauth/jwks", ScopesSupported: []string{voicegateway.DefaultVoiceScope}}); err != nil {
		slog.WarnContext(r.Context(), "write voice issuer metadata", "err", err)
	}
}

func (c *ExternalVoiceGateway) serveJWKS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.MarshalWrite(w, oauth.JWKSet{Keys: c.tokens.JWK()}); err != nil {
		slog.WarnContext(r.Context(), "write voice signing keys", "err", err)
	}
}
