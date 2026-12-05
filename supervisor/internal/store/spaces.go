package store

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store/internal/db"
)

// Spaces returns the spaces that are not deleted, in the order of their
// names.
func (s *Store) Spaces(ctx context.Context) ([]Space, error) {
	rows, err := s.queries.ListSpaces(ctx)
	if err != nil {
		return nil, err
	}
	spaces := make([]Space, len(rows))
	for i, row := range rows {
		spaces[i] = spaceFrom(row)
	}
	return spaces, nil
}

// Space returns the space, also if it is deleted.
func (s *Store) Space(ctx context.Context, id uuid.UUID) (Space, error) {
	row, err := s.queries.GetSpace(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Space{}, ErrNotFound
	}
	return spaceFrom(row), err
}

// SpaceNamed returns the space with the name that is not deleted. It returns
// ErrNotFound if there is none.
func (s *Store) SpaceNamed(ctx context.Context, name string) (Space, error) {
	row, err := s.queries.GetSpaceNamed(ctx, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return Space{}, ErrNotFound
	}
	return spaceFrom(row), err
}

func spaceFrom(row db.Space) Space {
	space := Space{ID: row.ID, Name: row.Name, CreatedAt: row.CreatedAt}
	if row.Atespace != nil {
		space.Atespace = *row.Atespace
	}
	return space
}

// spaceOr returns the space, or the default space if it is uuid.Nil, as the
// columns default to.
func spaceOr(space uuid.UUID) uuid.UUID {
	if space == uuid.Nil {
		return DefaultSpace
	}
	return space
}

// optionalID returns the column value for an ID that may be uuid.Nil: null
// if it is.
func optionalID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}
