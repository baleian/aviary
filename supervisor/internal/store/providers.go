package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
)

// agentsProvider is the foreign key of an agent's provider, as the schema
// names it.
const agentsProvider = "agents_provider_id_fkey"

// CreateProvider creates the provider, with its ID if it has one, which the
// places of its sealed values name.
func (s *Store) CreateProvider(ctx context.Context, provider Provider) (Provider, error) {
	id, err := idOf(provider.ID)
	if err != nil {
		return Provider{}, err
	}
	headers, err := headersIn(provider.Headers)
	if err != nil {
		return Provider{}, err
	}
	row, err := s.queries.CreateProvider(ctx, db.CreateProviderParams{
		ID: id, SpaceID: spaceOr(provider.Space), Name: provider.Name, Url: provider.URL, Headers: headers,
		ApiKey: optional(provider.APIKey.Plain), ApiKeySealed: provider.APIKey.Sealed, ApiKeyRef: optional(provider.APIKey.Ref),
		Auth: authOr(provider.Auth),
	})
	if err != nil {
		return Provider{}, err
	}
	return providerFrom(row)
}

func (s *Store) Provider(ctx context.Context, id uuid.UUID) (Provider, error) {
	row, err := s.queries.GetProvider(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	if err != nil {
		return Provider{}, err
	}
	return providerFrom(row)
}

// Providers returns the providers of the space, or of every space if space
// is uuid.Nil, in creation order.
func (s *Store) Providers(ctx context.Context, space uuid.UUID) ([]Provider, error) {
	rows, err := s.queries.ListProviders(ctx, optionalID(space))
	if err != nil {
		return nil, err
	}
	providers := make([]Provider, len(rows))
	for i, row := range rows {
		if providers[i], err = providerFrom(row); err != nil {
			return nil, err
		}
	}
	return providers, nil
}

// ReplaceProvider replaces the name, URL, headers and API key of the provider
// with the same ID. If provider.UpdatedAt is not zero, it replaces the
// provider only if it was last updated then. It returns ErrNotFound if there
// is no such provider, and ErrChanged if it was updated at another time.
func (s *Store) ReplaceProvider(ctx context.Context, provider Provider) (Provider, error) {
	headers, err := headersIn(provider.Headers)
	if err != nil {
		return Provider{}, err
	}
	row, err := s.queries.ReplaceProvider(ctx, db.ReplaceProviderParams{
		ID: provider.ID, Name: provider.Name, Url: provider.URL, Headers: headers,
		ApiKey: optional(provider.APIKey.Plain), ApiKeySealed: provider.APIKey.Sealed, ApiKeyRef: optional(provider.APIKey.Ref),
		Auth: authOr(provider.Auth), IfUpdatedAt: optionalTime(provider.UpdatedAt),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := s.Provider(ctx, provider.ID); err != nil {
			return Provider{}, err
		}
		return Provider{}, ErrChanged
	}
	if err != nil {
		return Provider{}, err
	}
	return providerFrom(row)
}

// DeleteProvider deletes the provider. It returns ErrNotFound if there is no
// such provider, and ErrInUse if an agent that is not deleted uses it.
func (s *Store) DeleteProvider(ctx context.Context, id uuid.UUID) error {
	deleted, err := s.queries.DeleteProvider(ctx, id)
	switch {
	case violates(err, agentsProvider):
		return ErrInUse
	case err != nil:
		return err
	case deleted == 0:
		return ErrNotFound
	}
	return nil
}

func providerFrom(row db.Provider) (Provider, error) {
	headers, err := headersFrom(row.Headers)
	if err != nil {
		return Provider{}, err
	}
	provider := Provider{
		ID: row.ID, Space: row.SpaceID, Name: row.Name, URL: row.Url, Headers: headers, Auth: row.Auth,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
	if row.ApiKey != nil {
		provider.APIKey.Plain = *row.ApiKey
	}
	provider.APIKey.Sealed = row.ApiKeySealed
	if row.ApiKeyRef != nil {
		provider.APIKey.Ref = *row.ApiKeyRef
	}
	return provider, nil
}

// headersIn returns the column value for the headers: null if there are
// none.
func headersIn(headers []Header) ([]byte, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	return json.Marshal(headers)
}

func headersFrom(column []byte) ([]Header, error) {
	if column == nil {
		return nil, nil
	}
	var headers []Header
	err := json.Unmarshal(column, &headers)
	return headers, err
}

// idOf returns the ID, or a new one if it is uuid.Nil.
func idOf(id uuid.UUID) (uuid.UUID, error) {
	if id != uuid.Nil {
		return id, nil
	}
	return uuid.NewV7()
}

// optional returns the column value for a text that is null when empty.
func optional(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

// optionalTime returns the column value for a time that is null when zero.
func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
