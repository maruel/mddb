// Owns handler services and publishes scoped workspace projection effects with bounded summary ancestry.

package handlers

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/maruel/mddb/backend/internal/storage"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/SherClockHolmes/webpush-go"
	"github.com/golang-jwt/jwt/v5"
	"github.com/gomodedev/gomode/devicelogin"
	"github.com/maruel/apisdkgen/apitime"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/email"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
	"github.com/maruel/mddb/backend/internal/server/sse"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	"github.com/maruel/mddb/backend/internal/syncsvc"
	"github.com/maruel/mddb/backend/internal/utils"
)

// Services holds all service dependencies for handlers.
type Services struct {
	FileStore        *content.FileStoreService
	Search           *content.SearchService
	User             *identity.UserService
	Organization     *identity.OrganizationService
	Workspace        *identity.WorkspaceService
	OrgInvitation    *identity.OrganizationInvitationService
	WSInvitation     *identity.WorkspaceInvitationService
	OrgMembership    *identity.OrganizationMembershipService
	WSMembership     *identity.WorkspaceMembershipService
	Session          *identity.SessionService
	EmailVerif       *identity.EmailVerificationService // may be nil
	Email            *email.Service                     // may be nil
	RootRepo         *git.RootRepo
	SyncService      *syncsvc.Service                  // may be nil
	Notification     *identity.NotificationService     // may be nil
	PushSubscription *identity.PushSubscriptionService // may be nil
	Broker           *sse.Broker

	userCreationLocks     keyedMutex
	rootPageCreationLocks keyedMutex

	background sync.WaitGroup

	backgroundMu     sync.Mutex
	backgroundCancel context.CancelFunc
	backgroundCtx    context.Context
	backgroundDone   chan struct{}
	// The count closes backgroundDone without starting another goroutine to wait.
	backgroundCount  int
	backgroundClosed bool
}

