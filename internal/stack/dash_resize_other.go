//go:build !unix

package stack

import "os"

func notifyWindowResize(_ chan<- os.Signal) func() {
	return func() {}
}
