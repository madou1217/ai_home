//go:build linux

// This native acceptance bridge invokes the production installer prerequisite.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/madou1217/ai_home/internal/runtime/distributioninstall"
)

func main() {
	if err := distributioninstall.EnsureLauncherSandbox(context.Background(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