// StartBackground starts work owned by the services. It returns false after shutdown.
func (s *Services) StartBackground(ctx context.Context, timeout time.Duration, fn func(context.Context)) bool {
	s.backgroundMu.Lock()
	defer s.backgroundMu.Unlock()
	if s.backgroundClosed {
		return false
	}
	if s.backgroundCtx == nil {
		s.backgroundCtx, s.backgroundCancel = context.WithCancel(context.Background())
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	stop := context.AfterFunc(s.backgroundCtx, cancel) //nolint:contextcheck // Shutdown also cancels the task's request-derived context.
	s.backgroundCount++
	s.background.Go(func() {
		defer func() {
			stop()
			cancel()
			s.backgroundMu.Lock()
			s.backgroundCount--
			if s.backgroundClosed && s.backgroundCount == 0 {
				close(s.backgroundDone)
			}
			s.backgroundMu.Unlock()
		}()
		fn(ctx)
	})
	return true
}

// StopBackground cancels owned work and waits until it completes or ctx expires.
// No new work is accepted after this call starts.
func (s *Services) StopBackground(ctx context.Context) error {
	s.backgroundMu.Lock()
	if !s.backgroundClosed {
		s.backgroundClosed = true
		if s.backgroundCancel != nil {
			s.backgroundCancel()
		}
		if s.backgroundCount != 0 {
			s.backgroundDone = make(chan struct{})
		}
	}
	done := s.backgroundDone
	s.backgroundMu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		s.background.Wait()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// PublishAssetEvent notifies asset-list consumers without invalidating the
// node's page/schema representation. Saving an asset does not change index.md.
func (s *Services) PublishAssetEvent(ctx context.Context, wsID, nodeID, actorID ksid.ID) {
	s.publishWorkspaceEvent(ctx, wsID, actorID, &dto.WorkspaceEvent{Type: dto.EventNodeUpdated, NodeID: nodeID, Aspects: []dto.EventAspect{dto.EventAspectAssets}})
}

// PublishNodeDeletion publishes the committed removed targets and ancestry.
func (s *Services) PublishNodeDeletion(ctx context.Context, wsID ksid.ID, deleted content.NodeDeletion, actorID ksid.ID) {
	event := dto.WorkspaceEvent{Type: dto.EventNodeDeleted, NodeID: deleted.NodeID, ParentID: deleted.ParentID, AffectedIDs: deleted.IDs,
		Aspects: []dto.EventAspect{dto.EventAspectCatalog, dto.EventAspectHierarchy, dto.EventAspectSummary}}
	if deleted.Resync {
		event = dto.WorkspaceEvent{Type: dto.EventResync}
	}
	s.publishWorkspaceEvent(ctx, wsID, actorID, &event)
}

// PublishNodeMove publishes the committed ancestry transition.
func (s *Services) PublishNodeMove(ctx context.Context, wsID, nodeID ksid.ID, move content.NodeMove, actorID ksid.ID) {
	if !move.Changed {
		return
	}
	s.publishWorkspaceEvent(ctx, wsID, actorID, &dto.WorkspaceEvent{Type: dto.EventNodeMoved, NodeID: nodeID, ParentID: move.ParentID, OldParentID: move.OldParentID,
		Aspects: []dto.EventAspect{dto.EventAspectCatalog, dto.EventAspectHierarchy, dto.EventAspectSummary}})
}

func (s *Services) publishWorkspaceEvent(ctx context.Context, wsID, actorID ksid.ID, event *dto.WorkspaceEvent) {
	if s.Broker == nil {
		return
	}
	if event.Type != dto.EventResync {
		event.ActorID, event.RequestID = actorID, reqctx.RequestID(ctx)
		if event.Modified.IsZero() {
			event.Modified = apitime.Now()
		}
	}
	if slices.Contains(event.Aspects, dto.EventAspectHierarchy) {
		store, err := s.FileStore.GetWorkspaceStore(ctx, wsID)
		if err == nil {
			parents := []ksid.ID{event.ParentID}
			if event.Type == dto.EventNodeMoved && event.OldParentID != event.ParentID {
				parents = append(parents, event.OldParentID)
			}
			for _, id := range parents {
				if id == 0 {
					continue
				}
				var parent ksid.ID
				parent, err = store.NodeParent(ctx, id)
				if err != nil {
					break
				}
				if !slices.Contains(event.SummaryParents, parent) {
					event.SummaryParents = append(event.SummaryParents, parent)
				}
			}
		}
		if err != nil {
			// Ancestry cannot be proven after a concurrent removal/cancellation. Do not
			// leave an authorized list with an undelivered summary change.
			event = &dto.WorkspaceEvent{Type: dto.EventResync}
		}
	}
	s.Broker.Publish(wsID, event)
}

// PublishNodeEvent publishes a node change carrying the node's own revision, so
// subscribers can tell their own write apart from a concurrent edit.
func (s *Services) PublishNodeEvent(ctx context.Context, wsID ksid.ID, eventType dto.EventType, node *content.Node, actorID ksid.ID) {
	if s.Broker == nil {
		return
	}
	var aspects []dto.EventAspect
	if eventType == dto.EventNodeCreated {
		aspects = []dto.EventAspect{dto.EventAspectBody, dto.EventAspectCatalog, dto.EventAspectHierarchy, dto.EventAspectSummary}
	} else {
		if node.Changes.Body {
			aspects = append(aspects, dto.EventAspectBody)
		}
		if node.Changes.Metadata {
			aspects = append(aspects, dto.EventAspectMetadata)
		}
		if node.Changes.Type {
			aspects = append(aspects, dto.EventAspectSummary)
		}
		if node.Changes.Schema {
			aspects = append(aspects, dto.EventAspectSchema)
		}
		if node.Changes.Title {
			aspects = append(aspects, dto.EventAspectCatalog, dto.EventAspectSummary)
		}
		if len(aspects) == 0 {
			return
		}
	}
	s.publishWorkspaceEvent(ctx, wsID, actorID, &dto.WorkspaceEvent{
		Aspects:   aspects,
		ParentID:  node.ParentID,
		Type:      eventType,
		NodeID:    node.ID,
		ActorID:   actorID,
		Modified:  node.Modified,
		Revision:  node.Revision,
		RequestID: reqctx.RequestID(ctx),
	})
}

// PublishRecordEvent publishes a record-level workspace SSE event.
func (s *Services) PublishRecordEvent(ctx context.Context, wsID, nodeID, recordID, actorID ksid.ID) {
	if s.Broker == nil {
		return
	}
	s.Broker.Publish(wsID, &dto.WorkspaceEvent{
		Aspects:   []dto.EventAspect{dto.EventAspectRecords},
		Type:      dto.EventRecordsChanged,
		NodeID:    nodeID,
		RecordID:  recordID,
		ActorID:   actorID,
		Modified:  apitime.Now(),
		RequestID: reqctx.RequestID(ctx),
	})
}

// Emit creates a notification and asynchronously dispatches it via enabled channels.
// It never blocks or returns errors — delivery failures are logged and ignored.
func (svc *Services) Emit(ctx context.Context, vapid *vapidKeys, userID ksid.ID, notifType identityv1.NotificationType, title, body, resourceID string, actorID ksid.ID) {
	if svc.Notification == nil {
		return
	}

	// Persist notification to the database.
	n, err := svc.Notification.Create(userID, notifType, title, body, resourceID, actorID)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to create notification", "err", err, "user_id", userID, "type", notifType)
		return
	}

	// Determine channels from user preferences.
	user, err := svc.User.Get(userID)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to get user for notification dispatch", "err", err, "user_id", userID)
		return
	}
	channels := identity.EffectiveChannels(&user.Settings.NotificationPrefs, notifType)

	// Web Push (async, fire-and-forget).
	if channels.Web && vapid != nil && svc.PushSubscription != nil {
		if !svc.StartBackground(context.WithoutCancel(ctx), 30*time.Second, func(ctx context.Context) {
			payload, _ := json.Marshal(map[string]string{
				"id":    n.ID.String(),
				"title": n.Title,
				"body":  n.Body,
				"type":  string(n.Type),
			})
			for sub := range svc.PushSubscription.ListByUser(userID) {
				// The login that registered this browser ended: stop delivering to it.
				if login, err := svc.Session.Get(sub.SessionID); err != nil || login.UserID != userID || !login.Active(time.Now()) {
					if err := svc.PushSubscription.Delete(sub.ID); err != nil {
						slog.ErrorContext(ctx, "Failed to delete push subscription of an ended login", "err", err, "sub_id", sub.ID)
					}
					continue
				}
				resp, err := webpush.SendNotificationWithContext(ctx, payload, &webpush.Subscription{
					Endpoint: sub.Endpoint,
					Keys:     webpush.Keys{P256dh: sub.P256dh, Auth: sub.Auth},
				}, &webpush.Options{
					VAPIDPublicKey:  vapid.Public,
					VAPIDPrivateKey: vapid.Private,
					TTL:             86400,
				})
				if err != nil {
					slog.ErrorContext(ctx, "Web push send failed", "err", err, "endpoint", sub.Endpoint)
					continue
				}
				_ = resp.Body.Close()
				// 410 Gone means subscription is invalid — auto-delete.
				if resp.StatusCode == http.StatusGone {
					if err := svc.PushSubscription.Delete(sub.ID); err != nil {
						slog.ErrorContext(ctx, "Failed to delete expired push subscription", "err", err, "sub_id", sub.ID)
					}
				}
			}
		}) {
			slog.WarnContext(ctx, "Web push skipped during shutdown", "user_id", userID)
		}
	}
}

