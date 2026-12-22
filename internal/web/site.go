package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/alexberardi/jarvis-loop/internal/access"
	"github.com/alexberardi/jarvis-loop/internal/api"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

// Site is the browser routes' Cloudflare Access sign-in
// (docs/decisions/2026-12-22-site-access-and-requests.md). With Access nil it is off and the
// routes take tokens as before. With Access set, a valid Access identity signs a person in as
// their role; Required refuses tokens on the browser routes, so only Access gets anyone in. The
// bearer-token API never looks at this.
type Site struct {
	Access   *access.Verifier
	Required bool
}

// KindCollaborator is a person signed in through Access as a collaborator: /requests and
// /progress only. No token has this kind.
const KindCollaborator = "collaborator"

// refuseNoAccess is the answer when Required and no valid Access identity came.
const refuseNoAccess = "sign in through Cloudflare Access"

// identify returns the Access identity on r, if the site has Access and r carries a valid one,
// with r carrying the email for emailOf. The principal is the person's display name (the email's
// part before the @), so what they do is recorded as "user:alex" or "collaborator:sam" and the
// email stays out of events and Slack; the request log says only "user:access".
func (s Site) identify(w http.ResponseWriter, r *http.Request, log *slog.Logger) (api.Principal, *http.Request, bool) {
	if s.Access == nil {
		return api.Principal{}, r, false
	}
	p, err := s.Access.Identify(r)
	if err != nil {
		if !errors.Is(err, access.ErrNoToken) {
			log.Info("access refused", "reason", err.Error(), "path", r.URL.Path)
		}
		return api.Principal{}, r, false
	}
	log.Debug("access ok", "role", p.Role, "email", p.Email)
	kind := api.KindUser
	if p.Role == access.RoleCollaborator {
		kind = KindCollaborator
	}
	api.SetActor(w, api.Principal{Kind: kind, Name: "access"})
	return api.Principal{Kind: kind, Name: store.DisplayName(p.Email)}, r.WithContext(context.WithValue(r.Context(), emailKey{}, p.Email)), true
}

type emailKey struct{}

// emailOf is the Access sign-in's email ("" for a token).
func emailOf(r *http.Request) string {
	e, _ := r.Context().Value(emailKey{}).(string)
	return e
}

type principalKey struct{}

func withPrincipal(r *http.Request, p api.Principal) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), principalKey{}, p))
}

// principalOf is who the browser route's auth signed in.
func principalOf(r *http.Request) api.Principal {
	p, _ := r.Context().Value(principalKey{}).(api.Principal)
	return p
}
