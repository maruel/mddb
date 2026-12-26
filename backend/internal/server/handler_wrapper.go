// Provides middleware for standardizing HTTP handlers.

package server

import (
	"context"
	"crypto/subtle"
	"encoding"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"time"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gomodedev/gomode/httpserver"
	"github.com/gomodedev/gomode/httpserver/ratelimit"
	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/handlers"
	"github.com/maruel/mddb/backend/internal/server/ratetier"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	"github.com/maruel/mddb/backend/internal/utils"
)

// addRequestMetadataToContext adds the User-Agent and request ID to the
// context. NewRouter already put the client IP there and normalized the
// request ID.
func addRequestMetadataToContext(ctx context.Context, r *http.Request) context.Context {
	ctx = reqctx.WithUserAgent(ctx, r.Header.Get("User-Agent"))
	return reqctx.WithRequestID(ctx, r.Header.Get("X-Request-ID"))
}

// isMutating returns true for HTTP methods that modify state.
func isMutating(method string) bool {
	return method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete
}

// commitDBIfMutating commits DB changes after a mutating request when a
// database table persisted a change.
//
// It runs regardless of handler outcome: if the handler wrote data before
// returning an error, the change is already on disk and marked dirty.
func commitDBIfMutating(ctx context.Context, r *http.Request, rootRepo *git.RootRepo, author git.Author) {
	if !isMutating(r.Method) {
		return
	}
	msg := fmt.Sprintf("%s %s", r.Method, r.URL.Path)
	if err := rootRepo.CommitDBChangesIfDirty(ctx, author, msg); err != nil {
		slog.ErrorContext(ctx, "Failed to commit DB changes", "err", err)
	}
}

// authResult holds the result of JWT/session validation.
type authResult struct {
	user        *identityv1.User
	sessionID   ksid.ID
	tokenString string
}

// checkRateLimit consumes one request from identifier's budget in tier and reports whether the
// request proceeds. Every limited response carries the budget headers; a rejection is written here.
func checkRateLimit(w http.ResponseWriter, r *http.Request, tier *ratetier.Tier, identifier string) bool {
	if tier == nil {
		return true
	}
	result := tier.Allow(identifier)
	ratelimit.WriteHeaders(w.Header(), result)
	if !result.Allowed {
		handlers.WriteError(w, r, dto.RateLimited(ratelimit.RetryAfterSeconds(result.RetryAfter)))
	}
	return result.Allowed
}

// rateLimitNavigation charges tier for the client IP before next serves a browser navigation. A
// rejection keeps the budget headers and passes dto.RateLimited to reject, which redirects into
// the app the way next reports its own failures.
func rateLimitNavigation(tier *ratetier.Tier, reject func(http.ResponseWriter, *http.Request, error), next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		result := tier.Allow(httpserver.ClientIP(r.Context()))
		ratelimit.WriteHeaders(w.Header(), result)
		if !result.Allowed {
			reject(w, r, dto.RateLimited(ratelimit.RetryAfterSeconds(result.RetryAfter)))
			return
		}
		next(w, r)
	}
}

var jsonMediaTypes = []string{apidto.MediaTypeJSON}

// negotiatedJSONRoutes maps negotiating unary SDK routes to whether they declare
// a request body. Keep response-only routes from checking Content-Type.
var negotiatedJSONRoutes = func() map[string]bool {
	routes := make(map[string]bool)
	for _, route := range dto.SDKAPI.Routes {
		if !route.SkipContentNegotiation && !route.IsSSE {
			routes[route.Method+" "+route.Path] = route.Req != nil
		}
	}
	return routes
}()

