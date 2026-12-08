package api

import (
	"context"

	"github.com/google/uuid"

	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/store"
)

// role is what a caller may do in a space where callers sign in: a member
// reads what the space holds and talks to its agents, and an editor also
// registers its agents, model providers and MCP servers.
type role int

const (
	noRole role = iota
	memberRole
	editorRole
)

// String names the role as responses show it.
func (r role) String() string {
	switch r {
	case memberRole:
		return "member"
	case editorRole:
		return "editor"
	}
	return ""
}

// signingIn reports whether callers sign in.
func (a *api) signingIn() bool {
	return a.callers.People != nil
}

// everything reports whether the caller may do everything: anyone where
// callers do not sign in, and an administrator where they do.
func (a *api) everything(ctx context.Context) bool {
	return !a.signingIn() || callerOf(ctx).admin
}

// rolesOf returns the rules of the space's roles.
func (a *api) rolesOf(space store.Space) auth.Roles {
	if space.ID == store.DefaultSpace {
		return a.callers.DefaultSpace
	}
	if a.callers.Spaces == nil {
		return auth.Roles{}
	}
	return a.callers.Spaces.Roles(space.Name)
}

// roleIn returns the role that the space's rules give the caller.
func (a *api) roleIn(ctx context.Context, space store.Space) role {
	person := callerOf(ctx).person
	if person == nil {
		return noRole
	}
	roles := a.rolesOf(space)
	switch {
	case person.Matches(roles.Editors):
		return editorRole
	case person.Matches(roles.Members):
		return memberRole
	}
	return noRole
}

// mayIn returns nil if the caller may do what needs the role in the space:
// a caller who may do everything, or one with the role or a greater one. It
// returns errNotFound for a caller without a role in the space, who does not
// see what is in it, and errForbidden for one with a lesser role.
func (a *api) mayIn(ctx context.Context, spaceID uuid.UUID, need role) error {
	if a.everything(ctx) {
		return nil
	}
	space, err := a.store.Space(ctx, spaceID)
	if err != nil {
		return err
	}
	switch has := a.roleIn(ctx, space); {
	case has == noRole:
		return errNotFound
	case has < need:
		return errForbidden
	}
	return nil
}

// spacesWith returns whether the caller has the role or a greater one in a
// space, by its ID, which lists use to leave out the rest. A caller who may
// do everything has every role in every space.
func (a *api) spacesWith(ctx context.Context, need role) (func(uuid.UUID) bool, error) {
	if a.everything(ctx) {
		return func(uuid.UUID) bool { return true }, nil
	}
	spaces, err := a.store.Spaces(ctx)
	if err != nil {
		return nil, err
	}
	with := map[uuid.UUID]bool{}
	for _, space := range spaces {
		if a.roleIn(ctx, space) >= need {
			with[space.ID] = true
		}
	}
	return func(id uuid.UUID) bool { return with[id] }, nil
}

// personOf returns the caller as the person who owns the sessions that it
// opens and sends their turns: no one where callers do not sign in.
func personOf(ctx context.Context) store.Person {
	if person := callerOf(ctx).person; person != nil {
		return store.Person{Issuer: person.Issuer, Subject: person.Subject}
	}
	return store.Person{}
}

// nameOf returns the caller's name, as its token's name claim has it, or ""
// where callers do not sign in or the token has none.
func (a *api) nameOf(ctx context.Context) string {
	if person := callerOf(ctx).person; person != nil && a.callers.NameClaim != "" {
		return person.Name(a.callers.NameClaim)
	}
	return ""
}

// mayActIn reports whether the caller may act in a session of an agent that
// it sees: send to it, answer and cancel its turns, title it and end it.
// Those are anyone where callers do not sign in, and otherwise the session's
// owner and administrators. Each turn runs as its sender. Whoever sees the
// agent reads its sessions.
func (a *api) mayActIn(ctx context.Context, session store.Session) bool {
	return !a.signingIn() || callerOf(ctx).admin || (!session.Owner.IsZero() && session.Owner == personOf(ctx))
}
