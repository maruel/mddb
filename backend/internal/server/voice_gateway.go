// Bounds embedded voice sessions and binds their signaling routes to the mddb user and login lifetime.

package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gomodedev/gomode/voicegateway"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
)

type mddbVoiceTicketState struct {
	owner   ksid.ID
	session *identityv1.Session
}

type mddbVoiceAuth struct{}

func (mddbVoiceAuth) Identify(ctx context.Context) (owner string, state any) {
	u := reqctx.User(ctx)
	if u == nil {
		return "", nil
	}
	return u.ID.String(), mddbVoiceTicketState{owner: u.ID, session: reqctx.Session(ctx)}
}

func (mddbVoiceAuth) Restore(ctx context.Context, state any) context.Context {
	s, ok := state.(mddbVoiceTicketState)
	if !ok {
		return ctx
	}
	ctx = reqctx.WithUser(ctx, &identityv1.User{ID: s.owner})
	if s.session != nil {
		ctx = reqctx.WithSession(ctx, s.session)
		ctx = reqctx.WithSessionID(ctx, s.session.ID)
	}
	return ctx
}

type mddbSessionLifetime struct {
	logins *identity.SessionService
}

func (l *mddbSessionLifetime) Bind(ctx context.Context) (lifetime context.Context, release func(), err error) {
	login := reqctx.Session(ctx)
	if login == nil {
		return nil, nil, errors.New("voice requires a login session")
	}
	return l.logins.Context(context.WithoutCancel(ctx), login)
}

func newVoiceGateway(log *slog.Logger, logins *identity.SessionService, bridge voicegateway.Server) http.Handler {
	admission := voicegateway.NewAdmissionServer(
		log,
		bridge,
		mddbVoiceAuth{},
		voicegateway.DefaultAdmissionConfig(),
		&mddbSessionLifetime{logins: logins},
	)
	return voicegateway.NewEmbeddedHandler(log, admission, mddbVoiceAuth{})
}
