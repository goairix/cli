//go:build !unix

package stack

import (
	"os"
	"sync"
	"time"
)

// notifyWindowResize polls periodically on non-Unix platforms (such as Windows) where SIGWINCH is unavailable.
func notifyWindowResize(ch chan<- os.Signal) func() {
	done := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(300 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				select {
				case ch <- nil:
				default:
				}
			}
		}
	}()
	return func() {
		once.Do(func() { close(done) })
	}
}
