// mddb server entry point: config.toml, onboarding prompts, auto-update, session and notification maintenance

// Package main is the entry point for the mddb server.
//
// mddb is a local-first markdown database that stores content as files,
// provides OAuth authentication (Google/Microsoft), and exposes a RESTful
// HTTP API. Startup configuration is read from config.toml and mutable server
// settings from settings.json, both in the config directory. Voice settings
// explicitly select disabled voice, embedded pipelines, or an external gateway.
package main

import (
	"bufio"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	mddbv1 "github.com/maruel/mddb/backend/cmd/mddb/data/v1"

	"github.com/fsnotify/fsnotify"
	"github.com/gomodedev/gomode/autoupdate"
	"github.com/gomodedev/gomode/voicegateway"
	"github.com/gomodedev/gomode/voicegateway/voicertc"
	"github.com/lmittmann/tint"
	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/mddb/backend/internal/email"
	"github.com/maruel/mddb/backend/internal/githubapp"
	"github.com/maruel/mddb/backend/internal/server"
	"github.com/maruel/mddb/backend/internal/server/handlers"
	"github.com/maruel/mddb/backend/internal/server/sse"
	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
	"github.com/maruel/mddb/backend/internal/syncsvc"
	"github.com/mattn/go-colorable"
	"github.com/mattn/go-isatty"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/sync/errgroup"
)

func main() {
	if err := mainImpl(); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(os.Stderr, "mddb: %v\n", err)
		os.Exit(1)
	}
}

