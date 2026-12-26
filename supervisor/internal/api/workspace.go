package api

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// A session's workspace is the directory in its sandbox where its agent
// works. The sandbox's runner, which these requests wake, reads and writes
// its files. A path is relative to the workspace, uses slashes, and is empty
// for the workspace itself. Who may read a session reads its workspace, and
// who may act in it changes it. A session that has ended, or that has no
// sandbox, has no workspace.

var (
	errInvalidPath      = invalid("path must be a relative path below the workspace, such as src/main.go")
	errIsADirectory     = refusal(http.StatusBadRequest, "is_a_directory", "the path names a directory")
	errNotADirectory    = refusal(http.StatusBadRequest, "not_a_directory", "the path does not name a directory")
	errNoSuchRange      = refusal(http.StatusRequestedRangeNotSatisfiable, "invalid_range", "there is nothing in the range")
	errFileNotPermitted = refusal(http.StatusForbidden, "not_permitted", "the sandbox may not read or write the file")
	errWorkspaceFull    = refusal(http.StatusInsufficientStorage, "storage_full", "the sandbox has no room for the file")
	errPathTaken        = refusal(http.StatusConflict, "exists", "something is at the path already")
	errFileChanged      = refusal(http.StatusPreconditionFailed, "file_changed", "the file is not at the version that the request names")
)

const (
	// The numbers of entries in a directory listing and in a search if the
	// request does not say, and the most that either has.
	defaultListedEntries = 200
	defaultFoundEntries  = 100
	maxListedEntries     = 1000
	// maxWorkspacePath is the longest path below a workspace, and
	// maxEntryName the longest name of an entry, in bytes.
	maxWorkspacePath = 4096
	maxEntryName     = 255
)

// The Content-Range header of a part of a file, and of a range that the file
// does not have.
var (
	partOfFile   = regexp.MustCompile(`^bytes \d+-\d+/\d+$`)
	noPartOfFile = regexp.MustCompile(`^bytes \*/\d+$`)
)

func workspaceEntry(entry sandbox.Entry) v1.WorkspaceEntry {
	return v1.WorkspaceEntry{
		Name: entry.Name, Type: entry.Type, Size: entry.Size, ModifiedAt: entry.Modified,
		Version: entry.Version, Target: entry.Target, Path: entry.Path,
	}
}

func workspaceEntries(listed []sandbox.Entry) []v1.WorkspaceEntry {
	entries := make([]v1.WorkspaceEntry, len(listed))
	for i, entry := range listed {
		entries[i] = workspaceEntry(entry)
	}
	return entries
}

// below returns the path if it is one below a workspace, or empty, which is
// the workspace itself.
func below(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if len(path) > maxWorkspacePath || !utf8.ValidString(path) || strings.ContainsRune(path, 0) {
		return "", errInvalidPath
	}
	for name := range strings.SplitSeq(path, "/") {
		if name == "" || name == "." || name == ".." {
			return "", errInvalidPath
		}
	}
	return path, nil
}

// workspacePath returns the query parameter path: a path below the
// workspace, or empty for the workspace itself.
func workspacePath(r *http.Request) (string, error) {
	return below(r.URL.Query().Get("path"))
}

// entryPath is like workspacePath, for a request about an entry of the
// workspace, whose path is not empty.
func entryPath(r *http.Request) (string, error) {
	path, err := workspacePath(r)
	if err == nil && path == "" {
		err = invalid("path must name an entry of the workspace")
	}
	return path, err
}