// ActiveWorkspaceID resolves the workspace the API treats as active for user:
// the most recent accessible entry from the user's LRU, otherwise the default
// workspace chosen from their memberships. It reuses populateActiveContext so
// non-HTTP surfaces such as the Go Mode MCP endpoint agree with the workspace
// the UI shows instead of failing when nothing was recorded yet. Returns the
// zero ID when the user has no accessible workspace.
func (s *Services) ActiveWorkspaceID(user *identityv1.User) ksid.ID {
	if user == nil {
		return 0
	}
	uwm, err := getUserWithMemberships(s.User, s.OrgMembership, s.WSMembership, s.Organization, s.Workspace, user.ID)
	if err != nil {
		return 0
	}
	var resp dto.UserResponse
	uwm.populateActiveContext(&resp)
	return resp.WorkspaceID
}

// WorkspaceAccess is a user's current access to a workspace.
type WorkspaceAccess struct {
	Role identityv1.WorkspaceRole
	// Since is a lower bound of when the access that Role reflects became
	// continuous: the latest of the creation of the memberships that admit the
	// user and of the organization role's last change. An owner or admin is
	// admitted by the organization membership alone; a member or guest also by
	// the workspace membership. Removing and recreating a membership, or
	// promoting an organization member to admin, which admits it to every
	// workspace of the organization, moves it forward. A workspace role change
	// does not: the workspace stream delivers the same events to every role.
	Since time.Time
}

