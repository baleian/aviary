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

// Access to all spaces does not grant ownership of their sessions.
func (a *api) allSpaces(ctx context.Context) bool {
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

// Hide the space from callers without access. Those with a lesser
// role know it exists and get a permission error.
func (a *api) mayIn(ctx context.Context, spaceID uuid.UUID, need role) error {
	if a.allSpaces(ctx) {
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
// space, by its ID, which lists use to leave out the rest. Administrators have
// every role in every space.
func (a *api) spacesWith(ctx context.Context, need role) (func(uuid.UUID) bool, error) {
	if a.allSpaces(ctx) {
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

func (a *api) owns(ctx context.Context, session store.Session) bool {
	if session.Owner.IsZero() {
		return !a.signingIn()
	}
	return session.Owner == personOf(ctx)
}

// An agent calling on behalf of an administrator cannot stop other owners' work.
func (a *api) mayManage(ctx context.Context, session store.Session) bool {
	who := callerOf(ctx)
	return a.owns(ctx, session) || (who.admin && who.session == nil)
}