// readAndDecodeBody negotiates eligible SDK routes after the caller checks
// access, then reads and decodes the size-limited JSON request.
// Returns false if an error occurred and was written to the response.
func readAndDecodeBody[In any](ctx context.Context, w http.ResponseWriter, r *http.Request, input *In, cfg *handlers.Config) bool {
	pattern := r.Pattern
	if pattern == "/api/mddb/v1/health" {
		// The health route is registered with a methodless ServeMux pattern.
		pattern = "GET " + pattern
	}
	if hasRequest, ok := negotiatedJSONRoutes[pattern]; ok {
		var requestTypes []string
		if hasRequest {
			requestTypes = jsonMediaTypes
		}
		if !handlers.NegotiateContent(w, r, requestTypes, jsonMediaTypes) {
			return false
		}
	}

	// Limit request body size
	if cfg != nil {
		if limit := cfg.Snapshot().Quotas.MaxRequestBodyBytes; limit > 0 {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
	}

	body, err := io.ReadAll(r.Body)
	if err2 := r.Body.Close(); err == nil {
		err = err2
	}
	if err != nil {
		if maxBytesErr := checkMaxBytesError(err); maxBytesErr != nil {
			handlers.WriteError(w, r, dto.PayloadTooLarge(maxBytesErr.Limit))
			return false
		}
		slog.ErrorContext(ctx, "Failed to read request body", "err", err, "rid", reqctx.RequestID(ctx))
		handlers.WriteError(w, r, invalidBody("Failed to read request body"))
		return false
	}

	if len(body) > 0 {
		if err := json.Unmarshal(body, input, json.RejectUnknownMembers(true)); err != nil {
			slog.ErrorContext(ctx, "Failed to decode request body", "err", err, "rid", reqctx.RequestID(ctx))
			handlers.WriteError(w, r, invalidBody("Invalid request body"))
			return false
		}
	}
	return true
}

// writeJSONResponse writes output, or err as the error response to r. It logs
// err in full with the request ID that the error response carries.
func writeJSONResponse[Out any](ctx context.Context, w http.ResponseWriter, r *http.Request, output *Out, err error) {
	if err != nil {
		status, code := handlers.WriteError(w, r, err)
		slog.ErrorContext(ctx, "Handler error", "err", err, "statusCode", status, "code", code, "rid", reqctx.RequestID(ctx))
		return
	}

	w.Header().Set("Content-Type", apidto.MediaTypeJSON)
	w.WriteHeader(http.StatusOK)
	if err := json.MarshalWrite(w, output); err != nil {
		slog.ErrorContext(ctx, "Failed to encode response", "err", err)
	}
}

// getRateLimitIdentifier returns the appropriate identifier for rate limiting based on scope.
func getRateLimitIdentifier(tier *ratetier.Tier, user *identityv1.User, r *http.Request) string {
	if tier.Scope == ratetier.ScopeUser && user != nil {
		return user.ID.String()
	}
	return httpserver.ClientIP(r.Context())
}

// validateAuthWithContext validates JWT and session, updating context with session info.
func validateAuthWithContext(ctx context.Context, r *http.Request, svc *handlers.Services, cfg *handlers.Config) (*authResult, context.Context, error) {
	user, sessionID, tokenString, err := validateJWTAndSession(r, svc.User, svc.Session, cfg.Snapshot().JWTSecret)
	if err != nil {
		return nil, ctx, err
	}
	session, err := svc.Session.Get(sessionID)
	if err != nil {
		return nil, ctx, err
	}
	ctx = reqctx.WithSession(ctx, session)
	ctx = reqctx.WithSessionID(ctx, sessionID)
	ctx = reqctx.WithTokenString(ctx, tokenString)
	return &authResult{user: user, sessionID: sessionID, tokenString: tokenString}, ctx, nil
}

// checkWSMembership returns an error unless the user holds requiredRole in
// the workspace.
func checkWSMembership(
	user *identityv1.User,
	wsID ksid.ID,
	svc *handlers.Services,
	requiredRole identityv1.WorkspaceRole,
) *dto.Error {
	access, err := svc.WorkspaceAccess(user, wsID)
	if err != nil {
		return err
	}
	if !hasWSPermission(access.Role, requiredRole) {
		return dto.Forbidden("Forbidden: insufficient permissions")
	}
	return nil
}

// Wrap wraps a handler function to work as an [http.Handler].
// In is unmarshalled from JSON and Out is a struct.
// Path parameters can be extracted by tagging struct fields with `path:"name"`.
// *In must implement [dto.Validatable].
//
// Example:
//
//	type GetPageRequest struct {
//	    ID string `path:"id"`
//	}
//
//	func (h *Handler) GetPage(ctx context.Context, req *GetPageRequest) (*Response, error)
func Wrap[In any, PtrIn interface {
	*In
	dto.Validatable
}, Out any](fn func(context.Context, PtrIn) (*Out, error), cfg *handlers.Config, limiters *ratetier.Limiters) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := addRequestMetadataToContext(r.Context(), r)

		// Rate limit check for unauthenticated endpoints
		if tier := limiters.MatchUnauth(r.Method, r.URL.Path); tier != nil {
			if !checkRateLimit(w, r, tier, httpserver.ClientIP(ctx)) {
				return
			}
		}

		input := new(In)
		if !readAndDecodeBody(ctx, w, r, input, cfg) {
			return
		}

		populatePathParams(r, input)
		populateQueryParams(r, input)

		if err := PtrIn(input).Validate(); err != nil {
			handleValidationError(ctx, w, r, err)
			return
		}

		output, err := fn(ctx, PtrIn(input))
		writeJSONResponse(ctx, w, r, output, err)
	})
}