// workspaceRefusal returns the refusal for an error of a workspace, or the
// error as it is.
func workspaceRefusal(err error) error {
	switch {
	case errors.Is(err, driver.ErrNoSandbox):
		return errNoSandbox
	case errors.Is(err, store.ErrWorkerLimit):
		return errSenderFull
	case errors.Is(err, sandbox.ErrNoWorker):
		return errNoRoom
	case errors.Is(err, sandbox.ErrCrashed), errors.Is(err, sandbox.ErrOperating):
		return errSandboxBusy
	case errors.Is(err, sandbox.ErrNotFound):
		return errNotFound
	case errors.Is(err, sandbox.ErrInvalidPath):
		return errInvalidPath
	case errors.Is(err, sandbox.ErrIsADirectory):
		return errIsADirectory
	case errors.Is(err, sandbox.ErrNotADirectory):
		return errNotADirectory
	case errors.Is(err, sandbox.ErrNotPermitted):
		return errFileNotPermitted
	case errors.Is(err, sandbox.ErrExists):
		return errPathTaken
	case errors.Is(err, sandbox.ErrChanged):
		return errFileChanged
	case errors.Is(err, sandbox.ErrNoRoom):
		return errWorkspaceFull
	}
	return err
}

// workspaceOf returns the runner of the session's sandbox for a request about
// its workspace, which the caller closes. The sandbox may have to wake up
// first, and wait for a worker with room.
func (a *api) workspaceOf(r *http.Request, session store.Session) (*driver.Workspace, error) {
	ctx := r.Context()
	var workspace *driver.Workspace
	err := a.aside(ctx, func() (err error) {
		workspace, err = a.driver.Workspace(ctx, session.ID, personOf(ctx))
		return err
	})
	if err != nil && workspace != nil {
		workspace.Close()
	}
	return workspace, workspaceRefusal(err)
}

// changed logs a change that a person made to the workspace of a session.
func changed(r *http.Request, session store.Session, what string, attributes ...any) {
	ctx := r.Context()
	attributes = append([]any{"session", session.ID}, attributes...)
	if person := callerOf(ctx).person; person != nil {
		attributes = append(attributes, "user", person.Subject, "issuer", person.Issuer)
	}
	slog.InfoContext(ctx, what, attributes...)
}

// asDownload makes the response a download of a file with the name, so that
// a browser never shows what an agent wrote at the API's address.
func asDownload(w http.ResponseWriter, name, mediaType string) {
	header := w.Header()
	header.Set("Content-Type", mediaType)
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "sandbox")
}

// pass copies what the runner sends to the client. The status is sent
// already, so a copy that fails cuts the response off, and the client knows
// that it is not whole.
func pass(w http.ResponseWriter, r *http.Request, from io.Reader) {
	if _, err := io.Copy(transfer{w}, from); err != nil {
		// A client that went away is not an error.
		if r.Context().Err() == nil {
			slog.ErrorContext(r.Context(), "send a file of a workspace", "path", r.URL.Path, "error", err)
		}
		panic(http.ErrAbortHandler)
	}
}

// listWorkspace lists a directory of a session's workspace: its directories
// first, and each kind by name. The query parameter after is the next of an
// earlier listing of the directory, which this one goes on from.
func (a *api) listWorkspace(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	path, err := workspacePath(r)
	if err != nil {
		return err
	}
	limit, err := queryNumber(r, "limit", defaultListedEntries, maxListedEntries)
	if err != nil {
		return err
	}
	after := r.URL.Query().Get("after")
	if len(after) > maxWorkspacePath || !utf8.ValidString(after) {
		return invalid("after must be the next of a listing of the directory")
	}
	workspace, err := a.workspaceOf(r, session)
	if err != nil {
		return err
	}
	defer workspace.Close()
	listed, next, err := workspace.List(workspace.Context, path, after, limit)
	switch {
	case errors.Is(err, sandbox.ErrInvalidPath):
		// The path is checked already, so the runner refused after.
		return invalid("after must be the next of a listing of the directory")
	case err != nil:
		return workspaceRefusal(err)
	}
	respond(w, http.StatusOK, v1.WorkspaceListing{Entries: workspaceEntries(listed), Next: next})
	return nil
}

