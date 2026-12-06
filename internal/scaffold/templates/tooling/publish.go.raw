//go:build ignore

// Publish a completed cache directory. Another process may already have published it.
package main

import (
	"fmt"
	"os"
)

func main() {
	if err := os.Rename(os.Args[1], os.Args[2]); err != nil {
		if _, statErr := os.Stat(os.Args[2] + "/checksum"); statErr != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}