// WorkspaceAccess applies current workspace membership and the organization owner/admin override.
// It returns NOT_FOUND for an unknown workspace and FORBIDDEN without membership.
func (svc *Services) WorkspaceAccess(user *identityv1.User, wsID ksid.ID) (WorkspaceAccess, *dto.APIError) {
	ws, err := svc.Workspace.Get(wsID)
	if err != nil {
		return WorkspaceAccess{}, dto.NewAPIError(http.StatusNotFound, dto.ErrorCodeNotFound, "Workspace not found")
	}

	orgMem, err := svc.OrgMembership.Get(user.ID, ws.OrganizationID)
	if err != nil {
		return WorkspaceAccess{}, dto.NewAPIError(http.StatusForbidden, dto.ErrorCodeForbidden, "Forbidden: not a member of this organization")
	}
	// RoleSince is zero until the first role change and in rows released
	// binaries wrote; Created then dates the role, and the maximum keeps it.
	access := WorkspaceAccess{Since: orgMem.Created.AsTime()}
	if t := orgMem.RoleSince.AsTime(); t.After(access.Since) {
		access.Since = t
	}
	if orgMem.Role == identityv1.OrgRoleOwner || orgMem.Role == identityv1.OrgRoleAdmin {
		access.Role = identityv1.WSRoleAdmin
		return access, nil
	}
	wsMem, err := svc.WSMembership.Get(user.ID, wsID)
	if err != nil {
		return WorkspaceAccess{}, dto.NewAPIError(http.StatusForbidden, dto.ErrorCodeForbidden, "Forbidden: not a member of this workspace")
	}
	if t := wsMem.Created.AsTime(); t.After(access.Since) {
		access.Since = t
	}
	access.Role = wsMem.Role
	return access, nil
}

// createWorkspace admits a workspace in orgID against the server and
// organization limits, initializes its storage, then makes user its admin. A
// later failure deletes the row and storage, which releases the slot.
func (s *Services) createWorkspace(ctx context.Context, cfg *Config, orgID ksid.ID, user *identityv1.User, name string) (*identityv1.Workspace, error) {
	ws, err := s.Workspace.Create(ctx, orgID, name, cfg.Snapshot().Quotas.MaxWorkspaces)
	if err != nil {
		return nil, dto.InternalWithError("Failed to create workspace", err)
	}
	if err := s.FileStore.InitWorkspace(ctx, ws.ID); err != nil {
		err = errors.Join(err, s.rollbackUnpublishedWorkspace(ws.ID))
		return nil, dto.InternalWithError("Failed to initialize workspace storage", err)
	}
	// Publish membership only after the workspace can be opened by the user.
	if _, err := s.WSMembership.Create(user.ID, ws.ID, identityv1.WSRoleAdmin); err != nil {
		err = errors.Join(err, s.rollbackUnpublishedWorkspace(ws.ID))
		return nil, dto.InternalWithError("Failed to create workspace membership", err)
	}
	return ws, nil
}

func (s *Services) rollbackUnpublishedWorkspace(wsID ksid.ID) error {
	return errors.Join(s.Workspace.Delete(wsID), s.FileStore.DiscardWorkspace(wsID))
}

// isOrgOwner reports whether the user owns the organization. Only an owner
// grants, changes, or removes the owner role; an administrator cannot raise
// itself to it.
func (s *Services) isOrgOwner(userID, orgID ksid.ID) bool {
	m, err := s.OrgMembership.Get(userID, orgID)
	return err == nil && m.Role == identityv1.OrgRoleOwner
}

// isOrgGuest reports whether the user is a guest of the organization.
func (s *Services) isOrgGuest(userID, orgID ksid.ID) bool {
	m, err := s.OrgMembership.Get(userID, orgID)
	return err == nil && m.Role == identityv1.OrgRoleGuest
}

// BandwidthUpdater allows updating bandwidth limits at runtime.
type BandwidthUpdater interface {
	Update(maxBytesPerSecond int64)
}

// RateLimitsUpdater allows updating rate limits at runtime.
type RateLimitsUpdater interface {
	Update(limits storagev1.RateLimits)
}

// Config holds configuration values needed by handlers.
type Config struct {
	*storage.ServerSettings

	BaseURL   string
	Version   string
	GoVersion string
	Revision  string
	Dirty     bool
}

// GenerateSignedAssetURL creates a parent-session-bound rooted asset link.
// Without a validated host session it returns no link; user-only contexts cannot delegate access.
func (c *Config) GenerateSignedAssetURL(ctx context.Context, wsID, nodeID ksid.ID, name string) string {
	session := reqctx.Session(ctx)
	if session == nil {
		return ""
	}
	sid := session.ID.String()
	expiry := min(time.Now().Add(AssetURLExpiry).Unix(), session.ExpiresAt.AsTime().Unix())
	path := fmt.Sprintf("%s/%s/%s", wsID, nodeID, name)
	sig := c.generateSignature(path, sid, expiry)
	urlPath := fmt.Sprintf("%s/%s/%s", wsID, nodeID, url.PathEscape(name))
	return fmt.Sprintf("/assets/%s?sig=%s&exp=%d&sid=%s", urlPath, sig, expiry, sid)
}

