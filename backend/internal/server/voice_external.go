// External voice gateway discovery and narrowly scoped, authenticated authorization.

package server

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/gomodedev/gomode"
	"github.com/gomodedev/gomode/oauth"
	"github.com/gomodedev/gomode/oauth/oauthserver"
	"github.com/gomodedev/gomode/voicegateway"
	voicev3 "github.com/gomodedev/gomode/voicegateway/api/v3"
	"github.com/maruel/apisdkgen/apidto"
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

// VoiceTokenMode selects the external gateway authorization format.
type VoiceTokenMode string

// Validate rejects unknown token modes.
func (m VoiceTokenMode) Validate() error {
	switch m {
	case VoiceTokenModeOAuth, VoiceTokenModeScoped:
		return nil
	default:
		return errors.New("voice-gateway.token_mode must be scoped or oauth")
	}
}

const (
	// VoiceTokenModeOAuth issues narrow OAuth access tokens.
	VoiceTokenModeOAuth VoiceTokenMode = "oauth"
	// VoiceTokenModeScoped issues scoped Ed25519 tokens.
	VoiceTokenModeScoped VoiceTokenMode = "scoped"
)

// ExternalVoiceGateway owns an external gateway's immutable signing configuration.
type ExternalVoiceGateway struct {
	URL        string
	Issuer     string
	InstanceID string

	key    ed25519.PrivateKey
	tokens *oauthserver.AccessTokenService
}

// NewExternalVoiceGateway validates origins and parses the configured signing key.
func NewExternalVoiceGateway(gateway, issuer, instance string, mode VoiceTokenMode, keyPEM []byte) (*ExternalVoiceGateway, error) {
	if err := mode.Validate(); err != nil {
		return nil, err
	}
	if err := validateVoiceOrigins(gateway, issuer, instance); err != nil {
		return nil, err
	}
	c := &ExternalVoiceGateway{URL: strings.TrimSuffix(gateway, "/"), Issuer: strings.TrimSuffix(issuer, "/"), InstanceID: instance}
	if mode == VoiceTokenModeOAuth {
		digest := sha256.Sum256(keyPEM)
		kid := hex.EncodeToString(digest[:16])
		var err error
		c.tokens, err = oauthserver.NewAccessTokenService(keyPEM, kid, 5*time.Minute)
		if err != nil {
			return nil, fmt.Errorf("voice OAuth signing key: %w", err)
		}
		return c, nil
	}
	block, rest := pem.Decode(keyPEM)
	if block == nil || block.Type != "PRIVATE KEY" || strings.TrimSpace(string(rest)) != "" {
		return nil, errors.New("voice signing key must be one PKCS#8 PEM private key")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse voice signing key: %w", err)
	}
	var ok bool
	c.key, ok = k.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("voice scoped signing key must be Ed25519")
	}
	return c, nil
}

// SigningPublicKey returns the scoped public key for the gateway's trusted issuer.
func (c *ExternalVoiceGateway) SigningPublicKey() (string, error) {
	if c.tokens != nil {
		return "", nil
	}
	pub, ok := c.key.Public().(ed25519.PublicKey)
	if !ok {
		return "", errors.New("voice scoped signing key has no Ed25519 public key")
	}
	return gomode.EncodeServiceSigningPublicKey(pub)
}

func (c *ExternalVoiceGateway) serveToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := reqctx.User(r.Context())
	if u == nil {
		handlers.WriteError(w, r, dto.Unauthorized())
		return
	}
	var token string
	var err error
	if c.tokens != nil {
		token, err = c.tokens.IssueAccessTokenTTL(c.Issuer, oauth.User{ID: u.ID.String()}, gomode.ScopedTokenAudience, voicegateway.DefaultVoiceScope, "", "", 5*time.Minute)
	} else {
		token, err = gomode.IssueServiceScopedToken(&gomode.ScopedTokenClaims{
			ServiceKind: "mddb", ServiceInstanceID: c.InstanceID, BackendOrigin: c.Issuer,
			Subject: u.ID.String(), Capabilities: []string{voicegateway.DefaultVoiceScope}, Audience: gomode.ScopedTokenAudience, Expiry: apidto.FromTime(time.Now().Add(5 * time.Minute).Truncate(time.Millisecond)), // Truncate so rounding never extends the TTL.
		}, c.key)
	}
	if err != nil {
		e := dto.InternalWithError("voice token unavailable", err)
		slog.ErrorContext(r.Context(), "Failed to issue voice token", "err", e, "rid", r.Header.Get("X-Request-ID"))
		handlers.WriteError(w, r, e)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.MarshalWrite(w, voicev3.ServiceAuthorization{Kind: "mddb", InstanceID: c.InstanceID, BaseURL: c.Issuer, Token: token}); err != nil {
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

// validateVoiceOrigins requires secure, fixed origins and a stable instance identity.
func validateVoiceOrigins(gateway, issuer, instance string) error {
	if strings.TrimSpace(instance) == "" {
		return errors.New("voice-gateway.instance_id is required")
	}
	for name, raw := range map[string]string{"voice-gateway.url": gateway, "server.base_url": issuer} {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") || u.RawPath != "" {
			return fmt.Errorf("%s must be an absolute origin without credentials, path, query or fragment", name)
		}
		loopback := u.Hostname() == "localhost"
		if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
			loopback = ip.IsLoopback()
		}
		if u.Scheme != "https" && (u.Scheme != "http" || !loopback) {
			return fmt.Errorf("%s requires HTTPS except on loopback", name)
		}
	}
	return nil
}
