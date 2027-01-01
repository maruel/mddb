// Tests update shutdown decisions, HTTP draining, and disabled notification cleanup.

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
	"github.com/maruel/mddb/backend/internal/testlog"

	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"

	"github.com/gomodedev/gomode/autoupdate"
	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/jsonldb"
	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

func TestRunNotificationCleanup(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "notifications.jsonl")
	table, err := jsonldb.NewTable[*identityv1.Notification](path, nil)
	if err != nil {
		t.Fatal(err)
	}
	user := ksid.NewID()
	if err := table.Append(&identityv1.Notification{ID: ksid.NewID(), UserID: user, Type: identityv1.NotifOrgInvite, Title: "Retained", Created: apidto.FromTime(time.Now().AddDate(-1, 0, 0))}); err != nil {
		t.Fatal(err)
	}
	svc, err := identity.NewNotificationService(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	settings := storage.NewServerSettings(&storagev1.ServerConfig{Quotas: storagev1.ServerQuotas{NotificationRetentionDays: 0, MaxNotificationsPerUser: 0}})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// The initial pass runs before observing cancellation. Disabled cleanup must
	// neither delete old notifications nor attempt a Git commit.
	runNotificationCleanup(ctx, svc, nil, settings)
	if svc.CountByUser(user) != 1 {
		t.Fatal("zero retention deleted existing notifications")
	}
}

func TestRunAutoUpdate(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"devel", "1.0.0+dirty", "0.0.0-20261109120000-abcdef123456", "1.0.0"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				u, err := autoupdate.New(autoupdate.Config{
					Repository: "maruel/mddb", CurrentVersion: version, Binary: "mddb",
					ArchiveName: func(string) string { return "mddb_linux_amd64.tar.gz" },
					Log:         testlog.New(t),
				})
				if err != nil {
					t.Fatal(err)
				}
				schedule, err := autoupdate.ParseSchedule("50 4 * * *")
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				stopped := false
				done := make(chan bool, 1)
				go func() { done <- runAutoUpdate(ctx, u, schedule, func() { stopped = true }) }()
				synctest.Wait()
				cancel()
				if <-done || stopped {
					t.Fatal("uncommitted update requested a restart")
				}
			})
		})
	}
}

func TestShutdownHTTPServer(t *testing.T) {
	t.Parallel()

	t.Run("graceful", func(t *testing.T) {
		t.Parallel()

		idle := make(chan struct{})
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
			if state == http.StateIdle {
				close(idle)
			}
		}
		srv.Start()
		t.Cleanup(srv.Close)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		// Avoid Shutdown's backoff polling when the HTTP connection is still
		// transitioning from the completed response to idle.
		<-idle
		if err := shutdownHTTPServer(t.Context(), srv.Config); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("stalled body", func(t *testing.T) {
		t.Parallel()

		entered := make(chan struct{})
		finished := make(chan error, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			close(entered)
			_, err := io.Copy(io.Discard, r.Body)
			finished <- err
			// No response remains deliverable after forced connection closure. Abort
			// instead of entering net/http's 500 ms unread-body FIN/RST delay.
			panic(http.ErrAbortHandler)
		}))
		t.Cleanup(srv.Close)
		conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := conn.Close(); err != nil {
				t.Error(err)
			}
		})
		if _, err := io.WriteString(conn, "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100\r\n\r\nx"); err != nil {
			t.Fatal(err)
		}
		<-entered
		ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		t.Cleanup(cancel)
		if err := shutdownHTTPServer(ctx, srv.Config); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("shutdown error = %v", err)
		}
		select {
		case err := <-finished:
			if err == nil {
				t.Fatal("stalled body read succeeded after forced shutdown")
			}
		case <-time.After(time.Second):
			t.Fatal("shutdown left an active request blocked reading its body")
		}
	})
}

func TestRunSessionMaintenance(t *testing.T) {
	t.Parallel()

	// ksid needs real time: the synctest epoch precedes it.
	user, early, late, current := ksid.NewID(), ksid.NewID(), ksid.NewID(), ksid.NewID()
	synctest.Test(t, func(t *testing.T) {
		s, err := identity.NewSessionService(filepath.Join(t.TempDir(), "sessions.jsonl"), nil)
		if err != nil {
			t.Fatal(err)
		}
		create := func(id ksid.ID, expires time.Duration) {
			if _, err := s.CreateWithID(id, user, "hash", "Browser", "", "", apidto.FromTime(time.Now().Add(expires)), 0); err != nil {
				t.Fatal(err)
			}
		}
		create(early, -sessionRetention-time.Hour)
		create(late, time.Hour)
		create(current, 30*sessionRetention)
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		wg.Go(func() { runSessionMaintenance(ctx, s) })
		exists := func(id ksid.ID) bool {
			_, err := s.Get(id)
			return err == nil
		}
		lastUsed := func() apidto.Time {
			got, err := s.Get(current)
			if err != nil {
				t.Fatal(err)
			}
			return got.LastUsed
		}

		synctest.Wait()
		if exists(early) || !exists(late) {
			t.Fatal("startup pass did not delete exactly the long-expired session")
		}
		before := lastUsed()
		time.Sleep(time.Minute)
		s.RecordUse(current)
		time.Sleep(sessionUseFlushPeriod)
		synctest.Wait()
		flushed := lastUsed()
		if flushed.UnixMilli() <= before.UnixMilli() {
			t.Fatal("periodic flush did not store the use")
		}

		time.Sleep(sessionRetention + sessionCleanupPeriod)
		synctest.Wait()
		if exists(late) || !exists(current) {
			t.Fatal("daily pass did not delete exactly the long-expired session")
		}

		s.RecordUse(current)
		cancel()
		wg.Wait()
		if lastUsed().UnixMilli() <= flushed.UnixMilli() {
			t.Fatal("shutdown did not store the last use")
		}
	})
}

func TestLocalBaseURL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, baseURL, addr, want string }{
		{"default", "http://localhost", "127.0.0.1:8080", "http://localhost:8080"},
		{"IPv6 listener", "http://localhost", "[::1]:8080", "http://localhost:8080"},
		{"port 80", "http://localhost", "127.0.0.1:80", "http://localhost"},
		{"explicit port", "http://localhost:3000", "127.0.0.1:8080", "http://localhost:3000"},
		{"local TLS proxy", "https://localhost", "127.0.0.1:8080", "https://localhost"},
		{"public", "http://mddb.example.com", "127.0.0.1:8080", "http://mddb.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := localBaseURL(tc.baseURL, tc.addr); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
