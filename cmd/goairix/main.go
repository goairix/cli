// Command goairix creates and extends Goairix services.
package main

import (
	"context"
	"fmt"
	"github.com/goairix/cli/internal/cli"
	"golang.org/x/term"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	root, err := os.Getwd()
	if err == nil {
		err = cli.Run(ctx, root, os.Args[1:], os.Stdin, os.Stdout, term.IsTerminal(int(os.Stdin.Fd())))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