func mainImpl() (result error) {
	// Register before all resource cleanup: a committed update may restart only
	// after HTTP requests, background work, watchers and voice sessions drain.
	var updater *autoupdate.Updater
	var updateWorkers sync.WaitGroup
	var updated bool // Read only after updateWorkers joins.
	defer func() {
		updateWorkers.Wait()
		if updated && result == nil {
			result = updater.Restart()
		}
	}()
	flag.Usage = func() {
		w := flag.CommandLine.Output()
		_, _ = fmt.Fprintf(w, `Usage: mddb [flags]

mddb serves the web UI, the HTTP API, and the workspace MCP endpoint.

Configuration is read from config.toml in the config directory
(default: ~/.config/mddb/). See https://docs.mddb.app/guide/configuration.

Flags:
`)
		flag.PrintDefaults()
	}
	configDirFlag := flag.String("config-dir", "", "Config directory (default: ~/.config/mddb)")
	version := flag.Bool("version", false, "Print version and exit")
	flag.Parse()
	if len(flag.Args()) > 0 {
		return fmt.Errorf("unknown arguments: %v", flag.Args())
	}

	if *version {
		printVersion()
		return nil
	}

	// config.toml owns every startup setting; -config-dir only selects which
	// directory holds it.
	cfgDir := defaultConfigDir()
	if *configDirFlag != "" {
		cfgDir = *configDirFlag
	}
	var err error
	cfgDir, err = expandHome(cfgDir)
	if err != nil {
		return fmt.Errorf("config-dir: %w", err)
	}
	tc, err := loadTOMLConfig(cfgDir)
	if err != nil {
		return err
	}
	// Run onboarding when no config file exists yet and stdin is a TTY.
	if _, err := os.Stat(configPath(cfgDir)); os.IsNotExist(err) && isatty.IsTerminal(os.Stdin.Fd()) {
		if err := runOnboarding(cfgDir, &tc.Server); err != nil {
			return fmt.Errorf("onboarding failed: %w", err)
		}
		if tc, err = loadTOMLConfig(cfgDir); err != nil {
			return err
		}
	}
	cfg, err := resolveConfig(&tc, cfgDir)
	if err != nil {
		return err
	}

	// shutdown stops the server on a fatal runtime failure; its cause becomes
	// the exit error. Signals, updates and executable changes call stop and
	// exit cleanly.
	fatalCtx, shutdown := context.WithCancelCause(context.Background())
	defer shutdown(nil)
	ctx, stop := signal.NotifyContext(fatalCtx, syscall.SIGINT, syscall.SIGTERM, os.Interrupt)
	defer stop()
	ll := &slog.LevelVar{}
	ll.Set(cfg.LogLevel)
	// Skip timestamps when running under systemd (it adds its own).
	underSystemd := os.Getenv("JOURNAL_STREAM") != ""
	logger := slog.New(tint.NewTextHandler(colorable.NewColorable(os.Stderr), &tint.Options{
		Level:      ll,
		TimeFormat: "15:04:05.000", // Like time.TimeOnly plus milliseconds.
		NoColor:    !isatty.IsTerminal(os.Stderr.Fd()),
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			// Drop time when running under systemd.
			if underSystemd && a.Key == slog.TimeKey && len(groups) == 0 {
				return slog.Attr{}
			}
			// Drop localhost IPs (not useful in logs).
			if a.Key == "ip" {
				if v := a.Value.String(); v == "127.0.0.1" || v == "::1" {
					return slog.Attr{}
				}
			}
			val := a.Value.Any()
			skip := false
			switch t := val.(type) {
			case string:
				skip = t == ""
			case bool:
				skip = !t
			case uint64:
				skip = t == 0
			case int64:
				skip = t == 0
			case float64:
				skip = t == 0
			case time.Time:
				skip = t.IsZero()
			case time.Duration:
				skip = t == 0
			case nil:
				skip = true
			}
			if skip {
				return slog.Attr{}
			}
			return a
		},
	}))
	slog.SetDefault(logger)
	binary, ext := "mddb", ".tar.gz"
	if runtime.GOOS == "windows" {
		binary += ".exe"
		ext = ".zip"
	}
	// New also cleans a previous Windows image when scheduling is disabled.
	updater, err = autoupdate.New(autoupdate.Config{
		Repository: "maruel/mddb", CurrentVersion: autoupdate.Version(), Binary: binary,
		ArchiveName: func(string) string { return "mddb_" + runtime.GOOS + "_" + runtime.GOARCH + ext },
		Log:         logger,
	})
	if err != nil {
		return fmt.Errorf("configure updates: %w", err)
	}

	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for data directories
		return fmt.Errorf("failed to create data directory: %w", err)
	}

	// Load settings.json for JWT secret, SMTP, and quotas (creates with defaults if missing)
	serverCfg, err := storage.LoadServerConfig(cfg.ConfigDir, e2eBuild)
	if err != nil {
		return fmt.Errorf("failed to load settings.json: %w", err)
	}
	settings := storage.NewServerSettings(serverCfg)

	// Normalize addr: ":8080" becomes "localhost:8080"
	addr := cfg.HTTP
	if strings.HasPrefix(addr, ":") {
		addr = "localhost" + addr
	}

	// Listen before using the port: the kernel picks it when the address has port 0.
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	cfg.BaseURL = localBaseURL(cfg.BaseURL, ln.Addr().String())

	var externalVoice *server.ExternalVoiceGateway
	if cfg.VoiceMode == mddbv1.VoiceGatewayExternal {
		externalVoice, err = loadExternalVoice(&tc.VoiceGateway, cfg.BaseURL, cfg.ConfigDir)
		if err != nil {
			return err
		}
		if key, err := externalVoice.SigningPublicKey(); err != nil {
			return err
		} else if key != "" {
			slog.InfoContext(ctx, "voice gateway trusted issuer", "service", "mddb", "issuer", externalVoice.Issuer, "public_key", key)
		}
	}

	// Create db directory for identity tables
	dbDir := filepath.Join(cfg.DataDir, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil { //nolint:gosec // G301: 0o755 is intentional for data directories
		return fmt.Errorf("failed to create db directory: %w", err)
	}

	rootRepo, err := git.NewRootRepo(ctx, cfg.DataDir, "", "")
	if err != nil {
		return fmt.Errorf("failed to initialize root repo: %w", err)
	}

	userService, err := identity.NewUserService(filepath.Join(dbDir, "users.jsonl"), rootRepo.MarkDBDirty)
	if err != nil {
		return fmt.Errorf("failed to initialize user service: %w", err)
	}
	if e2eBuild {
		userService.SetBcryptCostForTesting(bcrypt.MinCost)
	}

	orgService, err := identity.NewOrganizationService(filepath.Join(dbDir, "organizations.jsonl"), rootRepo.MarkDBDirty)
	if err != nil {
		return fmt.Errorf("failed to initialize organization service: %w", err)
	}

	wsService, err := identity.NewWorkspaceService(filepath.Join(dbDir, "workspaces.jsonl"), orgService, rootRepo.MarkDBDirty)
	if err != nil {
		return fmt.Errorf("failed to initialize workspace service: %w", err)
	}

	orgMemService, err := identity.NewOrganizationMembershipService(filepath.Join(dbDir, "org_memberships.jsonl"), userService, orgService, rootRepo.MarkDBDirty)
	if err != nil {
		return fmt.Errorf("failed to initialize organization membership service: %w", err)
	}

	wsMemService, err := identity.NewWorkspaceMembershipService(filepath.Join(dbDir, "ws_memberships.jsonl"), wsService, orgService, rootRepo.MarkDBDirty)
	if err != nil {
		return fmt.Errorf("failed to initialize workspace membership service: %w", err)
	}

	orgInvService, err := identity.NewOrganizationInvitationService(filepath.Join(dbDir, "org_invitations.jsonl"), rootRepo.MarkDBDirty)
	if err != nil {
		return fmt.Errorf("failed to initialize organization invitation service: %w", err)
	}

	wsInvService, err := identity.NewWorkspaceInvitationService(filepath.Join(dbDir, "ws_invitations.jsonl"), rootRepo.MarkDBDirty)
	if err != nil {
		return fmt.Errorf("failed to initialize workspace invitation service: %w", err)
	}

	gitMgr := git.NewManager(cfg.DataDir, "", "")

	fileStore, err := content.NewFileStoreService(cfg.DataDir, gitMgr, wsService, orgService, settings, shutdown)
	if err != nil {
		return fmt.Errorf("failed to initialize file store: %w", err)
	}

	if err := fileStore.ReconcileHistory(ctx); err != nil {
		return fmt.Errorf("reconcile workspace history: %w", err)
	}

	sessionService, err := identity.NewSessionService(filepath.Join(dbDir, "sessions.jsonl"), rootRepo.MarkDBDirty)
	if err != nil {
		return fmt.Errorf("failed to initialize session service: %w", err)
	}

	notificationService, err := identity.NewNotificationService(filepath.Join(dbDir, "notifications.jsonl"), rootRepo.MarkDBDirty)
	if err != nil {
		return fmt.Errorf("failed to initialize notification service: %w", err)
	}

	pushSubscriptionService, err := identity.NewPushSubscriptionService(filepath.Join(dbDir, "push_subscriptions.jsonl"), rootRepo.MarkDBDirty)
	if err != nil {
		return fmt.Errorf("failed to initialize push subscription service: %w", err)
	}

	// Initialize email verification service and email service (nil without a sender)
	var emailVerificationService *identity.EmailVerificationService
	var emailService *email.Service
	if sender := newEmailSender(ctx, serverCfg.SMTP, cfg.DataDir); sender != nil {
		emailService = &email.Service{Sender: sender}
		emailVerificationService, err = identity.NewEmailVerificationService(filepath.Join(dbDir, "email_verifications.jsonl"), rootRepo.MarkDBDirty)
		if err != nil {
			return fmt.Errorf("failed to initialize email verification service: %w", err)
		}
	}

	workerCtx, cancelWorkers := context.WithCancel(ctx)
	workers, workerCtx := errgroup.WithContext(workerCtx)
	defer func() {
		cancelWorkers()
		_ = workers.Wait()
	}()

	// Watch own executable for modifications (for development restarts)
	if err := watchExecutable(workerCtx, stop, workers); err != nil {
		return fmt.Errorf("failed to watch executable: %w", err)
	}

	geoChecker, err := cfg.openGeoIP(ctx, slog.Default())
	if err != nil {
		return fmt.Errorf("failed to configure IP origins: %w", err)
	}
	if geoChecker != nil {
		defer func() { _ = geoChecker.Close() }()
		slog.InfoContext(ctx, "IP origin lookup enabled", "db", cfg.GeoIP.DB, "allow_origins", cfg.GeoIP.AllowOrigins)
	}

	// Parse GitHub App config if provided
	var ghAppConfig server.GitHubAppConfig
	var ghAppClient *githubapp.Client
	if cfg.GitHubApp.ID != 0 {
		pemData, err := os.ReadFile(cfg.GitHubApp.PrivateKeyFile)
		if err != nil {
			return fmt.Errorf("failed to read GitHub App private key file: %w", err)
		}
		block, _ := pem.Decode(pemData)
		if block == nil {
			return errors.New("failed to parse GitHub App private key PEM")
		}
		privateKey, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return fmt.Errorf("failed to parse GitHub App private key: %w", err)
		}
		ghAppConfig = server.GitHubAppConfig{
			AppID:         cfg.GitHubApp.ID,
			PrivateKey:    privateKey,
			WebhookSecret: cfg.GitHubApp.WebhookSecret,
		}
		ghAppClient = githubapp.NewClient(cfg.GitHubApp.ID, privateKey)
		slog.InfoContext(ctx, "GitHub App configured", "appID", cfg.GitHubApp.ID)
	}

	// Initialize sync service
	syncService := syncsvc.New(wsService, fileStore, ghAppClient, rootRepo)
	var voiceBridge voicegateway.Server
	voiceCfg := cfg.VoiceConfig
	if cfg.VoiceMode == mddbv1.VoiceGatewayEmbedded {
		voiceCfg = voiceCfg.Available(ctx, logger)
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if err := voiceCfg.Validate(); err != nil {
			return fmt.Errorf("available voice choices: %w", err)
		}
		// Activity logs contain transcripts. Keep them outside the git-backed
		// data directory and remove them after the bridge has closed.
		activityDir, err := os.MkdirTemp("", "mddb-voice-")
		if err != nil {
			return fmt.Errorf("create voice activity directory: %w", err)
		}
		bridge, err := voicertc.NewBridge(ctx, logger, &voiceCfg, cfg.VoiceWebRTC, activityDir)
		if err != nil {
			return errors.Join(fmt.Errorf("start embedded voice gateway: %w", err), os.RemoveAll(activityDir))
		}
		voiceBridge = bridge
		defer func() {
			bridge.CloseAll(context.WithoutCancel(ctx))
			result = errors.Join(result, os.RemoveAll(activityDir))
		}()
	}

	svc := &handlers.Services{
		FileStore:        fileStore,
		Search:           content.NewSearchService(fileStore),
		User:             userService,
		Organization:     orgService,
		Workspace:        wsService,
		OrgInvitation:    orgInvService,
		WSInvitation:     wsInvService,
		OrgMembership:    orgMemService,
		WSMembership:     wsMemService,
		Session:          sessionService,
		EmailVerif:       emailVerificationService,
		Email:            emailService,
		RootRepo:         rootRepo,
		SyncService:      syncService,
		Notification:     notificationService,
		PushSubscription: pushSubscriptionService,
		Broker:           sse.NewBroker(),
	}

	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := svc.StopBackground(shutdownCtx); err != nil {
			result = errors.Join(result, fmt.Errorf("stop background work: %w", err))
		}
	}()

	buildVersion, buildGoVersion, buildRevision, buildDirty := getBuildInfo()
	routerCfg := &server.Config{
		ServerSettings: settings,
		ConfigDir:      cfg.ConfigDir,
		BaseURL:        cfg.BaseURL,
		Version:        buildVersion,
		GoVersion:      buildGoVersion,
		Revision:       buildRevision,
		Dirty:          buildDirty,
		FastRateLimits: e2eBuild,
		IPGeo:          geoChecker,
		TrustedProxies: cfg.TrustedProxies,
		VoiceBridge:    voiceBridge,
		ExternalVoice:  externalVoice,
		OAuth: server.OAuthConfig{
			GoogleClientID:     cfg.OAuth.Google.ClientID,
			GoogleClientSecret: cfg.OAuth.Google.ClientSecret,
			MSClientID:         cfg.OAuth.Microsoft.ClientID,
			MSClientSecret:     cfg.OAuth.Microsoft.ClientSecret,
			GitHubClientID:     cfg.OAuth.GitHub.ClientID,
			GitHubClientSecret: cfg.OAuth.GitHub.ClientSecret,
			TestOAuth:          cfg.TestOAuth,
		},
		GitHubApp: ghAppConfig,
	}

	router := server.NewRouter(logger, svc, routerCfg)

	httpServer := &http.Server{
		Handler:           router,
		BaseContext:       func(_ net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Retry failed root history commits without replaying database mutations.
	workers.Go(func() error {
		rootRepo.RunCommitRecovery(workerCtx)
		return nil
	})

	workers.Go(func() error {
		fileStore.RunCommitRecovery(workerCtx)
		return nil
	})

	// Start notification cleanup goroutine (runs once on startup, then daily).
	workers.Go(func() error {
		runNotificationCleanup(workerCtx, notificationService, rootRepo, settings)
		return nil
	})
	workers.Go(func() error {
		runSessionMaintenance(workerCtx, sessionService)
		return nil
	})

	// Run server in goroutine
	serverErr := make(chan error, 1)
	workers.Go(func() error {
		slog.InfoContext(ctx, "Starting server", "addr", ln.Addr(), "baseURL", cfg.BaseURL, "version", buildVersion)
		serverErr <- httpServer.Serve(ln)
		return nil
	})
	if cfg.AutoUpdate != nil {
		updateWorkers.Go(func() {
			updated = runAutoUpdate(workerCtx, updater, *cfg.AutoUpdate, stop)
		})
	}

	// Wait for either context cancellation or server error
	select {
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return errors.Join(fmt.Errorf("server error: %w", err), httpServer.Close())
		}
	case <-ctx.Done():
		// Graceful shutdown
		slog.InfoContext(ctx, "Shutting down server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if err := shutdownHTTPServer(shutdownCtx, httpServer); err != nil {
			return errors.Join(fmt.Errorf("shutdown error: %w", err), context.Cause(fatalCtx))
		}
		slog.InfoContext(ctx, "Server stopped")
	}
	return context.Cause(fatalCtx)
}

