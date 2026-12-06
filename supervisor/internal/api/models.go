package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/outbound"
	"aviary/supervisor/internal/store"
)

// modelsWait is how long a model provider may take to list its models.
const modelsWait = 10 * time.Second

// maxModelsBytes limits how much of a provider's list of models is read.
const maxModelsBytes = 1 << 20

// unlisted refuses a request for a provider's models, saying why its
// endpoint did not list them.
func unlisted(why string) error {
	return refusal(http.StatusBadGateway, "models_unlisted", why)
}

// providerModels lists the models of the provider, as its endpoint lists
// them at GET {url}/models in the OpenAI API's form, asked with the key and
// the headers that the turns' model requests carry.
func (a *api) providerModels(w http.ResponseWriter, r *http.Request) error {
	provider, err := a.provider(r)
	if err != nil {
		return err
	}
	space, err := a.spaceName(r.Context(), provider.Space)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), modelsWait)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(provider.URL, "/")+"/models", nil)
	if err != nil {
		return unlisted("the provider's URL is not one")
	}
	if err := a.authorize(r, request, provider, space); err != nil {
		return err
	}
	answer, err := a.reach.Do(request)
	switch {
	case r.Context().Err() != nil:
		return r.Context().Err()
	case errors.Is(err, context.DeadlineExceeded):
		return unlisted("the provider did not answer in " + modelsWait.String())
	case outbound.Refused(err):
		return unlisted("the provider's address is not one that the Supervisor reaches")
	case err != nil:
		slog.InfoContext(ctx, "ask a model provider for its models", "provider", provider.ID, "error", err)
		return unlisted("the provider cannot be reached")
	}
	defer answer.Body.Close()
	if answer.StatusCode != http.StatusOK {
		return unlisted(fmt.Sprintf("the provider answered %d %s", answer.StatusCode, http.StatusText(answer.StatusCode)))
	}
	var listed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(answer.Body, maxModelsBytes)).Decode(&listed) != nil {
		return unlisted("the provider's answer is not a list of models")
	}
	models := []string{}
	for _, model := range listed.Data {
		if model.ID != "" {
			models = append(models, model.ID)
		}
	}
	slices.Sort(models)
	respond(w, http.StatusOK, v1.Models{Models: slices.Compact(models)})
	return nil
}

// authorize puts into the request to the provider the key and the headers
// that its model requests carry. A provider that takes the users' tokens
// gets that of the person who asks.
func (a *api) authorize(r *http.Request, request *http.Request, provider store.Provider, space string) error {
	switch {
	case provider.Auth == store.AuthUserToken:
		token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if callerOf(r.Context()).person == nil || !bearer || token == "" || a.userTokens(provider.URL) != nil {
			return unlisted("the provider takes the token of the person who asks, and the request carries none that it may get")
		}
		request.Header.Set("Authorization", "Bearer "+token)
	case !provider.APIKey.IsZero():
		key, err := a.open(request.Context(), provider.APIKey, provider.KeyPlace(), space)
		if err != nil {
			slog.ErrorContext(request.Context(), "open the key of a model provider", "provider", provider.ID, "error", err)
			return unlisted("the provider's key cannot be read")
		}
		request.Header.Set("Authorization", "Bearer "+key)
	}
	for _, header := range provider.Headers {
		value, err := a.open(request.Context(), header.Credential, provider.HeaderPlace(header.Name), space)
		if err != nil {
			slog.ErrorContext(request.Context(), "open a header of a model provider", "provider", provider.ID, "header", header.Name, "error", err)
			return unlisted("the provider's header " + header.Name + " cannot be read")
		}
		request.Header.Set(header.Name, value)
	}
	return nil
}

// open returns the value in plain text: as it is, opened for the place where
// it was sealed, or read from the secret store of the space.
func (a *api) open(ctx context.Context, value store.Credential, place, space string) (string, error) {
	switch {
	case value.Ref != "":
		return a.secrets.Stores.Value(ctx, space, value.Ref)
	case len(value.Sealed) == 0:
		return value.Plain, nil
	case a.secrets.Keys == nil:
		return "", errors.New("a value is sealed, and the installation has no encryption key")
	}
	return a.secrets.Keys.Open(value.Sealed, place)
}
