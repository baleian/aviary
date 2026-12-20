package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/sandbox/runnertest"
	"aviary/supervisor/internal/store"
)

// withWorkspace returns the session of a turn that has ended and its
// sandbox, whose workspace has the files, by path.
func (s *supervisor) withWorkspace(files map[string]string) (session, sandbox string) {
	s.t.Helper()
	session = s.sessionThatRan()
	ran, err := s.store.Session(context.Background(), uuid.MustParse(session))
	if err != nil {
		s.t.Fatal(err)
	}
	for path, content := range files {
		s.service.Put(ran.Sandbox, path, content)
	}
	return session, ran.Sandbox
}

// answered is the answer to a request about a workspace.
type answered struct {
	status int
	header http.Header
	body   []byte
	// code is why the request was refused, if it was.
	code string
}

// asked sends a request about a session's workspace: at follows the
// workspace's path, and header holds a name and a value by turns.
func (s *supervisor) asked(method, session, at string, body io.Reader, header ...string) answered {
	s.t.Helper()
	request, err := http.NewRequest(method, s.api+"/v1/sessions/"+session+"/workspace"+at, body)
	if err != nil {
		s.t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		request.Header.Set(header[i], header[i+1])
	}
	response, err := httpClient.Do(request)
	if err != nil {
		s.t.Fatal(err)
	}
	defer response.Body.Close()
	// A response that is cut off is what was read of it.
	said, _ := io.ReadAll(response.Body)
	got := answered{status: response.StatusCode, header: response.Header, body: said}
	if response.StatusCode >= 400 {
		got.code = refusedWith(said)
	}
	return got
}

// jsonOf reads the JSON into what into points to.
func jsonOf(data []byte, into any) error {
	return json.Unmarshal(data, into)
}

// refusedWith returns the code of a refusal.
func refusedWith(body []byte) string {
	var refused v1.Error
	if err := jsonOf(body, &refused); err != nil {
		return string(body)
	}
	return refused.Code
}

// names returns the entries by their names, each with its type.
func names(entries []v1.WorkspaceEntry) []string {
	told := make([]string, len(entries))
	for i, entry := range entries {
		told[i] = entry.Name + " " + entry.Type
	}
	return told
}

