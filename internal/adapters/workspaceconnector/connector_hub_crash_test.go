package workspaceconnector

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	serverconnector "github.com/madou1217/ai_home/internal/runtime/workspaceconnector"
	webuiworkspaceconnectorapi "github.com/madou1217/ai_home/internal/transport/http/webuiworkspaceconnectorapi"
)

const connectorHubCrashHelperEnv = "AIH_CONNECTOR_HUB_CRASH_HELPER"

type connectorHubTestAuthorizer struct{}

func (connectorHubTestAuthorizer) Authorized(*http.Request) bool { return true }

type connectorHubChild struct {
	cmd    *exec.Cmd
	stdout bytes.Buffer
	stderr bytes.Buffer
	done   chan error
	waited bool
}

func (child *connectorHubChild) output() string {
	return child.stdout.String() + child.stderr.String()
}

func startConnectorHubChild(t *testing.T, endpoint, root, state, token, enrollment string, resume, crash bool) *connectorHubChild {
	return startConnectorHubChildWithBarrier(t, endpoint, root, state, token, enrollment, resume, crash, "", "")
}

func startConnectorHubChildWithBarrier(t *testing.T, endpoint, root, state, token, enrollment string, resume, crash bool, readyFile, releaseFile string) *connectorHubChild {
	t.Helper()
	child := &connectorHubChild{}
	child.cmd = exec.Command(os.Args[0], "-test.run=^TestConnectorHubCrashResponseLossHelper$")
	// os/exec copies stdout and stderr concurrently when the writers are not
	// files. Keep separate buffers so the test has no concurrent bytes.Buffer
	// writes on any supported platform.
	child.cmd.Stdout = &child.stdout
	child.cmd.Stderr = &child.stderr
	child.cmd.Env = append(os.Environ(),
		connectorHubCrashHelperEnv+"=1",
		"AIH_CONNECTOR_HUB_ENDPOINT="+endpoint,
		"AIH_CONNECTOR_HUB_ROOT="+root,
		"AIH_CONNECTOR_HUB_STATE="+state,
		"AIH_CONNECTOR_HUB_TOKEN="+token,
		"AIH_CONNECTOR_HUB_ENROLLMENT="+enrollment,
		"AIH_CONNECTOR_HUB_RESUME="+boolString(resume),
		"AIH_CONNECTOR_HUB_CRASH_AFTER_MUTATION="+boolString(crash),
		"AIH_CONNECTOR_HUB_EXPECT_DISCONNECT="+boolString(!crash),
	)
	if readyFile != "" && releaseFile != "" {
		child.cmd.Env = append(child.cmd.Env,
			"AIH_CONNECTOR_HUB_CRASH_READY_FILE="+readyFile,
			"AIH_CONNECTOR_HUB_CRASH_RELEASE_FILE="+releaseFile,
		)
	}
	if err := child.cmd.Start(); err != nil {
		t.Fatalf("start connector helper: %v", err)
	}
	child.done = make(chan error, 1)
	go func() { child.done <- child.cmd.Wait() }()
	t.Cleanup(child.stop)
	return child
}

func (child *connectorHubChild) pollExit() (bool, error) {
	if child == nil || child.waited {
		return child != nil && child.waited, nil
	}
	select {
	case err := <-child.done:
		child.waited = true
		return true, err
	default:
		return false, nil
	}
}

func (child *connectorHubChild) wait(timeout time.Duration) error {
	if child == nil || child.waited {
		return nil
	}
	select {
	case err := <-child.done:
		child.waited = true
		if err != nil {
			return err
		}
		return nil
	case <-time.After(timeout):
		_ = child.cmd.Process.Kill()
		err := <-child.done
		child.waited = true
		return &connectorHubChildTimeout{waitErr: err, output: child.output()}
	}
}

func (child *connectorHubChild) stop() {
	if child == nil || child.waited {
		return
	}
	_ = child.cmd.Process.Kill()
	<-child.done
	child.waited = true
}

type connectorHubChildTimeout struct {
	waitErr error
	output  string
}

func (err *connectorHubChildTimeout) Error() string {
	return "connector helper did not exit: " + err.output
}

func boolString(value bool) string {
	if value {
		return "1"
	}
	return "0"
}

