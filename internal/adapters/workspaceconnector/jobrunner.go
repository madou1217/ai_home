package workspaceconnector

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/remoteconnector"
)

// RunJobRunner executes one spooled job. The connector starts it detached, so
// the job survives the connector process; the runner owns the shell process,
// enforces the timeout and records the final status for later watch calls.
func RunJobRunner(dir string) error {
	meta, err := readJSONMeta(filepath.Join(dir, "meta.json"))
	if err != nil || (strings.TrimSpace(meta.Command) == "" && strings.TrimSpace(meta.Executable) == "") || strings.TrimSpace(meta.Cwd) == "" {
		return errors.New("job metadata is unavailable")
	}
	structured := meta.Executable != ""
	if meta.ControlVersion < 0 || meta.ControlVersion > 1 {
		return errors.New("unsupported job control version")
	}
	if meta.RunnerProtocolVersion < 0 || meta.RunnerProtocolVersion > 2 {
		return errors.New("unsupported runner lease protocol")
	}
	owned := structured || meta.ControlVersion == 1
	// New spools carry a persistent OS lock file. Acquiring it before the
	// runner claim closes the startup/recovery race; legacy spools remain
	// readable without the new lease protocol.
	releaseLease, leaseErr := acquireRunnerLease(dir, meta.RunnerProtocolVersion >= 1)
	if leaseErr != nil {
		return leaseErr
	}
	if releaseLease != nil {
		defer releaseLease()
	}
	if owned {
		if !validJobID(meta.ID) || filepath.Base(dir) != meta.ID || !filepath.IsAbs(dir) {
			return errors.New("invalid structured runner scope")
		}
		if err = claimStructuredRunner(dir); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteconnector.JobTimeout(meta.TimeoutMS))
	defer cancel()
	var interrupted atomic.Bool
	// A signal or durable cancellation marker cancels the command context.
	// It never reads process.Process concurrently with Start.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(signals)
	stop := make(chan struct{})
	watcherDone := make(chan struct{})
	defer func() { close(stop); <-watcherDone }()
	requested := func() bool {
		if !owned {
			return false
		}
		// Refuse to launch on an unreadable or malformed cancellation marker:
		// the private spool is an explicit part of the authority boundary.
		pending, err := structuredCancellation(dir)
		return pending || err != nil
	}
	if requested() {
		interrupted.Store(true)
		cancel()
	}
	go func() {
		defer close(watcherDone)
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-signals:
				interrupted.Store(true)
				cancel()
				return
			case <-tick.C:
				if requested() {
					interrupted.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	pidPath := filepath.Join(dir, "runner.pid")
	if err = os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		return errors.New("job state directory is not writable")
	}
	defer os.Remove(pidPath)
	stopHeartbeat := startJobHeartbeat(dir)
	defer stopHeartbeat()
	publish := func(status jobStatus) error {
		if owned {
			return publishStructuredStatus(dir, status)
		}
		return writeJSONFile(filepath.Join(dir, "status.json"), status)
	}
	if meta.Backend == "wsl" {
		return runWSLJobRunner(ctx, meta, dir, &interrupted)
	}
	if meta.Backend != "" {
		return errors.New("unsupported job execution backend")
	}
	familyProof := nativeCommandFamilyProof || meta.RunnerProtocolVersion == 2
	fail := func(started int64) error {
		state := remoteconnector.JobFailed
		if interrupted.Load() {
			state = remoteconnector.JobInterrupted
		} else if ctx.Err() == context.DeadlineExceeded {
			state = remoteconnector.JobTimedOut
		}
		return publish(jobStatus{FamilyConfirmed: familyProof, State: state, ExitCode: -1, StartedAt: started, EndedAt: time.Now().UnixMilli()})
	}
	if ctx.Err() != nil {
		return fail(0)
	}
	stdout, err := newSpoolWriter(filepath.Join(dir, "stdout.log"))
	if err != nil {
		return fail(0)
	}
	stderr, err := newSpoolWriter(filepath.Join(dir, "stderr.log"))
	if err != nil {
		_ = stdout.Close()
		return fail(0)
	}
	closed := false
	defer func() {
		if !closed {
			_ = stdout.Close()
			_ = stderr.Close()
		}
	}()
	var process *exec.Cmd
	if meta.IsolationRoot != "" || meta.IsolationIdentity != "" {
		process, err = isolatedRemoteCommand(ctx, meta, dir)
		if err != nil {
			_, _ = stderr.Write([]byte("isolated command rejected: " + err.Error()))
			_ = stdout.Close()
			_ = stderr.Close()
			closed = true
			return fail(0)
		}
	} else if structured {
		process = exec.CommandContext(ctx, meta.Executable, meta.Args...)
	} else {
		shell, args := commandShell(meta.Command)
		process = exec.CommandContext(ctx, shell, args...)
	}
	if meta.IsolationRoot == "" {
		process.Dir = meta.Cwd
	}
	process.Stdout = stdout
	process.Stderr = stderr
	process.WaitDelay = commandKillGrace
	configureCommand(process)
	startedAt := time.Now().UnixMilli()
	if requested() {
		interrupted.Store(true)
		cancel()
	}
	completion := runJobCommandProcess(ctx, process, meta.ID, dir)
	// Do not allow an unobserved short write or failed fsync to masquerade
	// as a complete successful transcript.
	outputErr := errors.Join(stdout.err, stderr.err, stdout.Sync(), stderr.Sync(), stdout.Close(), stderr.Close())
	closed = true
	// The Windows native runner proves that the entire owned Job Object
	// is empty. If proof fails, preserve the spool without terminal status.
	if !completion.Confirmed {
		return errors.Join(errCommandTerminationUnconfirmed, completion.Err, outputErr)
	}
	if !completion.Started {
		return fail(startedAt)
	}
	state, exitCode := remoteconnector.JobExited, completion.ExitCode
	switch {
	case interrupted.Load():
		state, exitCode = remoteconnector.JobInterrupted, -1
	case ctx.Err() == context.DeadlineExceeded:
		state, exitCode = remoteconnector.JobTimedOut, -1
	case outputErr != nil:
		state, exitCode = remoteconnector.JobFailed, -1
	case completion.Err != nil:
		state, exitCode = remoteconnector.JobFailed, -1
	}
	return publish(jobStatus{FamilyConfirmed: familyProof, State: state, ExitCode: exitCode, StartedAt: startedAt, EndedAt: time.Now().UnixMilli(), StdoutBytes: stdout.Stored(), StderrBytes: stderr.Stored(), StdoutTruncated: stdout.Truncated(), StderrTruncated: stderr.Truncated()})
}

func startJobHeartbeat(dir string) func() {
	path := filepath.Join(dir, "heartbeat")
	touch := func() {
		now := time.Now()
		_ = os.Chtimes(path, now, now)
	}
	_ = os.WriteFile(path, nil, 0o600)
	touch()
	stop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				touch()
			}
		}
	}()
	return func() {
		close(stop)
		touch()
	}
}

