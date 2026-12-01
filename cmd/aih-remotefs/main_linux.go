//go:build linux

// aih-remotefs is an isolated Phase 2 mount helper. A production supervisor
// must own its lifecycle and credentials; the AGY process receives neither.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
	api "github.com/madou1217/ai_home/internal/adapters/workspaceconnectorapi"
)

func run() error {
	endpoint := flag.String("endpoint", "http://127.0.0.1:8080", "local Server endpoint")
	workspace := flag.String("workspace", "", "enrolled workspace ID")
	mountpoint := flag.String("mount", "", "existing empty mount directory")
	broker := flag.String("broker", "", "private WSL authority broker endpoint")
	brokerPin := flag.String("broker-pin", "", "pinned ephemeral WSL broker certificate digest")
	execution := flag.Bool("execution", false, "mount the authority view executable for a mandatory Bubblewrap sandbox")
	flag.Parse()
	if *broker != "" {
		return runBrokerMount(*broker, *brokerPin, *workspace, *mountpoint, *execution)
	}
	u, err := url.Parse(*endpoint)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil {
		return errors.New("phase 2 helper requires a loopback HTTP endpoint")
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return errors.New("management credential must be supplied over stdin, terminated by newline")
	}
	client, err := api.New(&http.Client{Timeout: 35 * time.Second}, api.Config{BaseURL: *endpoint, ManagementKey: strings.TrimSpace(line)})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server, err := remotefsmount.Mount(ctx, client, *workspace, *mountpoint)
	if err != nil {
		return err
	}
	fmt.Println("REMOTEFS_READY")
	done := make(chan struct{})
	go func() { server.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return server.Unmount()
	}
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
