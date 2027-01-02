// Tests for TOML config loading, validation, and path resolution.

package main

import (
	"bytes"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	voicegatewayv2 "github.com/gomodedev/gomode/voicegateway/data/v2"

	mddbv1 "github.com/maruel/mddb/backend/cmd/mddb/data/v1"

	"github.com/gomodedev/gomode/httpserver/geoip"
	"github.com/gomodedev/gomode/voicegateway"
	"github.com/maruel/mddb/backend/internal/testlog"
	"github.com/pelletier/go-toml/v2"
)

// uncommentDirective strips the leading '#' from a commented-out TOML directive
// (a line like "#key = value"), leaving prose comments ("# explanation") intact.
// The two are distinguished by the character after the '#': a default directive
// has no space, a prose comment or example does. contrib/config.toml relies on
// this convention so uncommenting its defaults reproduces defaultConfig().
var uncommentDirective = regexp.MustCompile(`(?m)^#([^ ])`)

// TestContribConfigDefaults uncomments every default directive in the shipped
// contrib/config.toml and verifies the result loads into exactly the built-in
// defaults outside its explicit, disabled voice pipeline examples. This guards
// the shipped template on three axes at once:
//   - faithfulness: loadTOMLConfig uses DisallowUnknownFields, so an
//     undocumented or misspelled key fails the load;
//   - accuracy: host defaults match defaultConfig() and voice pipelines validate;
//   - coverage: every key defaultConfig() knows must appear in the example.
func TestContribConfigDefaults(t *testing.T) {
	t.Parallel()
	const contribPath = "../../../contrib/config.toml"
	src, err := os.ReadFile(contribPath)
	if err != nil {
		t.Fatal(err)
	}
	stripped := uncommentDirective.ReplaceAll(src, []byte("$1"))
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), stripped, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loadTOMLConfig(dir)
	if err != nil {
		t.Fatalf("%s documents a key mddb rejects, or a malformed default: %v", contribPath, err)
	}
	if got.VoiceGateway.Mode != mddbv1.VoiceGatewayDisabled {
		t.Fatal("shipped example enables voice")
	}
	want := defaultConfig()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("uncommenting %s does not reproduce the defaults:\n got = %+v\nwant = %+v", contribPath, got, want)
	}

	// Every key the decoder understands must be documented in the example.
	var documented map[string]any
	if err := toml.Unmarshal(stripped, &documented); err != nil {
		t.Fatal(err)
	}
	for _, path := range tomlKeyPaths(reflect.ValueOf(want), nil) {
		value := any(documented)
		for _, part := range path {
			table, ok := value.(map[string]any)
			if !ok {
				break
			}
			value, ok = table[part]
			if !ok {
				t.Errorf("%s does not document key %s", contribPath, strings.Join(path, "."))
				break
			}
		}
	}
}

// tomlKeyPaths returns the dotted TOML key path of every leaf field of v.
func tomlKeyPaths(v reflect.Value, prefix []string) [][]string {
	var paths [][]string
	t := v.Type()
	for i := range t.NumField() {
		field := t.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("toml"), ",")
		if name == "" || name == "-" {
			continue
		}
		path := append(append([]string{}, prefix...), name)
		if field.Type.Kind() == reflect.Struct {
			paths = append(paths, tomlKeyPaths(v.Field(i), path)...)
			continue
		}
		paths = append(paths, path)
	}
	return paths
}

