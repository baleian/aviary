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

// CreateSpace creates a space with the name and the atespace. It returns
// ErrSpaceExists if a space that is not deleted has the name, or if any
// space has had the atespace.
func (s *Store) CreateSpace(ctx context.Context, name, atespace string) (Space, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Space{}, err
	}
	row, err := s.queries.CreateSpace(ctx, db.CreateSpaceParams{ID: id, Name: name, Atespace: &atespace})
	if violates(err, "spaces_name") || violates(err, "spaces_atespace_key") {
		return Space{}, ErrSpaceExists
	}
	return spaceFrom(row), err
}

// DeleteSpace marks the space deleted. What is in it is deleted next, until
// EmptySpace records that nothing is left.
func (s *Store) DeleteSpace(ctx context.Context, id uuid.UUID) error {
	return s.queries.DeleteSpace(ctx, id)
}

// DeletedSpaces returns the deleted spaces in which something may be left.
func (s *Store) DeletedSpaces(ctx context.Context) ([]Space, error) {
	rows, err := s.queries.DeletedSpaces(ctx)
	if err != nil {
		return nil, err
	}
	spaces := make([]Space, len(rows))
	for i, row := range rows {
		spaces[i] = spaceFrom(row)
	}
	return spaces, nil
}

// EmptySpace records that nothing is left of the deleted space, not even
// its atespace.
func (s *Store) EmptySpace(ctx context.Context, id uuid.UUID) error {
	return s.queries.EmptySpace(ctx, id)
}

// SpaceAtespaces returns the atespaces in which spaces may have sandboxes,
// besides the installation's.
func (s *Store) SpaceAtespaces(ctx context.Context) ([]string, error) {
	return s.queries.SpaceAtespaces(ctx)
}

// UnfinishedTurnsOfSpace returns the turns that have not ended in the
// sessions of the space's agents.
func (s *Store) UnfinishedTurnsOfSpace(ctx context.Context, id uuid.UUID) ([]uuid.UUID, error) {
	return s.queries.UnfinishedTurnsOfSpace(ctx, id)
}

// SandboxesOfSpace counts sessions with a sandbox or snapshot, including
// those still being cleaned up after their records were deleted.
func (s *Store) SandboxesOfSpace(ctx context.Context, id uuid.UUID) (int, error) {
	count, err := s.queries.CountSandboxesOfSpace(ctx, id)
	return int(count), err
}

func spaceFrom(row db.Space) Space {
	space := Space{ID: row.ID, Name: row.Name, CreatedAt: row.CreatedAt, DeletedAt: row.DeletedAt}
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