// WrapWithSvc wraps an unauthenticated handler with access to services (for DB commit hook).
func WrapWithSvc[In any, PtrIn interface {
	*In
	dto.Validatable
}, Out any](fn func(context.Context, PtrIn) (*Out, error), svc *handlers.Services, cfg *handlers.Config, limiters *ratetier.Limiters) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := addRequestMetadataToContext(r.Context(), r)

		// Rate limit check for unauthenticated endpoints
		if tier := limiters.MatchUnauth(r.Method, r.URL.Path); tier != nil {
			if !checkRateLimit(w, r, tier, httpserver.ClientIP(ctx)) {
				return
			}
		}

		input := new(In)
		if !readAndDecodeBody(ctx, w, r, input, cfg) {
			return
		}

		populatePathParams(r, input)
		populateQueryParams(r, input)

		if err := PtrIn(input).Validate(); err != nil {
			handleValidationError(ctx, w, r, err)
			return
		}

		output, err := fn(ctx, PtrIn(input))
		commitDBIfMutating(ctx, r, svc.RootRepo, git.Author{})
		writeJSONResponse(ctx, w, r, output, err)
	})
}

// checkMaxBytesError checks if an error is a MaxBytesError and returns it, or nil.
func checkMaxBytesError(err error) *http.MaxBytesError {
	if maxBytesErr, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return maxBytesErr
	}
	return nil
}

// WrapAuth wraps an authenticated handler function to work as an [http.Handler].
// Use this for endpoints that require authentication but no organization context.
// *In must implement [dto.Validatable].
func WrapAuth[In any, PtrIn interface {
	*In
	dto.Validatable
}, Out any](
	fn func(context.Context, *identityv1.User, PtrIn) (*Out, error),
	svc *handlers.Services,
	cfg *handlers.Config,
	limiters *ratetier.Limiters,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := addRequestMetadataToContext(r.Context(), r)

		// Validate JWT and session
		auth, ctx, err := validateAuthWithContext(ctx, r, svc, cfg)
		if err != nil {
			handlers.WriteError(w, r, &dto.Error{Status: http.StatusUnauthorized, Code: dto.ErrorCodeUnauthorized, Message: err.Error()})
			return
		}

		// Rate limit check for authenticated endpoints
		if tier := limiters.MatchAuth(r.Method, r.URL.Path); tier != nil {
			if !checkRateLimit(w, r, tier, getRateLimitIdentifier(tier, auth.user, r)) {
				return
			}
		}

		input := new(In)
		if !readAndDecodeBody(ctx, w, r, input, cfg) {
			return
		}

		populatePathParams(r, input)
		populateQueryParams(r, input)

		if err := PtrIn(input).Validate(); err != nil {
			handleValidationError(ctx, w, r, err)
			return
		}

		output, err := fn(ctx, auth.user, PtrIn(input))
		commitDBIfMutating(ctx, r, svc.RootRepo, handlers.GitAuthor(auth.user))
		writeJSONResponse(ctx, w, r, output, err)
	})
}