// generateSignature creates an HMAC-SHA256 signature for asset access.
func (c *Config) generateSignature(path, sid string, expiry int64) string {
	data := fmt.Sprintf("mddb-asset-session-v1:%s:%s:%d", path, sid, expiry)
	mac := hmac.New(sha256.New, c.Snapshot().JWTSecret)
	mac.Write([]byte(data))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyAssetSignature checks if the provided signature is valid.
func (c *Config) VerifyAssetSignature(path, sid, sig string, expiry int64) bool {
	expected := c.generateSignature(path, sid, expiry)
	return hmac.Equal([]byte(expected), []byte(sig))
}

// AssetURLExpiry is the default duration for which signed asset URLs are valid.
const AssetURLExpiry = 1 * time.Hour

const tokenExpiration = 31 * 24 * time.Hour

// SessionClaims binds a host JWT to its persisted session and account.
type SessionClaims struct {
	jwt.RegisteredClaims

	SessionID string `json:"sid"`
	Email     string `json:"email"`
}

// IssueToken persists a session and returns its signed credential and non-secret ID.
// A nonzero ID on error identifies partial creation that the caller must revoke.
// Errors are dto API errors, so callers return them unchanged.
func (c *Config) IssueToken(sessionSvc *identity.SessionService, user *identityv1.User, clientIP, userAgent, countryCode string) (credential string, id ksid.ID, err error) {
	cfg := c.Snapshot()
	now := time.Now().Truncate(time.Second)
	expiresAt := now.Add(tokenExpiration)
	sessionID := ksid.NewID()
	claims := SessionClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   user.ID.String(),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
			IssuedAt:  jwt.NewNumericDate(now),
		},
		SessionID: sessionID.String(),
		Email:     user.Email,
	}

	// Generate the token
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, &claims)
	tokenString, err := token.SignedString(cfg.JWTSecret)
	if err != nil {
		return "", 0, dto.InternalWithError("token_generation", err)
	}

	// Create session with the pre-generated ID and token hash
	deviceInfo := devicelogin.UserAgent(userAgent)
	if created, err := sessionSvc.CreateWithID(sessionID, user.ID, utils.HashToken(tokenString), deviceInfo, clientIP, countryCode, apitime.FromTime(expiresAt), cfg.Quotas.MaxSessionsPerUser); err != nil {
		err = dto.InternalWithError("session_creation", err)
		if created != nil {
			return tokenString, sessionID, err
		}
		return "", 0, err
	}

	return tokenString, sessionID, nil
}

// VAPIDKeys returns a VAPIDKeys pair from the Config, or nil if unconfigured.
func (c *Config) VAPIDKeys() *vapidKeys {
	if c.Snapshot().VAPID.PublicKey == "" || c.Snapshot().VAPID.PrivateKey == "" {
		return nil
	}
	return &vapidKeys{Public: c.Snapshot().VAPID.PublicKey, Private: c.Snapshot().VAPID.PrivateKey}
}

// SessionCookieName identifies the host-only HttpOnly browser credential.
const SessionCookieName = "__Host-mddb_session"

// WriteSessionCookie serializes an already-issued session as a Secure, HttpOnly
// cookie. Local development uses localhost, which browsers treat as trustworthy.
func (c *Config) WriteSessionCookie(w http.ResponseWriter, token string) error {
	claims := &SessionClaims{}
	if _, err := jwt.ParseWithClaims(token, claims, func(_ *jwt.Token) (any, error) { return c.Snapshot().JWTSecret, nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired()); err != nil {
		return err
	}
	if claims.ExpiresAt == nil {
		return errors.New("session expiry missing")
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookieName, Value: token, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: claims.ExpiresAt.Time, MaxAge: int(math.Ceil(time.Until(claims.ExpiresAt.Time).Seconds()))})
	w.Header().Set("Cache-Control", "no-store")
	return nil
}

// ClearSessionCookie expires the browser credential after server-side revocation.
func ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: SessionCookieName, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	w.Header().Set("Cache-Control", "no-store")
}
