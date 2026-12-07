package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/objects"
	"aviary/supervisor/internal/store"
)

var (
	errLengthRequired = refusal(http.StatusLengthRequired, "length_required", "the request must give the length of the file")
	errFileTooLarge   = refusal(http.StatusRequestEntityTooLarge, "file_too_large", "the file is larger than a file may be")
	errFileGone       = refusal(http.StatusNotFound, "not_found", "the file is gone")
)

// maxFileName is the longest name of a file, in bytes, which leaves room
// within a file system's limit for the number that tells files of the same
// name apart.
const maxFileName = 200

// addressKey is the context key of the address at which the caller reaches
// the API.
type addressKey struct{}

// addressed passes on the request with the address at which the caller
// reaches the API in its context.
func (a *api) addressed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), addressKey{}, a.addressFor(r))))
	})
}

// addressIn returns the address at which the caller reaches the API.
func addressIn(ctx context.Context) string {
	address, _ := ctx.Value(addressKey{}).(string)
	return address
}

// fileShown returns the file as a response shows it.
func fileShown(ctx context.Context, file store.File) v1.File {
	return v1.File{
		ID: file.ID.String(), URL: addressIn(ctx) + driver.FilePath + file.ID.String(), Name: file.Name,
		MediaType: file.MediaType, Size: file.Size, CreatedAt: file.CreatedAt,
	}
}

// uploadFile keeps the request body as a file for a message to the agent to
// name. The query parameter name is the file's name, and the Content-Type
// header its media type.
func (a *api) uploadFile(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "agent")
	if err != nil {
		return err
	}
	ctx := r.Context()
	agent, err := a.store.Agent(ctx, id)
	if err != nil {
		return err
	}
	if err := a.mayIn(ctx, agent.Space, memberRole); err != nil {
		return err
	}
	if agent.DeletedAt != nil {
		return errAgentGone
	}
	name := fileName(r.URL.Query().Get("name"))
	if name == "" {
		return invalid("name must be the name of the file")
	}
	file, err := a.driver.Upload(ctx, agent, name, mediaType(r.Header.Get("Content-Type")), r.ContentLength, r.Body, personOf(ctx), false)
	switch {
	case errors.Is(err, driver.ErrLengthRequired):
		return errLengthRequired
	case errors.Is(err, driver.ErrFileTooLarge):
		return errFileTooLarge
	case err != nil:
		return err
	}
	respond(w, http.StatusCreated, fileShown(ctx, file))
	return nil
}

// downloadFile sends the file, or the part that a Range header names, always
// as a download, so that a browser never shows what a user sent at the API's
// address. Who may read a session reads the files that its messages name,
// and the uploader reads a file that no message names yet.
func (a *api) downloadFile(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "file")
	if err != nil {
		return err
	}
	ctx := r.Context()
	file, err := a.store.File(ctx, id)
	if err != nil {
		return err
	}
	if err := a.mayIn(ctx, file.SpaceID, memberRole); err != nil {
		return err
	}
	if who := personOf(ctx); file.SessionID == nil && !who.IsZero() && who != file.Uploader {
		return errNotFound
	}
	part, err := a.driver.ReadFile(ctx, file, r.Header.Get("Range"))
	switch {
	case errors.Is(err, objects.ErrRange):
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(file.Size, 10))
		return refusal(http.StatusRequestedRangeNotSatisfiable, "invalid_range", "the file has nothing in the range")
	case errors.Is(err, objects.ErrNotFound):
		return errFileGone
	case err != nil:
		return err
	}
	defer part.Body.Close()
	header := w.Header()
	header.Set("Content-Type", file.MediaType)
	header.Set("Content-Length", strconv.FormatInt(part.Size, 10))
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Name}))
	header.Set("Accept-Ranges", "bytes")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "sandbox")
	status := http.StatusOK
	if part.Range != "" {
		header.Set("Content-Range", part.Range)
		status = http.StatusPartialContent
	}
	w.WriteHeader(status)
	// The status is sent, so a failed write can only be logged.
	if _, err := io.Copy(w, part.Body); err != nil {
		slog.ErrorContext(ctx, "send a file", "file", id, "error", err)
	}
	return nil
}

