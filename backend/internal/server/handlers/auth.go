// Handles user authentication, registration, and session management.

package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/gomodedev/gomode/httpserver"
	"github.com/gomodedev/gomode/httpserver/ratelimit"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/email"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

// AuthHandler handles authentication requests.
type AuthHandler struct {
	svc *Services
	cfg *Config

	// verifyRateLimit allows one verification email per 10 s per user.
	verifyRateLimit *ratelimit.Limiter
}

// NewAuthHandler creates a new auth handler.
func NewAuthHandler(svc *Services, cfg *Config) *AuthHandler {
	return &AuthHandler{
		svc:             svc,
		cfg:             cfg,
		verifyRateLimit: ratelimit.New(1, 10*time.Second, 1),
	}
}

// Login handles user login and returns a JWT token.
func (h *AuthHandler) Login(ctx context.Context, req *dto.LoginRequest) (*dto.AuthResponse, error) {
	if req.Email == "" || req.Password == "" {
		return nil, dto.MissingField("email or password")
	}

	user, err := h.svc.User.Authenticate(req.Email, req.Password)
	if err != nil {
		return nil, &dto.Error{Status: http.StatusUnauthorized, Code: dto.ErrorCodeUnauthorized, Message: "Invalid credentials"}
	}

	response, sid, err := h.IssueSession(ctx, user)
	if err != nil && sid != 0 {
		err = errors.Join(err, h.svc.Session.Revoke(sid))
	}
	return response, err
}

// IssueSession builds the account response, then issues its tracked credential and session ID.
// A nonzero ID on error must be revoked; no account response is returned in that case.
func (h *AuthHandler) IssueSession(ctx context.Context, user *identityv1.User) (*dto.AuthResponse, ksid.ID, error) {
	// Build user response
	uwm, err := getUserWithMemberships(h.svc.User, h.svc.OrgMembership, h.svc.WSMembership, h.svc.Organization, h.svc.Workspace, user.ID)
	if err != nil {
		return nil, 0, dto.InternalWithError("Failed to get user response", err)
	}
	userResp := userWithMembershipsToResponse(uwm)

	// Set active context to first org/workspace
	uwm.populateActiveContext(userResp)

	token, sid, err := h.cfg.IssueToken(h.svc.Session, user, httpserver.ClientIP(ctx), reqctx.UserAgent(ctx), httpserver.Origin(ctx))
	if err != nil {
		return nil, sid, err
	}

	userResp.SessionID = sid
	return &dto.AuthResponse{
		Token: token,
		User:  userResp,
	}, sid, nil
}

// Register handles user registration.
func (h *AuthHandler) Register(ctx context.Context, req *dto.RegisterRequest) (*dto.AuthResponse, error) {
	if req.Email == "" || req.Password == "" || req.Name == "" {
		return nil, dto.MissingField("email, password, or name")
	}

	user, err := h.svc.User.Create(req.Email, req.Password, req.Name, h.cfg.Snapshot().Quotas.MaxUsers)
	if errors.Is(err, identity.ErrUserExists) {
		return nil, &dto.Error{Status: http.StatusConflict, Code: dto.ErrorCodeEmailInUse, Message: "User already exists"}
	}
	if err != nil {
		return nil, dto.InternalWithError("Failed to create user", err)
	}

	response, sid, err := h.IssueSession(ctx, user)
	if err != nil {
		if sid != 0 {
			err = errors.Join(err, h.svc.Session.Revoke(sid))
		}
		return nil, err
	}

	// Send verification email if SMTP is configured (use default locale for new users)
	if h.svc.Email != nil && h.svc.EmailVerif != nil {
		h.sendVerificationEmailAsync(ctx, user.ID, user.Email, user.Name, email.DefaultLocale)
	}

	return response, nil
}

