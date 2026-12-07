//go:build !unix

package shell

import "time"

// watchResizes calls measure four times a second, as this system does not
// signal that the terminal changes its size, until the function that it
// returns stops it.
func watchResizes(measure func()) func() {
	ticker := time.NewTicker(250 * time.Millisecond)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ticker.C:
				measure()
			case <-done:
				return
			}
		}
	}()
	return func() {
		ticker.Stop()
		close(done)
	}
}
