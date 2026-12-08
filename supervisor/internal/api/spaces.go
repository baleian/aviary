package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/vault"
)

// noSpace refuses a request that names a space which does not exist, or in
// which the caller has no role.
func noSpace(name string) error {
	return refusal(http.StatusNotFound, "not_found", fmt.Sprintf("no space named %q that you may use", name))
}

// listSpaces lists the spaces that the caller sees: those in which it has a
// role, or every space for a caller who may do everything.
func (a *api) listSpaces(w http.ResponseWriter, r *http.Request) error {
	spaces, err := a.store.Spaces(r.Context())
	if err != nil {
		return err
	}
	listed := v1.Spaces{Spaces: []v1.Space{}}
	for _, space := range spaces {
		if shown, sees := a.spaceShown(r.Context(), space); sees {
			listed.Spaces = append(listed.Spaces, shown)
		}
	}
	respond(w, http.StatusOK, listed)
	return nil
}

// spaceShown returns the space as the caller sees it, with its role in it,
// and whether the caller sees the space: whether it has a role in it, or may
// do everything.
func (a *api) spaceShown(ctx context.Context, space store.Space) (v1.Space, bool) {
	role := a.roleIn(ctx, space)
	shown := v1.Space{Name: space.Name, CreatedAt: space.CreatedAt, Role: role.String(), SecretProvider: a.secretProviderOf(space.Name)}
	return shown, role != noRole || a.everything(ctx)
}

// spaceEvents streams what changes in the space, as server-sent events, each
// as it is now: the space as the caller sees it, its agents, its providers
// and MCP servers to its editors, the sessions of its agents, and what of
// them is deleted. The stream tells only what changes
// after it opens, so a client reads what it shows after the stream opens,
// and again whenever it opens another. The stream ends when the space is
// deleted or the caller loses its role in it, when its life is over, when
// the client falls behind or changes may have been missed, and when the
// Supervisor stops.
func (a *api) spaceEvents(w http.ResponseWriter, r *http.Request) error {
	space, err := a.store.SpaceNamed(r.Context(), r.PathValue("space"))
	if errors.Is(err, store.ErrNotFound) {
		return noSpace(r.PathValue("space"))
	}
	if err != nil {
		return err
	}
	if err := a.mayInNamed(r.Context(), space.ID, memberRole); err != nil {
		return err
	}
	ctx, stop := a.untilStopping(r.Context())
	defer stop()
	edits := a.everything(ctx) || a.roleIn(ctx, space) >= editorRole
	// The watch begins before the response, once the store listens for
	// changes, so that it has every change after what the client reads next.
	watch := a.watching.addSpace(space.ID)
	defer a.watching.remove(watch)
	if err := a.watching.untilListening(ctx); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	ends := time.NewTimer(lifeOfAStream())
	defer ends.Stop()
	idle := time.NewTicker(keepalive)
	defer idle.Stop()
	// The status is sent, so errors only end the stream.
	for {
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case event, open := <-watch.events:
			if !open {
				return nil
			}
			switch {
			case event.space != nil:
				shown, sees := a.spaceShown(ctx, *event.space)
				if !sees {
					return nil
				}
				edits = a.everything(ctx) || a.roleIn(ctx, *event.space) >= editorRole
				if event.data, err = json.Marshal(shown); err != nil {
					return nil
				}
			case event.editors && !edits:
				continue
			}
			if writeEvent(w, "", event) != nil || event.last {
				return nil
			}
			idle.Reset(keepalive)
		case <-idle.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return nil
			}
		case <-ends.C:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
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

// checkSecretStore reads the secret store that the space declares anew, as
// the egress gateway reads it for values, and tells which of the keys that
// the values of the space's model providers and MCP servers name it has,
// without the values. Only the space's editors check it.
func (a *api) checkSecretStore(w http.ResponseWriter, r *http.Request) error {
	space, err := a.store.SpaceNamed(r.Context(), r.PathValue("space"))
	if errors.Is(err, store.ErrNotFound) {
		return noSpace(r.PathValue("space"))
	}
	if err != nil {
		return err
	}
	if err := a.mayInNamed(r.Context(), space.ID, editorRole); err != nil {
		return err
	}
	if !a.secrets.Stores.Has(space.Name) {
		return refusal(http.StatusNotFound, "not_found", fmt.Sprintf("the space %q declares no secret store", space.Name))
	}
	named, err := a.secretKeys(r.Context(), space.ID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), checkWait)
	defer cancel()
	checked := v1.SecretStoreCheck{Keys: []v1.SecretKey{}}
	held, err := a.secrets.Stores.Keys(ctx, space.Name)
	switch {
	case r.Context().Err() != nil:
		return r.Context().Err()
	case err != nil:
		// The store's errors run over several lines.
		checked.Reason = strings.Join(strings.Fields(err.Error()), " ")
	default:
		checked.Reached = true
	}
	for _, key := range named {
		checked.Keys = append(checked.Keys, v1.SecretKey{Key: key, Present: held[key]})
	}
	respond(w, http.StatusOK, checked)
	return nil
}

// secretKeys returns the keys of the space's secret store that the values of
// its model providers and MCP servers name, sorted.
func (a *api) secretKeys(ctx context.Context, space uuid.UUID) ([]string, error) {
	providers, err := a.store.Providers(ctx, space)
	if err != nil {
		return nil, err
	}
	servers, err := a.store.McpServers(ctx, space)
	if err != nil {
		return nil, err
	}
	var keys []string
	name := func(headers []store.Header) {
		for _, header := range headers {
			if header.Ref != "" {
				keys = append(keys, header.Ref)
			}
		}
	}
	for _, provider := range providers {
		if provider.APIKey.Ref != "" {
			keys = append(keys, provider.APIKey.Ref)
		}
		name(provider.Headers)
	}
	for _, server := range servers {
		name(server.Headers)
	}
	slices.Sort(keys)
	return slices.Compact(keys), nil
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
			return uuid.Nil, noSpace(named)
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
		name, err := a.spaceName(ctx, space)
		if err != nil {
			return err
		}
		return noSpace(name)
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
		return uuid.Nil, noSpace(named)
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
