package driver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/objects"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// The files of messages. A client uploads a file before the message that
// names it, by its address, or a message carries a file in a part of its own,
// which is taken out of the message when the message comes. Either way, the
// object storage keeps the file's bytes under the space of its agent, and the
// store keeps its record, which the turn of the first message that names it
// takes. A file that no message names is deleted after UnnamedFile.

var (
	// ErrLengthRequired means that an upload does not give the size of its
	// file, which is streamed to the object storage as it is read.
	ErrLengthRequired = errors.New("the length of the file is required")
	// ErrFileTooLarge means that a file is larger than MaxFileBytes.
	ErrFileTooLarge = errors.New("the file is larger than a file may be")
)

// pruned caps the number of files that one look deletes.
const pruned = 1000

// FilePath is the path below the API's address at which a file is read, and
// at which a message names it.
const FilePath = "/v1/files/"

// fileKey returns the key of the file's bytes in the object storage.
func fileKey(space, file uuid.UUID) string {
	return fmt.Sprintf("spaces/%s/files/%s", space, file)
}

// MaxFileBytes returns the largest size of a file that a client uploads.
func (d *Driver) MaxFileBytes() int64 {
	return d.config.MaxFileBytes
}

// Upload keeps the file, of size bytes, for a message to the agent: one that
// uploader uploads for a message to name, or one that a message carries if
// carried. It returns the file's record, ErrLengthRequired if size is
// negative, and ErrFileTooLarge if it is larger than MaxFileBytes.
func (d *Driver) Upload(ctx context.Context, agent store.Agent, name, mediaType string, size int64, body io.Reader, uploader store.Person, carried bool) (store.File, error) {
	switch {
	case size < 0:
		return store.File{}, ErrLengthRequired
	case size > d.config.MaxFileBytes:
		return store.File{}, ErrFileTooLarge
	}
	id, err := uuid.NewV7()
	if err != nil {
		return store.File{}, err
	}
	file := store.File{
		ID: id, AgentID: agent.ID, SpaceID: agent.Space, Name: name, MediaType: mediaType, Size: size,
		Carried: carried, Uploader: uploader, CreatedAt: time.Now(),
	}
	// The record comes first, so that the bytes of a file that no message
	// names are deleted with it, even if the upload breaks off.
	if err := d.store.CreateFile(ctx, file); err != nil {
		return store.File{}, err
	}
	if err := d.config.Objects.Put(ctx, fileKey(agent.Space, id), body, size); err != nil {
		return store.File{}, fmt.Errorf("keep the file: %w", err)
	}
	return file, nil
}

// ReadFile returns the file's bytes, or the part of them that ranged names
// as an HTTP Range header does, if it is not empty. The caller closes the
// part's body.
func (d *Driver) ReadFile(ctx context.Context, file store.File, ranged string) (objects.Part, error) {
	return d.config.Objects.Read(ctx, fileKey(file.SpaceID, file.ID), ranged)
}

