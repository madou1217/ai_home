package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/signal"
	"syscall"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// A cursor stream is the supported cross-OS watcher API. A reset is an
// explicit demand to rescan, not a synthesized Linux kernel inotify event.
func runWorkspaceWatch(ctx context.Context, args []string, runtime commandRuntime) error {
	fs := flag.NewFlagSet("workspace watch", flag.ContinueOnError)
	fs.SetOutput(runtime.stderr)
	server := fs.String("server", "", "Server profile")
	workspace := fs.String("workspace-id", "", "native workspace")
	generation := fs.String("generation", "", "previous generation")
	after := fs.Uint64("after", 0, "last processed sequence")
	once := fs.Bool("once", false, "return one response")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *workspace == "" || fs.NArg() != 0 || (*generation == "" && *after != 0) {
		return errors.New("workspace and valid cursor required")
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	client, _, _, err := newWorkspaceClient(ctx, runtime, *server)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(runtime.stdout)
	req := p.MountWatchRequest{Generation: *generation, After: *after, WaitMS: 2000}
	for {
		var result p.MountWatchResult
		err := client.MountRead(ctx, *workspace, p.OperationMountWatch, req, &result)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			// No invisible reconnect or skipped events: consumers must resume
			// with their last acknowledged cursor, or rescan on a reset.
			return err
		}
		if result.Generation == "" {
			return errors.New("invalid watch generation")
		}
		if !result.Reset {
			if result.Generation != req.Generation || result.Sequence < req.After {
				return errors.New("watch cursor discontinuity")
			}
			next := req.After
			for _, e := range result.Events {
				if e.Sequence != next+1 {
					return errors.New("watch event discontinuity")
				}
				next = e.Sequence
			}
			if result.Sequence != next {
				return errors.New("watch sequence mismatch")
			}
		}
		if err := enc.Encode(result); err != nil {
			return err
		}
		if *once {
			return nil
		}
		req.Generation, req.After = result.Generation, result.Sequence
	}
}