// WrapOptionalAuth wraps a read-only handler that serves signed-in and
// signed-out requests alike. The handler receives a nil user when the request
// carries no valid credential; such a request never answers 401.
func WrapOptionalAuth[In any, PtrIn interface {
	*In
	dto.Validatable
}, Out any](
	fn func(context.Context, *identityv1.User, PtrIn) (*Out, error),
	svc *handlers.Services,
	cfg *handlers.Config,
	limiters *ratetier.Limiters,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := addRequestMetadataToContext(r.Context(), r)
		var user *identityv1.User
		tier, limitKey := limiters.MatchUnauth(r.Method, r.URL.Path), httpserver.ClientIP(ctx)
		if auth, authCtx, err := validateAuthWithContext(ctx, r, svc, cfg); err == nil {
			user, ctx = auth.user, authCtx
			tier = limiters.MatchAuth(r.Method, r.URL.Path)
			if tier != nil {
				limitKey = getRateLimitIdentifier(tier, user, r)
			}
		}
		if tier != nil {
			if !checkRateLimit(w, r, tier, limitKey) {
				return
			}
		}

		input := new(In)
		if !readAndDecodeBody(ctx, w, r, input, cfg) {
			return
		}
		populatePathParams(r, input)
		populateQueryParams(r, input)
		if err := PtrIn(input).Validate(); err != nil {
			handleValidationError(ctx, w, r, err)
			return
		}
		output, err := fn(ctx, user, PtrIn(input))
		writeJSONResponse(ctx, w, r, output, err)
	})
}

// WrapOrgAuth wraps an authenticated handler function for organization-scoped routes.
// It validates JWT, checks organization membership with required role, and parses the request.
// fn receives the organization ID from the path.
// *In must implement [dto.Validatable].
func WrapOrgAuth[In any, PtrIn interface {
	*In
	dto.Validatable
}, Out any](
	fn func(context.Context, ksid.ID, *identityv1.User, PtrIn) (*Out, error),
	svc *handlers.Services,
	cfg *handlers.Config,
	requiredRole identityv1.OrganizationRole,
	limiters *ratetier.Limiters,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := addRequestMetadataToContext(r.Context(), r)

		// Validate JWT and session
		auth, ctx, err := validateAuthWithContext(ctx, r, svc, cfg)
		if err != nil {
			handlers.WriteError(w, r, &dto.Error{Status: http.StatusUnauthorized, Code: dto.ErrorCodeUnauthorized, Message: err.Error()})
			return
		}

		// Rate limit check for authenticated endpoints
		if tier := limiters.MatchAuth(r.Method, r.URL.Path); tier != nil {
			if !checkRateLimit(w, r, tier, getRateLimitIdentifier(tier, auth.user, r)) {
				return
			}
		}

		// Extract and validate organization ID from path
		orgIDStr := r.PathValue("orgID")
		if orgIDStr == "" {
			handlers.WriteError(w, r, dto.MissingField("orgID"))
			return
		}
		orgID, err := ksid.Parse(orgIDStr)
		if err != nil {
			handlers.WriteError(w, r, &dto.Error{Status: http.StatusBadRequest, Code: dto.ErrorCodeInvalidFormat, Message: "Invalid organization ID format"})
			return
		}

		// Check organization membership and role
		membership, err := svc.OrgMembership.Get(auth.user.ID, orgID)
		if err != nil {
			handlers.WriteError(w, r, dto.Forbidden("Forbidden: not a member of this organization"))
			return
		}
		if !hasOrgPermission(membership.Role, requiredRole) {
			handlers.WriteError(w, r, dto.Forbidden("Forbidden: insufficient permissions"))
			return
		}

		input := new(In)
		if !readAndDecodeBody(ctx, w, r, input, cfg) {
			return
		}

		populatePathParams(r, input)
		populateQueryParams(r, input)

		if err := PtrIn(input).Validate(); err != nil {
			handleValidationError(ctx, w, r, err)
			return
		}

		output, err := fn(ctx, orgID, auth.user, PtrIn(input))
		commitDBIfMutating(ctx, r, svc.RootRepo, handlers.GitAuthor(auth.user))
		writeJSONResponse(ctx, w, r, output, err)
	})
}

