package events

const (
	// windowBytes is about how much of a turn's outputs its log keeps. A
	// reader that falls further behind reads the saved record instead.
	windowBytes = 4 << 20
	partBytes   = windowBytes / 32
	// entryBytes is about what a log needs for an output beside its data.
	entryBytes = 200
)

// A Window tells a turn's log which outputs are too old to keep. Only the
// writer sees them all, so it counts. A writer that takes over counts anew,
// and leaves what is there until its own outputs fill the window.
type Window struct {
	parts []part
	bytes int
	keep  uint64
}

// A part is a run of outputs, which leaves the window as one.
type part struct {
	first uint64
	bytes int
}

// Add returns the first output that the log keeps once it has this one, or 0
// if it keeps them all.
func (w *Window) Add(output Output) uint64 {
	last := len(w.parts) - 1
	if last < 0 || w.parts[last].bytes >= partBytes {
		w.parts = append(w.parts, part{first: output.Seq})
		last++
	}
	size := len(output.Data) + entryBytes
	w.parts[last].bytes += size
	w.bytes += size
	for w.bytes-w.parts[0].bytes >= windowBytes {
		w.bytes -= w.parts[0].bytes
		w.parts = w.parts[1:]
		w.keep = w.parts[0].first
	}
	return w.keep
}