// GetSession returns the signed-in account, or a null user for a nil user.
// Unlike GetMe, a signed-out request is not an error, so a page that only
// discovers its session never answers 401.
func (h *AuthHandler) GetSession(ctx context.Context, user *identityv1.User, _ *dto.GetSessionRequest) (*dto.SessionUserResponse, error) {
	if user == nil {
		return &dto.SessionUserResponse{}, nil
	}
	resp, err := h.GetMe(ctx, user, &dto.GetMeRequest{})
	if err != nil {
		return nil, err
	}
	return &dto.SessionUserResponse{User: resp}, nil
}

// GetMe returns the current user info.
func (h *AuthHandler) GetMe(ctx context.Context, user *identityv1.User, req *dto.GetMeRequest) (*dto.UserResponse, error) {
	// Build user response with memberships
	uwm, err := getUserWithMemberships(h.svc.User, h.svc.OrgMembership, h.svc.WSMembership, h.svc.Organization, h.svc.Workspace, user.ID)
	if err != nil {
		return nil, dto.InternalWithError("Failed to get user response", err)
	}
	userResp := userWithMembershipsToResponse(uwm)
	userResp.SessionID = reqctx.SessionID(ctx)

	// Populate active context
	uwm.populateActiveContext(userResp)

	return userResp, nil
}

// CreateOrganization creates a new organization for the authenticated user.
func (h *AuthHandler) CreateOrganization(ctx context.Context, user *identityv1.User, req *dto.CreateOrganizationRequest) (*dto.OrganizationResponse, error) {
	if req.Name == "" {
		return nil, dto.MissingField("name")
	}
	defer h.svc.userCreationLocks.lock(user.ID)()
	if req.EnsureFirst {
		for membership := range h.svc.OrgMembership.IterByUser(user.ID) {
			org, err := h.svc.Organization.Get(membership.OrganizationID)
			if err != nil {
				return nil, dto.InternalWithError("Failed to get existing organization", err)
			}
			memberCount, guestCount := h.svc.OrgMembership.CountOrgMembers(org.ID)
			workspaceCount := h.svc.Workspace.CountByOrg(org.ID)
			return organizationToResponse(org, memberCount, guestCount, workspaceCount, h.cfg.Snapshot().Quotas.ResourceQuotas), nil
		}
	}

	org, err := h.svc.Organization.Create(ctx, req.Name, user.Email, h.cfg.Snapshot().Quotas.MaxOrganizations)
	if err != nil {
		return nil, dto.InternalWithError("Failed to create organization", err)
	}

	// The owner membership checks the user's organization limit. A refusal
	// deletes the organization, releasing its server slot.
	if _, err := h.svc.OrgMembership.Create(user.ID, org.ID, identityv1.OrgRoleOwner); err != nil {
		if cleanupErr := h.svc.Organization.Delete(org.ID); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
		return nil, dto.InternalWithError("Failed to create membership", err)
	}

	memberCount, guestCount := h.svc.OrgMembership.CountOrgMembers(org.ID)
	workspaceCount := h.svc.Workspace.CountByOrg(org.ID)
	return organizationToResponse(org, memberCount, guestCount, workspaceCount, h.cfg.Snapshot().Quotas.ResourceQuotas), nil
}

// Logout revokes the current session.
func (h *AuthHandler) Logout(ctx context.Context, _ *identityv1.User, _ *dto.LogoutRequest) (*dto.OkResponse, error) {
	sessionID := reqctx.SessionID(ctx)
	if err := h.svc.Session.Revoke(sessionID); err != nil {
		slog.ErrorContext(ctx, "Failed to revoke session", "error", err, "session_id", sessionID)
		return nil, dto.InternalWithError("Failed to logout", err)
	}

	return &dto.OkResponse{Ok: true}, nil
}

