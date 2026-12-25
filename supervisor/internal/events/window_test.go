package events

import (
	"strings"
	"testing"
)

// The log keeps about the window, whatever the size of the outputs, and never
// less than that.
func TestWindow(t *testing.T) {
	for _, size := range []int{0, 40, 60 << 10, partBytes, 1 << 20, 6 << 20} {
		var w Window
		data := strings.Repeat("x", size)
		each := size + entryBytes
		var keep uint64
		last := uint64(3 * windowBytes / each)
		if last < 20 {
			last = 20
		}
		for seq := uint64(1); seq <= last; seq++ {
			next := w.Add(Output{Seq: seq, Data: data})
			if next < keep {
				t.Fatalf("outputs of %d bytes: kept from %d, then from %d", size, keep, next)
			}
			keep = next
			if kept := int(seq-max(keep, 1)+1) * each; keep != 0 && kept < windowBytes || kept > windowBytes+2*max(each, partBytes) {
				t.Fatalf("outputs of %d bytes: kept %d bytes at %d", size, kept, seq)
			}
		}
		if keep == 0 || len(w.parts) > windowBytes/partBytes+2 {
			t.Fatalf("outputs of %d bytes: kept from %d in %d parts", size, keep, len(w.parts))
		}
	}
}
