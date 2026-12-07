package tui

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/charmbracelet/x/ansi"

	v1 "aviary/api/v1"
)

// folder makes the files under a new folder, each with its content, and
// returns the folder.
func folder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A mention is an "@" at the start or after a space, and the path after it,
// in which a backslash escapes a space.
func TestMentions(t *testing.T) {
	text := `see @a.png, @docs/my\ notes.txt and mail@example.com @`
	var paths []string
	for _, m := range mentionsIn(text) {
		paths = append(paths, m.path)
	}
	if want := []string{"a.png,", "docs/my notes.txt"}; strings.Join(paths, "|") != strings.Join(want, "|") {
		t.Errorf("the mentions of %q = %q, want %q", text, paths, want)
	}
	if got := escaped(`my notes\x.txt`); got != `my\ notes\\x.txt` {
		t.Errorf("escaped = %q", got)
	}
	for before, want := range map[string]string{"look at @docs/my\\ no": `docs/my\ no`, "@": "", "a @b c": "", "mail@ex": ""} {
		typed, isMention := typedMention(before)
		if isMention != (want != "" || before == "@") || typed != want {
			t.Errorf("typedMention(%q) = %q, %v; want %q", before, typed, isMention, want)
		}
	}
}

// A message has each file that it mentions right after the mention: a small
// picture or PDF in a part of its own, and any other file by the address at
// which it was uploaded. What is not a file stays text, and a file that the
// text mentions again comes once.
func TestTheFilesThatAMessageMentions(t *testing.T) {
	png := "\x89PNG\r\n\x1a\n a picture"
	dir := folder(t, map[string]string{"a.png": png, "docs/my notes.txt": "to do", "big.pdf": strings.Repeat("x", inlineBytes+1)})
	var uploaded []string
	upload := func(_ context.Context, name, mediaType string, file io.Reader, size int64) (string, error) {
		content, _ := io.ReadAll(file)
		if int64(len(content)) != size {
			t.Errorf("upload of %s: %d bytes, said %d", name, len(content), size)
		}
		uploaded = append(uploaded, name+" "+mediaType)
		return "https://aviary.example.com/v1/files/" + name, nil
	}
	text := "1: @a.png.\n2: @docs/my\\ notes.txt\n3: @big.pdf @missing @docs and @a.png again"
	parts, err := partsOf(context.Background(), text, dir, upload)
	if err != nil {
		t.Fatal(err)
	}
	var shown []string
	for _, part := range parts {
		switch content := part.Content.(type) {
		case a2a.Text:
			shown = append(shown, "text "+string(content))
		case a2a.Raw:
			shown = append(shown, "raw "+part.Filename+" "+part.MediaType+" "+string(content))
		case a2a.URL:
			shown = append(shown, "url "+string(content)+" "+part.Filename)
		}
	}
	want := []string{
		"text 1: @a.png", "raw a.png image/png " + png,
		"text .\n2: @docs/my\\ notes.txt", "url https://aviary.example.com/v1/files/my notes.txt my notes.txt",
		"text \n3: @big.pdf", "url https://aviary.example.com/v1/files/big.pdf big.pdf",
		"text  @missing @docs and @a.png again",
	}
	if strings.Join(shown, "|") != strings.Join(want, "|") {
		t.Errorf("the parts are\n%s\nwant\n%s", strings.Join(shown, "\n"), strings.Join(want, "\n"))
	}
	if strings.Join(uploaded, "|") != "my notes.txt text/plain|big.pdf application/pdf" {
		t.Errorf("uploaded %q", uploaded)
	}
	// A message that mentions no file is its text.
	if parts, err := partsOf(context.Background(), "hello @nothing", dir, upload); err != nil || len(parts) != 1 || parts[0].Text() != "hello @nothing" {
		t.Errorf("the parts of a message without files = %v, %v", parts, err)
	}
}