// searchWorkspace finds the entries of a session's workspace whose names
// contain the query, ignoring case.
func (a *api) searchWorkspace(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	query := r.URL.Query().Get("query")
	if query == "" || len(query) > maxEntryName || !utf8.ValidString(query) {
		return invalid("query must be 1 to " + strconv.Itoa(maxEntryName) + " bytes of a name")
	}
	limit, err := queryNumber(r, "limit", defaultFoundEntries, maxListedEntries)
	if err != nil {
		return err
	}
	workspace, err := a.workspaceOf(r, session)
	if err != nil {
		return err
	}
	defer workspace.Close()
	found, truncated, err := workspace.Search(workspace.Context, query, limit)
	if err != nil {
		return workspaceRefusal(err)
	}
	respond(w, http.StatusOK, v1.WorkspaceFound{Entries: workspaceEntries(found), Truncated: truncated})
	return nil
}

// readWorkspaceFile sends a file of a session's workspace, or the range of
// it that the request asks for, as a download.
func (a *api) readWorkspaceFile(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	path, err := entryPath(r)
	if err != nil {
		return err
	}
	workspace, err := a.workspaceOf(r, session)
	if err != nil {
		return err
	}
	defer workspace.Close()
	done, err := a.download(r.Context(), -1)
	if err != nil {
		return err
	}
	defer done()
	content, err := workspace.Read(workspace.Context, path, r.Header.Get("Range"))
	if err != nil {
		return workspaceRefusal(err)
	}
	defer content.Body.Close()
	// The runner's Content-Range is passed on only if it has the header's
	// form.
	header := w.Header()
	status := http.StatusOK
	switch {
	case content.Unsatisfiable:
		if noPartOfFile.MatchString(content.Range) {
			header.Set("Content-Range", content.Range)
		}
		return errNoSuchRange
	case content.Range != "":
		if !partOfFile.MatchString(content.Range) {
			return fmt.Errorf("runner sent a part of a file as %q", content.Range)
		}
		header.Set("Content-Range", content.Range)
		status = http.StatusPartialContent
	}
	asDownload(w, path[strings.LastIndex(path, "/")+1:], "application/octet-stream")
	header.Set("Accept-Ranges", "bytes")
	if content.Size >= 0 {
		header.Set("Content-Length", strconv.FormatInt(content.Size, 10))
	}
	if version.MatchString(content.Version) {
		header.Set("ETag", `"`+content.Version+`"`)
	}
	w.WriteHeader(status)
	pass(w, r, content.Body)
	return nil
}

// version is the form of a file's version.
var version = regexp.MustCompile(`^[0-9a-zA-Z._-]{1,64}$`)

// unless returns what a request that writes a file requires of the file
// that is there: the version in If-Match, or with If-None-Match: * that
// there is none.
func unless(r *http.Request) (sandbox.Unless, error) {
	if r.Header.Get("If-None-Match") == "*" {
		return sandbox.Unless{Absent: true}, nil
	}
	tag := r.Header.Get("If-Match")
	if tag == "" {
		return sandbox.Unless{}, nil
	}
	named := strings.Trim(strings.TrimSpace(tag), `"`)
	if !version.MatchString(named) {
		return sandbox.Unless{}, invalid("If-Match must be the version of the file")
	}
	return sandbox.Unless{Version: named}, nil
}

// writeWorkspaceFile writes the request body to a file of a session's
// workspace. It replaces a file at the path and makes the directories above
// it that are missing.
func (a *api) writeWorkspaceFile(w http.ResponseWriter, r *http.Request) error {
	session, err := a.ownedSession(r, memberRole)
	if err != nil {
		return err
	}
	path, err := entryPath(r)
	if err != nil {
		return err
	}
	required, err := unless(r)
	if err != nil {
		return err
	}
	// A file that is refused wakes no sandbox.
	switch size := r.ContentLength; {
	case size < 0:
		return errLengthRequired
	case size > a.driver.MaxFileBytes():
		return errFileTooLarge
	}
	// The body passes through.
	if err := a.stayOpen(r.Context()); err != nil {
		return err
	}
	workspace, err := a.workspaceOf(r, session)
	if err != nil {
		return err
	}
	defer workspace.Close()
	written, created, err := workspace.Write(workspace.Context, path, r.Body, r.ContentLength, required)
	if err != nil {
		return workspaceRefusal(err)
	}
	changed(r, session, "file written in a workspace", "path", path, "size", r.ContentLength)
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	respond(w, status, workspaceEntry(written))
	return nil
}

