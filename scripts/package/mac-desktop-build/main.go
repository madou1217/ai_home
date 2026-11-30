// Command mac-desktop-build produces a signed native app on a macOS build runner.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/madou1217/ai_home/internal/runtime/desktopbuild"
	"os"
)

func main() {
	root := flag.String("repo", "", "source root")
	home := flag.String("home", "", "isolated output cache")
	arch := flag.String("arch", "", "target architecture")
	flag.Parse()
	spec, e := desktopbuild.Build(context.Background(), desktopbuild.Options{AIHomeDir: *home, RepoRoot: *root, Arch: *arch, Platform: "darwin", Mode: "helper"})
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	raw, _ := json.Marshal(struct {
		Wrapper    string
		Executable string
	}{spec.File, spec.Args[0]})
	fmt.Println(string(raw))
}
