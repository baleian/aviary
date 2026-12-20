package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store/internal/db"
)

// ErrFileTaken is returned by CreateSession and CreateTurn for a message that
// names a file that another message named first.
var ErrFileTaken = errors.New("a message of another session names the file")

// FilePath precedes the file ID in a message part's stored URL.
const FilePath = "/v1/files/"

// File is a file that a client uploads for a message to name. The object
// storage keeps its bytes.
type File struct {
	ID      uuid.UUID
	AgentID uuid.UUID
	// SpaceID is the space of the file's agent.
	SpaceID   uuid.UUID
	Name      string
	MediaType string
	Size      int64
	// Uploader uploaded the file, where callers sign in.
	Uploader  Person
	CreatedAt time.Time
	// TurnID is the turn whose message named the file first, and SessionID
	// its session, or nil if no message named the file yet.
	TurnID    *uuid.UUID
	SessionID *uuid.UUID
}

// CreateFile records a file that no message names yet.
func (s *Store) CreateFile(ctx context.Context, file File) error {
	return s.CreateUpload(ctx, file, 0)
}

// CreateUpload protects a pending PUT from the unused-file sweep.
func (s *Store) CreateUpload(ctx context.Context, file File, lease time.Duration) error {
	params := db.CreateFileParams{
		ID: file.ID, AgentID: file.AgentID, SpaceID: file.SpaceID, Name: file.Name, MediaType: file.MediaType, Size: file.Size,
		Metadata: int64(fileOverhead + len(file.Name) + len(file.MediaType)), Seconds: lease.Seconds(),
		MaxRecords: s.storage.RecordBytes, MaxFiles: s.storage.FileBytes,
		ActionRate: s.storage.ActionsPerMinute, ByteRate: s.storage.BytesPerMinute,
	}
	params.UploaderIssuer, params.UploaderSubject = file.Uploader.nullable()
	return storageResult(s.queries.CreateFile(ctx, params))
}

// RenewUpload ends the lease when the transfer finishes (lease zero).
func (s *Store) RenewUpload(ctx context.Context, id uuid.UUID, lease time.Duration) (bool, error) {
	n, err := s.queries.RenewUpload(ctx, db.RenewUploadParams{ID: id, Seconds: lease.Seconds()})
	return n == 1, err
}

// Files returns the files with the IDs, by ID. An ID without a file has
// none.
func (s *Store) Files(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]File, error) {
	rows, err := s.queries.GetFiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	files := make(map[uuid.UUID]File, len(rows))
	for _, row := range rows {
		file := File{
			ID: row.File.ID, AgentID: row.File.AgentID, SpaceID: row.SpaceID, Name: row.File.Name,
			MediaType: row.File.MediaType, Size: row.File.Size, CreatedAt: row.File.CreatedAt,
			TurnID: row.File.TurnID, SessionID: row.SessionID,
		}
		if row.File.UploaderIssuer != nil && row.File.UploaderSubject != nil {
			file.Uploader = Person{Issuer: *row.File.UploaderIssuer, Subject: *row.File.UploaderSubject}
		}
		files[file.ID] = file
	}
	return files, nil
}

// File returns the file with the ID, or ErrNotFound if there is none.
func (s *Store) File(ctx context.Context, id uuid.UUID) (File, error) {
	files, err := s.Files(ctx, []uuid.UUID{id})
	if err != nil {
		return File{}, err
	}
	file, found := files[id]
	if !found {
		return File{}, ErrNotFound
	}
	return file, nil
}

// UnnamedFile is a file that no message named, and the space of its agent.
type UnnamedFile struct {
	ID, SpaceID uuid.UUID
}

// UnnamedFiles returns at most limit of the files that no message named
// before the time, the oldest first.
func (s *Store) UnnamedFiles(ctx context.Context, before time.Time, limit int) ([]UnnamedFile, error) {
	rows, err := s.queries.ListUnnamedFiles(ctx, db.ListUnnamedFilesParams{Before: before, Max: int32(limit)})
	if err != nil {
		return nil, err
	}
	files := make([]UnnamedFile, len(rows))
	for i, row := range rows {
		files[i] = UnnamedFile{ID: row.ID, SpaceID: row.SpaceID}
	}
	return files, nil
}

// DeleteUnnamedFile deletes the record of the file unless a message names
// it, and reports whether it did. deleteBytes deletes the file's bytes
// before the record is gone: the record stays if it fails. Until then, a
// message that names the file waits to learn whether the file is there.
func (s *Store) DeleteUnnamedFile(ctx context.Context, id uuid.UUID, deleteBytes func() error) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	deleted, err := s.queries.WithTx(tx).DeleteUnnamedFile(ctx, id)
	if err != nil || deleted == 0 {
		return false, err
	}
	if err := deleteBytes(); err != nil {
		return false, err
	}
	if err := s.queries.WithTx(tx).ReleaseFile(ctx, id); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
