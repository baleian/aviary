package runnertest

import (
	"archive/zip"
	"cmp"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A sandbox's workspace is its files by path, with the directories that
// were made in it. A directory is there too as long as a file is below it.

// Modified is the modification time that fake runners report for every
// entry.
var Modified = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// home is the workspace of a sandbox, and how its runner serves it.
type home struct {
	files map[string]string
	// made holds the directories that were made, which may be empty.
	made map[string]bool
	// links holds the links at the top of the workspace, by name.
	links map[string]string
	// denied holds the files that the runner may neither read nor write.
	denied map[string]bool
	// full means that the home has no room for another file, and cut that
	// the runner breaks off the archives that it sends.
	full, cut bool
}

// home returns the workspace of the sandbox. The caller holds rs.mu.
func (rs *Runners) home(sandbox string) *home {
	if rs.homes == nil {
		rs.homes = map[string]*home{}
	}
	if rs.homes[sandbox] == nil {
		rs.homes[sandbox] = &home{files: map[string]string{}, made: map[string]bool{}, links: map[string]string{}, denied: map[string]bool{}}
	}
	return rs.homes[sandbox]
}

// Put puts a file into the workspace of the sandbox, as an agent does.
func (rs *Runners) Put(sandbox, path, content string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.home(sandbox).files[path] = content
}

// Workspace returns the files of the sandbox's workspace by path.
func (rs *Runners) Workspace(sandbox string) map[string]string {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return maps.Clone(rs.home(sandbox).files)
}

// Link puts a link at the top of the sandbox's workspace. The target is the
// path of a file in the workspace, or anything else for a link that names
// nothing there.
func (rs *Runners) Link(sandbox, name, target string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.home(sandbox).links[name] = target
}

// Deny keeps the sandbox's runner from the file at the path, as the
// permissions of a file do: it may neither read it nor write it.
func (rs *Runners) Deny(sandbox, path string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.home(sandbox).denied[path] = true
}

// Fill leaves the sandbox's home no room for another file.
func (rs *Runners) Fill(sandbox string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.home(sandbox).full = true
}

// CutArchives makes the sandbox's runner break off the archives of the
// workspace that it sends, as when its sandbox goes away meanwhile.
func (rs *Runners) CutArchives(sandbox string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.home(sandbox).cut = true
}

// entry is an entry as a runner tells it.
type entry struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Size     *int   `json:"size,omitempty"`
	Modified int64  `json:"modified"`
	Version  string `json:"version,omitempty"`
	Target   string `json:"target,omitempty"`
	Path     string `json:"path,omitempty"`
}

func refuse(w http.ResponseWriter, status int, code string) {
	answer(w, status, map[string]string{"code": code})
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// inside reports whether the path is one below the workspace.
func inside(path string) bool {
	return path == "" || !slices.ContainsFunc(strings.Split(path, "/"), func(name string) bool {
		return name == "" || name == "." || name == ".."
	})
}

// versionOf returns the version of a file with the content, which another
// content does not have.
func versionOf(content string) string {
	sum := fnv.New32a()
	_, _ = io.WriteString(sum, content)
	return fmt.Sprintf("%d-%d", sum.Sum32(), len(content))
}

// kind returns "file" or "directory" for what the workspace has at the
// path, or "" for nothing.
func (h *home) kind(path string) string {
	if _, file := h.files[path]; file {
		return "file"
	}
	if path == "" || h.made[path] {
		return "directory"
	}
	for _, others := range []map[string]bool{h.made, within(h.files)} {
		for other := range others {
			if strings.HasPrefix(other, path+"/") {
				return "directory"
			}
		}
	}
	return ""
}

// within returns the paths of the files as a set.
func within(files map[string]string) map[string]bool {
	paths := map[string]bool{}
	for path := range files {
		paths[path] = true
	}
	return paths
}

// described returns the entry of the name at the path.
func (h *home) described(path, name string) entry {
	told := entry{Name: name, Type: h.kind(path), Modified: Modified.UnixMilli()}
	if content, file := h.files[path]; file {
		size := len(content)
		told.Size, told.Version = &size, versionOf(content)
	}
	return told
}

// below returns the path below the directory, if the path is below it.
func below(directory, path string) (string, bool) {
	if directory == "" {
		return path, true
	}
	return strings.CutPrefix(path, directory+"/")
}

// at returns the path of the request, if what the workspace has there is
// of the kind. Otherwise it refuses the request as a runner does. The caller
// holds the lock of the runners.
func (rn *Runner) at(w http.ResponseWriter, r *http.Request, h *home, kind string) (string, bool) {
	path := r.URL.Query().Get("path")
	switch found := h.kind(path); {
	case !inside(path):
		refuse(w, http.StatusBadRequest, "invalid_path")
	case found == "":
		refuse(w, http.StatusNotFound, "not_found")
	case h.denied[path]:
		refuse(w, http.StatusForbidden, "not_permitted")
	case found != kind && kind == "file":
		refuse(w, http.StatusConflict, "is_a_directory")
	case found != kind:
		refuse(w, http.StatusConflict, "not_a_directory")
	default:
		return path, true
	}
	return "", false
}

// place returns the sort key of a directory's entry: directories first, then
// by name.
func place(e entry) string {
	kind := "f/"
	if e.Type == "directory" {
		kind = "d/"
	}
	return kind + strings.ToLower(e.Name) + "/" + e.Name
}

// workspace serves the requests about the workspace of the runner's sandbox.
func (rn *Runner) workspace(mux *http.ServeMux) {
	held := func(serve func(http.ResponseWriter, *http.Request, *home)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			rn.runners.mu.Lock()
			defer rn.runners.mu.Unlock()
			serve(w, r, rn.runners.home(rn.sandbox))
		}
	}
	mux.HandleFunc("GET /workspace", held(rn.list))
	mux.HandleFunc("DELETE /workspace", held(rn.remove))
	mux.HandleFunc("GET /workspace/content", held(rn.content))
	mux.HandleFunc("PUT /workspace/content", held(rn.write))
	mux.HandleFunc("PUT /workspace/directory", held(rn.makeDirectory))
	mux.HandleFunc("POST /workspace/move", held(rn.move))
	mux.HandleFunc("GET /workspace/search", held(rn.search))
	mux.HandleFunc("GET /workspace/archive", held(rn.archive))
}

