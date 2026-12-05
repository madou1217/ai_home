package workspaceconnector

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	serverconnector "github.com/madou1217/ai_home/internal/runtime/workspaceconnector"
	webuiworkspaceconnectorapi "github.com/madou1217/ai_home/internal/transport/http/webuiworkspaceconnectorapi"
)

const connectorHubServerRestartHelperEnv = "AIH_CONNECTOR_HUB_SERVER_RESTART_HELPER"

type connectorHubServerCommand struct {
	Action      string          `json:"action"`
	WorkspaceID string          `json:"workspaceId,omitempty"`
	Operation   string          `json:"operation,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
	TimeoutMS   int             `json:"timeoutMs,omitempty"`
}

type connectorHubServerResponse struct {
	Type           string                    `json:"type"`
	Endpoint       string                    `json:"endpoint,omitempty"`
	EnrollmentCode string                    `json:"enrollmentCode,omitempty"`
	Workspace      serverconnector.Workspace `json:"workspace,omitempty"`
	Found          bool                      `json:"found,omitempty"`
	Result         json.RawMessage           `json:"result,omitempty"`
	ErrorCode      string                    `json:"errorCode,omitempty"`
	Error          string                    `json:"error,omitempty"`
}

type connectorHubServerChild struct {
	cmd            *exec.Cmd
	stdin          io.WriteCloser
	lines          chan string
	done           chan error
	stderr         syncBuffer
	requestMu      sync.Mutex
	waited         bool
	endpoint       string
	enrollmentCode string
}

// syncBuffer is only read after the child has exited; the mutex also keeps
// failure diagnostics safe if a timeout races the final stderr write.
type syncBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (buffer *syncBuffer) Write(data []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	buffer.b = append(buffer.b, data...)
	return len(data), nil
}

func (buffer *syncBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return string(buffer.b)
}

func startConnectorHubServerChild(t *testing.T, databasePath string, initial bool) *connectorHubServerChild {
	t.Helper()
	child := &connectorHubServerChild{lines: make(chan string, 8), done: make(chan error, 1)}
	child.cmd = exec.Command(os.Args[0], "-test.run=^TestConnectorHubServerRestartHelper$")
	child.cmd.Env = append(os.Environ(),
		connectorHubServerRestartHelperEnv+"=1",
		"AIH_CONNECTOR_HUB_SERVER_ADDR=127.0.0.1:0",
		"AIH_CONNECTOR_HUB_SERVER_DB="+databasePath,
		"AIH_CONNECTOR_HUB_SERVER_INITIAL="+boolString(initial),
	)
	stdout, err := child.cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("server helper stdout pipe: %v", err)
	}
	child.stdin, err = child.cmd.StdinPipe()
	if err != nil {
		t.Fatalf("server helper stdin pipe: %v", err)
	}
	child.cmd.Stderr = &child.stderr
	if err = child.cmd.Start(); err != nil {
		t.Fatalf("start server helper: %v", err)
	}
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			child.lines <- scanner.Text()
		}
		close(child.lines)
	}()
	go func() { child.done <- child.cmd.Wait() }()
	t.Cleanup(child.stop)
	ready, err := child.next(10 * time.Second)
	if err != nil {
		t.Fatalf("server helper readiness: %v; stderr: %s", err, child.stderr.String())
	}
	if ready.Type != "ready" || ready.Endpoint == "" {
		t.Fatalf("invalid server helper readiness: %+v", ready)
	}
	child.endpoint = ready.Endpoint
	child.enrollmentCode = ready.EnrollmentCode
	return child
}

func (child *connectorHubServerChild) next(timeout time.Duration) (connectorHubServerResponse, error) {
	if child == nil {
		return connectorHubServerResponse{}, fmt.Errorf("server helper is nil")
	}
	select {
	case line, ok := <-child.lines:
		if !ok {
			return connectorHubServerResponse{}, fmt.Errorf("server helper stdout closed: %s", child.stderr.String())
		}
		var response connectorHubServerResponse
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			return connectorHubServerResponse{}, fmt.Errorf("decode server helper response %q: %w", line, err)
		}
		return response, nil
	case <-time.After(timeout):
		return connectorHubServerResponse{}, fmt.Errorf("server helper response timed out after %s", timeout)
	}
}

func (child *connectorHubServerChild) request(command connectorHubServerCommand, timeout time.Duration) (connectorHubServerResponse, error) {
	if child == nil || child.waited {
		return connectorHubServerResponse{}, fmt.Errorf("server helper is not running")
	}
	child.requestMu.Lock()
	defer child.requestMu.Unlock()
	encoded, err := json.Marshal(command)
	if err != nil {
		return connectorHubServerResponse{}, err
	}
	if _, err = fmt.Fprintf(child.stdin, "%s\n", encoded); err != nil {
		return connectorHubServerResponse{}, fmt.Errorf("send server helper command: %w", err)
	}
	return child.next(timeout)
}

func (child *connectorHubServerChild) kill() {
	if child == nil || child.waited {
		return
	}
	_ = child.cmd.Process.Kill()
	<-child.done
	child.waited = true
}

func (child *connectorHubServerChild) wait(timeout time.Duration) error {
	if child == nil || child.waited {
		return nil
	}
	select {
	case err := <-child.done:
		child.waited = true
		return err
	case <-time.After(timeout):
		_ = child.cmd.Process.Kill()
		err := <-child.done
		child.waited = true
		return fmt.Errorf("server helper did not exit within %s: %v; stderr: %s", timeout, err, child.stderr.String())
	}
}

func (child *connectorHubServerChild) stop() {
	if child == nil || child.waited {
		return
	}
	child.kill()
}

func (child *connectorHubServerChild) shutdown(t *testing.T) {
	t.Helper()
	response, err := child.request(connectorHubServerCommand{Action: "shutdown"}, 5*time.Second)
	if err != nil {
		t.Fatalf("shutdown server helper: %v", err)
	}
	if response.Type != "stopped" {
		t.Fatalf("server helper shutdown response: %+v", response)
	}
	if err = child.wait(5 * time.Second); err != nil {
		t.Fatalf("wait for server helper shutdown: %v", err)
	}
}

func (child *connectorHubServerChild) waitOnline(t *testing.T, timeout time.Duration) serverconnector.Workspace {
	t.Helper()
	response, err := child.request(connectorHubServerCommand{Action: "wait_online", TimeoutMS: int(timeout / time.Millisecond)}, timeout+time.Second)
	if err != nil {
		t.Fatalf("wait for connector online: %v", err)
	}
	if response.Type != "workspace" || response.Workspace.ID == "" {
		t.Fatalf("connector did not become online: %+v", response)
	}
	return response.Workspace
}

func connectorHubServerCall[T any](t *testing.T, child *connectorHubServerChild, workspaceID, operation string, payload any) T {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	response, err := child.request(connectorHubServerCommand{
		Action: "call", WorkspaceID: workspaceID, Operation: operation,
		Payload: encoded, TimeoutMS: 5000,
	}, 7*time.Second)
	if err == nil && response.Type == "call_started" {
		response, err = child.next(7 * time.Second)
	}
	if err != nil {
		t.Fatalf("server RPC %s: %v", operation, err)
	}
	if response.Type != "result" {
		t.Fatalf("server RPC %s returned unexpected response type %q", operation, response.Type)
	}
	if response.ErrorCode != "" {
		t.Fatalf("server RPC %s failed: %s (%s)", operation, response.Error, response.ErrorCode)
	}
	var result T
	if err = json.Unmarshal(response.Result, &result); err != nil {
		t.Fatalf("server RPC %s response decode: %v; payload: %s", operation, err, response.Result)
	}
	return result
}

func TestConnectorHubServerRestartHelper(t *testing.T) {
	if os.Getenv(connectorHubServerRestartHelperEnv) != "1" {
		return
	}
	if err := runConnectorHubServerRestartHelper(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(0)
}

func runConnectorHubServerRestartHelper() error {
	ctx := context.Background()
	databasePath := os.Getenv("AIH_CONNECTOR_HUB_SERVER_DB")
	address := os.Getenv("AIH_CONNECTOR_HUB_SERVER_ADDR")
	if databasePath == "" || address == "" {
		return fmt.Errorf("server helper database and listen address are required")
	}
	store, err := serverconnector.NewStore(databasePath)
	if err != nil {
		return err
	}
	hub := serverconnector.NewHub()
	handler, err := webuiworkspaceconnectorapi.NewHandler(webuiworkspaceconnectorapi.Dependencies{
		Authorizer: connectorHubTestAuthorizer{}, Store: store, Hub: hub,
	})
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()

	response := connectorHubServerResponse{Type: "ready", Endpoint: "http://" + listener.Addr().String()}
	if os.Getenv("AIH_CONNECTOR_HUB_SERVER_INITIAL") == "1" {
		enrollment, createErr := store.CreateExperimentalWriteEnrollment(ctx, "server-restart-response-loss", 5*time.Minute)
		if createErr != nil {
			_ = server.Close()
			return createErr
		}
		response.EnrollmentCode = enrollment.Code
	}
	if err = json.NewEncoder(os.Stdout).Encode(response); err != nil {
		_ = server.Close()
		return err
	}

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var command connectorHubServerCommand
		if err = json.Unmarshal(scanner.Bytes(), &command); err != nil {
			_ = json.NewEncoder(os.Stdout).Encode(connectorHubServerResponse{Type: "error", Error: err.Error()})
			continue
		}
		switch command.Action {
		case "wait_online":
			budget := time.Duration(command.TimeoutMS) * time.Millisecond
			if budget <= 0 {
				budget = 10 * time.Second
			}
			deadline := time.Now().Add(budget)
			var found serverconnector.Workspace
			for time.Now().Before(deadline) {
				workspaces, listErr := store.List(ctx)
				if listErr != nil {
					return listErr
				}
				for _, workspace := range workspaces {
					if hub.Online(workspace.ID) {
						found = workspace
						break
					}
				}
				if found.ID != "" {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if found.ID == "" {
				_ = json.NewEncoder(os.Stdout).Encode(connectorHubServerResponse{Type: "error", Error: "connector did not become online"})
				continue
			}
			response = connectorHubServerResponse{Type: "workspace", Workspace: found}
		case "find":
			workspace, found, findErr := store.Find(ctx, command.WorkspaceID)
			if findErr != nil {
				return findErr
			}
			response = connectorHubServerResponse{Type: "workspace", Workspace: workspace, Found: found}
		case "call":
			if err = json.NewEncoder(os.Stdout).Encode(connectorHubServerResponse{Type: "call_started"}); err != nil {
				return err
			}
			timeout := time.Duration(command.TimeoutMS) * time.Millisecond
			if timeout <= 0 {
				timeout = 5 * time.Second
			}
			callCtx, cancel := context.WithTimeout(ctx, timeout)
			result, callErr := hub.CallWithTimeout(callCtx, command.WorkspaceID, command.Operation, command.Payload, timeout)
			cancel()
			response = connectorHubServerResponse{Type: "result", Result: result}
			if callErr != nil {
				response.ErrorCode = p.ErrorCode(callErr)
				response.Error = callErr.Error()
			}
		case "shutdown":
			hub.Close()
			_ = server.Close()
			response = connectorHubServerResponse{Type: "stopped"}
			if err = json.NewEncoder(os.Stdout).Encode(response); err != nil {
				return err
			}
			return nil
		default:
			response = connectorHubServerResponse{Type: "error", Error: "unknown server helper action"}
		}
		if err = json.NewEncoder(os.Stdout).Encode(response); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func TestConnectorHubServerRestartAfterLostMutationResponse(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	base := t.TempDir()
	root, state := newConnectorHubTestDirs(t, base)
	path := filepath.Join(root, "report.txt")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}

	recoverySecretBytes := make([]byte, 32)
	if _, err := rand.Read(recoverySecretBytes); err != nil {
		t.Fatal(err)
	}
	recoverySecret := base64.RawURLEncoding.EncodeToString(recoverySecretBytes)
	databasePath := filepath.Join(base, "aih.db")

	firstServer := startConnectorHubServerChild(t, databasePath, true)
	if firstServer.enrollmentCode == "" {
		t.Fatal("initial server did not issue an enrollment code")
	}
	readyFile := filepath.Join(base, "connector-response-pending")
	releaseFile := filepath.Join(base, "release-connector-exit")
	firstConnector := startConnectorHubChildWithBarrier(t, firstServer.endpoint, root, state, firstServer.enrollmentCode, recoverySecret, false, true, readyFile, releaseFile)
	workspace := firstServer.waitOnline(t, 10*time.Second)
	if workspace.ConnectorID == "" {
		t.Fatal("initial enrollment did not bind a connector identity")
	}

	rootMeta := connectorHubServerCall[p.MountMetadata](t, firstServer, workspace.ID, p.OperationMountLookup, p.MountPathRequest{Path: "."})
	lease := connectorHubServerCall[p.MountLeaseResult](t, firstServer, workspace.ID, p.OperationMountLeaseOpen, p.MountLeaseOpenRequest{
		RequestID: uuid.NewString(), ConnectorID: workspace.ConnectorID, RootIdentity: rootMeta.Identity, Writable: true,
	})
	fileMeta := connectorHubServerCall[p.MountMetadata](t, firstServer, workspace.ID, p.OperationMountLookup, struct {
		p.MountLeaseRef
		p.MountPathRequest
	}{
		MountLeaseRef: p.MountLeaseRef{Lease: lease.Lease}, MountPathRequest: p.MountPathRequest{Path: "report.txt", ParentIdentity: rootMeta.Identity},
	})

	data := []byte("committed-before-server-process-exit")
	expected := fileMeta.Version()
	mutation := p.MutationRequest{
		ID: uuid.NewString(), Operation: p.MutationWrite, Path: "report.txt",
		ParentIdentity: rootMeta.Identity, Expected: &expected, Offset: 0, Data: data,
	}
	payload, err := json.Marshal(struct {
		p.MountLeaseRef
		p.MutationRequest
	}{MountLeaseRef: p.MountLeaseRef{Lease: lease.Lease}, MutationRequest: mutation})
	if err != nil {
		t.Fatal(err)
	}
	started, startErr := firstServer.request(connectorHubServerCommand{
		Action: "call", WorkspaceID: workspace.ID, Operation: p.OperationMountMutate,
		Payload: payload, TimeoutMS: 8000,
	}, 5*time.Second)
	if startErr != nil || started.Type != "call_started" {
		t.Fatalf("dispatch mutation before server exit: response=%+v err=%v", started, startErr)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(readyFile); statErr == nil {
			break
		}
		if exited, exitErr := firstConnector.pollExit(); exited {
			t.Fatalf("connector exited before holding the committed response: %v; output: %s", exitErr, firstConnector.output())
		}
		if err = ctx.Err(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err = os.Stat(readyFile); err != nil {
		t.Fatalf("connector never reached committed-response-pending barrier: %v", err)
	}
	if exited, exitErr := firstConnector.pollExit(); exited {
		t.Fatalf("connector left the response barrier before Server/Hub termination: %v; output: %s", exitErr, firstConnector.output())
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(data) {
		t.Fatalf("file at committed-response-pending barrier = %q, err=%v", got, err)
	}

	// The connector is deliberately blocked after Journal commit and before
	// writing its WebSocket response. Kill the separate process that owns the
	// HTTP endpoint and Hub while that RPC is still pending.
	firstServer.kill()
	if err = os.WriteFile(releaseFile, []byte("exit"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = firstConnector.wait(5 * time.Second); err != nil {
		t.Fatalf("release connector after Server/Hub exit: %v; output: %s", err, firstConnector.output())
	}
	marker := []byte("external-change-after-server-restart")
	if err = os.WriteFile(path, marker, 0600); err != nil {
		t.Fatal(err)
	}

	secondServer := startConnectorHubServerChild(t, databasePath, false)
	secondConnector := startConnectorHubChild(t, secondServer.endpoint, root, state, recoverySecret, recoverySecret, true, false)
	waitedWorkspace := secondServer.waitOnline(t, 10*time.Second)
	if waitedWorkspace.ID != workspace.ID || waitedWorkspace.ConnectorID != workspace.ConnectorID {
		t.Fatalf("workspace identity changed after Server/Hub process restart: before=%+v after=%+v", workspace, waitedWorkspace)
	}
	storedWorkspace, found, err := requestConnectorHubServerWorkspace(secondServer, workspace.ID)
	if err != nil || !found || storedWorkspace.ConnectorID != workspace.ConnectorID {
		t.Fatalf("persisted workspace lookup after restart: found=%v workspace=%+v err=%v", found, storedWorkspace, err)
	}

	rootMeta = connectorHubServerCall[p.MountMetadata](t, secondServer, workspace.ID, p.OperationMountLookup, p.MountPathRequest{Path: "."})
	lease = connectorHubServerCall[p.MountLeaseResult](t, secondServer, workspace.ID, p.OperationMountLeaseOpen, p.MountLeaseOpenRequest{
		RequestID: uuid.NewString(), ConnectorID: waitedWorkspace.ConnectorID, RootIdentity: rootMeta.Identity, Writable: true,
	})
	outcome := connectorHubServerCall[p.MutationResult](t, secondServer, workspace.ID, p.OperationMountMutationOutcome, struct {
		p.MountLeaseRef
		p.MountMutationOutcomeRequest
	}{MountLeaseRef: p.MountLeaseRef{Lease: lease.Lease}, MountMutationOutcomeRequest: p.MountMutationOutcomeRequest{ID: mutation.ID}})
	if outcome.ID != mutation.ID || outcome.State != "committed" || outcome.Written != len(data) {
		t.Fatalf("MutationOutcome after Server/Hub restart = %+v", outcome)
	}

	replayed := connectorHubServerCall[p.MutationResult](t, secondServer, workspace.ID, p.OperationMountMutate, struct {
		p.MountLeaseRef
		p.MutationRequest
	}{MountLeaseRef: p.MountLeaseRef{Lease: lease.Lease}, MutationRequest: mutation})
	if replayed.ID != outcome.ID || replayed.State != outcome.State || replayed.Written != outcome.Written {
		t.Fatalf("same-ID replay after Server/Hub restart = %+v, original = %+v", replayed, outcome)
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(marker) {
		t.Fatalf("same-ID replay after Server/Hub restart overwrote external marker: got %q", got)
	}

	conflict := mutation
	conflict.Data = []byte("different-payload")
	conflictStarted, conflictErr := secondServer.request(connectorHubServerCommand{
		Action: "call", WorkspaceID: workspace.ID, Operation: p.OperationMountMutate,
		Payload: connectorHubServerJSON(t, struct {
			p.MountLeaseRef
			p.MutationRequest
		}{MountLeaseRef: p.MountLeaseRef{Lease: lease.Lease}, MutationRequest: conflict}),
		TimeoutMS: 5000,
	}, 5*time.Second)
	if conflictErr != nil || conflictStarted.Type != "call_started" {
		t.Fatalf("start conflicting mutation: response=%+v err=%v", conflictStarted, conflictErr)
	}
	conflictResponse, conflictErr := secondServer.next(7 * time.Second)
	if conflictErr != nil {
		t.Fatal(conflictErr)
	}
	if conflictResponse.ErrorCode != p.CodeVersionConflict {
		t.Fatalf("same-ID different-payload after Server/Hub restart = %+v, want version_conflict", conflictResponse)
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(marker) {
		t.Fatalf("conflicting replay after Server/Hub restart overwrote external marker: got %q", got)
	}

	secondServer.shutdown(t)
	if err = secondConnector.wait(5 * time.Second); err != nil {
		t.Fatalf("stop recovered Connector: %v; output: %s", err, secondConnector.output())
	}
}

func requestConnectorHubServerWorkspace(child *connectorHubServerChild, workspaceID string) (serverconnector.Workspace, bool, error) {
	response, err := child.request(connectorHubServerCommand{Action: "find", WorkspaceID: workspaceID}, 5*time.Second)
	if err != nil {
		return serverconnector.Workspace{}, false, err
	}
	return response.Workspace, response.Found, nil
}

func connectorHubServerJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
