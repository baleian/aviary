package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// A sandbox's runner serves the files of its workspace, the directory in
// which the agent works. A path is relative to the workspace, with slashes
// between its elements; the empty path is the workspace itself.

var (
	// ErrInvalidPath means that a path is not inside the workspace.
	ErrInvalidPath = errors.New("the path is not one below the workspace")
	// ErrIsADirectory means that a path names a directory, not a file.
	ErrIsADirectory = errors.New("the path names a directory")
	// ErrNotADirectory means that a path, or a part of it, names something
	// that is not a directory.
	ErrNotADirectory = errors.New("the path does not name a directory")
	// ErrNotPermitted means that the runner may not read or write what a path
	// names.
	ErrNotPermitted = errors.New("the runner may not access the file")
	// ErrExists means that something is at a path already.
	ErrExists = errors.New("something is at the path already")
	// ErrChanged means that a file is not at the version that a write
	// requires of it.
	ErrChanged = errors.New("the file has changed")
)

// reasons maps the codes of a runner's workspace refusals to their errors.
var reasons = map[string]error{
	"invalid_path":    ErrInvalidPath,
	"not_found":       ErrNotFound,
	"is_a_directory":  ErrIsADirectory,
	"not_a_directory": ErrNotADirectory,
	"not_permitted":   ErrNotPermitted,
	"exists":          ErrExists,
	"changed":         ErrChanged,
	"no_room":         ErrNoRoom,
}

// listingLimit caps, in bytes, a JSON answer about the workspace, such as a
// listing.
const listingLimit = 16 << 20

// Entry is an entry of a workspace directory.
type Entry struct {
	Name string
	// Type is "file", "directory" or "other". A link has the type of what it
	// names, or "symlink" if that is missing or outside the workspace.
	Type string
	// Size is the size of a file, in bytes.
	Size *int64
	// Modified is when the entry was last changed.
	Modified time.Time
	// Version is set for a file, and changes when the file does.
	Version string
	// Target is the path that a link names.
	Target string
	// Path is the entry's path in the workspace, set in search results.
	Path string
}

// reported is an entry as a runner reports it.
type reported struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size *int64 `json:"size"`
	// Modified is in milliseconds since the epoch.
	Modified int64  `json:"modified"`
	Version  string `json:"version"`
	Target   string `json:"target"`
	Path     string `json:"path"`
}

// entry returns the reported entry, or an error if it is invalid, since the
// runner is not trusted.
func (t reported) entry() (Entry, error) {
	switch t.Type {
	case "file", "directory", "symlink", "other":
	default:
		return Entry{}, fmt.Errorf("runner reported an entry of type %q", t.Type)
	}
	if t.Name == "" || strings.ContainsAny(t.Name, "/\x00") || (t.Size != nil && *t.Size < 0) {
		return Entry{}, fmt.Errorf("runner reported an invalid entry %q", t.Name)
	}
	return Entry{
		Name: t.Name, Type: t.Type, Size: t.Size, Modified: time.UnixMilli(t.Modified).UTC(),
		Version: t.Version, Target: t.Target, Path: t.Path,
	}, nil
}

func entries(all []reported) ([]Entry, error) {
	listed := make([]Entry, len(all))
	for i, each := range all {
		var err error
		if listed[i], err = each.entry(); err != nil {
			return nil, err
		}
	}
	return listed, nil
}

// List returns up to limit entries of the directory at the path, directories
// first and each group by name. after is a next returned by an earlier
// listing of the directory, or empty. next is empty unless the directory has
// more.
func (r *Runner) List(ctx context.Context, path, after string, limit int) (listed []Entry, next string, err error) {
	query := url.Values{"path": {path}, "limit": {strconv.Itoa(limit)}}
	if after != "" {
		query.Set("after", after)
	}
	var answer struct {
		Entries []reported `json:"entries"`
		Next    string     `json:"next"`
	}
	if err := r.ask(ctx, "/workspace?"+query.Encode(), &answer); err != nil {
		return nil, "", err
	}
	listed, err = entries(answer.Entries)
	return listed, answer.Next, err
}

// Search returns up to limit entries of the workspace whose names contain the
// query, ignoring case, each with its path, and whether the workspace has, or
// may have, more of them.
func (r *Runner) Search(ctx context.Context, query string, limit int) (found []Entry, truncated bool, err error) {
	asked := url.Values{"query": {query}, "limit": {strconv.Itoa(limit)}}
	var answer struct {
		Entries   []reported `json:"entries"`
		Truncated bool       `json:"truncated"`
	}
	if err := r.ask(ctx, "/workspace/search?"+asked.Encode(), &answer); err != nil {
		return nil, false, err
	}
	found, err = entries(answer.Entries)
	return found, answer.Truncated, err
}