// runAutoUpdate initiates shutdown on a committed install, including when later
// temporary-file cleanup fails. The caller joins this worker before restarting.
func runAutoUpdate(ctx context.Context, u *autoupdate.Updater, schedule autoupdate.Schedule, stop context.CancelFunc) bool {
	installed, err := u.Run(ctx, schedule)
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.WarnContext(ctx, "automatic update", "err", err)
	}
	if installed == "" {
		return false
	}
	stop()
	return true
}

// localBaseURL returns the base URL that clients use when the server listens on
// addr: an http://localhost URL without a port gets the port of addr. It leaves
// port 80 out, as a browser's origin does, and an https URL alone, because a
// proxy serves it.
func localBaseURL(baseURL, addr string) string {
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "http" || u.Host != "localhost" {
		return baseURL
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "80" {
		return baseURL
	}
	u.Host = net.JoinHostPort(u.Host, port)
	return u.String()
}

// shutdownHTTPServer preserves the graceful deadline and closes active HTTP
// connections if draining fails. It does not wait for arbitrary handler work
// or hijacked connections; fatal shutdown does not promise lossless completion.
func shutdownHTTPServer(ctx context.Context, srv *http.Server) error {
	if err := srv.Shutdown(ctx); err != nil {
		return errors.Join(err, srv.Close())
	}
	return nil
}

func printVersion() {
	version, goVersion, revision, dirty := getBuildInfo()
	fmt.Printf("mddb %s\n", version)
	fmt.Printf("  Go version: %s\n", goVersion)
	fmt.Printf("  Revision:   %s\n", revision)
	if dirty {
		fmt.Printf("  Modified:   true\n")
	}
}

func getBuildInfo() (version, goVersion, revision string, dirty bool) {
	version = autoupdate.Version()
	goVersion = "unknown"
	revision = "unknown"
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return
	}
	goVersion = info.GoVersion
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			dirty = setting.Value == "true"
		}
	}
	return
}

