//go:build linux

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remotefsmount"
)

func runBrokerMount(endpoint, certificatePin, workspace, mountpoint string, execution bool) error {
	if !execution || workspace == "" || mountpoint == "" {
		return errors.New("WSL authority broker mode requires workspace, mountpoint and --execution")
	}
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil {
		return errors.New("WSL broker credential must arrive over the private stdin pipe")
	}
	token := strings.TrimSpace(line)
	client, err := newBrokerClient(endpoint, workspace, token, certificatePin)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		// The Windows authority owns this pipe. EOF or unexpected extra input
		// retires the FUSE lease and unmounts the view.
		_, _ = reader.ReadByte()
		stop()
	}()
	status := &remotefsmount.WatchStatus{}
	server, lease, err := remotefsmount.MountManagedExecutionWithWatch(ctx, client, workspace, mountpoint, status)
	if err != nil {
		return err
	}
	serverDone := make(chan struct{})
	go func() {
		server.Wait()
		close(serverDone)
	}()
	healthPath := mountpoint + ".health"
	if err = writeMountHealth(healthPath, workspace, "running"); err != nil {
		stop()
		unmountErr := server.Unmount()
		select {
		case <-serverDone:
		case <-time.After(10 * time.Second):
			unmountErr = errors.Join(unmountErr, errors.New("WSL FUSE server did not stop after failed health publication"))
		}
		<-lease.Done
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return errors.Join(errors.New("cannot establish WSL authority health receipt"), unmountErr, lease.WaitClosed(closeCtx))
	}
	healthDone := make(chan struct{})
	go func() {
		defer close(healthDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				_ = writeMountHealth(healthPath, workspace, "stopped")
				return
			case <-lease.Done:
				_ = writeMountHealth(healthPath, workspace, "stopped")
				return
			case <-serverDone:
				_ = writeMountHealth(healthPath, workspace, "stopped")
				return
			case <-ticker.C:
				if writeMountHealth(healthPath, workspace, "running") != nil {
					stop()
					return
				}
			}
		}
	}()
	fmt.Println("REMOTEFS_READY")
	shutdown := func() error {
		stop()
		var shutdownErr error
		select {
		case <-serverDone:
		default:
			shutdownErr = server.Unmount()
		}
		select {
		case <-serverDone:
		case <-time.After(10 * time.Second):
			shutdownErr = errors.Join(shutdownErr, errors.New("WSL FUSE server did not confirm unmount"))
		}
		<-lease.Done
		<-healthDone
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return errors.Join(shutdownErr, lease.WaitClosed(closeCtx))
	}
	select {
	case <-lease.Done:
		return shutdown()
	case <-ctx.Done():
		return shutdown()
	case <-serverDone:
		return shutdown()
	}
}

type mountHealthReceipt struct {
	Version     int    `json:"version"`
	WorkspaceID string `json:"workspace_id"`
	State       string `json:"state"`
	UpdatedAt   int64  `json:"updated_at"`
}

func writeMountHealth(name, workspace, state string) error {
	if workspace == "" || (state != "running" && state != "stopped") {
		return errors.New("invalid mount health")
	}
	dir := filepath.Dir(name)
	tmp := name + ".tmp-" + strconv.Itoa(os.Getpid())
	fd, err := syscall.Open(tmp, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), tmp)
	receipt := mountHealthReceipt{Version: 3, WorkspaceID: workspace, State: state, UpdatedAt: time.Now().UnixMilli()}
	err = json.NewEncoder(f).Encode(receipt)
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err = os.Rename(tmp, name); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
