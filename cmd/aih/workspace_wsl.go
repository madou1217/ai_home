package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/wslhost"
)

func runWorkspaceWSL(ctx context.Context, args []string, runtime commandRuntime) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		writeWorkspaceWSLUsage(runtime.stdout)
		return nil
	}
	for _, arg := range args[1:] {
		if isRootHelp(arg) {
			writeWorkspaceWSLUsage(runtime.stdout)
			return nil
		}
	}
	switch strings.ToLower(args[0]) {
	case "list":
		jsonOutput := len(args) == 2 && args[1] == "--json"
		if len(args) != 1 && !jsonOutput {
			return errors.New("usage: aih workspace wsl list [--json]")
		}
		items, err := wslhost.List(ctx)
		if err != nil {
			return err
		}
		if jsonOutput {
			return json.NewEncoder(runtime.stdout).Encode(items)
		}
		if renderWorkspaceWSLListHUD(runtime, items) {
			return nil
		}
		if len(items) == 0 {
			_, _ = fmt.Fprintln(runtime.stdout, "No WSL distributions installed.")
			return nil
		}
		_, _ = fmt.Fprintf(runtime.stdout, "%-28s %-12s %-8s %s\n", "DISTRIBUTION", "STATE", "WSL", "DEFAULT")
		for _, item := range items {
			mark := ""
			if item.Default {
				mark = "*"
			}
			_, _ = fmt.Fprintf(runtime.stdout, "%-28s %-12s %-8d %s\n", item.Name, item.State, item.Version, mark)
		}
		return nil
	case "inspect":
		flags := flag.NewFlagSet("workspace wsl inspect", flag.ContinueOnError)
		ofFlagUsage(flags, "")
		flags.SetOutput(runtime.stderr)
		distribution := flags.String("distribution", "", "exact installed distribution name")
		root := flags.String("root", "", "Windows NTFS workspace root (optional)")
		state := flags.String("state-dir", "", "private Windows state directory (requires --root)")
		jsonOutput := flags.Bool("json", false, "emit JSON")
		if err := flags.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if flags.NArg() != 0 || strings.TrimSpace(*distribution) == "" {
			return errors.New("usage: aih workspace wsl inspect --distribution NAME")
		}
		var info wslhost.RuntimeInfo
		var err error
		if (*root == "") != (*state == "") {
			return errors.New("--root and --state-dir must be supplied together")
		}
		if *root != "" {
			info, err = wslhost.InspectWorkspace(ctx, *distribution, *root, *state)
		} else {
			info, err = wslhost.Inspect(ctx, *distribution)
		}
		if err != nil {
			return err
		}
		if *jsonOutput {
			enc := json.NewEncoder(runtime.stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(info)
		}
		if renderWorkspaceWSLInspectHUD(runtime, info) {
			return nil
		}
		_, _ = fmt.Fprintf(runtime.stdout, "Distribution: %s\nState before inspection: %s\nWSL version: %d\nRuntime: %s\nKernel: %s\nArchitecture: %s\nUser namespaces: %t\nProcess-group control tools trusted: %t\nSystem layout trusted: %t\nBubblewrap: %s\nBubblewrap trusted: %t\nBubblewrap sandbox probe: %t\nWSL execution preflight: %t\nDrvFS verified: %t\nWorkspace Linux path: %s\nState Linux path: %s\nWorkspace filesystem: %s\n", info.Distribution.Name, info.Distribution.State, info.Distribution.Version, info.Runtime, info.KernelRelease, info.Architecture, info.UserNamespaces, info.ProcessGroupControl, info.SystemLayoutTrusted, info.BubblewrapPath, info.BubblewrapTrusted, info.BubblewrapSandbox, info.ExecutionReady, info.DrvFSVerified, info.WorkspaceRootLinux, info.StateDirLinux, info.WorkspaceFilesystem)
		_, _ = fmt.Fprintf(runtime.stdout, "WSL FUSE prerequisites ready: %t\nFUSE device: %t\nWindows interop disabled: %t\nWSL gateway: %s\n", info.ExecutionBoundaryReady, info.FUSEDeviceReady, info.InteropDisabled, info.WSLGateway)
		if info.ExecutionBoundaryBlocker != "" {
			_, _ = fmt.Fprintf(runtime.stdout, "RemoteExec blocker: %s\n", info.ExecutionBoundaryBlocker)
		}
		if info.StartedForInspection {
			_, _ = fmt.Fprintln(runtime.stdout, "Note: this inspection started the previously stopped distribution; it was not automatically terminated.")
		}
		return nil
	default:
		return fmt.Errorf("unknown workspace wsl command: %s", args[0])
	}
}

func writeWorkspaceWSLUsage(output io.Writer) {
	output, helpDone := ofHelpOutput(output)
	defer helpDone()
	_, _ = fmt.Fprintln(output, "  aih workspace wsl list [--json]")
	_, _ = fmt.Fprintln(output, "  aih workspace wsl inspect --distribution NAME [--root DIR --state-dir DIR] [--json]  (starts a stopped distro for read-only preflight)")
}