// Who reads a session reads the workspace of its sandbox: a directory a
// page at a time, the entries with a name, a file whole or by a range, and
// a directory as a ZIP file.
func TestReadingTheWorkspaceOfASession(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	session, sandbox := s.withWorkspace(map[string]string{
		"README.md":           "# Read me",
		"Makefile":            "all:",
		"src/main.go":         "package main",
		"src/util/strings.go": "package util",
		"docs/guide.md":       "the guide",
	})
	s.service.Link(sandbox, "latest", "README.md")
	s.service.Link(sandbox, "elsewhere", "/etc/passwd")

	// A directory lists its directories first, and each kind by name. A link
	// is as what it names in the workspace, or a link.
	var listed v1.WorkspaceListing
	if got := s.asked("GET", session, "", nil); got.status != http.StatusOK || jsonOf(got.body, &listed) != nil {
		t.Fatalf("list the workspace: %d %s", got.status, got.body)
	}
	want := []string{"docs directory", "src directory", "elsewhere symlink", "latest file", "Makefile file", "README.md file"}
	if got := names(listed.Entries); !slices.Equal(got, want) || listed.Next != "" {
		t.Errorf("the workspace lists %v, next %q; want %v", got, listed.Next, want)
	}
	readme := listed.Entries[5]
	if readme.Size == nil || *readme.Size != 9 || !readme.ModifiedAt.Equal(runnertest.Modified) || readme.Version == "" {
		t.Errorf("the entry of a file = %+v", readme)
	}
	if link := listed.Entries[3]; link.Target != "README.md" || link.Version != readme.Version {
		t.Errorf("the entry of a link = %+v", link)
	}
	if directory := listed.Entries[0]; directory.Size != nil || directory.Version != "" {
		t.Errorf("the entry of a directory = %+v", directory)
	}
	// A listing goes on after the next of the one before it.
	var first, rest v1.WorkspaceListing
	if got := s.asked("GET", session, "?limit=2", nil); jsonOf(got.body, &first) != nil || len(first.Entries) != 2 || first.Next == "" {
		t.Fatalf("the first two entries: %d %s", got.status, got.body)
	}
	if got := s.asked("GET", session, "?limit=10&after="+first.Next, nil); jsonOf(got.body, &rest) != nil {
		t.Fatalf("the entries after them: %d %s", got.status, got.body)
	}
	if got := append(names(first.Entries), names(rest.Entries)...); !slices.Equal(got, want) {
		t.Errorf("two pages list %v, want %v", got, want)
	}
	var below v1.WorkspaceListing
	if got := s.asked("GET", session, "?path=src", nil); jsonOf(got.body, &below) != nil ||
		!slices.Equal(names(below.Entries), []string{"util directory", "main.go file"}) {
		t.Errorf("src lists %d %s", got.status, got.body)
	}

	// The entries whose names have the query, each with its path.
	var found v1.WorkspaceFound
	if got := s.asked("GET", session, "/search?query=MAIN", nil); got.status != http.StatusOK || jsonOf(got.body, &found) != nil ||
		len(found.Entries) != 1 || found.Entries[0].Path != "src/main.go" || found.Truncated {
		t.Errorf("a search for MAIN found %d %s", got.status, got.body)
	}
	if got := s.asked("GET", session, "/search?query=.&limit=2", nil); jsonOf(got.body, &found) != nil || len(found.Entries) != 2 || !found.Truncated {
		t.Errorf("a search with more than its limit found %d %s", got.status, got.body)
	}

	// A file is a download, whole or by a range, and tells its version.
	file := s.asked("GET", session, "/content?path=src/main.go", nil)
	if file.status != http.StatusOK || string(file.body) != "package main" {
		t.Fatalf("read a file: %d %s", file.status, file.body)
	}
	for name, want := range map[string]string{
		"Content-Type":            "application/octet-stream",
		"Content-Disposition":     "attachment; filename=main.go",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox",
		"Accept-Ranges":           "bytes",
		"Content-Length":          "12",
	} {
		if got := file.header.Get(name); got != want {
			t.Errorf("a file has %s %q, want %q", name, got, want)
		}
	}
	if tag := file.header.Get("ETag"); tag != `"`+below.Entries[1].Version+`"` {
		t.Errorf("a file has ETag %s, want its version %s", tag, below.Entries[1].Version)
	}
	if part := s.asked("GET", session, "/content?path=src/main.go", nil, "Range", "bytes=8-"); part.status != http.StatusPartialContent ||
		string(part.body) != "main" || part.header.Get("Content-Range") != "bytes 8-11/12" {
		t.Errorf("a range of a file: %d %q %s", part.status, part.body, part.header.Get("Content-Range"))
	}
	if none := s.asked("GET", session, "/content?path=src/main.go", nil, "Range", "bytes=100-"); none.status != http.StatusRequestedRangeNotSatisfiable ||
		none.code != "invalid_range" || none.header.Get("Content-Range") != "bytes */12" {
		t.Errorf("a range that a file does not have: %d %s %s", none.status, none.code, none.header.Get("Content-Range"))
	}

	// A directory is a ZIP file, whose paths begin with its name.
	archive := s.asked("GET", session, "/archive?path=src", nil)
	if archive.status != http.StatusOK || archive.header.Get("Content-Type") != "application/zip" ||
		archive.header.Get("Content-Disposition") != "attachment; filename=src.zip" {
		t.Fatalf("the archive of src: %d %v", archive.status, archive.header)
	}
	packed, err := zip.NewReader(bytes.NewReader(archive.body), int64(len(archive.body)))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, file := range packed.File {
		paths = append(paths, file.Name)
	}
	if !slices.Equal(paths, []string{"src/main.go", "src/util/strings.go"}) {
		t.Errorf("the archive of src has %v", paths)
	}
	if whole := s.asked("GET", session, "/archive", nil); whole.header.Get("Content-Disposition") != "attachment; filename=workspace.zip" {
		t.Errorf("the archive of the workspace is named %s", whole.header.Get("Content-Disposition"))
	}

	s.service.Deny(sandbox, "Makefile")
	for _, test := range []struct {
		at     string
		status int
		code   string
	}{
		{"?path=../src", http.StatusBadRequest, "invalid_request"},
		{"?path=/src", http.StatusBadRequest, "invalid_request"},
		{"?path=nowhere", http.StatusNotFound, "not_found"},
		{"?path=README.md", http.StatusBadRequest, "not_a_directory"},
		{"?limit=0", http.StatusBadRequest, "invalid_request"},
		{"?limit=1001", http.StatusBadRequest, "invalid_request"},
		{"?after=nowhere", http.StatusBadRequest, "invalid_request"},
		{"/search", http.StatusBadRequest, "invalid_request"},
		{"/content", http.StatusBadRequest, "invalid_request"},
		{"/content?path=src", http.StatusBadRequest, "is_a_directory"},
		{"/content?path=src/gone.go", http.StatusNotFound, "not_found"},
		{"/content?path=Makefile", http.StatusForbidden, "not_permitted"},
		{"/archive?path=README.md", http.StatusBadRequest, "not_a_directory"},
	} {
		if got := s.asked("GET", session, test.at, nil); got.status != test.status || got.code != test.code {
			t.Errorf("GET %s: %d %s, want %d %s", test.at, got.status, got.code, test.status, test.code)
		}
	}

	// An archive that the runner breaks off is cut off, and not sent as a
	// whole one.
	s.service.CutArchives(sandbox)
	if cut, err := httpClient.Get(s.api + "/v1/sessions/" + session + "/workspace/archive"); err == nil {
		sent, err := io.ReadAll(cut.Body)
		cut.Body.Close()
		if _, whole := zip.NewReader(bytes.NewReader(sent), int64(len(sent))); err == nil && whole == nil {
			t.Errorf("an archive that broke off was sent whole: %d bytes", len(sent))
		}
	}
}

