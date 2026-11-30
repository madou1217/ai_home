package acpclient

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// fakeAgent exercises the client over a real ACP JSON-RPC connection. It is
// intentionally in-process: the wire format is the same, but the test needs no
// external AGY binary.
type fakeAgent struct {
	conn *acp.AgentSideConnection
}

func (agent *fakeAgent) Authenticate(context.Context, acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	return acp.AuthenticateResponse{}, nil
}

func (agent *fakeAgent) Initialize(context.Context, acp.InitializeRequest) (acp.InitializeResponse, error) {
	return acp.InitializeResponse{ProtocolVersion: acp.ProtocolVersionNumber}, nil
}

func (agent *fakeAgent) Logout(context.Context, acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}

func (agent *fakeAgent) Cancel(context.Context, acp.CancelNotification) error { return nil }
func (agent *fakeAgent) CloseSession(context.Context, acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	return acp.CloseSessionResponse{}, nil
}
func (agent *fakeAgent) DeleteSession(context.Context, acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	return acp.DeleteSessionResponse{}, nil
}
func (agent *fakeAgent) ListSessions(context.Context, acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	return acp.ListSessionsResponse{}, nil
}
func (agent *fakeAgent) NewSession(context.Context, acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	return acp.NewSessionResponse{SessionId: "session-1"}, nil
}
func (agent *fakeAgent) ResumeSession(context.Context, acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	return acp.ResumeSessionResponse{}, nil
}
func (agent *fakeAgent) SetSessionConfigOption(context.Context, acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	return acp.SetSessionConfigOptionResponse{}, nil
}
func (agent *fakeAgent) SetSessionMode(context.Context, acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error) {
	return acp.SetSessionModeResponse{}, nil
}

func (agent *fakeAgent) Prompt(ctx context.Context, params acp.PromptRequest) (acp.PromptResponse, error) {
	if _, err := agent.conn.ReadTextFile(ctx, acp.ReadTextFileRequest{
		SessionId: params.SessionId,
		Path:      testWorkspacePath("input.txt"),
	}); err != nil {
		return acp.PromptResponse{}, err
	}
	if _, err := agent.conn.WriteTextFile(ctx, acp.WriteTextFileRequest{
		SessionId: params.SessionId,
		Path:      testWorkspacePath("output.txt"),
		Content:   "written",
	}); err != nil {
		return acp.PromptResponse{}, err
	}
	permission, err := agent.conn.RequestPermission(ctx, acp.RequestPermissionRequest{
		SessionId: params.SessionId,
		ToolCall:  acp.ToolCallUpdate{ToolCallId: "call-1"},
		Options: []acp.PermissionOption{{
			OptionId: "allow", Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce,
		}},
	})
	if err != nil {
		return acp.PromptResponse{}, err
	}
	if permission.Outcome.Selected == nil || string(permission.Outcome.Selected.OptionId) != "allow" {
		return acp.PromptResponse{}, io.ErrUnexpectedEOF
	}
	if err := agent.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: params.SessionId,
		Update: acp.SessionUpdate{
			AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{Content: acp.TextBlock("done")},
		},
	}); err != nil {
		return acp.PromptResponse{}, err
	}
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