// prompt asks one onboarding question and returns the trimmed answer.
func prompt(reader *bufio.Reader, question string) (string, error) {
	fmt.Print(question)
	line, err := reader.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// promptCredentials asks for one provider's client ID and, when it is given,
// its client secret.
func promptCredentials(reader *bufio.Reader, provider string) (oauthCredentials, error) {
	clientID, err := prompt(reader, provider+" Client ID (optional): ")
	if err != nil {
		return oauthCredentials{}, fmt.Errorf("failed to read %s Client ID: %w", provider, err)
	}
	if clientID == "" {
		return oauthCredentials{}, nil
	}
	secret, err := prompt(reader, provider+" Client Secret: ")
	if err != nil {
		return oauthCredentials{}, fmt.Errorf("failed to read %s Client Secret: %w", provider, err)
	}
	if secret == "" {
		return oauthCredentials{}, fmt.Errorf("%s Client ID requires its client secret", provider)
	}
	return oauthCredentials{ClientID: clientID, ClientSecret: secret}, nil
}

// runOnboarding asks for the OAuth settings and writes them to
// cfgDir/config.toml. The file holds client secrets, so it is created with mode
// 0600. defaults supplies the base URL default and the port shown in the
// callback URLs.
func runOnboarding(cfgDir string, defaults *mddbv1.Server) error {
	fmt.Println("Welcome to mddb! Let's set up your configuration.")
	fmt.Println("This wizard writes " + configPath(cfgDir) + ", which holds client secrets.")
	fmt.Println("")

	reader := bufio.NewReader(os.Stdin)

	// Base URL
	fmt.Println("\n--- Base URL Setup ---")
	fmt.Println("The base URL is used for OAuth callback URLs.")
	fmt.Println("An http://localhost URL without a port uses the server's port.")
	baseURL, err := prompt(reader, "Base URL (default: "+defaults.BaseURL+"): ")
	if err != nil {
		return fmt.Errorf("failed to read base URL: %w", err)
	}
	if baseURL == "" {
		baseURL = defaults.BaseURL
	}
	displayBaseURL := localBaseURL(baseURL, defaults.HTTP)

	// Google OAuth
	fmt.Println("\n--- Google OAuth Setup ---")
	fmt.Println("To use Google login, create a project at https://console.cloud.google.com/apis/credentials")
	fmt.Printf("Configure an OAuth 2.0 Client ID with redirect URI: %s%s\n", displayBaseURL, handlers.OAuthCallbackPath(identityv1.OAuthProviderGoogle))
	google, err := promptCredentials(reader, "Google")
	if err != nil {
		return err
	}

	// Microsoft OAuth
	fmt.Println("\n--- Microsoft OAuth Setup ---")
	fmt.Println("To use Microsoft login, register an app at https://portal.azure.com/")
	fmt.Printf("Configure a redirect URI: %s%s\n", displayBaseURL, handlers.OAuthCallbackPath(identityv1.OAuthProviderMicrosoft))
	microsoft, err := promptCredentials(reader, "Microsoft")
	if err != nil {
		return err
	}

	// GitHub OAuth
	fmt.Println("\n--- GitHub OAuth Setup ---")
	fmt.Println("To use GitHub login, create an OAuth App at https://github.com/settings/developers")
	fmt.Printf("Configure a redirect URI: %s%s\n", displayBaseURL, handlers.OAuthCallbackPath(identityv1.OAuthProviderGitHub))
	github, err := promptCredentials(reader, "GitHub")
	if err != nil {
		return err
	}

	var b strings.Builder
	b.WriteString("# mddb instance configuration written by the onboarding wizard.\n")
	b.WriteString("# This file holds client secrets; keep it readable by the server account only (mode 0600).\n")
	b.WriteString("# See https://docs.mddb.app/guide/configuration for every option and its default.\n\n")
	b.WriteString("[server]\n")
	fmt.Fprintf(&b, "base_url = %q\n", baseURL)
	for _, provider := range []struct {
		section string
		creds   oauthCredentials
	}{
		{"google", google},
		{"microsoft", microsoft},
		{"github", github},
	} {
		if provider.creds.ClientID == "" {
			continue
		}
		fmt.Fprintf(&b, "\n[oauth.%s]\nclient_id = %q\nclient_secret = %q\n", provider.section, provider.creds.ClientID, provider.creds.ClientSecret)
	}

	if err := os.MkdirAll(cfgDir, 0o750); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}
	path := configPath(cfgDir)
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("failed to write %s: %w", path, err)
	}

	fmt.Printf("\nConfiguration saved to %s\n", path)
	fmt.Println("You can edit this file later; see https://docs.mddb.app/guide/configuration.")
	fmt.Println("")

	return nil
}