func TestConnectorHubCrashResponseLossHelper(t *testing.T) {
	if os.Getenv(connectorHubCrashHelperEnv) != "1" {
		return
	}
	config := Config{
		Endpoint:                  os.Getenv("AIH_CONNECTOR_HUB_ENDPOINT"),
		Root:                      os.Getenv("AIH_CONNECTOR_HUB_ROOT"),
		Token:                     os.Getenv("AIH_CONNECTOR_HUB_TOKEN"),
		EnrollmentToken:           os.Getenv("AIH_CONNECTOR_HUB_ENROLLMENT"),
		ResumeEnrollment:          os.Getenv("AIH_CONNECTOR_HUB_RESUME") == "1",
		ExperimentalWriteStateDir: os.Getenv("AIH_CONNECTOR_HUB_STATE"),
		DisableCommand:            true,
		Heartbeat:                 time.Hour,
		RequestTimeout:            5 * time.Second,
	}
	connector, err := Dial(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("AIH_CONNECTOR_HUB_CRASH_AFTER_MUTATION") == "1" {
		connector.beforeSendResponseForTest = func(request, response p.Message) {
			if request.Operation == p.OperationMountMutate && response.Type == p.MessageResponse {
				// The authority and Journal have committed, but no response frame
				// has been sent to the Hub. This is the lost-RPC-response window.
				readyFile := os.Getenv("AIH_CONNECTOR_HUB_CRASH_READY_FILE")
				releaseFile := os.Getenv("AIH_CONNECTOR_HUB_CRASH_RELEASE_FILE")
				if readyFile != "" && releaseFile != "" {
					if err := os.WriteFile(readyFile, []byte("committed-response-pending"), 0600); err != nil {
						os.Exit(2)
					}
					deadline := time.Now().Add(20 * time.Second)
					for {
						if _, err := os.Stat(releaseFile); err == nil {
							break
						}
						if time.Now().After(deadline) {
							os.Exit(3)
						}
						time.Sleep(5 * time.Millisecond)
					}
				}
				os.Exit(0)
			}
		}
	}
	err = connector.Serve(context.Background())
	if err != nil && os.Getenv("AIH_CONNECTOR_HUB_EXPECT_DISCONNECT") == "1" {
		return
	} else if err != nil {
		t.Fatal(err)
	}
}

func TestConnectorHubCrashResponseLoss(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	base := t.TempDir()
	root, state := newConnectorHubTestDirs(t, base)
	path := filepath.Join(root, "report.txt")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}

	store, err := serverconnector.NewStore(filepath.Join(base, "aih.db"))
	if err != nil {
		t.Fatal(err)
	}
	hub := serverconnector.NewHub()
	handler, err := webuiworkspaceconnectorapi.NewHandler(webuiworkspaceconnectorapi.Dependencies{
		Authorizer: connectorHubTestAuthorizer{},
		Store:      store,
		Hub:        hub,
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	defer hub.Close()

	enrollment, err := store.CreateExperimentalWriteEnrollment(ctx, "crash-response-loss", 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	recoverySecretBytes := make([]byte, 32)
	if _, err = rand.Read(recoverySecretBytes); err != nil {
		t.Fatal(err)
	}
	recoverySecret := base64.RawURLEncoding.EncodeToString(recoverySecretBytes)
	first := startConnectorHubChild(t, server.URL, root, state, enrollment.Code, recoverySecret, false, true)
	workspace := waitConnectorHubWorkspace(t, ctx, store, hub, first)
	if workspace.ConnectorID == "" {
		t.Fatal("enrollment did not bind a connector identity")
	}

	rootMeta := connectorHubCall[p.MountMetadata](t, ctx, hub, workspace.ID, p.OperationMountLookup, p.MountPathRequest{Path: "."})
	lease := connectorHubOpenLease(t, ctx, hub, workspace, rootMeta)
	fileMeta := connectorHubCall[p.MountMetadata](t, ctx, hub, workspace.ID, p.OperationMountLookup, struct {
		p.MountLeaseRef
		p.MountPathRequest
	}{
		MountLeaseRef:    p.MountLeaseRef{Lease: lease.Lease},
		MountPathRequest: p.MountPathRequest{Path: "report.txt", ParentIdentity: rootMeta.Identity},
	})

	data := []byte("committed-before-websocket-response")
	expected := fileMeta.Version()
	mutation := p.MutationRequest{
		ID:             uuid.NewString(),
		Operation:      p.MutationWrite,
		Path:           "report.txt",
		ParentIdentity: rootMeta.Identity,
		Expected:       &expected,
		Offset:         0,
		Data:           data,
	}
	_, err = hub.CallWithTimeout(ctx, workspace.ID, p.OperationMountMutate, struct {
		p.MountLeaseRef
		p.MutationRequest
	}{
		MountLeaseRef:   p.MountLeaseRef{Lease: lease.Lease},
		MutationRequest: mutation,
	}, 8*time.Second)
	if err == nil || (p.ErrorCode(err) != p.CodeConnectorDisconnected && p.ErrorCode(err) != p.CodeWorkspaceOffline) {
		t.Fatalf("mutation call after helper exit = %v (code %q), want a lost-connection result", err, p.ErrorCode(err))
	}
	if err = first.wait(5 * time.Second); err != nil {
		t.Fatalf("crashing connector helper: %v; output: %s", err, first.output())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("file after lost response = %q, want committed bytes %q", got, data)
	}

	marker := []byte("external-change-after-lost-response")
	if err = os.WriteFile(path, marker, 0600); err != nil {
		t.Fatal(err)
	}

	second := startConnectorHubChild(t, server.URL, root, state, recoverySecret, recoverySecret, true, false)
	waitConnectorHubOnline(t, ctx, hub, workspace.ID, second)
	recoveredWorkspace, found, err := store.Find(ctx, workspace.ID)
	if err != nil || !found || recoveredWorkspace.ConnectorID != workspace.ConnectorID {
		t.Fatalf("recoverable enrollment changed workspace identity: found=%v workspace=%+v err=%v", found, recoveredWorkspace, err)
	}

	rootMeta = connectorHubCall[p.MountMetadata](t, ctx, hub, workspace.ID, p.OperationMountLookup, p.MountPathRequest{Path: "."})
	lease = connectorHubOpenLease(t, ctx, hub, recoveredWorkspace, rootMeta)
	outcome := connectorHubCall[p.MutationResult](t, ctx, hub, workspace.ID, p.OperationMountMutationOutcome, struct {
		p.MountLeaseRef
		p.MountMutationOutcomeRequest
	}{
		MountLeaseRef:               p.MountLeaseRef{Lease: lease.Lease},
		MountMutationOutcomeRequest: p.MountMutationOutcomeRequest{ID: mutation.ID},
	})
	if outcome.ID != mutation.ID || outcome.State != "committed" || outcome.Written != len(data) {
		t.Fatalf("recovered mutation outcome = %+v", outcome)
	}

	replayed := connectorHubCall[p.MutationResult](t, ctx, hub, workspace.ID, p.OperationMountMutate, struct {
		p.MountLeaseRef
		p.MutationRequest
	}{
		MountLeaseRef:   p.MountLeaseRef{Lease: lease.Lease},
		MutationRequest: mutation,
	})
	if replayed.ID != outcome.ID || replayed.State != outcome.State || replayed.Written != outcome.Written {
		t.Fatalf("same-ID replay = %+v, original outcome = %+v", replayed, outcome)
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, marker) {
		t.Fatalf("same-ID replay overwrote external marker: got %q", got)
	}

	conflict := mutation
	conflict.Data = []byte("different-payload")
	_, err = hub.CallWithTimeout(ctx, workspace.ID, p.OperationMountMutate, struct {
		p.MountLeaseRef
		p.MutationRequest
	}{
		MountLeaseRef:   p.MountLeaseRef{Lease: lease.Lease},
		MutationRequest: conflict,
	}, 5*time.Second)
	if p.ErrorCode(err) != p.CodeVersionConflict {
		t.Fatalf("same-ID different-payload request = %v (code %q), want version_conflict", err, p.ErrorCode(err))
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, marker) {
		t.Fatalf("conflicting replay overwrote external marker: got %q", got)
	}

	hub.Disconnect(workspace.ID, "test_complete")
	if err = second.wait(5 * time.Second); err != nil {
		t.Fatalf("stop recovered connector helper: %v; output: %s", err, second.output())
	}
}

func waitConnectorHubWorkspace(t *testing.T, ctx context.Context, store *serverconnector.Store, hub *serverconnector.Hub, child *connectorHubChild) serverconnector.Workspace {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		workspaces, err := store.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, workspace := range workspaces {
			if hub.Online(workspace.ID) {
				return workspace
			}
		}
		if exited, err := child.pollExit(); exited {
			t.Fatalf("connector exited before becoming ready: %v; output: %s", err, child.output())
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("connector did not enroll and become online")
	return serverconnector.Workspace{}
}

func waitConnectorHubOnline(t *testing.T, ctx context.Context, hub *serverconnector.Hub, workspaceID string, child *connectorHubChild) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if hub.Online(workspaceID) {
			return
		}
		if exited, err := child.pollExit(); exited {
			t.Fatalf("restarted connector exited before becoming ready: %v; output: %s", err, child.output())
		}
		if err := ctx.Err(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("connector workspace %s did not reconnect", workspaceID)
}

func connectorHubOpenLease(t *testing.T, ctx context.Context, hub *serverconnector.Hub, workspace serverconnector.Workspace, root p.MountMetadata) p.MountLeaseResult {
	t.Helper()
	return connectorHubCall[p.MountLeaseResult](t, ctx, hub, workspace.ID, p.OperationMountLeaseOpen, p.MountLeaseOpenRequest{
		RequestID:    uuid.NewString(),
		ConnectorID:  workspace.ConnectorID,
		RootIdentity: root.Identity,
		Writable:     true,
	})
}

func connectorHubCall[T any](t *testing.T, ctx context.Context, hub *serverconnector.Hub, workspaceID, operation string, payload any) T {
	t.Helper()
	raw, err := hub.CallWithTimeout(ctx, workspaceID, operation, payload, 5*time.Second)
	if err != nil {
		t.Fatalf("%s: %v (code %q)", operation, err, p.ErrorCode(err))
	}
	var result T
	if err = json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("%s response decode: %v; payload: %s", operation, err, strings.TrimSpace(string(raw)))
	}
	return result
}