// makeWorkspaceDirectory makes a directory of a session's workspace, with
// the directories above it that are missing.
func (a *api) makeWorkspaceDirectory(w http.ResponseWriter, r *http.Request) error {
	session, err := a.ownedSession(r, memberRole)
	if err != nil {
		return err
	}
	path, err := entryPath(r)
	if err != nil {
		return err
	}
	workspace, err := a.workspaceOf(r, session)
	if err != nil {
		return err
	}
	defer workspace.Close()
	made, created, err := workspace.MakeDirectory(workspace.Context, path)
	if err != nil {
		return workspaceRefusal(err)
	}
	status := http.StatusOK
	if created {
		changed(r, session, "directory made in a workspace", "path", path)
		status = http.StatusCreated
	}
	respond(w, status, workspaceEntry(made))
	return nil
}

// moveInWorkspace moves a file or a directory of a session's workspace to
// another path of it, where nothing is.
func (a *api) moveInWorkspace(w http.ResponseWriter, r *http.Request) error {
	session, err := a.ownedSession(r, memberRole)
	if err != nil {
		return err
	}
	var move v1.WorkspaceMove
	if err := decode(w, r, &move); err != nil {
		return err
	}
	from, err := below(move.From)
	if err == nil && from == "" {
		err = invalid("from must name an entry of the workspace")
	}
	if err != nil {
		return err
	}
	to, err := below(move.To)
	if err == nil && to == "" {
		err = invalid("to must name an entry of the workspace")
	}
	if err != nil {
		return err
	}
	workspace, err := a.workspaceOf(r, session)
	if err != nil {
		return err
	}
	defer workspace.Close()
	moved, err := workspace.Move(workspace.Context, from, to)
	if err != nil {
		return workspaceRefusal(err)
	}
	changed(r, session, "entry moved in a workspace", "from", from, "to", to)
	respond(w, http.StatusOK, workspaceEntry(moved))
	return nil
}

// deleteFromWorkspace deletes a file of a session's workspace, or a
// directory with all that it holds.
func (a *api) deleteFromWorkspace(w http.ResponseWriter, r *http.Request) error {
	session, err := a.ownedSession(r, memberRole)
	if err != nil {
		return err
	}
	path, err := entryPath(r)
	if err != nil {
		return err
	}
	workspace, err := a.workspaceOf(r, session)
	if err != nil {
		return err
	}
	defer workspace.Close()
	if err := workspace.Delete(workspace.Context, path); err != nil {
		return workspaceRefusal(err)
	}
	changed(r, session, "entry deleted in a workspace", "path", path)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// archiveWorkspace sends a directory of a session's workspace as a ZIP
// file, which the runner writes while it is sent. The paths in it begin
// with the directory's name, or with "workspace" for the whole workspace.
func (a *api) archiveWorkspace(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	path, err := workspacePath(r)
	if err != nil {
		return err
	}
	name := "workspace"
	if path != "" {
		name = path[strings.LastIndex(path, "/")+1:]
	}
	workspace, err := a.workspaceOf(r, session)
	if err != nil {
		return err
	}
	defer workspace.Close()
	done, err := a.download(r.Context(), -1)
	if err != nil {
		return err
	}
	defer done()
	archive, err := workspace.Archive(workspace.Context, path)
	if err != nil {
		return workspaceRefusal(err)
	}
	defer archive.Close()
	asDownload(w, name+".zip", "application/zip")
	w.WriteHeader(http.StatusOK)
	pass(w, r, archive)
	return nil
}
