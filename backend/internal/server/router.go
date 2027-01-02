// HTTP router: /api/mddb/v1 route table, auth wrappers, OAuth providers, MCP and voice endpoints, security headers

// Package server implements HTTP routing, middleware, and request handling.
//
// It provides handler composition utilities (Wrap, WrapAuth) for type-safe routes
// with JWT authentication, role-based access control, and automatic JSON marshaling.
// It also serves the embedded SolidJS frontend.
package server

//go:generate go run ../cmd/gen-contracts

import (
	"context"
	"crypto/rsa"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/maruel/mddb/backend/internal/storage"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/gomodedev/gomode"
	"github.com/gomodedev/gomode/httpserver"
	"github.com/gomodedev/gomode/httpserver/geoip"
	"github.com/gomodedev/gomode/voicegateway"
	"github.com/maruel/mddb/backend/frontend"
	"github.com/maruel/mddb/backend/internal/githubapp"
	"github.com/maruel/mddb/backend/internal/server/bandwidth"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/handlers"
	"github.com/maruel/mddb/backend/internal/server/ratetier"
)

// Config holds configuration for the router.
type Config struct {
	*storage.ServerSettings

	ConfigDir      string
	BaseURL        string
	Version        string
	GoVersion      string
	Revision       string
	Dirty          bool
	FastRateLimits bool // Multiply every rate limit for the e2e suite.
	OAuth          OAuthConfig
	GitHubApp      GitHubAppConfig
	IPGeo          *geoip.Checker
	TrustedProxies []netip.Prefix // Direct peers whose X-Forwarded-For and X-Real-IP are honored.
	VoiceBridge    voicegateway.Server
	ExternalVoice  *ExternalVoiceGateway
}

// GitHubAppConfig holds GitHub App credentials for installation-based auth.
type GitHubAppConfig struct {
	AppID         int64
	PrivateKey    *rsa.PrivateKey // parsed PEM at startup
	WebhookSecret string
}

// OAuthConfig holds OAuth provider credentials.
type OAuthConfig struct {
	GoogleClientID     string
	GoogleClientSecret string
	MSClientID         string
	MSClientSecret     string
	GitHubClientID     string
	GitHubClientSecret string
	TestOAuth          bool // When true, OAuth login bypasses real providers and uses fake accounts.
}

// Router serves HTTP requests and owns rate-limiter cleanup workers.
// Construct it with NewRouter and close it when the HTTP server shuts down.
type Router struct {
	handler  http.Handler
	limiters *ratetier.Limiters
}