// ListSessions returns all active sessions for the current user.
func (h *AuthHandler) ListSessions(ctx context.Context, user *identityv1.User, _ *dto.ListSessionsRequest) (*dto.ListSessionsResponse, error) {
	currentSessionID := reqctx.SessionID(ctx)

	sessions := make([]dto.SessionResponse, 0, 8)
	for session := range h.svc.Session.GetActiveByUserID(user.ID) {
		sessions = append(sessions, dto.SessionResponse{ID: session.ID, DeviceInfo: session.DeviceInfo, IPAddress: session.IPAddress, CountryCode: session.CountryCode, Created: session.Created, LastUsed: session.LastUsed, IsCurrent: session.ID == currentSessionID, ExpiresAt: session.ExpiresAt})
	}

	return &dto.ListSessionsResponse{Sessions: sessions}, nil
}

// RevokeSession revokes a specific session.
func (h *AuthHandler) RevokeSession(ctx context.Context, user *identityv1.User, req *dto.RevokeSessionRequest) (*dto.OkResponse, error) {
	// Verify the session belongs to the user
	session, err := h.svc.Session.Get(req.SessionID)
	if err != nil {
		return nil, dto.NotFound("Session")
	}
	if session.UserID != user.ID {
		return nil, dto.Forbidden("Cannot revoke another user's session")
	}

	if err := h.svc.Session.Revoke(req.SessionID); err != nil {
		return nil, dto.InternalWithError("Failed to revoke session", err)
	}

	return &dto.OkResponse{Ok: true}, nil
}

// RevokeAllSessions revokes all sessions for the current user except the current one.
func (h *AuthHandler) RevokeAllSessions(ctx context.Context, user *identityv1.User, _ *dto.RevokeAllSessionsRequest) (*dto.RevokeAllSessionsResponse, error) {
	currentSessionID := reqctx.SessionID(ctx)

	var toRevoke []ksid.ID
	for session := range h.svc.Session.GetActiveByUserID(user.ID) {
		if session.ID != currentSessionID {
			toRevoke = append(toRevoke, session.ID)
		}
	}

	revokedCount := 0
	for _, id := range toRevoke {
		if err := h.svc.Session.Revoke(id); err != nil {
			slog.ErrorContext(ctx, "Failed to revoke session", "error", err, "session_id", id)
			continue
		}
		revokedCount++
	}

	return &dto.RevokeAllSessionsResponse{RevokedCount: revokedCount}, nil
}

// ChangeEmail changes the user's email address after password verification.
func (h *AuthHandler) ChangeEmail(ctx context.Context, user *identityv1.User, req *dto.ChangeEmailRequest) (*dto.ChangeEmailResponse, error) {
	// Verify password
	if !h.svc.User.VerifyPassword(user.ID, req.Password) {
		return nil, &dto.Error{Status: http.StatusUnauthorized, Code: dto.ErrorCodeUnauthorized, Message: "Invalid password"}
	}

	// Check if new email is same as current
	if req.NewEmail == user.Email {
		return &dto.ChangeEmailResponse{
			Ok:            true,
			EmailVerified: user.EmailVerified,
			Message:       "Email unchanged",
		}, nil
	}

	// Check if new email is already in use by another account
	existingUser, _ := h.svc.User.GetByEmail(req.NewEmail)
	if existingUser != nil && existingUser.ID != user.ID {
		return nil, dto.EmailInUse()
	}

	// Update email and reset EmailVerified
	if _, err := h.svc.User.Modify(user.ID, func(u *identityv1.User) error {
		u.Email = req.NewEmail
		u.EmailVerified = false
		return nil
	}); err != nil {
		return nil, dto.InternalWithError("Failed to update email", err)
	}

	// Send verification email if SMTP is configured
	if h.svc.Email != nil && h.svc.EmailVerif != nil {
		locale := email.ParseLocale(user.Settings.Language)
		h.sendVerificationEmailAsync(ctx, user.ID, req.NewEmail, user.Name, locale)
	}

	return &dto.ChangeEmailResponse{
		Ok:            true,
		EmailVerified: false,
		Message:       "Email changed successfully. Please verify your new email.",
	}, nil
}