// WrapWSAuth wraps an authenticated handler function for workspace-scoped routes.
// It validates JWT, checks workspace membership (or org admin access), and parses the request.
// fn receives the workspace ID from the path and the authenticated user.
// Org admins/owners automatically have admin access to workspaces within their org.
// *In must implement [dto.Validatable].
func WrapWSAuth[In any, PtrIn interface {
	*In
	dto.Validatable
}, Out any](
	fn func(context.Context, ksid.ID, *identityv1.User, PtrIn) (*Out, error),
	svc *handlers.Services,
	cfg *handlers.Config,
	requiredRole identityv1.WorkspaceRole,
	limiters *ratetier.Limiters,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := addRequestMetadataToContext(r.Context(), r)

		// Validate JWT and session
		auth, ctx, err := validateAuthWithContext(ctx, r, svc, cfg)
		if err != nil {
			handlers.WriteError(w, r, &dto.Error{Status: http.StatusUnauthorized, Code: dto.ErrorCodeUnauthorized, Message: err.Error()})
			return
		}

		// Rate limit check
		if tier := limiters.MatchAuth(r.Method, r.URL.Path); tier != nil {
			if !checkRateLimit(w, r, tier, getRateLimitIdentifier(tier, auth.user, r)) {
				return
			}
		}

		// Check workspace membership
		var wsID ksid.ID
		wsIDStr := r.PathValue("wsID")
		if wsIDStr != "" {
			wsID, err = ksid.Parse(wsIDStr)
			if err != nil {
				handlers.WriteError(w, r, &dto.Error{Status: http.StatusBadRequest, Code: dto.ErrorCodeInvalidFormat, Message: "Invalid workspace ID format"})
				return
			}

			if err := checkWSMembership(auth.user, wsID, svc, requiredRole); err != nil {
				handlers.WriteError(w, r, err)
				return
			}
		}

		input := new(In)
		if !readAndDecodeBody(ctx, w, r, input, cfg) {
			return
		}

		populatePathParams(r, input)
		populateQueryParams(r, input)

		if err := PtrIn(input).Validate(); err != nil {
			handleValidationError(ctx, w, r, err)
			return
		}

		output, err := fn(ctx, wsID, auth.user, PtrIn(input))
		commitDBIfMutating(ctx, r, svc.RootRepo, handlers.GitAuthor(auth.user))
		triggerAutoPush(svc, r.Method, wsID, err)
		writeJSONResponse(ctx, w, r, output, err)
	})
}

// triggerAutoPush fires an async push if the request was mutating, successful,
// and the workspace has auto-push enabled.
func triggerAutoPush(svc *handlers.Services, method string, wsID ksid.ID, handlerErr error) {
	if handlerErr != nil || !isMutating(method) || wsID.IsZero() || svc.SyncService == nil {
		return
	}
	svc.SyncService.TriggerPush(wsID)
}

// WrapAuthRaw wraps a mutating raw HTTP handler with authentication and role checking.
// Use this for handlers that need to handle requests directly (e.g., multipart forms).
func WrapAuthRaw(
	fn http.HandlerFunc,
	svc *handlers.Services,
	cfg *handlers.Config,
	requiredRole identityv1.WorkspaceRole,
	limiters *ratetier.Limiters,
) http.Handler {
	return wrapAuthRaw(fn, svc, cfg, requiredRole, limiters, true)
}