func (rn *Runner) list(w http.ResponseWriter, r *http.Request, h *home) {
	path, found := rn.at(w, r, h, "directory")
	if !found {
		return
	}
	names := map[string]bool{}
	for _, others := range []map[string]bool{h.made, within(h.files)} {
		for other := range others {
			if rest, is := below(path, other); is && other != path {
				name, _, _ := strings.Cut(rest, "/")
				names[name] = true
			}
		}
	}
	var entries []entry
	for name := range names {
		entries = append(entries, h.described(strings.TrimPrefix(path+"/"+name, "/"), name))
	}
	// A link is listed as the file that it names, or as a link that names
	// nothing.
	if path == "" {
		for name, target := range h.links {
			named := h.described(target, name)
			if named.Type != "file" {
				named = entry{Name: name, Type: "symlink", Modified: Modified.UnixMilli()}
			}
			named.Target = target
			entries = append(entries, named)
		}
	}
	slices.SortFunc(entries, func(a, b entry) int { return cmp.Compare(place(a), place(b)) })
	if after := r.URL.Query().Get("after"); after != "" {
		kind, name, _ := strings.Cut(after, "/")
		if kind != "d" && kind != "f" {
			refuse(w, http.StatusBadRequest, "invalid_path")
			return
		}
		from := kind + "/" + strings.ToLower(name) + "/" + name
		entries = slices.DeleteFunc(entries, func(e entry) bool { return place(e) <= from })
	}
	listing := struct {
		Entries []entry `json:"entries"`
		Next    string  `json:"next,omitempty"`
	}{Entries: append([]entry{}, entries...)}
	if limit, _ := strconv.Atoi(r.URL.Query().Get("limit")); limit > 0 && len(entries) > limit {
		last := entries[limit-1]
		listing.Entries, listing.Next = entries[:limit], place(last)[:2]+last.Name
	}
	answer(w, http.StatusOK, listing)
}

func (rn *Runner) content(w http.ResponseWriter, r *http.Request, h *home) {
	if path, found := rn.at(w, r, h, "file"); found {
		w.Header().Set("ETag", `"`+versionOf(h.files[path])+`"`)
		// The version is told, and not compared: a file is read whole or
		// by a range, whatever the request has of it.
		r.Header.Del("If-None-Match")
		r.Header.Del("If-Match")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(h.files[path]))
	}
}

// above reports whether a file is at a part of the path above its end.
func (h *home) above(path string) bool {
	for other := range h.files {
		if strings.HasPrefix(path, other+"/") {
			return true
		}
	}
	return false
}

// write writes the body to the file at the path, unless the home is full,
// or the file is not as the request requires.
func (rn *Runner) write(w http.ResponseWriter, r *http.Request, h *home) {
	path := r.URL.Query().Get("path")
	content, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	had, was := h.files[path]
	version := strings.Trim(r.Header.Get("If-Match"), `"`)
	switch {
	case path == "" || !inside(path):
		refuse(w, http.StatusBadRequest, "invalid_path")
	case h.denied[path]:
		refuse(w, http.StatusForbidden, "not_permitted")
	case !was && h.kind(path) == "directory":
		refuse(w, http.StatusConflict, "is_a_directory")
	case h.above(path):
		refuse(w, http.StatusConflict, "not_a_directory")
	case r.Header.Get("If-None-Match") == "*" && was:
		refuse(w, http.StatusConflict, "exists")
	case version != "" && (!was || versionOf(had) != version):
		refuse(w, http.StatusPreconditionFailed, "changed")
	case h.full:
		refuse(w, http.StatusInsufficientStorage, "no_room")
	default:
		h.files[path] = string(content)
		status := http.StatusCreated
		if was {
			status = http.StatusOK
		}
		answer(w, status, h.described(path, path[strings.LastIndex(path, "/")+1:]))
	}
}