// SendVerificationEmail sends a verification email to the current user.
func (h *AuthHandler) SendVerificationEmail(ctx context.Context, user *identityv1.User, _ *dto.SendVerificationEmailRequest) (*dto.SendVerificationEmailResponse, error) {
	// Check if SMTP is configured
	if h.svc.Email == nil {
		return nil, &dto.Error{Status: http.StatusNotImplemented, Code: dto.ErrorCodeNotImplemented, Message: "Email service not configured"}
	}
	if h.svc.EmailVerif == nil {
		return nil, &dto.Error{Status: http.StatusNotImplemented, Code: dto.ErrorCodeNotImplemented, Message: "Email verification service not configured"}
	}

	// Check if email is already verified
	if user.EmailVerified {
		return &dto.SendVerificationEmailResponse{
			Ok:      true,
			Message: "Email is already verified",
		}, nil
	}

	if result := h.verifyRateLimit.Allow(user.ID.String()); !result.Allowed {
		return nil, dto.RateLimited(ratelimit.RetryAfterSeconds(result.RetryAfter))
	}

	// Create verification token
	verification, err := h.svc.EmailVerif.Create(user.ID, user.Email)
	if err != nil {
		return nil, dto.InternalWithError("Failed to create verification token", err)
	}

	// Build verify URL
	verifyURL := h.cfg.BaseURL + "/api/mddb/v1/auth/email/verify?token=" + verification.Token

	// Send email using user's language preference
	locale := email.ParseLocale(user.Settings.Language)
	if err := h.svc.Email.SendVerification(ctx, user.Email, user.Name, verifyURL, locale); err != nil {
		slog.ErrorContext(ctx, "Failed to send verification email", "err", err, "user_id", user.ID)
		return nil, dto.InternalWithError("Failed to send verification email", err)
	}

	slog.InfoContext(ctx, "Verification email sent", "user_id", user.ID, "email", user.Email, "locale", locale)

	return &dto.SendVerificationEmailResponse{
		Ok:      true,
		Message: "Verification email sent",
	}, nil
}

// VerifyEmail verifies the user's email via magic link token. It reports an
// unknown or used token as [dto.ErrorCodeNotFound], an expired one as
// [dto.ErrorCodeExpired], and an address that changed since the token was sent
// as [dto.ErrorCodeConflict].
func (h *AuthHandler) VerifyEmail(ctx context.Context, req *dto.VerifyEmailRequest) error {
	if h.svc.EmailVerif == nil {
		return &dto.Error{Status: http.StatusNotImplemented, Code: dto.ErrorCodeNotImplemented, Message: "Email verification service not configured"}
	}

	// Get verification by token
	verification, err := h.svc.EmailVerif.GetByToken(req.Token)
	if err != nil {
		return dto.NotFound("verification token")
	}

	// Check if expired
	if h.svc.EmailVerif.IsExpired(verification) {
		// Delete expired token
		_ = h.svc.EmailVerif.Delete(verification.ID)
		return dto.Expired("verification token")
	}

	// Update user's EmailVerified status
	_, err = h.svc.User.Modify(verification.UserID, func(u *identityv1.User) error {
		// Only verify if the email matches (user might have changed email since token was created)
		if u.Email != verification.Email {
			return &dto.Error{Status: http.StatusConflict, Code: dto.ErrorCodeConflict, Message: "Email address has changed since verification was requested"}
		}
		u.EmailVerified = true
		return nil
	})
	if err != nil {
		return err
	}

	// Delete the used token
	if err := h.svc.EmailVerif.Delete(verification.ID); err != nil {
		slog.WarnContext(ctx, "Failed to delete verification token", "err", err, "id", verification.ID)
	}

	slog.InfoContext(ctx, "Email verified", "user_id", verification.UserID, "email", verification.Email)

	return nil
}