// filesOf takes the files out of a message to the agent before the message
// is kept, and returns the files that it is the first to name. A file that
// the message carries in a part of its own is kept as a file, which the
// part then names by its path. A part may name a file that the sender
// uploaded for a message to the agent, or one that a message of the same
// session named, in session.
func (h a2aHandler) filesOf(ctx context.Context, message *a2a.Message, session uuid.UUID) ([]uuid.UUID, error) {
	agent := agentOf(ctx)
	sender := personOf(ctx)
	var named []uuid.UUID
	for i, part := range message.Parts {
		switch content := part.Content.(type) {
		case a2a.Raw:
			name := fileName(part.Filename)
			if name == "" {
				name = "part-" + strconv.Itoa(i+1)
			}
			kind := part.MediaType
			if kind == "" {
				kind = "application/octet-stream"
			}
			file, err := h.driver.Upload(ctx, agent, name, kind, int64(len(content)), bytes.NewReader(content), sender, true)
			if err != nil {
				return nil, err
			}
			part.Content = a2a.URL(driver.FilePath + file.ID.String())
			part.Filename, part.MediaType = name, kind
			named = append(named, file.ID)
		case a2a.URL:
			id, ours := driver.FileOf(string(content))
			if !ours {
				continue
			}
			file, err := h.store.File(ctx, id)
			switch {
			case errors.Is(err, store.ErrNotFound):
				return nil, errNoFile
			case err != nil:
				return nil, err
			case file.AgentID != agent.ID:
				return nil, errNoFile
			case file.SessionID != nil:
				if *file.SessionID != session {
					return nil, errNoFile
				}
			case !sender.IsZero() && file.Uploader != sender:
				return nil, errNoFile
			default:
				named = append(named, id)
			}
			// The part names the file by its path, at whatever address the
			// sender reached it.
			part.Content = a2a.URL(driver.FilePath + id.String())
			if part.Filename == "" {
				part.Filename = file.Name
			}
			if part.MediaType == "" {
				part.MediaType = file.MediaType
			}
		}
	}
	return unique(named), nil
}

// errNoFile refuses a message that names a file that is not one of the
// files that it may name.
var errNoFile = coded(a2a.ErrInvalidParams, "a part names a file that the message may not name", "file_not_found")

// unique returns the IDs without repeats, in order.
func unique(ids []uuid.UUID) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	var once []uuid.UUID
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			once = append(once, id)
		}
	}
	return once
}

// addressedFiles returns the message with the address of the API before the
// path of each part that names one of its files.
func addressedFiles(ctx context.Context, message json.RawMessage) (json.RawMessage, error) {
	if message == nil || !strings.Contains(string(message), driver.FilePath) {
		return message, nil
	}
	var sent a2a.Message
	if err := json.Unmarshal(message, &sent); err != nil {
		return nil, err
	}
	for _, part := range sent.Parts {
		if address, isURL := part.Content.(a2a.URL); isURL && strings.HasPrefix(string(address), driver.FilePath) {
			part.Content = a2a.URL(addressIn(ctx) + string(address))
		}
	}
	return json.Marshal(&sent)
}

// fileName returns the name that a file is kept under: the last element of
// the given path, without control characters or leading dots, and cut before
// its extension if it is too long. It is empty if nothing of the given name
// is left.
func fileName(given string) string {
	if at := strings.LastIndexAny(given, `/\`); at >= 0 {
		given = given[at+1:]
	}
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, given)
	name = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(name), "."))
	if len(name) <= maxFileName {
		return name
	}
	extension := path.Ext(name)
	if len(extension) > 16 {
		extension = ""
	}
	stem := name[:maxFileName-len(extension)]
	// A character is not cut in two.
	for !utf8.ValidString(stem) {
		stem = stem[:len(stem)-1]
	}
	return strings.TrimSpace(stem) + extension
}

// mediaType returns the media type in an upload's Content-Type header,
// without its parameters, or application/octet-stream if it has none usable.
func mediaType(header string) string {
	said, _, err := mime.ParseMediaType(header)
	if err != nil || said == "" || len(said) > 127 || !strings.Contains(said, "/") {
		return "application/octet-stream"
	}
	return said
}