// spoolWriter keeps at most jobSpoolBytes of one stream but always drains the
// process pipe, so a chatty command cannot block on a full file.
type spoolWriter struct {
	file      *os.File
	stored    int64
	truncated bool
	err       error
}

func newSpoolWriter(path string) (*spoolWriter, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &spoolWriter{file: file}, nil
}

func (writer *spoolWriter) Write(chunk []byte) (int, error) {
	remaining := int64(jobSpoolBytes) - writer.stored
	if remaining <= 0 {
		if len(chunk) > 0 {
			writer.truncated = true
		}
		return len(chunk), nil
	}
	head := chunk
	if int64(len(head)) > remaining {
		head = head[:remaining]
		writer.truncated = true
	}
	if len(head) > 0 {
		n, err := writer.file.Write(head)
		writer.stored += int64(n)
		if err != nil {
			writer.err = err
			return n, err
		}
		if n != len(head) {
			writer.err = io.ErrShortWrite
			return n, writer.err
		}
	}
	return len(chunk), nil
}

func (writer *spoolWriter) Stored() int64 { return writer.stored }

func (writer *spoolWriter) Truncated() bool { return writer.truncated }

func (writer *spoolWriter) Sync() error  { return writer.file.Sync() }
func (writer *spoolWriter) Close() error { return writer.file.Close() }