// SetPassword sets or changes the user's password.
func (h *AuthHandler) SetPassword(_ context.Context, user *identityv1.User, req *dto.SetPasswordRequest) (*dto.OkResponse, error) {
	if err := h.svc.User.SetPassword(user.ID, req.CurrentPassword, req.NewPassword); err != nil {
		// Check for invalid credentials error (wrong current password)
		if err.Error() == "invalid credentials" {
			return nil, &dto.Error{Status: http.StatusUnauthorized, Code: dto.ErrorCodeUnauthorized, Message: "Invalid current password"}
		}
		return nil, dto.InternalWithError("Failed to set password", err)
	}
	return &dto.OkResponse{Ok: true}, nil
}

const (
	// verifyEmailPath is the public page that shows the outcome of a
	// verification link, with or without a session.
	verifyEmailPath = "/verify-email"
	// emailVerifiedParam marks a verified address on verifyEmailPath.
	emailVerifiedParam = "email_verified"
	// verifyErrorParam carries the dto.ErrorCode of a failed verification link
	// to verifyEmailPath, as oauthErrorParam does for OAuth.
	verifyErrorParam = "verify_error"
)

// VerifyEmailRedirect is an HTTP handler that verifies the email of a
// verification link and redirects the browser to verifyEmailPath with the
// outcome.
func (h *AuthHandler) VerifyEmailRedirect(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token := r.URL.Query().Get("token")
	if token == "" {
		h.RejectVerifyEmail(w, r, dto.MissingField("token"))
		return
	}

	req := &dto.VerifyEmailRequest{Token: token}
	if err := h.VerifyEmail(ctx, req); err != nil {
		h.RejectVerifyEmail(w, r, err)
		return
	}

	if err := h.svc.RootRepo.CommitDBChanges(ctx, git.Author{}, "verify email"); err != nil {
		slog.WarnContext(ctx, "Failed to commit email verification", "err", err)
	}

	http.Redirect(w, r, h.cfg.BaseURL+verifyEmailPath+"?"+emailVerifiedParam+"=true", http.StatusFound)
}

// RejectVerifyEmail redirects a verification link that failed with err, such
// as an expired token or a rate limit, to verifyEmailPath with the
// [dto.ErrorCode] of err in verifyErrorParam. The code defaults to
// [dto.ErrorCodeInternal]; err itself only reaches the log.
func (h *AuthHandler) RejectVerifyEmail(w http.ResponseWriter, r *http.Request, err error) {
	code := dto.ErrorCodeInternal
	if e, ok := errors.AsType[*dto.Error](err); ok {
		code = e.Code
	}
	slog.WarnContext(r.Context(), "Email verification failed", "err", err, "code", code)
	q := url.Values{verifyErrorParam: {string(code)}}
	http.Redirect(w, r, h.cfg.BaseURL+verifyEmailPath+"?"+q.Encode(), http.StatusFound)
}

// sendVerificationEmailAsync sends a verification email in the background.
// Errors are logged but don't affect the caller.
func (h *AuthHandler) sendVerificationEmailAsync(ctx context.Context, userID ksid.ID, toEmail, name string, locale email.Locale) {
	if !h.svc.StartBackground(context.WithoutCancel(ctx), 30*time.Second, func(ctx context.Context) {
		// Create verification token
		verification, err := h.svc.EmailVerif.Create(userID, toEmail)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to create verification token", "err", err, "user_id", userID)
			return
		}

		if err := h.svc.RootRepo.CommitDBChanges(ctx, git.Author{}, "create email verification"); err != nil {
			slog.ErrorContext(ctx, "Failed to commit email verification", "err", err, "user_id", userID)
		}

		// Build verify URL
		verifyURL := h.cfg.BaseURL + "/api/mddb/v1/auth/email/verify?token=" + verification.Token

		// Send email
		if err := h.svc.Email.SendVerification(ctx, toEmail, name, verifyURL, locale); err != nil {
			slog.ErrorContext(ctx, "Failed to send verification email", "err", err, "user_id", userID)
			return
		}

		slog.InfoContext(ctx, "Verification email sent", "user_id", userID, "email", toEmail, "locale", locale)
	}) {
		slog.WarnContext(ctx, "Verification email not sent: server is shutting down", "user_id", userID)
	}
}