func TestClientACPProtocolRoundTrip(t *testing.T) {
	clientToAgentReader, clientToAgentWriter := io.Pipe()
	agentToClientReader, agentToClientWriter := io.Pipe()
	defer clientToAgentWriter.Close()
	defer agentToClientWriter.Close()

	files := &fakeFiles{content: "input"}
	var events []Event
	client := NewClient(files, nil, FuncBroker(func(context.Context, PermissionRequest) (PermissionDecision, error) {
		return PermissionDecision{OptionID: "allow"}, nil
	}), FuncSink(func(_ context.Context, event Event) error {
		events = append(events, event)
		return nil
	}))
	agent := &fakeAgent{}
	clientConn := acp.NewClientSideConnection(client, clientToAgentWriter, agentToClientReader)
	agent.conn = acp.NewAgentSideConnection(agent, agentToClientWriter, clientToAgentReader)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := clientConn.Initialize(ctx, acp.InitializeRequest{ProtocolVersion: acp.ProtocolVersionNumber}); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	created, err := clientConn.NewSession(ctx, acp.NewSessionRequest{Cwd: "/work", McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	response, err := clientConn.Prompt(ctx, acp.PromptRequest{
		SessionId: created.SessionId,
		Prompt:    []acp.ContentBlock{acp.TextBlock("run")},
	})
	if err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	if response.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("stopReason = %q, want end_turn", response.StopReason)
	}
	if files.wrote != "written" {
		t.Fatalf("wrote = %q, want written", files.wrote)
	}
	if len(events) != 1 || events[0].Kind != EventMessageDelta || !strings.Contains(events[0].Text, "done") {
		t.Fatalf("events = %+v", events)
	}
}

func testWorkspacePath(name string) string {
	root := os.Getenv("ACP_TEST_ROOT")
	if root == "" {
		return "/work/" + name
	}
	return filepath.Join(root, name)
}

// TestACPHelperProcess is the child-process half of TestRunnerStartsAgent.
// It behaves as an ACP agent and exits without the testing package printing
// PASS to stdout, which would corrupt the NDJSON channel.
func TestACPHelperProcess(t *testing.T) {
	if os.Getenv("ACP_HELPER") != "1" {
		return
	}
	agent := &fakeAgent{}
	conn := acp.NewAgentSideConnection(agent, os.Stdout, os.Stdin)
	agent.conn = conn
	<-conn.Done()
	os.Exit(0)
}

func TestRunnerStartsAgentAndExchangesTools(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "input.txt"), []byte("input"), 0o644); err != nil {
		t.Fatalf("write input: %v", err)
	}
	host, err := NewLocalWorkspaceHost(root)
	if err != nil {
		t.Fatalf("NewLocalWorkspaceHost() error = %v", err)
	}
	var events []Event
	session, err := Start(context.Background(), Config{
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestACPHelperProcess"},
		Dir:       root,
		Env:       []string{"ACP_HELPER=1", "ACP_TEST_ROOT=" + root},
		Files:     host,
		Terminals: host,
		Permissions: FuncBroker(func(context.Context, PermissionRequest) (PermissionDecision, error) {
			return PermissionDecision{OptionID: "allow"}, nil
		}),
		Events: FuncSink(func(_ context.Context, event Event) error {
			events = append(events, event)
			return nil
		}),
		Handshake: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() { _ = session.Close() }()
	if session.SessionID() != "session-1" {
		t.Fatalf("session id = %q", session.SessionID())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stopReason, err := session.Prompt(ctx, "run")
	if err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	if stopReason != string(acp.StopReasonEndTurn) {
		t.Fatalf("stop reason = %q", stopReason)
	}
	content, err := os.ReadFile(filepath.Join(root, "output.txt"))
	if err != nil || string(content) != "written" {
		t.Fatalf("output file = %q, %v", content, err)
	}
	if len(events) != 1 || events[0].Kind != EventMessageDelta || events[0].Text != "done" {
		t.Fatalf("events = %+v", events)
	}
}

func TestAgentEnvironmentStripsManagementSecrets(t *testing.T) {
	t.Setenv("AIH_MANAGEMENT_KEY", "secret")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	env := agentEnvironment([]string{"ACP_TEST_ROOT=/tmp/work"})
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "AIH_MANAGEMENT_KEY") || strings.Contains(joined, "AWS_SECRET_ACCESS_KEY") {
		t.Fatalf("agent environment leaked secrets: %v", env)
	}
	if !strings.Contains(joined, "ACP_TEST_ROOT=/tmp/work") {
		t.Fatalf("explicit env was dropped: %v", env)
	}
}

type resumeTestAgent struct {
	*fakeAgent
	listCwd                                      string
	returnedCwd                                  string
	listedID                                     string
	resumedID                                    string
	resumeCalls, newCalls, listCalls, closeCalls int
}

func (a *resumeTestAgent) Initialize(context.Context, acp.InitializeRequest) (acp.InitializeResponse, error) {
	return acp.InitializeResponse{ProtocolVersion: acp.ProtocolVersionNumber, AgentCapabilities: acp.AgentCapabilities{SessionCapabilities: acp.SessionCapabilities{List: &acp.SessionListCapabilities{}, Resume: &acp.SessionResumeCapabilities{}, Close: &acp.SessionCloseCapabilities{}}}}, nil
}
func (a *resumeTestAgent) ListSessions(_ context.Context, p acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	a.listCalls++
	if p.Cwd != nil {
		a.listCwd = *p.Cwd
	}
	cwd := a.returnedCwd
	if cwd == "" {
		cwd = a.listCwd
	}
	return acp.ListSessionsResponse{Sessions: []acp.SessionInfo{{SessionId: acp.SessionId(a.listedID), Cwd: cwd}}}, nil
}
func (a *resumeTestAgent) ResumeSession(_ context.Context, p acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	a.resumeCalls++
	a.resumedID = string(p.SessionId)
	if p.Cwd != "/work" || len(p.McpServers) != 0 {
		return acp.ResumeSessionResponse{}, io.ErrUnexpectedEOF
	}
	return acp.ResumeSessionResponse{}, nil
}
func (a *resumeTestAgent) CloseSession(context.Context, acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	a.closeCalls++
	return acp.CloseSessionResponse{}, nil
}
func (a *resumeTestAgent) NewSession(context.Context, acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	a.newCalls++
	return acp.NewSessionResponse{SessionId: "unexpected-new-session"}, nil
}

type pipeACPTransport struct {
	reader io.Reader
	writer io.Writer
	close  func() error
}

func (t *pipeACPTransport) Reader() io.Reader { return t.reader }
func (t *pipeACPTransport) Writer() io.Writer { return t.writer }
func (t *pipeACPTransport) Close() error      { return t.close() }
func (t *pipeACPTransport) Stderr() string    { return "" }

func newPipeACPTransport(agent acp.Agent) (*pipeACPTransport, *acp.AgentSideConnection) {
	clientReader, agentWriter := io.Pipe()
	agentReader, clientWriter := io.Pipe()
	server := acp.NewAgentSideConnection(agent, agentWriter, agentReader)
	closeAll := func() error {
		_ = clientWriter.Close()
		_ = clientReader.Close()
		_ = agentWriter.Close()
		return agentReader.Close()
	}
	return &pipeACPTransport{reader: clientReader, writer: clientWriter, close: closeAll}, server
}

func TestRunnerResumesDSHSessionWithoutTranscriptReplay(t *testing.T) {
	agent := &resumeTestAgent{fakeAgent: &fakeAgent{}, listedID: "session-1"}
	transport, server := newPipeACPTransport(agent)
	agent.conn = server
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := StartTransport(ctx, Config{Dir: "/work", ResumeSessionID: "session-1", RequireSessionList: true, RequireSessionClose: true}, transport)
	if err != nil {
		t.Fatalf("StartTransport() error = %v", err)
	}
	defer session.Close()
	if !session.CanResume() {
		t.Fatal("CanResume() = false for session/resume capability")
	}
	if agent.listCalls != 1 || agent.listCwd != "/work" || agent.resumeCalls != 1 || agent.resumedID != "session-1" || agent.newCalls != 0 {
		t.Fatalf("list=%d cwd=%q resume=%d id=%q new=%d", agent.listCalls, agent.listCwd, agent.resumeCalls, agent.resumedID, agent.newCalls)
	}
	if !session.CanClose() {
		t.Fatal("CanClose() = false for session/close capability")
	}
	if err = session.CloseSession(ctx); err != nil {
		t.Fatalf("CloseSession() error = %v", err)
	}
	if agent.closeCalls != 1 {
		t.Fatalf("session/close calls = %d", agent.closeCalls)
	}
}

func TestRunnerRefusesDSHResumeWhenSessionListWorkspaceDiffers(t *testing.T) {
	agent := &resumeTestAgent{fakeAgent: &fakeAgent{}, listedID: "session-1"}
	transport, server := newPipeACPTransport(agent)
	agent.conn = server
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The test agent deliberately returns a different physical cwd.
	agent.returnedCwd = "/other"
	_, err := StartTransport(ctx, Config{Dir: "/work", ResumeSessionID: "session-1", RequireSessionList: true}, transport)
	if err == nil {
		t.Fatal("expected workspace mismatch")
	}
	if agent.resumeCalls != 0 || agent.newCalls != 0 {
		t.Fatalf("unsafe fallback: resume=%d new=%d", agent.resumeCalls, agent.newCalls)
	}
}
