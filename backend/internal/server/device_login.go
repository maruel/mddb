// Mounts reusable device-login handlers behind mddb request limits.

package server

import (
	"log/slog"
	"net/http"

	"github.com/gomodedev/gomode/devicelogin"
	"github.com/gomodedev/gomode/httpserver"
	"github.com/maruel/mddb/backend/internal/server/handlers"
	"github.com/maruel/mddb/backend/internal/server/ratetier"
)

func mountDeviceLogin(log *slog.Logger, mux *http.ServeMux, svc *handlers.Services, cfg *Config, hcfg *handlers.Config, authh *handlers.AuthHandler, limiters *ratetier.Limiters) {
	core := devicelogin.New(log, &deviceLoginHost{services: svc, config: cfg, auth: authh})
	for _, route := range []struct {
		path    string
		handler http.HandlerFunc
		tier    *ratetier.Tier
	}{
		{devicelogin.StartPath, core.Start, &limiters.Auth},
		// Polling is a read despite its private JSON body. The auth tier permits only five requests/minute.
		{devicelogin.PollPath, core.Poll, &limiters.ReadUnauth},
		{devicelogin.LookupPath, core.Lookup, &limiters.Auth},
		{devicelogin.ApprovePath, core.Approve, &limiters.Auth},
	} {
		mux.HandleFunc("POST "+route.path, func(w http.ResponseWriter, r *http.Request) {
			ctx := addRequestMetadataToContext(r.Context(), r)
			if !checkRateLimit(w, r, route.tier, httpserver.ClientIP(ctx)) {
				return
			}
			r = r.WithContext(ctx)
			if limit := hcfg.Snapshot().Quotas.MaxRequestBodyBytes; limit > 0 {
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
			route.handler(w, r)
		})
	}
}
