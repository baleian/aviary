package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
)

var errNoSpace = invalid("space must name a space: GET /v1/spaces lists them")

func (a *api) listSpaces(w http.ResponseWriter, r *http.Request) error {
	spaces, err := a.store.Spaces(r.Context())
	if err != nil {
		return err
	}
	listed := v1.Spaces{Spaces: []v1.Space{}}
	for _, space := range spaces {
		listed.Spaces = append(listed.Spaces, v1.Space{Name: space.Name, CreatedAt: space.CreatedAt})
	}
	respond(w, http.StatusOK, listed)
	return nil
}

// spaceOf returns the space of a resource that a request creates, or
// replaces if had is the resource's space: the space that the request names,
// or the default space if it names none. A replacement keeps its space,
// which the request may leave out but cannot change.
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
	if named == "" {
		return store.DefaultSpace, nil
	}
	space, err := a.store.SpaceNamed(ctx, named)
	if errors.Is(err, store.ErrNotFound) {
		return uuid.Nil, errNoSpace
	}
	return space.ID, err
}

// listedSpace returns the space whose resources a list asks for in its query
// parameter space, or uuid.Nil for every space.
func (a *api) listedSpace(r *http.Request) (uuid.UUID, error) {
	named := r.URL.Query().Get("space")
	if named == "" {
		return uuid.Nil, nil
	}
	space, err := a.store.SpaceNamed(r.Context(), named)
	if errors.Is(err, store.ErrNotFound) {
		return uuid.Nil, errNoSpace
	}
	return space.ID, err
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