// The paths that complete a mention are those in its folder that begin with
// what it has after the folder, folders first.
func TestPathChoices(t *testing.T) {
	dir := folder(t, map[string]string{"Docs/a.txt": "", "dist/b": "", "data.csv": "", "deep space.txt": "", ".hidden": "", "x.go": ""})
	names := func(choices []pathChoice) string {
		var got []string
		for _, choice := range choices {
			got = append(got, choice.path)
		}
		return strings.Join(got, " ")
	}
	for typed, want := range map[string]string{
		"":      `dist/ Docs/ data.csv deep\ space.txt x.go`,
		"d":     `dist/ Docs/ data.csv deep\ space.txt`,
		"do":    `Docs/`,
		"Docs/": `Docs/a.txt`,
		".":     `.hidden`,
		"nope/": ``,
	} {
		if got := names(pathChoices(dir, typed)); got != want {
			t.Errorf("the choices for %q = %q, want %q", typed, got, want)
		}
	}
}

// Typing "@" in the input lists the files and folders to mention: tab or
// enter goes into a folder and takes a file, and esc hides the list until
// the mention changes.
func TestTheInputCompletesMentions(t *testing.T) {
	dir := folder(t, map[string]string{"docs/notes.txt": "", "docs/plan.md": "", "readme.md": ""})
	s := newChat(&env{ctx: t.Context(), dir: dir}, v1.Space{}, v1.Agent{}, v1.Session{ID: "s1"})
	s.input.Focus()
	s.resize(80, 30)
	typing := func(text string) {
		for _, r := range text {
			s.key(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
	typing("read @")
	if got := ansi.Strip(s.bottom(80)); !strings.Contains(got, "docs/") || !strings.Contains(got, "readme.md") {
		t.Fatalf("the input shows\n%s\nwant the folder's files", got)
	}
	s.key(tea.KeyPressMsg{Code: tea.KeyTab})
	if got := s.input.Value(); got != "read @docs/" {
		t.Fatalf("tab on a folder makes %q", got)
	}
	s.key(tea.KeyPressMsg{Code: tea.KeyDown})
	s.key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := s.input.Value(); got != "read @docs/plan.md " || len(s.choices()) != 0 {
		t.Fatalf("enter on a file makes %q, with choices %v", got, s.choices())
	}
	typing("@r")
	s.key(tea.KeyPressMsg{Code: tea.KeyEscape})
	if len(s.choices()) != 0 || s.input.Value() != "read @docs/plan.md @r" {
		t.Fatalf("esc leaves %q, with choices %v", s.input.Value(), s.choices())
	}
	typing("e")
	if choices := s.choices(); len(choices) != 1 || choices[0].name != "readme.md" {
		t.Fatalf("typing after esc shows %v", choices)
	}
}

// A message with mentions goes to the agent with the files in place, once
// the files that it names are uploaded.
func TestSendingFiles(t *testing.T) {
	dir := folder(t, map[string]string{"a.png": "\x89PNG\r\n\x1a\n", "notes.txt": "to do"})
	responses := map[string]any{"POST /v1/agents/a1/files": v1.File{ID: "f1", URL: "https://aviary.example.com/v1/files/f1", Name: "notes.txt"}}
	fake, api := serve(t, responses)
	s := newChat(&env{ctx: t.Context(), api: api, dir: dir}, v1.Space{}, v1.Agent{ID: "a1"}, v1.Session{ID: "s1"})
	agent := newFakeAgent(nil)
	s.remote = agent
	s.input.SetValue("compare @a.png with @notes.txt")
	s.key(tea.KeyPressMsg{Code: tea.KeyEnter})
	deadline := time.Now().Add(5 * time.Second)
	for len(agent.messages()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	sent := agent.messages()
	if len(sent) != 1 {
		t.Fatal("no message was sent")
	}
	parts := sent[0].Parts
	if len(parts) != 4 || parts[0].Text() != "compare @a.png" || !bytes.Equal(parts[1].Content.(a2a.Raw), []byte("\x89PNG\r\n\x1a\n")) ||
		parts[2].Text() != " with @notes.txt" || parts[3].Content != a2a.URL("https://aviary.example.com/v1/files/f1") {
		t.Errorf("the message's parts = %+v", parts)
	}
	if body := fake.body("POST /v1/agents/a1/files"); body != "to do" {
		t.Errorf("uploaded %q, want the file", body)
	}
	if said, others := textOf(sent[0]); said != "compare @a.png with @notes.txt" || len(others) != 0 {
		t.Errorf("the message shows as %q and %v, want what was typed", said, others)
	}
}
