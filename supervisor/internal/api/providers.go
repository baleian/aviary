package api

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/net/http/httpguts"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
)

// maxProviderHeaders limits a provider's headers: the egress gateway puts at
// most 16 headers into a request, one of which is the key.
const maxProviderHeaders = 15

// providerShown returns the provider as a response shows it, in the space
// with the name.
func providerShown(provider store.Provider, space string) v1.Provider {
	return v1.Provider{
		ID: provider.ID.String(), Space: space, Name: provider.Name, URL: provider.URL, Headers: headersShown(provider.Headers),
		HasAPIKey: provider.APIKey != "", CreatedAt: provider.CreatedAt, UpdatedAt: provider.UpdatedAt,
	}
}

// readProvider decodes and validates a request to create a provider, or to
// replace the provider had. The provider keeps its key and the values of its
// headers while its URL stays the same, so that they go to no other
// endpoint.
func (a *api) readProvider(w http.ResponseWriter, r *http.Request, had *store.Provider) (store.Provider, error) {
	var request v1.Provider
	if err := decode(w, r, &request); err != nil {
		return store.Provider{}, err
	}
	if strings.TrimSpace(request.Name) == "" {
		return store.Provider{}, invalid("name is required")
	}
	if err := a.endpoint(request.URL, "set the key in api_key"); err != nil {
		return store.Provider{}, err
	}
	read := store.Provider{Name: request.Name, URL: request.URL}
	keeps := had != nil && had.URL == request.URL
	if had != nil {
		read.ID, read.Space = had.ID, had.Space
	} else {
		had = &store.Provider{}
	}
	var err error
	if read.Space, err = a.spaceOf(r.Context(), request.Space, read.Space); err != nil {
		return store.Provider{}, err
	}
	if read.Headers, err = headersOf(request.Headers, maxProviderHeaders, false, had.Headers, keeps); err != nil {
		return store.Provider{}, err
	}
	switch {
	case request.APIKey != nil:
		read.APIKey = strings.TrimSpace(*request.APIKey)
		if !httpguts.ValidHeaderFieldValue(read.APIKey) {
			return store.Provider{}, invalid("api_key must be a token that a header can carry")
		}
	case had.APIKey != "" && !keeps:
		return store.Provider{}, invalid(`api_key must be given again, or "" for none: the URL changed`)
	default:
		read.APIKey = had.APIKey
	}
	return read, nil
}

func (a *api) createProvider(w http.ResponseWriter, r *http.Request) error {
	read, err := a.readProvider(w, r, nil)
	if err != nil {
		return err
	}
	created, err := a.store.CreateProvider(r.Context(), read)
	if err != nil {
		return err
	}
	space, err := a.spaceName(r.Context(), created.Space)
	if err != nil {
		return err
	}
	respond(w, http.StatusCreated, providerShown(created, space))
	return nil
}

// listProviders lists the providers of the spaces in which the caller is an
// editor.
func (a *api) listProviders(w http.ResponseWriter, r *http.Request) error {
	space, err := a.listedSpace(r, editorRole)
	if err != nil {
		return err
	}
	providers, err := a.store.Providers(r.Context(), space)
	if err != nil {
		return err
	}
	names, err := a.spaceNames(r.Context())
	if err != nil {
		return err
	}
	editing, err := a.spacesWith(r.Context(), editorRole)
	if err != nil {
		return err
	}
	listed := v1.Providers{Providers: []v1.Provider{}}
	for _, provider := range providers {
		if editing(provider.Space) {
			listed.Providers = append(listed.Providers, providerShown(provider, names[provider.Space]))
		}
	}
	respond(w, http.StatusOK, listed)
	return nil
}

// provider returns the provider that the path names, if the caller is an
// editor of its space.
func (a *api) provider(r *http.Request) (store.Provider, error) {
	id, err := pathID(r, "provider")
	if err != nil {
		return store.Provider{}, err
	}
	provider, err := a.store.Provider(r.Context(), id)
	if err != nil {
		return store.Provider{}, err
	}
	return provider, a.mayIn(r.Context(), provider.Space, editorRole)
}

func (a *api) getProvider(w http.ResponseWriter, r *http.Request) error {
	provider, err := a.provider(r)
	if err != nil {
		return err
	}
	space, err := a.spaceName(r.Context(), provider.Space)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, providerShown(provider, space))
	return nil
}

func (a *api) replaceProvider(w http.ResponseWriter, r *http.Request) error {
	had, err := a.provider(r)
	if err != nil {
		return err
	}
	read, err := a.readProvider(w, r, &had)
	if err != nil {
		return err
	}
	replaced, err := a.store.ReplaceProvider(r.Context(), read)
	if err != nil {
		return err
	}
	space, err := a.spaceName(r.Context(), replaced.Space)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, providerShown(replaced, space))
	return nil
}

func (a *api) deleteProvider(w http.ResponseWriter, r *http.Request) error {
	provider, err := a.provider(r)
	if err != nil {
		return err
	}
	if err := a.store.DeleteProvider(r.Context(), provider.ID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// providerID returns the ID of a provider in a request, which must be the
// ID of a provider.
func providerID(given string) (uuid.UUID, error) {
	id, err := uuid.Parse(given)
	if err != nil {
		return uuid.Nil, errNoProvider
	}
	return id, nil
}
