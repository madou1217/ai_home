package main

import (
	"encoding/json"
	"errors"
	"flag"
	"path/filepath"

	"github.com/madou1217/ai_home/internal/adapters/remotefs"
)

// Diagnostic does not need a Server profile, enrollment code or journal
// creation. It can be run inside WSL itself before enrolling the authority.
func runWorkspaceStorage(args []string, runtime commandRuntime) error {
	flags := flag.NewFlagSet("workspace storage", flag.ContinueOnError)
	ofFlagUsage(flags, "")
	flags.SetOutput(runtime.stderr)
	jsonOutput := flags.Bool("json", false, "emit JSON")
	root := flags.String("root", "", "existing native authority directory")
	state := flags.String("state-dir", "", "existing private state directory outside authority")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *root == "" || *state == "" {
		return errors.New("usage: aih workspace storage --root DIR --state-dir PRIVATE_DIR")
	}
	r, err := filepath.Abs(*root)
	if err != nil {
		return err
	}
	r, err = filepath.EvalSymlinks(r)
	if err != nil {
		return err
	}
	s, err := validateNativeState(r, *state)
	if err != nil {
		return err
	}
	profile, err := remotefs.InspectNativeStorage(r, s)
	if err != nil {
		return err
	}
	if !*jsonOutput && renderWorkspaceStorageHUD(runtime, profile) {
		return nil
	}
	enc := json.NewEncoder(runtime.stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(profile)
}