// FileOf returns the ID of the file that a part's URL names, if it names one
// of the API's files: by the address at which it is read, or by that
// address's path alone.
func FileOf(address string) (uuid.UUID, bool) {
	at, err := url.Parse(address)
	if err != nil {
		return uuid.Nil, false
	}
	named, found := strings.CutPrefix(at.Path, FilePath)
	if !found {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(named)
	return id, err == nil
}

// prune deletes the files that no message named for UnnamedFile.
func (d *Driver) prune(ctx context.Context) {
	files, err := d.store.UnnamedFiles(ctx, time.Now().Add(-d.config.UnnamedFile), pruned)
	if err != nil {
		slog.ErrorContext(ctx, "list files that no message names", "error", err)
		return
	}
	for _, file := range files {
		key := fileKey(file.SpaceID, file.ID)
		_, err := d.store.DeleteUnnamedFile(ctx, file.ID, func() error { return d.config.Objects.Delete(ctx, key) })
		if err != nil {
			slog.ErrorContext(ctx, "delete a file that no message names", "file", file.ID, "error", err)
		}
	}
}

// piece is a piece of a turn's prompt: an ACP content block, or a file that
// the runner writes into the sandbox before the turn, which a link then
// names.
type piece struct {
	block json.RawMessage
	file  *store.File
}

// plan returns the pieces of the turn's prompt, from the parts of its
// message: a text is a text block; a file that the message carried is a
// block with its bytes, a picture or a sound as such and another file as an
// embedded resource; a file that the message names is written into the
// sandbox, and a link names it there; an address elsewhere is a link; and
// data is a text block with its JSON. It reports false if the store does not
// have the message, and returns ErrNotFound from package objects if the
// object storage no longer has a file that a part names.
func (d *Driver) plan(ctx context.Context, message json.RawMessage) ([]piece, bool, error) {
	var sent struct {
		Parts []struct {
			Text      *string         `json:"text"`
			Raw       *string         `json:"raw"`
			URL       *string         `json:"url"`
			Data      json.RawMessage `json:"data"`
			Filename  string          `json:"filename"`
			MediaType string          `json:"mediaType"`
		} `json:"parts"`
	}
	if message == nil || json.Unmarshal(message, &sent) != nil {
		return nil, false, nil
	}
	var named []uuid.UUID
	for _, part := range sent.Parts {
		if part.URL != nil {
			if id, ours := FileOf(*part.URL); ours {
				named = append(named, id)
			}
		}
	}
	files, err := d.store.Files(ctx, named)
	if err != nil {
		return nil, false, err
	}
	var pieces []piece
	for i, part := range sent.Parts {
		var block map[string]any
		switch {
		case part.Text != nil && *part.Text != "":
			block = map[string]any{"type": "text", "text": *part.Text}
		case part.URL != nil:
			if id, ours := FileOf(*part.URL); ours {
				file, found := files[id]
				if !found {
					return nil, false, fmt.Errorf("a file that the message names: %w", objects.ErrNotFound)
				}
				if !file.Carried {
					pieces = append(pieces, piece{file: &file})
					continue
				}
				carried, err := d.carried(ctx, file)
				if err != nil {
					return nil, false, err
				}
				block = blockOf(carried, file.Name, file.MediaType)
				break
			}
			name := part.Filename
			if name == "" {
				name = path.Base(*part.URL)
			}
			block = map[string]any{"type": "resource_link", "uri": *part.URL, "name": name}
			if part.MediaType != "" {
				block["mimeType"] = part.MediaType
			}
		case part.Raw != nil:
			name := part.Filename
			if name == "" {
				name = fmt.Sprintf("part-%d", i+1)
			}
			block = blockOf(*part.Raw, name, part.MediaType)
		case part.Data != nil:
			block = map[string]any{"type": "text", "text": string(part.Data)}
		default:
			continue
		}
		// The block is made of plain values.
		encoded, _ := json.Marshal(block)
		pieces = append(pieces, piece{block: encoded})
	}
	return pieces, true, nil
}

// carried returns the bytes of a file that a message carried, in base64.
func (d *Driver) carried(ctx context.Context, file store.File) (string, error) {
	part, err := d.ReadFile(ctx, file, "")
	if err != nil {
		return "", err
	}
	defer part.Body.Close()
	var encoded strings.Builder
	writer := base64.NewEncoder(base64.StdEncoding, &encoded)
	if _, err := io.Copy(writer, part.Body); err != nil {
		return "", fmt.Errorf("read a file that the message carried: %w", err)
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	return encoded.String(), nil
}

// blockOf returns the content block of a file's bytes in base64: a picture
// or a sound as such, and another file as an embedded resource.
func blockOf(raw, name, mediaType string) map[string]any {
	switch {
	case strings.HasPrefix(mediaType, "image/"):
		return map[string]any{"type": "image", "data": raw, "mimeType": mediaType}
	case strings.HasPrefix(mediaType, "audio/"):
		return map[string]any{"type": "audio", "data": raw, "mimeType": mediaType}
	}
	resource := map[string]any{"uri": "file:///" + url.PathEscape(name), "blob": raw}
	if mediaType != "" {
		resource["mimeType"] = mediaType
	}
	return map[string]any{"type": "resource", "resource": resource}
}

// give writes the files that the pieces name into the sandbox through its
// runner, below a directory of the turn's, and returns the turn's prompt: a
// link names each file, without its type, since a harness that is told the
// type may pass the file to its model, and a model that does not take it
// refuses the turn. Files of the same name in a turn are told apart by a
// number. It returns sandbox.ErrNoRoom if the sandbox has no room for a
// file, and ErrNotFound from package objects if the object storage no longer
// has one.
func (d *Driver) give(ctx context.Context, runner *sandbox.Runner, seq int, pieces []piece) ([]json.RawMessage, error) {
	prompt := make([]json.RawMessage, 0, len(pieces))
	taken := map[string]bool{}
	for _, each := range pieces {
		if each.file == nil {
			prompt = append(prompt, each.block)
			continue
		}
		name := unique(each.file.Name, taken)
		uri, err := d.writeFile(ctx, runner, strconv.Itoa(seq)+"/"+name, *each.file)
		if err != nil {
			return nil, err
		}
		link, _ := json.Marshal(map[string]any{"type": "resource_link", "uri": uri, "name": name})
		prompt = append(prompt, link)
	}
	return prompt, nil
}

// writeFile writes the file into the sandbox at the path below the home's
// files, and returns its URI there.
func (d *Driver) writeFile(ctx context.Context, runner *sandbox.Runner, at string, file store.File) (string, error) {
	part, err := d.ReadFile(ctx, file, "")
	if err != nil {
		return "", err
	}
	defer part.Body.Close()
	return runner.PutFile(ctx, at, part.Body, part.Size)
}

// unique returns the name, or the name with a number before its extension
// if taken has it already, and adds what it returns to taken.
func unique(name string, taken map[string]bool) string {
	unique := name
	extension := path.Ext(name)
	for n := 2; taken[unique]; n++ {
		unique = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, extension), n, extension)
	}
	taken[unique] = true
	return unique
}