func TestLoadTOMLConfig(t *testing.T) {
	t.Parallel()

	writeConfig := func(t *testing.T, content string) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	t.Run("missing file uses defaults", func(t *testing.T) {
		t.Parallel()
		got, err := loadTOMLConfig(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if want := defaultConfig(); !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	})

	t.Run("parses every field", func(t *testing.T) {
		t.Parallel()
		dir := writeConfig(t, `
auto_update = "0 3 * * 6"
[server]
http = ":9090"
data_dir = "/srv/mddb"
base_url = "https://mddb.example.com"
geo_db = "GeoLite2-Country.mmdb"
allow_origins = ["CA", "local", "192.0.2.0/24"]
trusted_proxies = ["127.0.0.1/32", "::1/128"]

[oauth.google]
client_id = "google-id"
client_secret = "google-secret"

[oauth.microsoft]
client_id = "microsoft-id"
client_secret = "microsoft-secret"

[oauth.github]
client_id = "github-id"
client_secret = "github-secret"

[github.app]
id = 42
private_key_file = "github-app.pem"
webhook_secret = "webhook-secret"

[voice-gateway]
mode = "embedded"
stun_servers = []

[debug]
log_level = "debug"
`)
		got, err := loadTOMLConfig(dir)
		if err != nil {
			t.Fatal(err)
		}
		want := mddbv1.File{
			AutoUpdate: "0 3 * * 6",
			Server: mddbv1.Server{
				HTTP:         ":9090",
				DataDir:      "/srv/mddb",
				BaseURL:      "https://mddb.example.com",
				GeoDB:        "GeoLite2-Country.mmdb",
				AllowOrigins: []string{"CA", "local", "192.0.2.0/24"},

				TrustedProxies: []string{"127.0.0.1/32", "::1/128"},
			},
			OAuth: mddbv1.OAuth{
				Google:    mddbv1.OAuthProvider{ClientID: "google-id", ClientSecret: "google-secret"},
				Microsoft: mddbv1.OAuthProvider{ClientID: "microsoft-id", ClientSecret: "microsoft-secret"},
				GitHub:    mddbv1.OAuthProvider{ClientID: "github-id", ClientSecret: "github-secret"},
			},
			GitHub: mddbv1.GitHub{App: mddbv1.GitHubApp{
				ID:             42,
				PrivateKeyFile: "github-app.pem",
				WebhookSecret:  "webhook-secret",
			}},
			VoiceGateway: mddbv1.VoiceGateway{Mode: mddbv1.VoiceGatewayEmbedded, TokenMode: string(voicegateway.TokenModeScoped), WebRTC: voicegatewayv2.WebRTC{STUNServers: []string{}}},
			Debug:        mddbv1.Debug{LogLevel: "debug"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	})

	t.Run("malformed file fails with the path", func(t *testing.T) {
		t.Parallel()
		dir := writeConfig(t, "[server]\nhttp = \n")
		_, err := loadTOMLConfig(dir)
		if err == nil {
			t.Fatal("expected an error")
		}
		if want := configPath(dir); !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	})

	t.Run("unknown key fails with the offending path", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			content  string
			wantPath string
		}{
			{"misspelled server key", "[server]\nhtpp = \":8080\"\n", "server.htpp"},
			{"unknown section", "[server]\n[server.extra]\nkey = 1\n", "server.extra"},
			{"unknown oauth provider", "[oauth.myspace]\nclient_id = \"x\"\n", "oauth.myspace"},
			{"unknown debug key", "[debug]\nno_log_time = true\n", "debug.no_log_time"},
			{"unknown voice key", "[voice-gateway]\napi_key_env = \"GEMINI_API_KEY\"\n", "voice-gateway.api_key_env"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				dir := writeConfig(t, tc.content)
				_, err := loadTOMLConfig(dir)
				if err == nil {
					t.Fatalf("expected an error for %q", tc.content)
				}
				if want := configPath(dir); !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %q", err, want)
				}
				if !strings.Contains(err.Error(), tc.wantPath) {
					t.Errorf("error %q does not name %q", err, tc.wantPath)
				}
			})
		}
	})
}