// WrapAuthReadRaw wraps a read-only raw HTTP handler, including POST transports
// whose request body selects a read operation rather than mutating data.
func WrapAuthReadRaw(
	fn http.HandlerFunc,
	svc *handlers.Services,
	cfg *handlers.Config,
	requiredRole identityv1.WorkspaceRole,
	limiters *ratetier.Limiters,
) http.Handler {
	return wrapAuthRaw(fn, svc, cfg, requiredRole, limiters, false)
}

func wrapAuthRaw(
	fn http.HandlerFunc,
	svc *handlers.Services,
	cfg *handlers.Config,
	requiredRole identityv1.WorkspaceRole,
	limiters *ratetier.Limiters,
	mutating bool,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Validate JWT and session (don't need context for raw handlers)
		auth, ctx, err := validateAuthWithContext(r.Context(), r, svc, cfg)
		var user *identityv1.User
		if auth != nil {
			user = auth.user
		}
		if err != nil {
			handlers.WriteError(w, r, &dto.Error{Status: http.StatusUnauthorized, Code: dto.ErrorCodeUnauthorized, Message: err.Error()})
			return
		}

		// Rate limit check for authenticated endpoints
		if tier := limiters.MatchAuth(r.Method, r.URL.Path); tier != nil {
			if !checkRateLimit(w, r, tier, getRateLimitIdentifier(tier, user, r)) {
				return
			}
		}

		// Check workspace membership if wsID is in path
		var wsID ksid.ID
		wsIDStr := r.PathValue("wsID")
		if wsIDStr != "" {
			var err error
			wsID, err = ksid.Parse(wsIDStr)
			if err != nil {
				handlers.WriteError(w, r, &dto.Error{Status: http.StatusBadRequest, Code: dto.ErrorCodeInvalidFormat, Message: "Invalid workspace ID format"})
				return
			}

			if err := checkWSMembership(user, wsID, svc, requiredRole); err != nil {
				handlers.WriteError(w, r, err)
				return
			}
		}

		// Limit request body size for raw handlers. Mutating multipart asset
		// uploads enforce their own per-quota limit in the asset handler.
		ct := r.Header.Get("Content-Type")
		isMultipart := len(ct) >= 9 && ct[:9] == "multipart"
		if (!mutating || !isMultipart) && cfg != nil {
			if limit := cfg.Snapshot().Quotas.MaxRequestBodyBytes; limit > 0 {
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
		}

		// Store user in context for raw handlers
		ctx = reqctx.WithUser(ctx, user)
		ctx = addRequestMetadataToContext(ctx, r)
		fn(w, r.WithContext(ctx))
		if mutating {
			// Commit DB changes for mutating raw handlers (e.g., asset upload).
			commitDBIfMutating(ctx, r, svc.RootRepo, handlers.GitAuthor(user))
			triggerAutoPush(svc, r.Method, wsID, nil)
		}
	})
}

// WrapGlobalAdmin wraps a handler that requires global admin privileges.
// These endpoints are for server-wide administration (stats, all users, all orgs).
// No organization context is required - just valid JWT and IsGlobalAdmin flag.
// *In must implement [dto.Validatable].
func WrapGlobalAdmin[In any, PtrIn interface {
	*In
	dto.Validatable
}, Out any](
	fn func(context.Context, *identityv1.User, PtrIn) (*Out, error),
	svc *handlers.Services,
	cfg *handlers.Config,
	limiters *ratetier.Limiters,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := addRequestMetadataToContext(r.Context(), r)

		auth, ctx, err := validateAuthWithContext(ctx, r, svc, cfg)
		var user *identityv1.User
		if auth != nil {
			user = auth.user
		}
		if err != nil {
			handlers.WriteError(w, r, &dto.Error{Status: http.StatusUnauthorized, Code: dto.ErrorCodeUnauthorized, Message: err.Error()})
			return
		}

		if !user.IsGlobalAdmin {
			handlers.WriteError(w, r, dto.Forbidden("Forbidden: global admin required"))
			return
		}

		// Rate limit check for admin endpoints
		if tier := limiters.MatchAuth(r.Method, r.URL.Path); tier != nil {
			if !checkRateLimit(w, r, tier, getRateLimitIdentifier(tier, user, r)) {
				return
			}
		}

		input := new(In)
		if !readAndDecodeBody(ctx, w, r, input, cfg) {
			return
		}

		populatePathParams(r, input)
		populateQueryParams(r, input)

		if err := PtrIn(input).Validate(); err != nil {
			handleValidationError(ctx, w, r, err)
			return
		}

		output, err := fn(ctx, user, PtrIn(input))
		commitDBIfMutating(ctx, r, svc.RootRepo, handlers.GitAuthor(user))
		writeJSONResponse(ctx, w, r, output, err)
	})
}

