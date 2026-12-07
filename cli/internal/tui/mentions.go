package tui

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

// A message mentions a file with "@" and the file's path, as in "@notes.txt"
// or "@docs/my\ notes.txt": relative to the folder where aviary runs, or
// absolute, or below the home with "~/". A backslash makes the character
// after it part of the path. The message carries each file that it mentions
// right after the mention, so that the agent's model sees the file where the
// text names it.

const (
	// inlineBytes is the most bytes of a picture or a PDF that a message
	// carries in a part of its own. A larger one, and any other file, is
	// uploaded for the message to name, and the agent finds it in its
	// sandbox.
	inlineBytes = 2 << 20
	// inlineTotal is the most bytes of the files that one message carries
	// in parts of their own. They take a third more in the message, which
	// the API takes up to 8 MiB of by default.
	inlineTotal = 4 << 20
	// choicesShown is how many of the paths that complete a mention the
	// input shows at once.
	choicesShown = 8
)

// inlined are the media types of the files that a message carries in parts
// of their own if they are small: those that models take as they are.
var inlined = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "application/pdf": true}

// mention is a path that a message mentions: where the mention ends in the
// text, in bytes, and the path, unescaped.
type mention struct {
	end  int
	path string
}

// mentionsIn returns the mentions of the text, in order: an "@" at the
// start of the text or after a space, and the path that follows it.
func mentionsIn(text string) []mention {
	var found []mention
	for i := 0; i < len(text); i++ {
		if text[i] != '@' || i > 0 && !isSpace(text[i-1]) {
			continue
		}
		path, end := pathAt(text, i+1)
		if path != "" {
			found = append(found, mention{end, path})
		}
		i = end
	}
	return found
}