//nolint:tparallel // Subtests that call t.Setenv need every ancestor sequential.
func TestResolveConfig(t *testing.T) {
	cfgDir := t.TempDir()
	t.Run("automatic updates", func(t *testing.T) {
		t.Parallel()

		t.Run("valid", func(t *testing.T) {
			t.Parallel()

			for _, expr := range []string{"50 4 * * *", "0 3 * * 6", ""} {
				t.Run(expr, func(t *testing.T) {
					t.Parallel()

					dir := t.TempDir()
					if err := os.WriteFile(configPath(dir), []byte("auto_update = "+strconv.Quote(expr)), 0o600); err != nil {
						t.Fatal(err)
					}
					tc, err := loadTOMLConfig(dir)
					if err != nil {
						t.Fatal(err)
					}
					cfg, err := resolveConfig(&tc, dir)
					if err != nil {
						t.Fatal(err)
					}
					if expr == "" {
						if cfg.AutoUpdate != nil {
							t.Fatal("empty schedule enabled updates")
						}
						return
					}
					if cfg.AutoUpdate == nil {
						t.Fatal("schedule disabled updates")
					}
					loc := time.FixedZone("local", -5*60*60)
					now := time.Date(2026, 11, 13, 23, 0, 0, 0, loc)
					want := time.Date(2026, 11, 14, 4, 50, 0, 0, loc)
					if expr == "0 3 * * 6" {
						want = time.Date(2026, 11, 14, 3, 0, 0, 0, loc)
					}
					if got := cfg.AutoUpdate.Next(now); !got.Equal(want) || got.Location() != loc {
						t.Fatalf("next update = %v, want %v", got, want)
					}
				})
			}
		})
		t.Run("error", func(t *testing.T) {
			t.Parallel()

			for _, expr := range []string{"nightly", "60 4 * * *", "0 0 31 2 *"} {
				tc := defaultConfig()
				tc.AutoUpdate = expr
				if _, err := resolveConfig(&tc, cfgDir); err == nil || !strings.Contains(err.Error(), "auto_update:") {
					t.Fatalf("schedule %q: %v", expr, err)
				}
			}
		})
	})

	t.Run("defaults", func(t *testing.T) {
		t.Parallel()

		tc := defaultConfig()
		got, err := resolveConfig(&tc, cfgDir)
		if err != nil {
			t.Fatal(err)
		}
		if got.LogLevel != slog.LevelInfo {
			t.Errorf("got log level %v, want info", got.LogLevel)
		}
		if got.ConfigDir != cfgDir || got.DataDir != "data" || got.HTTP != "localhost:8080" || got.BaseURL != "http://localhost" {
			t.Errorf("got %+v", got)
		}
		if got.GeoIP.DB != "" || got.VoiceMode != mddbv1.VoiceGatewayDisabled {
			t.Errorf("expected geo_db and voice to be off: %+v", got)
		}
		if got.GitHubApp != (githubAppSettings{}) {
			t.Errorf("expected no GitHub App: %+v", got)
		}
		if len(got.TrustedProxies) != 0 {
			t.Errorf("expected no trusted proxies: %v", got.TrustedProxies)
		}
		if got.AutoUpdate == nil || tc.AutoUpdate != "50 4 * * *" {
			t.Fatalf("default update schedule = %q, %v", tc.AutoUpdate, got.AutoUpdate)
		}
	})

	t.Run("IP origins", func(t *testing.T) {
		t.Parallel()

		t.Run("valid", func(t *testing.T) {
			t.Parallel()

			for _, origins := range [][]string{
				{},
				{"local", "tailscale", "anthropic", "192.0.2.0/24", "::1/128"},
				{"github", "openai"},
			} {
				tc := defaultConfig()
				tc.Server.AllowOrigins = origins
				got, err := resolveConfig(&tc, cfgDir)
				if err != nil {
					t.Fatal(err)
				}
				if got.GeoIP.DB != "" || !slices.Equal(got.GeoIP.AllowOrigins, origins) {
					t.Fatalf("IP origins = %+v", got.GeoIP)
				}
			}
			tc := defaultConfig()
			tc.Server.GeoDB = "country.mmdb"
			// Country presence is checked when opening the database, not during parsing.
			tc.Server.AllowOrigins = []string{"ca", "US", "BU", "AN", "EZ", "ZZ"}
			got, err := resolveConfig(&tc, cfgDir)
			if err != nil {
				t.Fatal(err)
			}
			if got.GeoIP.DB != filepath.Join(cfgDir, "country.mmdb") || !slices.Equal(got.GeoIP.AllowOrigins, tc.Server.AllowOrigins) {
				t.Fatalf("country origins = %+v", got.GeoIP)
			}
		})
		//nolint:paralleltest // Later statements of this test depend on its subtests having finished.
		t.Run("error", func(t *testing.T) {
			t.Parallel()

			for _, token := range []string{"", "US", "1A", "é", "Atlantis", "192.0.2.0/99"} {
				t.Run(token, func(t *testing.T) {
					tc := defaultConfig()
					tc.Server.AllowOrigins = []string{token}
					if token != "US" {
						tc.Server.GeoDB = "country.mmdb"
					}
					_, err := resolveConfig(&tc, cfgDir)
					if err == nil || !strings.Contains(err.Error(), "server.") {
						t.Fatalf("origin %q: %v", token, err)
					}
				})
			}
			tc := defaultConfig()
			tc.Server.GeoDB = "   "
			if _, err := resolveConfig(&tc, cfgDir); err == nil || !strings.Contains(err.Error(), "server.geo_db") {
				t.Fatalf("whitespace DB: %v", err)
			}
		})
	})

	t.Run("trusted proxies", func(t *testing.T) {
		t.Parallel()

		tc := defaultConfig()
		tc.Server.TrustedProxies = []string{"127.0.0.1/32", "10.1.2.3/8"}
		got, err := resolveConfig(&tc, cfgDir)
		if err != nil {
			t.Fatal(err)
		}
		want := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("10.0.0.0/8")}
		if !slices.Equal(got.TrustedProxies, want) {
			t.Errorf("got %v, want %v", got.TrustedProxies, want)
		}
	})

	t.Run("invalid trusted proxy fails with the path", func(t *testing.T) {
		t.Parallel()

		for _, raw := range []string{"127.0.0.1", "proxy.example.com/24", ""} {
			tc := defaultConfig()
			tc.Server.TrustedProxies = []string{raw}
			_, err := resolveConfig(&tc, cfgDir)
			if err == nil {
				t.Fatalf("expected an error for %q", raw)
			}
			if !strings.Contains(err.Error(), "server.trusted_proxies") {
				t.Errorf("error %q does not name server.trusted_proxies", err)
			}
		}
	})

	t.Run("oauth credentials", func(t *testing.T) {
		t.Parallel()

		tc := defaultConfig()
		tc.OAuth.Google = mddbv1.OAuthProvider{ClientID: "google-id", ClientSecret: "google-secret"}
		tc.OAuth.Microsoft = mddbv1.OAuthProvider{ClientID: "microsoft-id", ClientSecret: "microsoft-secret"}
		tc.OAuth.GitHub = mddbv1.OAuthProvider{ClientID: "github-id", ClientSecret: "github-secret"}
		got, err := resolveConfig(&tc, cfgDir)
		if err != nil {
			t.Fatal(err)
		}
		want := oauthCredentialsSet{
			Google:    oauthCredentials{ClientID: "google-id", ClientSecret: "google-secret"},
			Microsoft: oauthCredentials{ClientID: "microsoft-id", ClientSecret: "microsoft-secret"},
			GitHub:    oauthCredentials{ClientID: "github-id", ClientSecret: "github-secret"},
		}
		if got.OAuth != want {
			t.Errorf("got %+v, want %+v", got.OAuth, want)
		}
	})

	t.Run("incomplete oauth pair fails with the section path", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name    string
			mutate  func(*mddbv1.File)
			wantErr string
		}{
			{"client id without secret", func(tc *mddbv1.File) {
				tc.OAuth.Google = mddbv1.OAuthProvider{ClientID: "google-id"}
			}, "oauth.google"},
			{"secret without client id", func(tc *mddbv1.File) {
				tc.OAuth.Microsoft = mddbv1.OAuthProvider{ClientSecret: "microsoft-secret"}
			}, "oauth.microsoft"},
			{"github incomplete", func(tc *mddbv1.File) {
				tc.OAuth.GitHub = mddbv1.OAuthProvider{ClientID: "github-id"}
			}, "oauth.github"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				cfg := defaultConfig()
				tc.mutate(&cfg)
				_, err := resolveConfig(&cfg, cfgDir)
				if err == nil {
					t.Fatal("expected an error")
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error %q does not name %q", err, tc.wantErr)
				}
			})
		}
	})

	t.Run("unknown log level fails with the path", func(t *testing.T) {
		t.Parallel()

		tc := defaultConfig()
		tc.Debug.LogLevel = "verbose"
		_, err := resolveConfig(&tc, cfgDir)
		if err == nil {
			t.Fatal("expected an error")
		}
		if !strings.Contains(err.Error(), "debug.log_level") {
			t.Errorf("error %q does not name debug.log_level", err)
		}
	})

	t.Run("paths resolve against their documented base", func(t *testing.T) {
		t.Parallel()

		tc := defaultConfig()
		tc.Server.DataDir = "./content"
		tc.Server.GeoDB = "GeoLite2-Country.mmdb"
		tc.GitHub.App = mddbv1.GitHubApp{ID: 42, PrivateKeyFile: "github-app.pem", WebhookSecret: "secret"}
		got, err := resolveConfig(&tc, cfgDir)
		if err != nil {
			t.Fatal(err)
		}
		// data_dir stays relative to the working directory.
		if got.DataDir != "./content" {
			t.Errorf("got data_dir %q, want ./content", got.DataDir)
		}
		if want := filepath.Join(cfgDir, "GeoLite2-Country.mmdb"); got.GeoIP.DB != want {
			t.Errorf("got geo_db %q, want %q", got.GeoIP.DB, want)
		}
		wantApp := githubAppSettings{ID: 42, PrivateKeyFile: filepath.Join(cfgDir, "github-app.pem"), WebhookSecret: "secret"}
		if got.GitHubApp != wantApp {
			t.Errorf("got GitHub App %+v, want %+v", got.GitHubApp, wantApp)
		}
	})

	t.Run("tilde expands to home directory", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home) // The home directory on Windows.

		tc := defaultConfig()
		tc.Server.DataDir = "~/content"
		tc.Server.GeoDB = "~/GeoLite2-Country.mmdb"
		tc.GitHub.App = mddbv1.GitHubApp{ID: 42, PrivateKeyFile: "~/github-app.pem"}
		got, err := resolveConfig(&tc, "~/custom-cfg")
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(home, "custom-cfg"); got.ConfigDir != want {
			t.Errorf("got ConfigDir %q, want %q", got.ConfigDir, want)
		}
		if want := filepath.Join(home, "content"); got.DataDir != want {
			t.Errorf("got data_dir %q, want %q", got.DataDir, want)
		}
		if want := filepath.Join(home, "GeoLite2-Country.mmdb"); got.GeoIP.DB != want {
			t.Errorf("got geo_db %q, want %q", got.GeoIP.DB, want)
		}
		if want := filepath.Join(home, "github-app.pem"); got.GitHubApp.PrivateKeyFile != want {
			t.Errorf("got private_key_file %q, want %q", got.GitHubApp.PrivateKeyFile, want)
		}
	})

	t.Run("home resolution error fails with the path", func(t *testing.T) {
		t.Setenv("HOME", "")
		t.Setenv("USERPROFILE", "") // The home directory on Windows.

		for _, tc := range []struct {
			name    string
			mutate  func(*mddbv1.File)
			cfgDir  string
			wantErr string
		}{
			{
				name: "data_dir with tilde",
				mutate: func(tc *mddbv1.File) {
					tc.Server.DataDir = "~/data"
				},
				cfgDir:  cfgDir,
				wantErr: "server.data_dir",
			},
			{
				name: "geo_db with tilde",
				mutate: func(tc *mddbv1.File) {
					tc.Server.GeoDB = "~/geo.mmdb"
				},
				cfgDir:  cfgDir,
				wantErr: "server.geo_db",
			},
			{
				name: "github app private key with tilde",
				mutate: func(tc *mddbv1.File) {
					tc.GitHub.App = mddbv1.GitHubApp{ID: 42, PrivateKeyFile: "~/key.pem"}
				},
				cfgDir:  cfgDir,
				wantErr: "github.app.private_key_file",
			},
			{
				name:    "cfgDir with tilde",
				mutate:  func(tc *mddbv1.File) {},
				cfgDir:  "~/config",
				wantErr: "config_dir",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				cfg := defaultConfig()
				tc.mutate(&cfg)
				_, err := resolveConfig(&cfg, tc.cfgDir)
				if err == nil {
					t.Fatal("expected an error")
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error %q does not name %q", err, tc.wantErr)
				}
			})
		}
	})

	t.Run("github app needs both id and private key file", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name    string
			app     mddbv1.GitHubApp
			wantErr bool
		}{
			{"id without private key file", mddbv1.GitHubApp{ID: 42}, true},
			{"private key file without id", mddbv1.GitHubApp{PrivateKeyFile: "github-app.pem"}, true},
			{"disabled", mddbv1.GitHubApp{}, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				cfg := defaultConfig()
				cfg.GitHub.App = tc.app
				_, err := resolveConfig(&cfg, cfgDir)
				if (err != nil) != tc.wantErr {
					t.Fatalf("got error %v for %+v, wantErr %t", err, tc.app, tc.wantErr)
				}
				if err != nil && !strings.Contains(err.Error(), "github.app") {
					t.Errorf("error %q does not name github.app", err)
				}
			})
		}
	})
}