// Who may act in a session writes, makes, moves and deletes in the
// workspace of its sandbox. A file is replaced only as the request requires
// of it.
func TestChangingTheWorkspaceOfASession(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.MaxFileBytes = 32 }).supervisor()
	session, sandbox := s.withWorkspace(map[string]string{"notes.md": "one"})
	files := func() map[string]string { return s.service.Workspace(sandbox) }

	// A new file, with the directories above it, and then another in its
	// place.
	var written v1.WorkspaceEntry
	if got := s.asked("PUT", session, "/content?path=reports/2026/summary.md", strings.NewReader("first")); got.status != http.StatusCreated ||
		jsonOf(got.body, &written) != nil || written.Name != "summary.md" || written.Type != "file" || *written.Size != 5 {
		t.Fatalf("write a file: %d %s", got.status, got.body)
	}
	if got := s.asked("PUT", session, "/content?path=reports/2026/summary.md", strings.NewReader("second")); got.status != http.StatusOK ||
		files()["reports/2026/summary.md"] != "second" {
		t.Errorf("write the file again: %d %s", got.status, got.body)
	}

	// With a version, only the file that was read is replaced. With
	// If-None-Match, none is.
	stale := `"` + written.Version + `"`
	if got := s.asked("PUT", session, "/content?path=reports/2026/summary.md", strings.NewReader("third"), "If-Match", stale); got.status != http.StatusPreconditionFailed ||
		got.code != "file_changed" || files()["reports/2026/summary.md"] != "second" {
		t.Errorf("write a file that has changed: %d %s", got.status, got.code)
	}
	var now v1.WorkspaceListing
	jsonOf(s.asked("GET", session, "?path=reports/2026", nil).body, &now)
	if got := s.asked("PUT", session, "/content?path=reports/2026/summary.md", strings.NewReader("third"), "If-Match", `"`+now.Entries[0].Version+`"`); got.status != http.StatusOK ||
		files()["reports/2026/summary.md"] != "third" {
		t.Errorf("write the file as it was read: %d %s", got.status, got.body)
	}
	if got := s.asked("PUT", session, "/content?path=notes.md", strings.NewReader("new"), "If-None-Match", "*"); got.status != http.StatusConflict ||
		got.code != "exists" || files()["notes.md"] != "one" {
		t.Errorf("write a new file where one is: %d %s", got.status, got.code)
	}
	if got := s.asked("PUT", session, "/content?path=new.md", strings.NewReader("new"), "If-None-Match", "*"); got.status != http.StatusCreated {
		t.Errorf("write a new file where none is: %d %s", got.status, got.body)
	}

	// A directory, with those above it, and one that is there.
	var made v1.WorkspaceEntry
	if got := s.asked("PUT", session, "/directory?path=drafts/old", nil); got.status != http.StatusCreated ||
		jsonOf(got.body, &made) != nil || made.Name != "old" || made.Type != "directory" {
		t.Errorf("make a directory: %d %s", got.status, got.body)
	}
	if got := s.asked("PUT", session, "/directory?path=drafts", nil); got.status != http.StatusOK {
		t.Errorf("make a directory that is there: %d %s", got.status, got.body)
	}

	// A file or a directory moves to where nothing is.
	move := func(from, to string) answered {
		return s.asked("POST", session, "/move", strings.NewReader(`{"from": "`+from+`", "to": "`+to+`"}`), "Content-Type", "application/json")
	}
	var moved v1.WorkspaceEntry
	if got := move("notes.md", "drafts/notes.md"); got.status != http.StatusOK || jsonOf(got.body, &moved) != nil ||
		moved.Name != "notes.md" || files()["drafts/notes.md"] != "one" || files()["notes.md"] != "" {
		t.Errorf("move a file: %d %s", got.status, got.body)
	}
	if got := move("reports", "archive/reports"); got.status != http.StatusOK || files()["archive/reports/2026/summary.md"] != "third" {
		t.Errorf("move a directory: %d %s", got.status, got.body)
	}

	// A file goes, and a directory with all that it holds.
	if got := s.asked("DELETE", session, "?path=new.md", nil); got.status != http.StatusNoContent || len(got.body) != 0 {
		t.Errorf("delete a file: %d %s", got.status, got.body)
	}
	if got := s.asked("DELETE", session, "?path=archive", nil); got.status != http.StatusNoContent {
		t.Errorf("delete a directory: %d %s", got.status, got.body)
	}
	if left := files(); len(left) != 1 || left["drafts/notes.md"] != "one" {
		t.Errorf("the workspace has %v left, want only drafts/notes.md", left)
	}

	s.service.Deny(sandbox, "secret.md")
	chunked := func() io.Reader { return io.NopCloser(strings.NewReader("no length")) }
	for _, test := range []struct {
		method, at string
		body       io.Reader
		status     int
		code       string
	}{
		{"PUT", "/content", strings.NewReader("x"), http.StatusBadRequest, "invalid_request"},
		{"PUT", "/content?path=../notes.md", strings.NewReader("x"), http.StatusBadRequest, "invalid_request"},
		{"PUT", "/content?path=drafts", strings.NewReader("x"), http.StatusBadRequest, "is_a_directory"},
		{"PUT", "/content?path=drafts/notes.md/x", strings.NewReader("x"), http.StatusBadRequest, "not_a_directory"},
		{"PUT", "/content?path=secret.md", strings.NewReader("x"), http.StatusForbidden, "not_permitted"},
		{"PUT", "/content?path=long.md", chunked(), http.StatusLengthRequired, "length_required"},
		{"PUT", "/content?path=large.md", strings.NewReader(strings.Repeat("x", 33)), http.StatusRequestEntityTooLarge, "file_too_large"},
		{"PUT", "/directory", nil, http.StatusBadRequest, "invalid_request"},
		{"PUT", "/directory?path=drafts/notes.md", nil, http.StatusBadRequest, "not_a_directory"},
		{"DELETE", "", nil, http.StatusBadRequest, "invalid_request"},
		{"DELETE", "?path=gone.md", nil, http.StatusNotFound, "not_found"},
	} {
		if got := s.asked(test.method, session, test.at, test.body); got.status != test.status || got.code != test.code {
			t.Errorf("%s %s: %d %s, want %d %s", test.method, test.at, got.status, got.code, test.status, test.code)
		}
	}
	if got := s.asked("PUT", session, "/content?path=notes.md", strings.NewReader("x"), "If-Match", "not a version"); got.status != http.StatusBadRequest {
		t.Errorf("a write with a version of no form: %d %s", got.status, got.code)
	}
	for _, test := range []struct {
		from, to string
		status   int
		code     string
	}{
		{"drafts/notes.md", "drafts/old", http.StatusConflict, "exists"},
		{"gone.md", "here.md", http.StatusNotFound, "not_found"},
		{"", "here.md", http.StatusBadRequest, "invalid_request"},
		{"drafts/notes.md", "", http.StatusBadRequest, "invalid_request"},
		{"drafts/notes.md", "../notes.md", http.StatusBadRequest, "invalid_request"},
	} {
		if got := move(test.from, test.to); got.status != test.status || got.code != test.code {
			t.Errorf("move %q to %q: %d %s, want %d %s", test.from, test.to, got.status, got.code, test.status, test.code)
		}
	}

	// A home without room for the file.
	s.service.Fill(sandbox)
	if got := s.asked("PUT", session, "/content?path=more.md", strings.NewReader("x")); got.status != http.StatusInsufficientStorage || got.code != "storage_full" {
		t.Errorf("write to a home without room: %d %s", got.status, got.code)
	}
}