var (
	errUnauthorized     = errors.New("unauthorized")
	errInvalidAuthHdr   = errors.New("invalid authorization header")
	errInvalidToken     = errors.New("invalid token")
	errInvalidClaims    = errors.New("invalid claims")
	errInvalidUserIDFmt = errors.New("invalid user ID format")
	errUserNotFound     = errors.New("user not found")
	errSessionRevoked   = errors.New("session revoked")
)

// validateJWTAndSession extracts and validates the JWT token and session from the request.
// Returns the user, session ID, token string, and any error.
// Every credential must exactly match a live, persisted session owned by its subject.
// A valid credential records the session's use for least-recently-used eviction.
func validateJWTAndSession(r *http.Request, userService *identity.UserService, sessionService *identity.SessionService, jwtSecret []byte) (authUser *identityv1.User, authSessionID ksid.ID, authToken string, authErr error) {
	tokenString, err := requestCredential(r)
	if err != nil {
		return nil, 0, "", err
	}
	if sessionService == nil || len(jwtSecret) < 32 {
		return nil, 0, "", errInvalidToken
	}
	claims := &handlers.SessionClaims{}
	token, err := jwt.ParseWithClaims(tokenString, claims, func(_ *jwt.Token) (any, error) {
		return jwtSecret, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil || !token.Valid {
		return nil, 0, "", errInvalidToken
	}
	if claims.IssuedAt == nil || claims.ExpiresAt == nil || claims.IssuedAt.Unix() <= 0 ||
		!claims.ExpiresAt.After(claims.IssuedAt.Time) || claims.Email == "" {
		return nil, 0, "", errInvalidClaims
	}
	userID, err := ksid.Parse(claims.Subject)
	if err != nil || userID.IsZero() {
		return nil, 0, "", errInvalidUserIDFmt
	}
	sessionID, err := ksid.Parse(claims.SessionID)
	if err != nil || sessionID.IsZero() {
		return nil, 0, "", errInvalidToken
	}
	expected := r.Header.Get("X-Mddb-Session")
	querySession := r.URL.Query().Get("session_id")
	if len(r.Header.Values("X-Mddb-Session")) > 1 || (expected != "" && querySession != "" && expected != querySession) {
		return nil, 0, "", errInvalidToken
	}
	if expected == "" {
		expected = querySession
	}
	if expected != "" && expected != sessionID.String() {
		return nil, 0, "", errInvalidToken
	}
	session, err := sessionService.Get(sessionID)
	if err != nil || session.UserID != userID || session.ExpiresAt.AsTime().Unix() != claims.ExpiresAt.Unix() ||
		subtle.ConstantTimeCompare([]byte(session.TokenHash), []byte(utils.HashToken(tokenString))) != 1 {
		return nil, 0, "", errInvalidToken
	}
	if !session.Active(time.Now()) {
		return nil, 0, "", errSessionRevoked
	}
	user, err := userService.Get(userID)
	if err != nil {
		return nil, 0, "", errUserNotFound
	}
	sessionService.RecordUse(sessionID)
	return user, sessionID, tokenString, nil
}

// hasOrgPermission checks if the user's org role meets the required level.
// Role hierarchy: owner > admin > member > guest.
func hasOrgPermission(userRole, requiredRole identityv1.OrganizationRole) bool {
	roleLevel := map[identityv1.OrganizationRole]int{
		identityv1.OrgRoleGuest:  1,
		identityv1.OrgRoleMember: 2,
		identityv1.OrgRoleAdmin:  3,
		identityv1.OrgRoleOwner:  4,
	}
	return roleLevel[userRole] >= roleLevel[requiredRole]
}

// hasWSPermission checks if the user's workspace role meets the required level.
// Role hierarchy: admin > editor > viewer.
func hasWSPermission(userRole, requiredRole identityv1.WorkspaceRole) bool {
	roleLevel := map[identityv1.WorkspaceRole]int{
		identityv1.WSRoleViewer: 0,
		identityv1.WSRoleEditor: 1,
		identityv1.WSRoleAdmin:  2,
	}
	return roleLevel[userRole] >= roleLevel[requiredRole]
}

// populatePathParams extracts path parameters from the request and populates
// struct fields tagged with `path:"paramName"`.
func populatePathParams(r *http.Request, input any) {
	val := reflect.ValueOf(input)
	if val.Kind() != reflect.Pointer {
		return // Skip if not a pointer
	}

	elem := val.Elem()
	if elem.Kind() != reflect.Struct {
		return // Skip if not a struct
	}

	typ := elem.Type()
	jsonldbIDType := reflect.TypeFor[ksid.ID]()
	for i := range typ.NumField() {
		field := typ.Field(i)
		tag := field.Tag.Get("path")
		if tag == "" {
			continue
		}

		paramValue := r.PathValue(tag)
		if paramValue == "" {
			continue
		}

		// Set the field value based on type
		switch {
		case field.Type.Kind() == reflect.String:
			elem.Field(i).SetString(paramValue)
		case field.Type == jsonldbIDType:
			if id, err := ksid.Parse(paramValue); err == nil {
				elem.Field(i).Set(reflect.ValueOf(id))
			}
		}
	}
}

// populateQueryParams extracts query parameters from the request and populates
// struct fields tagged with `query:"paramName"`.
func populateQueryParams(r *http.Request, input any) {
	val := reflect.ValueOf(input)
	if val.Kind() != reflect.Pointer {
		return // Skip if not a pointer
	}

	elem := val.Elem()
	if elem.Kind() != reflect.Struct {
		return // Skip if not a struct
	}

	query := r.URL.Query()
	typ := elem.Type()
	for i := range typ.NumField() {
		field := typ.Field(i)
		tag := field.Tag.Get("query")
		if tag == "" {
			continue
		}

		paramValue := query.Get(tag)
		if paramValue == "" {
			continue
		}

		// Set the field value based on its type
		fieldVal := elem.Field(i)
		switch field.Type.Kind() {
		case reflect.String:
			fieldVal.SetString(paramValue)
		case reflect.Int:
			if intVal, err := strconv.Atoi(paramValue); err == nil {
				fieldVal.SetInt(int64(intVal))
			}
		default:
			// Try to use encoding.TextUnmarshaler interface for custom types
			if fieldVal.CanAddr() {
				if unmarshaler, ok := reflect.TypeAssert[encoding.TextUnmarshaler](fieldVal.Addr()); ok {
					_ = unmarshaler.UnmarshalText([]byte(paramValue))
				}
			}
		}
	}
}

// handleValidationError writes a validation error from a request's Validate
// method as the error response to r and logs it with the request ID.
func handleValidationError(ctx context.Context, w http.ResponseWriter, r *http.Request, err error) {
	if _, ok := errors.AsType[*dto.Error](err); !ok {
		err = dto.BadRequest(err.Error())
	}
	status, code := handlers.WriteError(w, r, err)
	slog.ErrorContext(ctx, "Validation error", "err", err, "statusCode", status, "code", code, "rid", reqctx.RequestID(ctx))
}

// invalidBody reports a request body that cannot be read or decoded.
func invalidBody(message string) *dto.Error {
	return &dto.Error{Status: http.StatusBadRequest, Code: dto.ErrorCodeInvalidFormat, Message: message}
}
