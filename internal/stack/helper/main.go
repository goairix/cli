package main

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/goairix/cli/internal/stack/helper/wire"
)

func main() {
	if len(os.Args) > 1 {
		if len(os.Args) != 4 {
			os.Exit(2)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if challenge(ctx, os.Args[1], os.Args[2], os.Args[3]) != nil {
			os.Exit(1)
		}
		return
	}
	var req wire.Request
	var result wire.Result
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		result.Error = "invalid request"
	} else {
		var err error
		result, err = wire.Execute(context.Background(), req)
		if err != nil {
			result.Error = err.Error()
		}
	}
	if json.NewEncoder(os.Stdout).Encode(result) != nil {
		os.Exit(1)
	}
}