// The sandbox can already be asleep while the Supervisor is still saving
// that state. Probe with a zero-length use until it releases the reservation.
func (s *supervisor) waitForSleep(session, name string) {
	s.t.Helper()
	id, uid := uuid.MustParse(session), s.service.UID(name)
	eventually(s.t, "the sandbox finishes going to sleep", func() bool {
		if s.service.State(name) != "Asleep" {
			return false
		}
		ready, err := s.store.UseSandbox(s.t.Context(), id, uid, 0)
		if err != nil {
			s.t.Fatal(err)
		}
		return ready
	})
}

func TestWorkspaceDuringSuspension(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	session, name := s.withWorkspace(nil)
	id, uid := uuid.MustParse(session), s.service.UID(name)
	until, err := s.store.BeginSandboxSleep(t.Context(), id, uid, patience)
	if err != nil || until.IsZero() {
		t.Fatalf("reserve sleep: %v, %v", until, err)
	}
	if got := s.asked("GET", session, "", nil); got.status != http.StatusServiceUnavailable || got.code != "sandbox_busy" {
		t.Fatalf("during suspension: %d %s", got.status, got.body)
	}
	if _, err := s.store.EndSandboxSleep(t.Context(), id, uid, until); err != nil {
		t.Fatal(err)
	}
	if got := s.asked("GET", session, "", nil); got.status != http.StatusOK {
		t.Fatalf("after release: %d %s", got.status, got.body)
	}
}