func TestDefaultConfigDir(t *testing.T) {
	t.Run("XDG_CONFIG_HOME", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		if got, want := defaultConfigDir(), filepath.Join(dir, "mddb"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("home fallback", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", "")
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home) // The home directory on Windows.
		if got, want := defaultConfigDir(), filepath.Join(home, ".config", "mddb"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

//nolint:tparallel // t.Setenv needs a sequential top level.
func TestPathResolutionHelpers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // The home directory on Windows.

	t.Run("expandHome", func(t *testing.T) {
		t.Parallel()

		got, err := expandHome("")
		if err != nil || got != "" {
			t.Fatalf("expandHome(\"\") = (%q, %v), want (\"\", nil)", got, err)
		}
		got, err = expandHome("~")
		if err != nil || got != home {
			t.Fatalf("expandHome(\"~\") = (%q, %v), want (%q, nil)", got, err, home)
		}
		got, err = expandHome("~/abc/def")
		if err != nil || got != filepath.Join(home, "abc", "def") {
			t.Fatalf("expandHome(\"~/abc/def\") = (%q, %v)", got, err)
		}
		got, err = expandHome(`~\abc\def`)
		if err != nil || got != filepath.Join(home, "abc", "def") {
			t.Fatalf("expandHome(`~\\abc\\def`) = (%q, %v)", got, err)
		}
		got, err = expandHome("relative/path")
		if err != nil || got != "relative/path" {
			t.Fatalf("expandHome(\"relative/path\") = (%q, %v)", got, err)
		}
		got, err = expandHome("/absolute/path")
		if err != nil || got != "/absolute/path" {
			t.Fatalf("expandHome(\"/absolute/path\") = (%q, %v)", got, err)
		}
	})

	t.Run("resolveDataDir", func(t *testing.T) {
		t.Parallel()

		got, err := resolveDataDir("")
		if err != nil || got != "" {
			t.Fatalf("resolveDataDir(\"\") = (%q, %v)", got, err)
		}
		got, err = resolveDataDir("data")
		if err != nil || got != "data" {
			t.Fatalf("resolveDataDir(\"data\") = (%q, %v)", got, err)
		}
		got, err = resolveDataDir("/srv/data")
		if err != nil || got != "/srv/data" {
			t.Fatalf("resolveDataDir(\"/srv/data\") = (%q, %v)", got, err)
		}
		got, err = resolveDataDir("~/data")
		if err != nil || got != filepath.Join(home, "data") {
			t.Fatalf("resolveDataDir(\"~/data\") = (%q, %v)", got, err)
		}
		got, err = resolveDataDir("~")
		if err != nil || got != home {
			t.Fatalf("resolveDataDir(\"~\") = (%q, %v)", got, err)
		}
	})

	t.Run("resolveConfigPath", func(t *testing.T) {
		t.Parallel()

		cfgDir := "/etc/mddb"
		got, err := resolveConfigPath("", cfgDir)
		if err != nil || got != "" {
			t.Fatalf("resolveConfigPath(\"\") = (%q, %v)", got, err)
		}
		got, err = resolveConfigPath("geo.mmdb", cfgDir)
		if err != nil || got != filepath.Join(cfgDir, "geo.mmdb") {
			t.Fatalf("resolveConfigPath(\"geo.mmdb\") = (%q, %v)", got, err)
		}
		abs := filepath.Join(home, "geo.mmdb")
		got, err = resolveConfigPath(abs, cfgDir)
		if err != nil || got != abs {
			t.Fatalf("resolveConfigPath(%q) = (%q, %v)", abs, got, err)
		}
		got, err = resolveConfigPath("~/geo.mmdb", cfgDir)
		if err != nil || got != filepath.Join(home, "geo.mmdb") {
			t.Fatalf("resolveConfigPath(\"~/geo.mmdb\") = (%q, %v)", got, err)
		}
		got, err = resolveConfigPath("~", cfgDir)
		if err != nil || got != home {
			t.Fatalf("resolveConfigPath(\"~\") = (%q, %v)", got, err)
		}
	})
}

func TestVoiceGatewayConfiguration(t *testing.T) {
	t.Parallel()
	t.Run("external OAuth signing identity", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`[server]
base_url = "https://mddb.example.com"
[voice-gateway]
mode = "external"
url = "https://voice.example.com"
instance_id = "mddb-main"
token_mode = "oauth"
`), 0o600); err != nil {
			t.Fatal(err)
		}
		tc, err := loadTOMLConfig(dir)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := resolveConfig(&tc, dir)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.VoiceMode != mddbv1.VoiceGatewayExternal {
			t.Fatalf("config: %+v", cfg)
		}
		gateway, err := loadExternalVoice(&tc.VoiceGateway, cfg.BaseURL, cfg.ConfigDir)
		if err != nil {
			t.Fatal(err)
		}
		if gateway.InstanceID != "mddb-main" || gateway.Issuer != "https://mddb.example.com" {
			t.Fatalf("gateway: %+v", gateway)
		}
		first, err := os.ReadFile(filepath.Join(dir, "voice-oauth-key.pem")) //nolint:gosec // Test-owned temporary signing key.
		if err != nil {
			t.Fatal(err)
		}
		if _, err := loadExternalVoice(&tc.VoiceGateway, cfg.BaseURL, cfg.ConfigDir); err != nil {
			t.Fatal(err)
		}
		second, err := os.ReadFile(filepath.Join(dir, "voice-oauth-key.pem")) //nolint:gosec // Test-owned temporary signing key.
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first, second) {
			t.Fatal("OAuth signing identity changed on restart")
		}
		info, err := os.Stat(filepath.Join(dir, "voice-oauth-key.pem"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
			t.Fatalf("private key permissions: %v", info.Mode())
		}
	})
	t.Run("embedded declarations replace the defaults", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[voice-gateway]\nmode = \"embedded\"\nwebrtc_udp_port = 3478\nstun_servers = [\"stun:stun.example:3478\"]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		voice := "[[realtime]]\nid = \"live\"\nlabel = \"Live\"\nprovider = \"gemini\"\nmodel = \"gemini-live-test\"\n"
		if err := os.WriteFile(filepath.Join(dir, voicegateway.ConfigFileName), []byte(voice), 0o600); err != nil {
			t.Fatal(err)
		}
		tc, err := loadTOMLConfig(dir)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := resolveConfig(&tc, dir)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.VoiceMode != mddbv1.VoiceGatewayEmbedded || cfg.VoiceWebRTC.UDPPort != 3478 || !slices.Equal(cfg.VoiceWebRTC.STUNServers, []string{"stun:stun.example:3478"}) {
			t.Fatalf("voice settings: mode %q, WebRTC %+v", cfg.VoiceMode, cfg.VoiceWebRTC)
		}
		if len(cfg.VoiceConfig.Realtime) != 1 || cfg.VoiceConfig.Realtime[0].Model != "gemini-live-test" || len(cfg.VoiceConfig.LLM)+len(cfg.VoiceConfig.Pipelines) != 0 {
			t.Fatalf("voice choices: %+v", cfg.VoiceConfig)
		}
	})
	t.Run("invalid external", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct{ name, url, issuer, id, mode, key string }{
			{"missing URL", "", "https://mddb.example.com", "main", "oauth", ""},
			{"insecure gateway", "http://voice.example.com", "https://mddb.example.com", "main", "oauth", ""},
			{"insecure issuer", "https://voice.example.com", "http://mddb.example.com", "main", "oauth", ""},
			{"URL credentials", "https://user:pass@voice.example.com", "https://mddb.example.com", "main", "oauth", ""},
			{"URL query", "https://voice.example.com?key=secret", "https://mddb.example.com", "main", "oauth", ""},
			{"URL path", "https://voice.example.com/path", "https://mddb.example.com", "main", "oauth", ""},
			{"missing ID", "https://voice.example.com", "https://mddb.example.com", "", "oauth", ""},
			{"missing key", "https://voice.example.com", "https://mddb.example.com", "main", "scoped", ""},
			{"unknown token mode", "https://voice.example.com", "https://mddb.example.com", "main", "unknown", ""},
			{"unused key", "https://voice.example.com", "https://mddb.example.com", "main", "oauth", "key.pem"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				c := defaultConfig()
				c.VoiceGateway.URL = tc.url
				c.VoiceGateway.InstanceID = tc.id
				c.VoiceGateway.TokenMode = tc.mode
				c.VoiceGateway.SigningPrivateKeyPEM = tc.key
				if _, err := loadExternalVoice(&c.VoiceGateway, tc.issuer, t.TempDir()); err == nil {
					t.Fatal("invalid config accepted")
				}
			})
		}
	})
	t.Run("invalid embedded", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct{ name, voice string }{
			{"missing pipelines", ""},
			{"unknown key", "bogus = 1\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, voicegateway.ConfigFileName), []byte(tc.voice), 0o600); err != nil {
					t.Fatal(err)
				}
				c := defaultConfig()
				c.VoiceGateway.Mode = mddbv1.VoiceGatewayEmbedded
				if _, err := resolveConfig(&c, dir); err == nil {
					t.Fatal("invalid config accepted")
				}
			})
		}
	})
	t.Run("embedded UDP port range", func(t *testing.T) {
		t.Parallel()

		for _, port := range []int{-1, 65536} {
			c := defaultConfig()
			c.VoiceGateway.Mode = mddbv1.VoiceGatewayEmbedded
			c.VoiceGateway.UDPPort = port
			if _, err := resolveConfig(&c, t.TempDir()); err == nil {
				t.Fatalf("invalid UDP port %d accepted", port)
			}
		}
	})
	t.Run("unknown mode", func(t *testing.T) {
		t.Parallel()

		c := defaultConfig()
		c.VoiceGateway.Mode = "unknown"
		if _, err := resolveConfig(&c, t.TempDir()); err == nil {
			t.Fatal("unknown mode accepted")
		}
	})
	t.Run("disabled voice ignores declarations", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, voicegateway.ConfigFileName), []byte("bogus = 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		c := defaultConfig()
		cfg, err := resolveConfig(&c, dir)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.VoiceMode != mddbv1.VoiceGatewayDisabled {
			t.Fatal("configured pipeline enabled disabled gateway")
		}
	})
}