// pathAt returns the path that begins at the index from of the text,
// unescaped, and the index at which it ends: at a space that no backslash
// escapes, or at the end.
func pathAt(text string, from int) (string, int) {
	var path strings.Builder
	i := from
	for i < len(text) && !isSpace(text[i]) {
		if text[i] == '\\' && i+1 < len(text) {
			i++
		}
		path.WriteByte(text[i])
		i++
	}
	return path.String(), i
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// escaped returns the path as a mention writes it.
func escaped(path string) string {
	return strings.NewReplacer(`\`, `\\`, " ", `\ `, "\t", "\\\t").Replace(path)
}

// located returns where the path is: in dir if it is relative, or below the
// home if it begins with "~/".
func located(dir, path string) string {
	if rest, below := strings.CutPrefix(path, "~/"); below {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	if filepath.IsAbs(path) || dir == "" {
		return path
	}
	return filepath.Join(dir, path)
}

// fileOf returns the file that the mention names, where it is and where the
// mention of it ends in the text, or false if it names no file. A mention
// that ends a sentence, as in "@notes.txt.", names the file without the
// punctuation that follows it.
func fileOf(dir string, m mention) (string, os.FileInfo, int, bool) {
	path, end := m.path, m.end
	for {
		at := located(dir, path)
		if info, err := os.Stat(at); err == nil && info.Mode().IsRegular() {
			return at, info, end, true
		}
		trimmed := strings.TrimRight(path, ".,;:!?)]}'\"")
		if trimmed == path || trimmed == "" {
			return "", nil, 0, false
		}
		end -= len(path) - len(trimmed)
		path = trimmed
	}
}

// partsOf returns the parts of a message of the text, with each file that
// the text mentions right after its first mention. The message carries a
// small picture or PDF in a part of its own, and names any other file by
// the address that upload returns, which keeps it for the message. A
// mention of what is not a file stays text.
func partsOf(ctx context.Context, text, dir string, upload func(ctx context.Context, name, mediaType string, file io.Reader, size int64) (string, error)) ([]*a2a.Part, error) {
	var parts []*a2a.Part
	from, carried := 0, int64(0)
	seen := map[string]bool{}
	for _, m := range mentionsIn(text) {
		at, info, end, found := fileOf(dir, m)
		if !found || seen[at] {
			continue
		}
		seen[at] = true
		part, err := filePart(ctx, at, info, &carried, upload)
		if err != nil {
			return nil, fmt.Errorf("@%s: %w", m.path, err)
		}
		if end > from {
			parts = append(parts, a2a.NewTextPart(text[from:end]))
		}
		parts = append(parts, part)
		from = end
	}
	if from < len(text) || len(parts) == 0 {
		parts = append(parts, a2a.NewTextPart(text[from:]))
	}
	return parts, nil
}

// filePart returns the part of the file at the path, which the message
// carries if it is a small picture or PDF and carried, the bytes that the
// message carries so far, leaves room for it.
func filePart(ctx context.Context, at string, info os.FileInfo, carried *int64, upload func(ctx context.Context, name, mediaType string, file io.Reader, size int64) (string, error)) (*a2a.Part, error) {
	file, err := os.Open(at)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	name, size := info.Name(), info.Size()
	kind, err := mediaTypeOf(name, file)
	if err != nil {
		return nil, err
	}
	if inlined[kind] && size <= inlineBytes && *carried+size <= inlineTotal {
		raw := make([]byte, size)
		if _, err := io.ReadFull(file, raw); err != nil {
			return nil, err
		}
		*carried += size
		return &a2a.Part{Content: a2a.Raw(raw), Filename: name, MediaType: kind}, nil
	}
	address, err := upload(ctx, name, kind, file, size)
	if err != nil {
		return nil, err
	}
	return &a2a.Part{Content: a2a.URL(address), Filename: name, MediaType: kind}, nil
}

// mediaTypeOf returns the media type of the file with the name: by its
// extension, or else by its first bytes, after which the file is read from
// its start again.
func mediaTypeOf(name string, file io.ReadSeeker) (string, error) {
	kind := mime.TypeByExtension(filepath.Ext(name))
	if kind == "" {
		head := make([]byte, 512)
		n, err := io.ReadFull(file, head)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return "", err
		}
		kind = http.DetectContentType(head[:n])
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return "", err
		}
	}
	if bare, _, err := mime.ParseMediaType(kind); err == nil {
		return bare, nil
	}
	return "application/octet-stream", nil
}

// pathChoice is a file or a folder that completes a mention: the path that
// the mention then has, escaped, and the name that the input shows.
type pathChoice struct {
	path, name string
	folder     bool
}

// typedMention returns what follows the "@" of the mention that the text
// before the input's cursor ends with, as the input holds it, and false if
// the text does not end with a mention.
func typedMention(before string) (string, bool) {
	start := len(before)
	for start > 0 && (!isSpace(before[start-1]) || start > 1 && before[start-2] == '\\') {
		start--
	}
	typed, isMention := strings.CutPrefix(before[start:], "@")
	if !isMention {
		return "", false
	}
	return typed, true
}

// pathChoices returns the files and folders that complete the typed path of
// a mention, relative to dir: those in its folder whose names begin with
// what follows the folder, ignoring case, folders first. Names that begin
// with a dot are left out unless what follows the folder begins with one.
func pathChoices(dir, typed string) []pathChoice {
	path, _ := pathAt(typed, 0)
	folder, prefix := path[:strings.LastIndex(path, "/")+1], path[strings.LastIndex(path, "/")+1:]
	listed := folder
	if listed == "" {
		listed = "."
	}
	entries, err := os.ReadDir(located(dir, listed))
	if err != nil {
		return nil
	}
	var choices []pathChoice
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(prefix, ".") ||
			!strings.HasPrefix(strings.ToLower(name), strings.ToLower(prefix)) {
			continue
		}
		isFolder := entry.IsDir()
		if entry.Type()&os.ModeSymlink != 0 {
			info, err := os.Stat(located(dir, folder+name))
			isFolder = err == nil && info.IsDir()
		}
		choice := pathChoice{path: escaped(folder + name), name: name, folder: isFolder}
		if isFolder {
			choice.path += "/"
			choice.name += "/"
		}
		choices = append(choices, choice)
	}
	slices.SortStableFunc(choices, func(a, b pathChoice) int {
		if a.folder != b.folder {
			if a.folder {
				return -1
			}
			return 1
		}
		return cmp.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
	})
	return choices
}