// ask asks the runner about its workspace, and reads its answer into answer.
func (r *Runner) ask(ctx context.Context, asked string, answer any) error {
	ctx, cancel := context.WithTimeout(ctx, told)
	defer cancel()
	response, err := r.workspace(ctx, http.MethodGet, asked, nil, -1, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if err := json.NewDecoder(io.LimitReader(response.Body, listingLimit)).Decode(answer); err != nil {
		return fmt.Errorf("runner: read the answer to GET %s: %w", asked, err)
	}
	return nil
}

// Content is a workspace file, or a range of it, as the runner sends it.
type Content struct {
	// Body is to be closed.
	Body io.ReadCloser
	// Size is the length of the body in bytes, or -1 if unknown.
	Size int64
	// Range is the Content-Range of the answer to a request for a range.
	// Unsatisfiable is set if the file does not have the range: the body is
	// then empty.
	Range         string
	Unsatisfiable bool
	// Version is the file's version, if the runner tells it.
	Version string
}

// Read opens the file at the path. ranged is the Range header of a request
// for a part of the file, or empty.
func (r *Runner) Read(ctx context.Context, path, ranged string) (*Content, error) {
	header := http.Header{}
	if ranged != "" {
		header.Set("Range", ranged)
	}
	asked := "/workspace/content?" + url.Values{"path": {path}}.Encode()
	response, err := r.workspace(ctx, http.MethodGet, asked, nil, -1, header)
	if err != nil {
		return nil, err
	}
	content := &Content{
		Body: response.Body, Size: response.ContentLength,
		Version: strings.Trim(response.Header.Get("ETag"), `"`),
	}
	if response.StatusCode != http.StatusOK {
		content.Range = response.Header.Get("Content-Range")
		content.Unsatisfiable = response.StatusCode == http.StatusRequestedRangeNotSatisfiable
	}
	return content, nil
}

// Unless is what a write requires of the file that is at its path.
type Unless struct {
	// Version, if not empty, is the version that the file must have.
	Version string
	// Absent requires that no file is there.
	Absent bool
}

// Write writes file, of size bytes, at the path, replacing any file there and
// creating the missing directories above it. It returns the file's entry and
// whether the file is new. It returns ErrNoRoom if the home has no room for
// the file, ErrChanged if the file is not at the version that unless names,
// and ErrExists if a file is there that unless requires to be absent.
func (r *Runner) Write(ctx context.Context, path string, file io.Reader, size int64, unless Unless) (written Entry, created bool, err error) {
	header := http.Header{}
	if unless.Absent {
		header.Set("If-None-Match", "*")
	} else if unless.Version != "" {
		header.Set("If-Match", `"`+unless.Version+`"`)
	}
	asked := "/workspace/content?" + url.Values{"path": {path}}.Encode()
	return r.made(ctx, http.MethodPut, asked, file, size, header)
}

// MakeDirectory makes the directory at the path, and the missing directories
// above it. It returns the directory's entry, and whether it made it.
func (r *Runner) MakeDirectory(ctx context.Context, path string) (made Entry, created bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, told)
	defer cancel()
	return r.made(ctx, http.MethodPut, "/workspace/directory?"+url.Values{"path": {path}}.Encode(), nil, 0, nil)
}

// Move moves the file or the directory at from to the path to, and returns
// its entry there. It returns ErrExists if something is at to already.
func (r *Runner) Move(ctx context.Context, from, to string) (Entry, error) {
	ctx, cancel := context.WithTimeout(ctx, told)
	defer cancel()
	moved, _, err := r.made(ctx, http.MethodPost, "/workspace/move?"+url.Values{"from": {from}, "to": {to}}.Encode(), nil, 0, nil)
	return moved, err
}

// made sends a request that the runner answers with an entry, and returns
// the entry and whether the runner made it.
func (r *Runner) made(ctx context.Context, method, asked string, body io.Reader, size int64, header http.Header) (Entry, bool, error) {
	response, err := r.workspace(ctx, method, asked, body, size, header)
	if err != nil {
		return Entry{}, false, err
	}
	defer response.Body.Close()
	var answer reported
	if err := json.NewDecoder(io.LimitReader(response.Body, listingLimit)).Decode(&answer); err != nil {
		return Entry{}, false, fmt.Errorf("runner: read the answer to %s %s: %w", method, asked, err)
	}
	entry, err := answer.entry()
	return entry, response.StatusCode == http.StatusCreated, err
}

// Delete deletes the file at the path, or the directory with all that it
// holds.
func (r *Runner) Delete(ctx context.Context, path string) error {
	response, err := r.workspace(ctx, http.MethodDelete, "/workspace?"+url.Values{"path": {path}}.Encode(), nil, 0, nil)
	if err != nil {
		return err
	}
	return response.Body.Close()
}

// Archive opens the directory at the path as a ZIP file, which the runner
// writes as it is read. The caller closes it. Reading fails if the runner
// does not send all of it.
func (r *Runner) Archive(ctx context.Context, path string) (io.ReadCloser, error) {
	asked := "/workspace/archive?" + url.Values{"path": {path}}.Encode()
	response, err := r.workspace(ctx, http.MethodGet, asked, nil, -1, nil)
	if err != nil {
		return nil, err
	}
	return response.Body, nil
}

// workspace sends a request about the workspace, and returns the response
// unless the runner refuses it. A refusal with a known code returns that
// code's error.
func (r *Runner) workspace(ctx context.Context, method, asked string, body io.Reader, size int64, header http.Header) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, r.address+asked, body)
	if err != nil {
		return nil, err
	}
	r.name(request)
	for name, values := range header {
		request.Header[name] = values
	}
	if body != nil {
		request.ContentLength = size
	}
	response, err := r.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("runner: %w", err)
	}
	switch response.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent, http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable:
		return response, nil
	}
	defer response.Body.Close()
	said, _ := io.ReadAll(io.LimitReader(response.Body, 4<<10))
	var refusal struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(said, &refusal) == nil {
		if reason, known := reasons[refusal.Code]; known {
			return nil, fmt.Errorf("runner: %s %s: %w", method, asked, reason)
		}
	}
	return nil, &Refusal{Who: "runner", Asked: method + " " + asked, Status: response.StatusCode, Said: strings.TrimSpace(string(said))}
}