// runNotificationCleanup periodically deletes old notifications and caps per-user counts.
func runNotificationCleanup(ctx context.Context, notifSvc *identity.NotificationService, rootRepo *git.RootRepo, settings *storage.ServerSettings) {
	cleanup := func() {
		quotas := settings.Snapshot().Quotas
		retentionDays := quotas.NotificationRetentionDays

		maxPerUser := quotas.MaxNotificationsPerUser

		cutoff := apidto.FromTime(time.Now().AddDate(0, 0, -retentionDays))
		var totalDeleted int

		if retentionDays > 0 {
			if count, err := notifSvc.DeleteOlderThan(cutoff); err != nil {
				slog.WarnContext(ctx, "Failed to delete old notifications", "error", err)
			} else {
				totalDeleted += count
			}
		}
		if maxPerUser > 0 {
			if count, err := notifSvc.DeleteExcessPerUser(maxPerUser); err != nil {
				slog.WarnContext(ctx, "Failed to cap notifications per user", "error", err)
			} else {
				totalDeleted += count
			}
		}
		if totalDeleted > 0 {
			slog.InfoContext(ctx, "Notification cleanup", "deleted", totalDeleted)
			if err := rootRepo.CommitDBChanges(ctx, git.Author{}, fmt.Sprintf("cleanup %d notifications", totalDeleted)); err != nil {
				slog.WarnContext(ctx, "Failed to commit notification cleanup", "error", err)
			}
		}
	}

	// Run once at startup.
	cleanup()

	// Then run daily.
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cleanup()
		}
	}
}

