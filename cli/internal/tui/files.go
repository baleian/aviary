package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"sigs.k8s.io/yaml"
)

// filePicker picks a file, from the folder in which aviary runs: it lists
// the folders and files of a folder, typing narrows the list, enter opens a
// folder or picks a file, and backspace with nothing typed goes up a folder.
type filePicker struct {
	// what says what file to pick.
	what string
	// start is the folder where the picker began, which paths are shown
	// relative to.
	start  string
	dir    string
	all    []os.DirEntry
	shown  []os.DirEntry
	filter string
	list   list
	err    error
	pick   func(path string) tea.Cmd
}

func newFilePicker(what string, pick func(path string) tea.Cmd) *filePicker {
	dir, err := os.Getwd()
	return &filePicker{what: what, start: dir, dir: dir, err: err, pick: pick}
}

func (f *filePicker) title() string { return "@ " + f.what }

func (f *filePicker) init() tea.Cmd {
	f.read()
	return nil
}

func (f *filePicker) capturing() bool { return true }

// read reads the folder, its folders first.
func (f *filePicker) read() {
	entries, err := os.ReadDir(f.dir)
	f.err = err
	slices.SortStableFunc(entries, func(a, b os.DirEntry) int {
		if a.IsDir() != b.IsDir() {
			if a.IsDir() {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name(), b.Name())
	})
	f.all = entries
	f.narrow()
}

// narrow shows the entries whose names have what was typed. Hidden ones are
// shown only to a filter that begins with a dot.
func (f *filePicker) narrow() {
	f.shown = nil
	var rows []string
	for _, entry := range f.all {
		name := entry.Name()
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(f.filter, ".") {
			continue
		}
		if !strings.Contains(strings.ToLower(name), strings.ToLower(f.filter)) {
			continue
		}
		f.shown = append(f.shown, entry)
		if entry.IsDir() {
			rows = append(rows, titleStyle.Render(name+"/"))
		} else {
			rows = append(rows, name)
		}
	}
	f.list.set(rows)
}

func (f *filePicker) update(msg tea.Msg) tea.Cmd {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	switch key.String() {
	case "esc":
		return back
	case "up", "down", "pgup", "pgdown":
		f.list.key(key)
	case "enter", "tab":
		if len(f.shown) == 0 {
			return nil
		}
		entry := f.shown[f.list.cursor]
		path := filepath.Join(f.dir, entry.Name())
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			f.dir, f.filter, f.list.cursor = path, "", 0
			f.read()
			return nil
		}
		return f.pick(path)
	case "backspace":
		if f.filter == "" {
			f.dir, f.list.cursor = filepath.Dir(f.dir), 0
			f.read()
			return nil
		}
		runes := []rune(f.filter)
		f.filter = string(runes[:len(runes)-1])
		f.list.cursor = 0
		f.narrow()
	default:
		if key.Text != "" {
			f.filter += key.Text
			f.list.cursor = 0
			f.narrow()
		}
	}
	return nil
}

func (f *filePicker) view(width, height int) string {
	dir, err := filepath.Rel(f.start, f.dir)
	if err != nil || strings.HasPrefix(dir, "..") {
		dir = f.dir
	}
	lines := []string{" " + keyStyle.Render("@") + " " + mutedStyle.Render(dir+string(filepath.Separator)) + f.filter + titleStyle.Render("▏"), ""}
	switch {
	case f.err != nil:
		lines = append(lines, " "+errorStyle.Render(f.err.Error()))
	case len(f.shown) == 0:
		lines = append(lines, " "+mutedStyle.Render("Nothing here has "+f.filter+"."))
	default:
		lines = append(lines, f.list.view(width-1, height-4))
	}
	return strings.Join(lines, "\n")
}

func (f *filePicker) hints() []hint {
	return []hint{{"type", "narrow"}, {"enter", "open or pick"}, {"backspace", "up a folder"}, {"esc", "cancel"}}
}

// decodeFile reads a resource from a file of YAML or JSON, whose fields must
// all be the resource's.
func decodeFile(path string, into any) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return yaml.UnmarshalStrict(content, into)
}
