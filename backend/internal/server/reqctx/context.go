// Carries validated identity, user-agent and parent-session metadata through request contexts.

// Package reqctx provides request context utilities for passing request metadata.
package reqctx

import (
	"context"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/ksid"
)

// Context keys for request metadata.
type contextKey string

const (
	keyUserAgent   contextKey = "userAgent"
	keySessionID   contextKey = "sessionID"
	keySession     contextKey = "session"
	keyTokenString contextKey = "tokenString"
	keyUser        contextKey = "user"
	keyRequestID   contextKey = "requestID"
)

// WithRequestID adds the ID that correlates a write with its events. On REST
// routes it is the X-Request-ID that apidto.RequestIDHandler normalized, which
// the response and the logs share; the MCP endpoint replaces it with a
// server-generated ID. It never affects authentication or authorization.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, keyRequestID, id)
}

// RequestID returns the request ID, if any.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(keyRequestID).(string)
	return id
}

// WithUserAgent adds the User-Agent to the context.
func WithUserAgent(ctx context.Context, ua string) context.Context {
	return context.WithValue(ctx, keyUserAgent, ua)
}

// WithSessionID adds the session ID to the context.
func WithSessionID(ctx context.Context, id ksid.ID) context.Context {
	return context.WithValue(ctx, keySessionID, id)
}

// WithTokenString adds the JWT token string to the context.
func WithTokenString(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, keyTokenString, token)
}

// UserAgent extracts the User-Agent from the context.
func UserAgent(ctx context.Context) string {
	if v, ok := ctx.Value(keyUserAgent).(string); ok {
		return v
	}
	return ""
}

// SessionID extracts the session ID from the context.
func SessionID(ctx context.Context) ksid.ID {
	if v, ok := ctx.Value(keySessionID).(ksid.ID); ok {
		return v
	}
	return 0
}

// TokenString extracts the JWT token string from the context.
func TokenString(ctx context.Context) string {
	if v, ok := ctx.Value(keyTokenString).(string); ok {
		return v
	}
	return ""
}

// WithUser adds the authenticated user to the context.
func WithUser(ctx context.Context, user *identityv1.User) context.Context {
	return context.WithValue(ctx, keyUser, user)
}

// User extracts the authenticated user from the context.
func User(ctx context.Context) *identityv1.User {
	if v, ok := ctx.Value(keyUser).(*identityv1.User); ok {
		return v
	}
	return nil
}

// WithSession binds the validated host session to downstream authorization and asset links.
func WithSession(ctx context.Context, session *identityv1.Session) context.Context {
	return context.WithValue(ctx, keySession, session)
}

// Session returns the host session validated for this request, if any.
func Session(ctx context.Context) *identityv1.Session {
	session, _ := ctx.Value(keySession).(*identityv1.Session)
	return session
}