// A request about a workspace wakes the session's sandbox, which is not
// idle meanwhile. A session without a sandbox, or one that has ended, has no
// workspace.
func TestTheWorkspaceIsOfASandbox(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.Idle = 500 * time.Millisecond }).supervisor()
	session, sandbox := s.withWorkspace(map[string]string{"notes.md": "one"})
	s.waitForSleep(session, sandbox)

	if got := s.asked("GET", session, "", nil); got.status != http.StatusOK {
		t.Fatalf("list the workspace of a sandbox that sleeps: %d %s", got.status, got.body)
	}
	if state := s.service.State(sandbox); state != "Running" {
		t.Errorf("the sandbox whose workspace was listed is %s, want it woken", state)
	}
	var read v1.Session
	if s.request("GET", "/v1/sessions/"+session, "", &read); read.Sandbox != "awake" {
		t.Errorf("the session's sandbox is %q, want awake", read.Sandbox)
	}
	s.waitForSleep(session, sandbox)

	// A session whose first turn has not run has no sandbox.
	without, first, _, err := s.store.CreateSession(context.Background(), uuid.MustParse(s.agent()), uuid.New(), nil, 0, nil, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.store.CancelTurn(context.Background(), first.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ method, at string }{
		{"GET", ""}, {"GET", "/content?path=notes.md"}, {"GET", "/search?query=notes"}, {"GET", "/archive"},
		{"PUT", "/content?path=notes.md"}, {"PUT", "/directory?path=notes"}, {"DELETE", "?path=notes.md"},
	} {
		if got := s.asked(test.method, without.ID.String(), test.at, strings.NewReader("")); got.status != http.StatusConflict || got.code != "no_sandbox" {
			t.Errorf("%s %s in a session without a sandbox: %d %s, want 409 no_sandbox", test.method, test.at, got.status, got.code)
		}
	}

	if status := s.request("DELETE", "/v1/sessions/"+session, "", nil); status != http.StatusOK {
		t.Fatalf("end the session: %d", status)
	}
	if got := s.asked("GET", session, "", nil); got.status != http.StatusConflict || got.code != "session_ended" {
		t.Errorf("list the workspace of a session that has ended: %d %s", got.status, got.code)
	}
	if got := s.asked("GET", uuid.NewString(), "", nil); got.status != http.StatusNotFound {
		t.Errorf("list the workspace of a session that does not exist: %d", got.status)
	}
}
