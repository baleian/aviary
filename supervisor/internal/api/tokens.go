package api

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/store"
)

const (
	// keptFor is how long a Supervisor takes a token that it kept to be there
	// still. The event log can lose it.
	keptFor = time.Minute
	// keepWait is how long a request waits at most for its token to be kept.
	keepWait = 2 * time.Second
)

// keptTokens remembers of late when the last token that was kept for each
// person was issued, and until when it lasts. A request with this one or an
// older one needs nothing from the event log.
type keptTokens struct {
	mu    sync.Mutex
	since time.Time
	last  map[store.Person]auth.Caller
}

// replaces reports whether the caller's token goes in place of the last, and
// remembers it.
func (k *keptTokens) replaces(token auth.Caller) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	now, person := time.Now(), store.Person{Issuer: token.Issuer, Subject: token.Subject}
	if now.Sub(k.since) >= keptFor {
		k.since, k.last = now, map[store.Person]auth.Caller{}
	}
	last := k.last[person]
	same := token.Issued.Equal(last.Issued) && token.Expiry.Equal(last.Expiry)
	if now.Before(last.Expiry) && (same || token.IssuedBefore(last)) {
		return false
	}
	k.last[person] = auth.Caller{Issued: token.Issued, Expiry: token.Expiry}
	return true
}

// keepTokens keeps the token of each person who sends a request, if it is
// newer than the one kept. So their work goes on as them, with the rights that
// they have by then, for as long as a client of theirs stays, and no longer
// than its last token. No request fails because its token could not be kept.
func (a *api) keepTokens(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.bringsToken(r.Context()) && a.kept.replaces(*callerOf(r.Context()).person) {
			ctx, cancel := context.WithTimeout(r.Context(), keepWait)
			if err := a.keepToken(ctx); err != nil {
				slog.WarnContext(ctx, "keep the token of a request", "error", err)
			}
			cancel()
		}
		next.ServeHTTP(w, r)
	})
}

// bringsToken reports whether the request has a token of its sender's that can
// be kept. An agent has none: it calls with the one that is kept.
func (a *api) bringsToken(ctx context.Context) bool {
	who := callerOf(ctx)
	return who.person != nil && who.session == nil && a.secrets.Keys != nil
}

// keepToken keeps the token of the request, sealed. While it lasts, the egress
// gateway puts it into the requests of the person's turns to the endpoints
// that take it, and agents call agents as the person. Each window of a person
// has a token of its own, so one that was issued before the one kept is passed
// over, unless that one is no longer good: the provider's keys or the
// installation's settings may have changed.
func (a *api) keepToken(ctx context.Context) error {
	person, token := personOf(ctx), callerOf(ctx).person
	if kept, err := a.keptToken(ctx, person); err == nil && token.IssuedBefore(kept) {
		return nil
	}
	sealed, err := a.secrets.Keys.Seal(token.Token, person.TokenPlace())
	if err != nil {
		return err
	}
	return a.events.KeepToken(ctx, person, sealed, token.Expiry)
}

// keptToken returns the caller whom the kept token of the person names, or
// errSenderTokenGone if none is kept that the API would take.
func (a *api) keptToken(ctx context.Context, person store.Person) (auth.Caller, error) {
	sealed, found, err := a.events.Token(ctx, person)
	switch {
	case err != nil:
		return auth.Caller{}, err
	case !found:
		return auth.Caller{}, errSenderTokenGone
	}
	token, err := a.secrets.Keys.Open(sealed, person.TokenPlace())
	if err != nil {
		return auth.Caller{}, err
	}
	caller, err := a.callers.People.Caller(ctx, token)
	if err != nil || caller.Issuer != person.Issuer || caller.Subject != person.Subject {
		slog.InfoContext(ctx, "kept token refused", "user", person.Subject, "issuer", person.Issuer, "error", err)
		return auth.Caller{}, errSenderTokenGone
	}
	return caller, nil
}