// NewRouter creates and configures the HTTP router.
// Serves API endpoints at /api/* and static SolidJS frontend at /.
// Services.Email and Services.EmailVerif may be nil when no email sender is configured.
// log receives router setup and transport diagnostics.
func NewRouter(log *slog.Logger, svc *handlers.Services, cfg *Config) *Router {
	mux := &http.ServeMux{}
	settings := goModeSettings(cfg.Version, cfg.VoiceBridge != nil)
	if cfg.ExternalVoice != nil {
		settings.WebShell.VoiceGateway = gomode.VoiceGatewaySettings{URL: cfg.ExternalVoice.URL, AuthRequired: true, TokenEndpoint: voiceTokenEndpoint}
	}
	goModeHandler, err := gomode.NewHandler(&settings)
	if err != nil {
		log.Error("Go Mode discovery disabled", "err", err)
	} else {
		mux.Handle("GET /.well-known/gomode.json", goModeHandler)
	}

	limiters := ratetier.NewLimiters(cfg.Snapshot().RateLimits, cfg.FastRateLimits)

	// Create bandwidth limiter
	bandwidthLim := bandwidth.NewLimiter(cfg.Snapshot().Quotas.MaxEgressBandwidthBps)

	// Create handler config from server config
	hcfg := &handlers.Config{
		ServerSettings: cfg.ServerSettings,
		BaseURL:        cfg.BaseURL,
		Version:        cfg.Version,
		GoVersion:      cfg.GoVersion,
		Revision:       cfg.Revision,
		Dirty:          cfg.Dirty,
	}

	// Auth handler (needs New* for map initialization)
	authh := handlers.NewAuthHandler(svc, hcfg)
	mountDeviceLogin(log, mux, svc, cfg, hcfg, authh, limiters)
	if cfg.ExternalVoice != nil {
		// The Go Mode Android shell uses GET; browser clients use POST.
		token := WrapAuthReadRaw(cfg.ExternalVoice.serveToken, svc, hcfg, identityv1.WSRoleViewer, limiters)
		mux.Handle("GET "+voiceTokenEndpoint, token)
		mux.Handle("POST "+voiceTokenEndpoint, token)
		if cfg.ExternalVoice.tokens != nil {
			mux.HandleFunc("GET /.well-known/oauth-authorization-server", cfg.ExternalVoice.serveMetadata)
			mux.HandleFunc("GET /oauth/jwks", cfg.ExternalVoice.serveJWKS)
		}
	} else if cfg.VoiceBridge != nil {
		voice := newVoiceGateway(log, svc.Session, cfg.VoiceBridge)
		serve := WrapAuthReadRaw(voice.ServeHTTP, svc, hcfg, identityv1.WSRoleViewer, limiters)
		// Browser ticket redemptions authenticate their own single-use ticket and
		// restore the issuing mddb identity through mddbVoiceAuth; mddb
		// authenticates every other route before voice applies admission rules.
		for rt := range voicegateway.EmbeddedRoutes() {
			if rt.TicketAuth {
				mux.Handle(rt.Pattern, voice)
			} else {
				mux.Handle(rt.Pattern, serve)
			}
		}
	}

	// Content handlers
	ah := &handlers.AssetHandler{Svc: svc, Cfg: hcfg}
	nh := &handlers.NodeHandler{Svc: svc, Cfg: hcfg}
	sh := &handlers.SearchHandler{Svc: svc}

	// Go Mode MCP: workspace-scoped reads for every member, writes for editors.
	focus := newVoiceFocusState()
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/gomode/focus", WrapAuthReadRaw(goModeFocus(svc, hcfg, focus), svc, hcfg, identityv1.WSRoleViewer, limiters))
	if err := (&workspaceRegistry{svc: svc}).validateTools(); err != nil {
		log.Error("Go Mode MCP disabled: invalid tools", "err", err)
	} else {
		mcpHandler := WrapAuthReadRaw(goModeMCP(log, svc, hcfg, nh, focus, &limiters.Write), svc, hcfg, identityv1.WSRoleViewer, limiters)
		mux.Handle("POST "+goModeMCPEndpoint, mcpHandler)
		mux.Handle("GET "+goModeMCPEndpoint, mcpHandler)
		mux.Handle("DELETE "+goModeMCPEndpoint, mcpHandler)
	}

	// Other handlers
	uh := &handlers.UserHandler{Svc: svc}
	ih := &handlers.InvitationHandler{Svc: svc, Cfg: hcfg}
	mh := &handlers.MembershipHandler{Svc: svc}
	orgh := &handlers.OrganizationHandler{Svc: svc, Cfg: hcfg}
	// GitHub App client for git remote handler.
	var ghAppClient *githubapp.Client
	if cfg.GitHubApp.PrivateKey != nil {
		ghAppClient = githubapp.NewClient(cfg.GitHubApp.AppID, cfg.GitHubApp.PrivateKey)
	}
	grh := &handlers.GitRemoteHandler{Svc: svc, GitHubApp: ghAppClient}

	// Health check (public)
	hh := &handlers.HealthHandler{Cfg: hcfg, RootRepo: svc.RootRepo, FileStore: svc.FileStore}
	mux.Handle("/api/mddb/v1/health", Wrap(hh.GetHealth, hcfg, limiters))

	// Admin endpoints (requires IsGlobalAdmin)
	adminh := &handlers.AdminHandler{Svc: svc, RateLimitCounts: limiters.Counts, ServerStartTime: limiters.StartTime}
	mux.Handle("GET /api/mddb/v1/admin/server", WrapGlobalAdmin(adminh.GetServerDetail, svc, hcfg, limiters))

	// Server config endpoints (requires IsGlobalAdmin)
	serverh := &handlers.ServerHandler{Settings: cfg.ServerSettings, ConfigDir: cfg.ConfigDir, BandwidthLimiter: bandwidthLim, RateLimiters: limiters}
	mux.Handle("GET /api/mddb/v1/server/config", WrapGlobalAdmin(serverh.GetConfig, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/server/config", WrapGlobalAdmin(serverh.UpdateConfig, svc, hcfg, limiters))

	// OAuth handler setup (needed before auth routes)
	oh := handlers.NewOAuthHandler(svc, hcfg)
	base := strings.TrimRight(cfg.BaseURL, "/")
	var providers []identityv1.OAuthProvider
	if cfg.OAuth.GoogleClientID != "" && cfg.OAuth.GoogleClientSecret != "" {
		oh.AddProvider(identityv1.OAuthProviderGoogle, cfg.OAuth.GoogleClientID, cfg.OAuth.GoogleClientSecret, base+handlers.OAuthCallbackPath(identityv1.OAuthProviderGoogle))
		providers = append(providers, identityv1.OAuthProviderGoogle)
	}
	if cfg.OAuth.MSClientID != "" && cfg.OAuth.MSClientSecret != "" {
		oh.AddProvider(identityv1.OAuthProviderMicrosoft, cfg.OAuth.MSClientID, cfg.OAuth.MSClientSecret, base+handlers.OAuthCallbackPath(identityv1.OAuthProviderMicrosoft))
		providers = append(providers, identityv1.OAuthProviderMicrosoft)
	}
	if cfg.OAuth.GitHubClientID != "" && cfg.OAuth.GitHubClientSecret != "" {
		oh.AddProvider(identityv1.OAuthProviderGitHub, cfg.OAuth.GitHubClientID, cfg.OAuth.GitHubClientSecret, base+handlers.OAuthCallbackPath(identityv1.OAuthProviderGitHub))
		providers = append(providers, identityv1.OAuthProviderGitHub)
	}
	if len(providers) > 0 {
		log.Info("OAuth providers initialized", "providers", providers)
	} else {
		log.Info("No OAuth providers configured")
	}

	// In an e2e build, use a fake handler that bypasses real OAuth providers.
	loginRedirect := oh.LoginRedirect
	if cfg.OAuth.TestOAuth {
		toh := handlers.NewFakeOAuthHandler(svc, hcfg, providers)
		loginRedirect = toh.LoginRedirect
	}

	// OAuth browser navigations. Start only signs a state cookie and redirects, so it costs an
	// unauthenticated read. Callback exchanges the code with the provider and issues a session, so
	// it costs one authentication attempt, as a password login does.
	mux.HandleFunc(handlers.OAuthStartPattern, rateLimitNavigation(&limiters.ReadUnauth, oh.RejectLoginRedirect, loginRedirect))
	mux.HandleFunc(handlers.OAuthCallbackPattern, rateLimitNavigation(&limiters.Auth, oh.RejectCallback, oh.Callback))

	// Auth endpoints - /api/mddb/v1/auth/*
	// Public
	mux.Handle("POST /api/mddb/v1/auth/login", WrapWithSvc(authh.Login, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/register", WrapWithSvc(authh.Register, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/browser/login", wrapBrowserLogin(authh.Login, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/browser/register", wrapBrowserLogin(authh.Register, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/browser/logout", wrapBrowserLogout(authh, svc, hcfg, limiters))
	mux.Handle("GET /api/mddb/v1/auth/invitations/org", Wrap(ih.GetOrgInvitationInfo, hcfg, limiters))
	mux.Handle("GET /api/mddb/v1/auth/invitations/ws", Wrap(ih.GetWSInvitationInfo, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/invitations/org/accept", WrapAuth(ih.AcceptOrgInvitation, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/invitations/ws/accept", WrapAuth(ih.AcceptWSInvitation, svc, hcfg, limiters))
	// A browser navigation that consumes a token: guessing one costs an authentication attempt.
	mux.HandleFunc("GET /api/mddb/v1/auth/email/verify", rateLimitNavigation(&limiters.Auth, authh.RejectVerifyEmail, authh.VerifyEmailRedirect))
	mux.Handle("GET /api/mddb/v1/auth/providers", Wrap(oh.ListProviders, hcfg, limiters))
	// Authenticated
	mux.Handle("GET /api/mddb/v1/auth/me", WrapAuth(authh.GetMe, svc, hcfg, limiters))
	mux.Handle("GET /api/mddb/v1/auth/session", WrapOptionalAuth(authh.GetSession, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/logout", WrapAuth(authh.Logout, svc, hcfg, limiters))
	mux.Handle("GET /api/mddb/v1/auth/sessions", WrapAuth(authh.ListSessions, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/sessions/revoke", WrapAuth(authh.RevokeSession, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/sessions/revoke-all", WrapAuth(authh.RevokeAllSessions, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/email", WrapAuth(authh.ChangeEmail, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/email/send-verification", WrapAuth(authh.SendVerificationEmail, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/switch-workspace", WrapAuth(mh.SwitchWorkspace, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/settings", WrapAuth(uh.UpdateUserSettings, svc, hcfg, limiters))
	// Raw: the response also sets the OAuth state cookie.
	mux.Handle("POST /api/mddb/v1/auth/oauth/link", WrapAuthReadRaw(oh.LinkOAuth, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("POST /api/mddb/v1/auth/oauth/unlink", WrapAuth(oh.UnlinkOAuth, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/auth/password", WrapAuth(authh.SetPassword, svc, hcfg, limiters))

	// Organization endpoints - /api/mddb/v1/organizations/*
	mux.Handle("POST /api/mddb/v1/organizations", WrapAuth(authh.CreateOrganization, svc, hcfg, limiters))
	mux.Handle("GET /api/mddb/v1/organizations/{orgID}", WrapOrgAuth(orgh.GetOrganization, svc, hcfg, identityv1.OrgRoleMember, limiters))
	mux.Handle("POST /api/mddb/v1/organizations/{orgID}", WrapOrgAuth(orgh.UpdateOrganization, svc, hcfg, identityv1.OrgRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/organizations/{orgID}/settings", WrapOrgAuth(orgh.UpdateOrgPreferences, svc, hcfg, identityv1.OrgRoleAdmin, limiters))
	mux.Handle("GET /api/mddb/v1/organizations/{orgID}/users", WrapOrgAuth(uh.ListUsers, svc, hcfg, identityv1.OrgRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/organizations/{orgID}/users/role", WrapOrgAuth(uh.UpdateOrgMemberRole, svc, hcfg, identityv1.OrgRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/organizations/{orgID}/users/remove", WrapOrgAuth(uh.RemoveOrgMember, svc, hcfg, identityv1.OrgRoleAdmin, limiters))
	mux.Handle("GET /api/mddb/v1/organizations/{orgID}/invitations", WrapOrgAuth(ih.ListOrgInvitations, svc, hcfg, identityv1.OrgRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/organizations/{orgID}/invitations", WrapOrgAuth(ih.CreateOrgInvitation, svc, hcfg, identityv1.OrgRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/organizations/{orgID}/invitations/{invitationID}/delete", WrapOrgAuth(ih.DeleteOrgInvitation, svc, hcfg, identityv1.OrgRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/organizations/{orgID}/workspaces", WrapOrgAuth(orgh.CreateWorkspace, svc, hcfg, identityv1.OrgRoleAdmin, limiters))

	// Notion import endpoints
	nih := handlers.NewNotionImportHandler(svc, hcfg)
	mux.Handle("POST /api/mddb/v1/organizations/{orgID}/notion/import", WrapOrgAuth(nih.StartImport, svc, hcfg, identityv1.OrgRoleAdmin, limiters))
	mux.Handle("GET /api/mddb/v1/organizations/{orgID}/notion/import/{importWsID}/status", WrapOrgAuth(nih.GetStatus, svc, hcfg, identityv1.OrgRoleMember, limiters))

	// Workspace endpoints - /api/mddb/v1/workspaces/*
	// Details and settings
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}", WrapWSAuth(orgh.GetWorkspace, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}", WrapWSAuth(orgh.UpdateWorkspace, svc, hcfg, identityv1.WSRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/settings/membership", WrapWSAuth(mh.UpdateWSMembershipSettings, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/settings/git", WrapWSAuth(grh.GetGitRemote, svc, hcfg, identityv1.WSRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/settings/git", WrapWSAuth(grh.UpdateGitRemote, svc, hcfg, identityv1.WSRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/settings/git/push", WrapWSAuth(grh.PushGit, svc, hcfg, identityv1.WSRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/settings/git/pull", WrapWSAuth(grh.PullGit, svc, hcfg, identityv1.WSRoleAdmin, limiters))
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/settings/git/status", WrapWSAuth(grh.GetSyncStatus, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/settings/git/github-app", WrapWSAuth(grh.SetupGitHubAppRemote, svc, hcfg, identityv1.WSRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/settings/git/delete", WrapWSAuth(grh.DeleteGitRemote, svc, hcfg, identityv1.WSRoleAdmin, limiters))

	// GitHub App routes
	mux.Handle("POST /api/mddb/v1/github-app/repos", WrapAuth(grh.ListGitHubAppRepos, svc, hcfg, limiters))
	mux.Handle("GET /api/mddb/v1/github-app/installations", WrapAuth(grh.ListGitHubAppInstallations, svc, hcfg, limiters))
	mux.Handle("GET /api/mddb/v1/github-app/available", Wrap(grh.IsGitHubAppAvailable, hcfg, limiters))
	// Notion import cancel
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/notion/import/cancel", WrapWSAuth(nih.CancelImport, svc, hcfg, identityv1.WSRoleAdmin, limiters))
	// Users and invitations
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/members", WrapWSAuth(uh.ListWorkspaceMembers, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/users/resolve", WrapWSAuth(uh.ResolveUsers, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/users/role", WrapWSAuth(uh.UpdateWSMemberRole, svc, hcfg, identityv1.WSRoleAdmin, limiters))
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/invitations", WrapWSAuth(ih.ListWSInvitations, svc, hcfg, identityv1.WSRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/invitations", WrapWSAuth(ih.CreateWSInvitation, svc, hcfg, identityv1.WSRoleAdmin, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/invitations/{invitationID}/delete", WrapWSAuth(ih.DeleteWSInvitation, svc, hcfg, identityv1.WSRoleAdmin, limiters))
	// Nodes (id=0 is valid for root node)
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/nodes/titles", WrapWSAuth(nh.GetNodeTitles, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/nodes/{id}", WrapWSAuth(nh.GetNode, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/nodes/{id}/children", WrapWSAuth(nh.ListNodeChildren, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/move", WrapWSAuth(nh.MoveNode, svc, hcfg, identityv1.WSRoleEditor, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/delete", WrapWSAuth(nh.DeleteNode, svc, hcfg, identityv1.WSRoleEditor, limiters))
	// Pages (under nodes)
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/page/create", WrapWSAuth(nh.CreatePage, svc, hcfg, identityv1.WSRoleEditor, limiters))
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/nodes/{id}/page", WrapWSAuth(nh.GetPage, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/page", WrapWSAuth(nh.UpdatePage, svc, hcfg, identityv1.WSRoleEditor, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/page/append", WrapWSAuth(nh.AppendPage, svc, hcfg, identityv1.WSRoleEditor, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/page/delete", WrapWSAuth(nh.DeletePage, svc, hcfg, identityv1.WSRoleEditor, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/page/frontmatter", WrapWSAuth(nh.UpdatePageFrontmatter, svc, hcfg, identityv1.WSRoleEditor, limiters))
	// Tables (under nodes)
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/table/create", WrapWSAuth(nh.CreateTable, svc, hcfg, identityv1.WSRoleEditor, limiters))
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/nodes/{id}/table", WrapWSAuth(nh.GetTable, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/table", WrapWSAuth(nh.UpdateTable, svc, hcfg, identityv1.WSRoleEditor, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/table/delete", WrapWSAuth(nh.DeleteTable, svc, hcfg, identityv1.WSRoleEditor, limiters))

	// Views (under nodes/table)
	vh := &handlers.ViewHandler{Svc: svc, Cfg: hcfg}
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/views/create", WrapWSAuth(vh.CreateView, svc, hcfg, identityv1.WSRoleEditor, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/views/{viewID}", WrapWSAuth(vh.UpdateView, svc, hcfg, identityv1.WSRoleEditor, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/views/{viewID}/delete", WrapWSAuth(vh.DeleteView, svc, hcfg, identityv1.WSRoleEditor, limiters))

	// Records (under nodes/table)
	// TODO: no route updates or deletes several records at once, so a
	// multi-row operation costs one request and one commit per record. Add
	// batch update and delete routes that commit once.
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/nodes/{id}/table/records", WrapWSAuth(nh.ListRecords, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/nodes/{id}/table/records/{rid}", WrapWSAuth(nh.GetRecord, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/table/records/create", WrapWSAuth(nh.CreateRecord, svc, hcfg, identityv1.WSRoleEditor, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/table/records/{rid}", WrapWSAuth(nh.UpdateRecord, svc, hcfg, identityv1.WSRoleEditor, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/table/records/{rid}/delete", WrapWSAuth(nh.DeleteRecord, svc, hcfg, identityv1.WSRoleEditor, limiters))
	// History (under nodes)
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/nodes/{id}/history", WrapWSAuth(nh.ListNodeVersions, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/nodes/{id}/history/{hash}", WrapWSAuth(nh.GetNodeVersion, svc, hcfg, identityv1.WSRoleViewer, limiters))
	// Assets (under nodes)
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/nodes/{id}/assets", WrapWSAuth(nh.ListNodeAssets, svc, hcfg, identityv1.WSRoleViewer, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/assets", WrapAuthRaw(ah.UploadNodeAssetHandler, svc, hcfg, identityv1.WSRoleEditor, limiters))
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/nodes/{id}/assets/{name}/delete", WrapWSAuth(nh.DeleteNodeAsset, svc, hcfg, identityv1.WSRoleEditor, limiters))
	// Search
	mux.Handle("POST /api/mddb/v1/workspaces/{wsID}/search", WrapWSAuth(sh.Search, svc, hcfg, identityv1.WSRoleViewer, limiters))

	// Workspace event stream
	sseH := &handlers.SSEHandler{Svc: svc, Cfg: hcfg}
	mux.Handle("GET /api/mddb/v1/workspaces/{wsID}/events", WrapAuthRaw(sseH.ServeHTTP, svc, hcfg, identityv1.WSRoleViewer, limiters))

	// Notification endpoints - /api/mddb/v1/notifications/*
	notifh := &handlers.NotificationHandler{Svc: svc, Cfg: hcfg}
	mux.Handle("GET /api/mddb/v1/notifications", WrapAuth(notifh.ListNotifications, svc, hcfg, limiters))
	mux.Handle("GET /api/mddb/v1/notifications/unread-count", WrapAuth(notifh.GetUnreadCount, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/notifications/{id}/read", WrapAuth(notifh.MarkNotificationRead, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/notifications/read-all", WrapAuth(notifh.MarkAllNotificationsRead, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/notifications/{id}/delete", WrapAuth(notifh.DeleteNotification, svc, hcfg, limiters))
	mux.Handle("GET /api/mddb/v1/notifications/preferences", WrapAuth(notifh.GetNotificationPrefs, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/notifications/preferences", WrapAuth(notifh.UpdateNotificationPrefs, svc, hcfg, limiters))
	mux.Handle("GET /api/mddb/v1/notifications/vapid-key", WrapAuth(notifh.GetVAPIDPublicKey, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/notifications/subscribe", WrapAuth(notifh.SubscribePush, svc, hcfg, limiters))
	mux.Handle("POST /api/mddb/v1/notifications/unsubscribe", WrapAuth(notifh.UnsubscribePush, svc, hcfg, limiters))

	// GitHub webhook (unauthenticated, signature-verified)
	if cfg.GitHubApp.WebhookSecret != "" || cfg.GitHubApp.PrivateKey != nil {
		wh := &handlers.GitHubWebhookHandler{
			WebhookSecret: cfg.GitHubApp.WebhookSecret,
			SyncService:   svc.SyncService,
			WsSvc:         svc.Workspace,
			Services:      svc,
		}
		mux.HandleFunc("POST /api/mddb/v1/webhooks/github", wh.HandleWebhook)
	}

	// File serving (raw asset files) - requires signed URL (sig + exp query params)
	mux.HandleFunc("GET /assets/{wsID}/{id}/{name}", ah.ServeAssetFile)

	// API catch-all: a JSON 404 for any unmatched /api/ path or method, which
	// never falls through to the SPA. It matches every method, so the mux
	// never answers a plain-text 405 under /api/.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		handlers.WriteError(w, r, dto.NotFound("route"))
	})

	// Serve embedded SolidJS frontend with SPA fallback
	dist, _ := fs.Sub(frontend.Files, "dist")
	gateway := ""
	if cfg.ExternalVoice != nil {
		gateway = cfg.ExternalVoice.URL
	}
	csp, err := pagePolicy(dist, gateway)
	if err != nil {
		panic(err) // The embedded frontend always has its page.
	}
	mux.HandleFunc("/", newStaticHandler(dist, csp))

	// Wrap mux with compression middleware chain.
	var inner http.Handler = mux
	inner = compressMiddleware(log, inner)
	inner = decompressMiddleware(inner)
	inner = http.NewCrossOriginProtection().Handler(inner)

	limited := inner
	inner = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limited.ServeHTTP(&bandwidthWriter{ResponseWriter: w, ctx: r.Context(), bandwidthLimiter: bandwidthLim}, r)
	})
	opts := httpserver.Options{
		TrustedProxies: cfg.TrustedProxies,
		Logger:         log,
	}
	if cfg.IPGeo != nil {
		opts.GeoIP = cfg.IPGeo
	}
	h, err := httpserver.NewHandler(inner, opts)
	if err != nil {
		panic(err) // No origin policy is configured, so these options cannot fail validation.
	}
	return &Router{handler: h, limiters: limiters}
}

// ServeHTTP routes the request through the configured middleware and handlers.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.handler.ServeHTTP(w, req)
}

// bandwidthWriter applies the host egress limit while preserving response control.
type bandwidthWriter struct {
	http.ResponseWriter

	ctx              context.Context
	bandwidthLimiter *bandwidth.Limiter
}

func (rw *bandwidthWriter) Write(b []byte) (int, error) {
	if err := rw.ctx.Err(); err != nil {
		return 0, err
	}
	// Apply bandwidth limiting before writing
	if rw.bandwidthLimiter != nil {
		waitDuration := rw.bandwidthLimiter.Allow(int64(len(b)))
		if waitDuration > 0 {
			timer := time.NewTimer(waitDuration)
			defer timer.Stop()
			select {
			case <-rw.ctx.Done():
				return 0, rw.ctx.Err()
			case <-timer.C:
			}
		}
	}

	if err := rw.ctx.Err(); err != nil {
		return 0, err
	}
	return rw.ResponseWriter.Write(b)
}

// Flush implements http.Flusher, which streaming handlers assert.
func (rw *bandwidthWriter) Flush() {
	_ = rw.FlushError()
}

// FlushError flushes the underlying writer and returns its flush error.
func (rw *bandwidthWriter) FlushError() error {
	return http.NewResponseController(rw.ResponseWriter).Flush()
}

// Unwrap returns the underlying ResponseWriter for http.ResponseController.
func (rw *bandwidthWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

// setSecurityHeaders sets security-related HTTP headers.
func setSecurityHeaders(w http.ResponseWriter) {
	// Prevent MIME type sniffing
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Prevent clickjacking
	w.Header().Set("X-Frame-Options", "DENY")
	// Control referrer information
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	// Prevent XSS in older browsers (modern browsers ignore this)
	w.Header().Set("X-XSS-Protection", "1; mode=block")
}
