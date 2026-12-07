//go:build unix

package shell

import (
	"os"
	"os/signal"
	"syscall"
)

// watchResizes calls measure each time the terminal changes its size, until
// the function that it returns stops it.
func watchResizes(measure func()) func() {
	changed := make(chan os.Signal, 1)
	signal.Notify(changed, syscall.SIGWINCH)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-changed:
				measure()
			case <-done:
				return
			}
		}
	}()
	return func() {
		signal.Stop(changed)
		close(done)
	}
}