func TestVoiceGatewayEnvironmentIsolation(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "test-key")
	t.Setenv("OPENAI_API_KEY", "test-key")
	tc := defaultConfig()
	cfg, err := resolveConfig(&tc, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.VoiceMode != mddbv1.VoiceGatewayDisabled || len(cfg.VoiceConfig.Realtime)+len(cfg.VoiceConfig.LLM)+len(cfg.VoiceConfig.Pipelines) != 0 {
		t.Fatal("provider credentials enabled voice or supplied implicit pipelines")
	}
}

func TestResolvedConfig(t *testing.T) {
	t.Run("openGeoIP", func(t *testing.T) {
		// Disabled lookup and database-only enrichment need no user cache.
		t.Setenv("HOME", "")
		t.Setenv("XDG_CACHE_HOME", "")
		t.Setenv("LocalAppData", "")
		t.Setenv("home", "")
		log := testlog.New(t)
		t.Run("disabled", func(t *testing.T) {
			t.Parallel()

			c := resolvedConfig{}
			checker, err := c.openGeoIP(t.Context(), log)
			if err != nil || checker != nil {
				t.Fatalf("disabled: checker=%v err=%v", checker, err)
			}
		})
		t.Run("local filter", func(t *testing.T) {
			cacheDir := t.TempDir()
			for _, key := range []string{"HOME", "LocalAppData", "XDG_CACHE_HOME", "home"} {
				t.Setenv(key, cacheDir)
			}
			c := resolvedConfig{GeoIP: geoip.Config{AllowOrigins: []string{"local", "203.0.113.0/24"}}}
			checker, err := c.openGeoIP(t.Context(), log)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = checker.Close() })
			if origin, allowed := checker.CheckOrigin("127.0.0.1"); origin != "local" || !allowed {
				t.Fatalf("local: origin=%q allowed=%v", origin, allowed)
			}
			if _, allowed := checker.CheckOrigin("8.8.8.8"); allowed {
				t.Fatal("filter allowed an unknown origin")
			}
		})
		t.Run("DB error precedes cache", func(t *testing.T) {
			t.Parallel()

			c := resolvedConfig{GeoIP: geoip.Config{DB: filepath.Join(t.TempDir(), "missing.mmdb")}}
			if _, err := c.openGeoIP(t.Context(), log); err == nil || !strings.Contains(err.Error(), "geo_db") {
				t.Fatalf("DB-only without cache location: %v", err)
			}
		})
	})
}
