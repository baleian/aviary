package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/vault"
)

var errNoSpace = invalid("space must name a space: GET /v1/spaces lists them")

// listSpaces lists the spaces that the caller sees: those in which it has a
// role, or every space for a caller who may do everything.
func (a *api) listSpaces(w http.ResponseWriter, r *http.Request) error {
	spaces, err := a.store.Spaces(r.Context())
	if err != nil {
		return err
	}
	listed := v1.Spaces{Spaces: []v1.Space{}}
	for _, space := range spaces {
		role := a.roleIn(r.Context(), space)
		if role == noRole && !a.everything(r.Context()) {
			continue
		}
		listed.Spaces = append(listed.Spaces, v1.Space{
			Name: space.Name, CreatedAt: space.CreatedAt, Role: role.String(), SecretProvider: a.secretProviderOf(space.Name),
		})
	}
	respond(w, http.StatusOK, listed)
	return nil
}

// secretProviderOf returns where the secret store that the space declares
// is, or nil if it declares none.
func (a *api) secretProviderOf(space string) *v1.SecretProvider {
	store, found := a.secrets.Stores.Of(space)
	if !found {
		return nil
	}
	mount := store.Mount
	if mount == "" {
		mount = vault.DefaultMount
	}
	return &v1.SecretProvider{Vault: &v1.VaultSecret{Address: store.Address, Mount: mount, Path: store.Path}}
}

// spaceOf returns the space of a resource that a request creates, or
// replaces if had is the resource's space: the space that the request names,
// or the default space if it names none. A replacement keeps its space,
// which the request may leave out but cannot change. Only the space's
// editors create in it.
func (a *api) spaceOf(ctx context.Context, named string, had uuid.UUID) (uuid.UUID, error) {
	if had != uuid.Nil {
		if named == "" {
			return had, nil
		}
		space, err := a.store.Space(ctx, had)
		if err != nil {
			return uuid.Nil, err
		}
		if named != space.Name {
			return uuid.Nil, invalid("space cannot change: create another in the other space")
		}
		return had, nil
	}
	space := store.DefaultSpace
	if named != "" {
		found, err := a.store.SpaceNamed(ctx, named)
		if errors.Is(err, store.ErrNotFound) {
			return uuid.Nil, errNoSpace
		}
		if err != nil {
			return uuid.Nil, err
		}
		space = found.ID
	}
	return space, a.mayInNamed(ctx, space, editorRole)
}

// mayInNamed is mayIn for a space that the request names, which is no space
// for a caller that does not see it.
func (a *api) mayInNamed(ctx context.Context, space uuid.UUID, need role) error {
	err := a.mayIn(ctx, space, need)
	if err == errNotFound {
		return errNoSpace
	}
	return err
}

// listedSpace returns the space whose resources a list asks for in its query
// parameter space, in which the caller must have the role, or uuid.Nil for
// every space.
func (a *api) listedSpace(r *http.Request, need role) (uuid.UUID, error) {
	named := r.URL.Query().Get("space")
	if named == "" {
		return uuid.Nil, nil
	}
	space, err := a.store.SpaceNamed(r.Context(), named)
	if errors.Is(err, store.ErrNotFound) {
		return uuid.Nil, errNoSpace
	}
	if err != nil {
		return uuid.Nil, err
	}
	return space.ID, a.mayInNamed(r.Context(), space.ID, need)
}

// spaceNames returns the names of the spaces by their IDs, which responses
// show in place of the IDs.
func (a *api) spaceNames(ctx context.Context) (map[uuid.UUID]string, error) {
	spaces, err := a.store.Spaces(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[uuid.UUID]string, len(spaces))
	for _, space := range spaces {
		names[space.ID] = space.Name
	}
	return names, nil
}

// spaceName returns the name of the space.
func (a *api) spaceName(ctx context.Context, id uuid.UUID) (string, error) {
	space, err := a.store.Space(ctx, id)
	return space.Name, err
}
