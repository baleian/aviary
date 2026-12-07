package shell

import (
	"os"

	"golang.org/x/term"
)

// Terminal puts the terminal of in into raw mode, so that every key reaches
// the command, and returns the sizes of the terminal of out, beginning with
// the size that it has, and a function that restores the terminal.
func Terminal(in, out *os.File) (<-chan Size, func(), error) {
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return nil, nil, err
	}
	sizes := make(chan Size, 8)
	var last Size
	measure := func() {
		width, height, err := term.GetSize(int(out.Fd()))
		if err != nil || (Size{width, height}) == last {
			return
		}
		select {
		case sizes <- Size{Width: width, Height: height}:
			last = Size{width, height}
		default:
		}
	}
	measure()
	stop := watchResizes(measure)
	return sizes, func() {
		stop()
		_ = term.Restore(int(in.Fd()), state)
	}, nil
}