const (
	// sessionRetention is how long an expired session row stays listed before
	// runSessionMaintenance deletes it.
	sessionRetention = 7 * 24 * time.Hour
	// sessionUseFlushPeriod bounds how far stored Session.LastUsed lags real use.
	sessionUseFlushPeriod = time.Hour
	// sessionCleanupPeriod is how often expired sessions are deleted.
	sessionCleanupPeriod = 24 * time.Hour
)

// runSessionMaintenance stores recorded session uses every
// sessionUseFlushPeriod and once more when ctx is canceled, and deletes
// sessions expired for longer than sessionRetention at startup and every
// sessionCleanupPeriod. The root .gitignore keeps sessions out of history, so
// neither needs a commit. Uses recorded after the final flush are lost; they
// only order eviction.
func runSessionMaintenance(ctx context.Context, s *identity.SessionService) {
	ticker := time.NewTicker(sessionUseFlushPeriod)
	defer ticker.Stop()
	flush := func() {
		if err := s.FlushUses(); err != nil {
			slog.WarnContext(ctx, "Failed to store session uses", "err", err)
		}
	}
	var lastCleanup time.Time
	for {
		if time.Since(lastCleanup) >= sessionCleanupPeriod {
			lastCleanup = time.Now()
			if count, err := s.CleanupExpired(sessionRetention); err != nil {
				slog.WarnContext(ctx, "Failed to clean up expired sessions", "err", err)
			} else if count > 0 {
				slog.InfoContext(ctx, "Cleaned up expired sessions", "count", count)
			}
		}
		select {
		case <-ctx.Done():
			flush()
			return
		case <-ticker.C:
			flush()
		}
	}
}

// watchExecutable watches the current executable for modifications and calls
// stop to trigger graceful shutdown when detected. This enables seamless
// restarts during development.
func watchExecutable(ctx context.Context, stop context.CancelFunc, workers *errgroup.Group) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	if err := w.Add(exe); err != nil {
		_ = w.Close()
		return err
	}
	workers.Go(func() error {
		defer func() { _ = w.Close() }()
		for {
			select {
			case <-ctx.Done():
				return nil
			case event, ok := <-w.Events:
				if !ok {
					return nil
				}
				if event.Has(fsnotify.Write) || event.Has(fsnotify.Chmod) {
					slog.InfoContext(ctx, "Executable modified, initiating shutdown")
					stop()
					return nil
				}
			case err, ok := <-w.Errors:
				if !ok {
					return nil
				}
				slog.WarnContext(ctx, "Error watching executable", "err", err)
			}
		}
	})
	return nil
}