func (rn *Runner) makeDirectory(w http.ResponseWriter, r *http.Request, h *home) {
	path := r.URL.Query().Get("path")
	switch found := h.kind(path); {
	case path == "" || !inside(path):
		refuse(w, http.StatusBadRequest, "invalid_path")
	case found == "file" || h.above(path):
		refuse(w, http.StatusConflict, "not_a_directory")
	default:
		h.made[path] = true
		status := http.StatusCreated
		if found == "directory" {
			status = http.StatusOK
		}
		answer(w, status, h.described(path, path[strings.LastIndex(path, "/")+1:]))
	}
}

// moved returns the paths of the set with those at or below from at or
// below to.
func moved[V any](all map[string]V, from, to string) map[string]V {
	next := map[string]V{}
	for path, value := range all {
		if rest, is := below(from, path); path == from {
			next[to] = value
		} else if is {
			next[to+"/"+rest] = value
		} else {
			next[path] = value
		}
	}
	return next
}

func (rn *Runner) move(w http.ResponseWriter, r *http.Request, h *home) {
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	switch {
	case from == "" || to == "" || !inside(from) || !inside(to) || strings.HasPrefix(to, from+"/"):
		refuse(w, http.StatusBadRequest, "invalid_path")
	case h.kind(from) == "":
		refuse(w, http.StatusNotFound, "not_found")
	case h.kind(to) != "":
		refuse(w, http.StatusConflict, "exists")
	case h.above(to):
		refuse(w, http.StatusConflict, "not_a_directory")
	default:
		directory := h.kind(from) == "directory"
		h.files, h.made = moved(h.files, from, to), moved(h.made, from, to)
		if directory {
			h.made[to] = true
		}
		answer(w, http.StatusOK, h.described(to, to[strings.LastIndex(to, "/")+1:]))
	}
}

func (rn *Runner) remove(w http.ResponseWriter, r *http.Request, h *home) {
	path := r.URL.Query().Get("path")
	_, link := h.links[path]
	switch {
	case path == "" || !inside(path):
		refuse(w, http.StatusBadRequest, "invalid_path")
	case link:
		delete(h.links, path)
		w.WriteHeader(http.StatusNoContent)
	case h.kind(path) == "":
		refuse(w, http.StatusNotFound, "not_found")
	default:
		for _, others := range []map[string]bool{h.made, within(h.files)} {
			for other := range others {
				if _, is := below(path, other); is || other == path {
					delete(h.files, other)
					delete(h.made, other)
				}
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (rn *Runner) search(w http.ResponseWriter, r *http.Request, h *home) {
	wanted := strings.ToLower(r.URL.Query().Get("query"))
	if wanted == "" {
		refuse(w, http.StatusBadRequest, "invalid_path")
		return
	}
	paths := map[string]bool{}
	for _, others := range []map[string]bool{h.made, within(h.files)} {
		for other := range others {
			for end := 0; end >= 0; {
				next := strings.Index(other[end:], "/")
				path := other
				if next >= 0 {
					path = other[:end+next]
					end += next + 1
				} else {
					end = -1
				}
				paths[path] = true
			}
		}
	}
	var entries []entry
	for path := range paths {
		name := path[strings.LastIndex(path, "/")+1:]
		if strings.Contains(strings.ToLower(name), wanted) {
			found := h.described(path, name)
			found.Path = path
			entries = append(entries, found)
		}
	}
	slices.SortFunc(entries, func(a, b entry) int {
		begins := func(e entry) int {
			if strings.HasPrefix(strings.ToLower(e.Name), wanted) {
				return 0
			}
			return 1
		}
		return cmp.Or(cmp.Compare(begins(a), begins(b)), cmp.Compare(strings.Count(a.Path, "/"), strings.Count(b.Path, "/")), cmp.Compare(a.Path, b.Path))
	})
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	truncated := limit > 0 && len(entries) > limit
	if truncated {
		entries = entries[:limit]
	}
	answer(w, http.StatusOK, struct {
		Entries   []entry `json:"entries"`
		Truncated bool    `json:"truncated"`
	}{append([]entry{}, entries...), truncated})
}

func (rn *Runner) archive(w http.ResponseWriter, r *http.Request, h *home) {
	path, found := rn.at(w, r, h, "directory")
	if !found {
		return
	}
	name := "workspace"
	if path != "" {
		name = path[strings.LastIndex(path, "/")+1:]
	}
	w.Header().Set("Content-Type", "application/zip")
	if h.cut {
		_, _ = io.WriteString(w, "PK")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	archive := zip.NewWriter(w)
	for _, file := range slices.Sorted(maps.Keys(h.files)) {
		rest, is := below(path, file)
		if !is {
			continue
		}
		if to, err := archive.Create(name + "/" + rest); err == nil {
			_, _ = io.WriteString(to, h.files[file])
		}
	}
	_ = archive.Close()
}
