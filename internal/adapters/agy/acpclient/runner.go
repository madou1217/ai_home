package acpclient

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

const defaultHandshakeTimeout = 30 * time.Second

// Config describes one ACP agent process and the capabilities exposed to it.
type Config struct {
	Command string
	Args    []string
	Dir     string
	// ProcessDir overrides the OS child's starting directory, not the ACP
	// session cwd. This is useful when the session cwd is a remote FUSE mount.
	ProcessDir string
	Env        []string
	// ExactEnvironment is for a preconfigured OS isolation launcher. No
	// ambient proxy, account or provider variables may be inherited.
	ExactEnvironment bool

	// McpServers contains descriptors explicitly supplied by the trusted caller.
	// Start and StartTransport snapshot them without ambient MCP discovery.
	// Nil becomes an empty list with existing SDK wire encoding preserved.
	// Descriptor admission policy belongs to the caller.
	McpServers []acp.McpServer

	Files       FileSystem
	Terminals   TerminalHost
	Permissions PermissionBroker
	Events      EventSink

	// Model selects the agent's advertised model config option and Effort the
	// thinking-level option after session/new. Empty leaves the agent default
	// untouched; a value the agent does not advertise fails the handshake
	// instead of silently running a different model.
	Model  string
	Effort string
	// Mode selects an advertised session mode/agent through session/set_mode.
	// Empty preserves the ACP agent's default mode.
	Mode           string
	ModelOptionID  string
	EffortOptionID string
	ModeOptionID   string

	ClientName    string
	ClientVersion string
	Handshake     time.Duration
	// ResumeSessionID resumes an existing session only through an advertised
	// session/load or session/resume method. Never create a replacement or replay.
	ResumeSessionID string
	// RequireModelMatch refuses a persisted session whose currently selected
	// model/effort differs from the requested values; it never silently migrates.
	RequireModelMatch bool
	// RequireSessionList verifies the exact persisted session and cwd before
	// resume, and confirms a newly created session was durably published.
	RequireSessionList bool
	// RequireSessionResume requires the non-replaying session/resume method.
	RequireSessionResume bool
	// RequireSessionClose requires an advertised session/close lifecycle method.
	RequireSessionClose bool
	// PreferResume selects session/resume over session/load when both are
	// advertised. Resume preserves the existing transcript without replaying
	// historical session/update notifications into a new client.
	PreferResume bool
}

// Transport lets the ACP JSON-RPC stream come from a remote connector instead
// of a child process while keeping the same session lifecycle.
type Transport interface {
	Reader() io.Reader
	Writer() io.Writer
	Close() error
	Stderr() string
}

// Session is one initialized ACP session. It is safe for one active Prompt;
// concurrent prompts are rejected by the ACP SDK/session and should be
// serialized by the owner.
type Session struct {
	conn        *acp.ClientSideConnection
	command     *exec.Cmd
	sessionID   string
	canResume   bool
	canClose    bool
	stderr      *boundedBuffer
	transport   Transport
	processDone chan struct{}

	closeOnce sync.Once
	closeErr  error
}

// Start launches the agent, negotiates ACP and creates a session.
func Start(ctx context.Context, config Config) (*Session, error) {
	if strings.TrimSpace(config.Command) == "" {
		return nil, fmt.Errorf("ACP command is required")
	}
	config.McpServers = cloneMcpServers(config.McpServers)
	command := exec.Command(config.Command, config.Args...)
	if config.ProcessDir != "" {
		command.Dir = config.ProcessDir
	} else if config.Dir != "" {
		command.Dir = config.Dir
	}
	if config.ExactEnvironment {
		command.Env = append([]string{}, config.Env...)
	} else {
		command.Env = agentEnvironment(config.Env)
	}
	configureCommand(command)
	stdin, err := command.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("ACP stdin: %w", err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("ACP stdout: %w", err)
	}
	stderr := newBoundedBuffer(64 * 1024)
	command.Stderr = stderr
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start ACP agent: %w", err)
	}

	client := NewClient(config.Files, config.Terminals, config.Permissions, config.Events)
	conn := acp.NewClientSideConnection(client, stdin, stdout)
	session := &Session{conn: conn, command: command, stderr: stderr, processDone: make(chan struct{})}
	go func() { _ = command.Wait(); close(session.processDone) }()
	if err := initializeSession(ctx, config, session, conn); err != nil {
		_ = session.Close()
		return nil, err
	}
	return session, nil
}

// StartTransport initializes the same ACP session over an injected stream.
// The remote connector owns the agent process; this process only speaks ACP.
func StartTransport(ctx context.Context, config Config, transport Transport) (*Session, error) {
	if transport == nil {
		return nil, fmt.Errorf("ACP transport is required")
	}
	if strings.TrimSpace(config.Dir) == "" {
		return nil, fmt.Errorf("ACP session cwd is required")
	}
	config.McpServers = cloneMcpServers(config.McpServers)
	client := NewClient(config.Files, config.Terminals, config.Permissions, config.Events)
	conn := acp.NewClientSideConnection(client, transport.Writer(), transport.Reader())
	session := &Session{conn: conn, transport: transport}
	if err := initializeSession(ctx, config, session, conn); err != nil {
		_ = session.Close()
		return nil, err
	}
	return session, nil
}

// cloneMcpServers owns the descriptor data for one connection, including
// mutable union members, headers/env and raw extension metadata. The empty
// result is non-nil so existing callers still send [] rather than null.
func cloneMcpServers(servers []acp.McpServer) []acp.McpServer {
	cloned := make([]acp.McpServer, len(servers))
	for i, server := range servers {
		cloned[i] = server
		if server.Http != nil {
			http := *server.Http
			http.Meta = cloneMcpMeta(http.Meta)
			http.Headers = cloneMcpHeaders(http.Headers)
			cloned[i].Http = &http
		}
		if server.Sse != nil {
			sse := *server.Sse
			sse.Meta = cloneMcpMeta(sse.Meta)
			sse.Headers = cloneMcpHeaders(sse.Headers)
			cloned[i].Sse = &sse
		}
		if server.Acp != nil {
			acpServer := *server.Acp
			acpServer.Meta = cloneMcpMeta(acpServer.Meta)
			cloned[i].Acp = &acpServer
		}
		if server.Stdio != nil {
			stdio := *server.Stdio
			stdio.Meta = cloneMcpMeta(stdio.Meta)
			stdio.Args = slices.Clone(stdio.Args)
			stdio.Env = slices.Clone(stdio.Env)
			for j := range stdio.Env {
				stdio.Env[j].Meta = cloneMcpMeta(stdio.Env[j].Meta)
			}
			cloned[i].Stdio = &stdio
		}
	}
	return cloned
}

func cloneMcpHeaders(headers []acp.HttpHeader) []acp.HttpHeader {
	cloned := slices.Clone(headers)
	for i := range cloned {
		cloned[i].Meta = cloneMcpMeta(cloned[i].Meta)
	}
	return cloned
}

func cloneMcpMeta(meta acp.Meta) acp.Meta {
	if meta == nil {
		return nil
	}
	cloned := make(acp.Meta, len(meta))
	for key, raw := range meta {
		cloned[key] = slices.Clone(raw)
	}
	return cloned
}

func initializeSession(ctx context.Context, config Config, session *Session, conn *acp.ClientSideConnection) error {
	handshake := config.Handshake
	if handshake <= 0 {
		handshake = defaultHandshakeTimeout
	}
	handshakeCtx, cancel := context.WithTimeout(ctx, handshake)
	defer cancel()
	initialized, err := conn.Initialize(handshakeCtx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		ClientCapabilities: acp.ClientCapabilities{
			Fs:       acp.FileSystemCapabilities{ReadTextFile: config.Files != nil, WriteTextFile: config.Files != nil},
			Terminal: config.Terminals != nil,
		},
		ClientInfo: &acp.Implementation{
			Name:    firstNonEmpty(config.ClientName, "aih-acp-client"),
			Version: firstNonEmpty(config.ClientVersion, "1"),
		},
	})
	if err != nil {
		return fmt.Errorf("ACP initialize: %w%s", err, session.errorSuffix())
	}
	if initialized.ProtocolVersion != acp.ProtocolVersionNumber {
		return fmt.Errorf("ACP protocol version not supported")
	}
	caps := initialized.AgentCapabilities
	session.canResume = caps.LoadSession || caps.SessionCapabilities.Resume != nil
	session.canClose = caps.SessionCapabilities.Close != nil
	if config.RequireSessionClose && !session.canClose {
		return fmt.Errorf("ACP agent does not advertise session/close")
	}
	if config.RequireSessionList && caps.SessionCapabilities.List == nil {
		return fmt.Errorf("ACP agent does not advertise session/list")
	}
	if config.RequireSessionResume && caps.SessionCapabilities.Resume == nil {
		return fmt.Errorf("ACP agent does not advertise session/resume")
	}
	if id := config.ResumeSessionID; id != "" {
		if strings.TrimSpace(id) != id || len(id) > 512 || strings.ContainsAny(id, "\x00\r\n") {
			return fmt.Errorf("invalid ACP resume session ID")
		}
		if !session.canResume {
			return fmt.Errorf("ACP agent does not advertise session/load or session/resume")
		}
		if config.RequireSessionList {
			if caps.SessionCapabilities.List == nil {
				return fmt.Errorf("ACP agent does not advertise session/list")
			}
			if err := verifyListedSession(handshakeCtx, conn, id, config.Dir); err != nil {
				return err
			}
		}
		var options []acp.SessionConfigOption
		modelOptionID := firstNonEmpty(config.ModelOptionID, modelOptionID)
		effortOptionID := firstNonEmpty(config.EffortOptionID, effortOptionID)
		if config.PreferResume && caps.SessionCapabilities.Resume == nil {
			return fmt.Errorf("ACP agent does not advertise session/resume")
		}
		if caps.LoadSession && !config.PreferResume {
			loaded, err := conn.LoadSession(handshakeCtx, acp.LoadSessionRequest{SessionId: acp.SessionId(id), Cwd: config.Dir, McpServers: config.McpServers})
			if err != nil {
				return fmt.Errorf("ACP session/load: %w%s", err, session.errorSuffix())
			}
			options = loaded.ConfigOptions
		} else if caps.SessionCapabilities.Resume != nil {
			resumed, err := conn.ResumeSession(handshakeCtx, acp.ResumeSessionRequest{SessionId: acp.SessionId(id), Cwd: config.Dir, McpServers: config.McpServers})
			if err != nil {
				return fmt.Errorf("ACP session/resume: %w%s", err, session.errorSuffix())
			}
			options = resumed.ConfigOptions
		} else if caps.LoadSession {
			loaded, err := conn.LoadSession(handshakeCtx, acp.LoadSessionRequest{SessionId: acp.SessionId(id), Cwd: config.Dir, McpServers: config.McpServers})
			if err != nil {
				return fmt.Errorf("ACP session/load: %w%s", err, session.errorSuffix())
			}
			options = loaded.ConfigOptions
		} else {
			return fmt.Errorf("ACP agent advertises no supported resume method")
		}
		if config.RequireModelMatch {
			if err := validateModelSelectionWithIDs(options, config.Model, config.Effort, modelOptionID, effortOptionID); err != nil {
				return fmt.Errorf("ACP persisted model selection differs: %w", err)
			}
		}
		if config.Mode != "" {
			modeOptionID := firstNonEmpty(config.ModeOptionID, "mode")
			if err := validateModeSelection(options, config.Mode, modeOptionID); err != nil {
				return fmt.Errorf("ACP persisted mode differs: %w", err)
			}
		}
		session.sessionID = id
		return applyModelSelectionWithIDs(handshakeCtx, conn, id, options, config.Model, config.Effort, modelOptionID, effortOptionID)
	}
	created, err := conn.NewSession(handshakeCtx, acp.NewSessionRequest{
		Cwd:        config.Dir,
		McpServers: config.McpServers,
	})
	if err != nil {
		return fmt.Errorf("ACP session/new: %w%s", err, session.errorSuffix())
	}
	if strings.TrimSpace(string(created.SessionId)) == "" {
		return fmt.Errorf("ACP session/new returned an empty session id")
	}
	session.sessionID = string(created.SessionId)
	if config.RequireSessionList {
		if err := verifyListedSession(handshakeCtx, conn, session.sessionID, config.Dir); err != nil {
			return err
		}
	}
	modelOptionID := firstNonEmpty(config.ModelOptionID, modelOptionID)
	effortOptionID := firstNonEmpty(config.EffortOptionID, effortOptionID)
	if err := applyModelSelectionWithIDs(handshakeCtx, conn, session.sessionID, created.ConfigOptions, config.Model, config.Effort, modelOptionID, effortOptionID); err != nil {
		return fmt.Errorf("%w%s", err, session.errorSuffix())
	}
	modeOptionID := firstNonEmpty(config.ModeOptionID, "mode")
	if err := applyModeSelection(handshakeCtx, conn, created.SessionId, created.ConfigOptions, config.Mode, modeOptionID); err != nil {
		return fmt.Errorf("%w%s", err, session.errorSuffix())
	}
	return nil
}

func (session *Session) SessionID() string { return session.sessionID }

// ProcessDone signals exit for a locally launched ACP process. A transport
// session has no local process; its owner must observe transport closure.
func (session *Session) ProcessDone() <-chan struct{} {
	if session == nil {
		return nil
	}
	return session.processDone
}

func (session *Session) CanResume() bool { return session != nil && session.canResume }
func (session *Session) CanClose() bool  { return session != nil && session.canClose }

// CloseSession asks the ACP agent to quiesce and durably close this session
// while leaving the enclosing transport/process available for shutdown.
func (session *Session) CloseSession(ctx context.Context) error {
	if session == nil || session.conn == nil || !session.canClose {
		return fmt.Errorf("ACP session/close is not supported")
	}
	_, err := session.conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: acp.SessionId(session.sessionID)})
	if err != nil {
		return fmt.Errorf("ACP session/close: %w%s", err, session.errorSuffix())
	}
	return nil
}

// Prompt sends one user turn. ACP intentionally has no client-side prompt
// timeout: the owner decides how long a model turn may take.
func (session *Session) Prompt(ctx context.Context, text string) (string, error) {
	if session == nil || session.conn == nil {
		return "", fmt.Errorf("ACP session is not initialized")
	}
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("prompt is required")
	}
	response, err := session.conn.Prompt(ctx, acp.PromptRequest{
		SessionId: acp.SessionId(session.sessionID),
		Prompt:    []acp.ContentBlock{acp.TextBlock(text)},
	})
	if err != nil {
		return "", fmt.Errorf("ACP session/prompt: %w%s", err, session.errorSuffix())
	}
	return string(response.StopReason), nil
}

func (session *Session) Cancel(ctx context.Context) error {
	if session == nil || session.conn == nil {
		return nil
	}
	return session.conn.Cancel(ctx, acp.CancelNotification{SessionId: acp.SessionId(session.sessionID)})
}

// Close terminates the agent and its process group. It is idempotent.
func (session *Session) Close() error {
	if session == nil {
		return nil
	}
	session.closeOnce.Do(func() {
		if session.transport != nil {
			session.closeErr = session.transport.Close()
			return
		}
		if session.processDone != nil {
			select {
			case <-session.processDone:
				return
			default:
			}
		}
		session.closeErr = terminateCommand(session.command)
		if session.processDone != nil {
			select {
			case <-session.processDone:
			case <-time.After(5 * time.Second):
				session.closeErr = fmt.Errorf("ACP child did not exit after termination: %v", session.closeErr)
			}
		}
	})
	return session.closeErr
}

func (session *Session) errorSuffix() string {
	if session == nil {
		return ""
	}
	if session.transport != nil {
		text := strings.TrimSpace(session.transport.Stderr())
		if text == "" {
			return ""
		}
		if len(text) > 2000 {
			text = text[len(text)-2000:]
		}
		return ": " + text
	}
	return stderrSuffix(session.stderr)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func stderrSuffix(stderr *boundedBuffer) string {
	if stderr == nil {
		return ""
	}
	text, _ := stderr.snapshot()
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if len(text) > 2000 {
		text = text[len(text)-2000:]
	}
	return ": " + text
}

// verifyListedSession requires an exact session/cwd match, rejects duplicate
// identities and cursor loops, and bounds work even for a corrupted agent.
func verifyListedSession(ctx context.Context, conn *acp.ClientSideConnection, id, cwd string) error {
	if id == "" || cwd == "" || !filepath.IsAbs(cwd) {
		return fmt.Errorf("exact ACP session and absolute cwd required")
	}
	cursor := (*string)(nil)
	seenCursors := map[string]bool{}
	seenSessions := map[string]bool{}
	matches := 0
	total := 0
	for page := 0; page < 64; page++ {
		result, err := conn.ListSessions(ctx, acp.ListSessionsRequest{Cwd: &cwd, Cursor: cursor})
		if err != nil {
			return fmt.Errorf("ACP session/list: %w", err)
		}
		for _, item := range result.Sessions {
			sid := string(item.SessionId)
			if sid == "" || seenSessions[sid] {
				return fmt.Errorf("ACP session/list contains duplicate or empty identity")
			}
			seenSessions[sid] = true
			total++
			if total > 4096 {
				return fmt.Errorf("ACP session/list exceeds verification bound")
			}
			if sid == id {
				if item.Cwd != cwd || len(item.AdditionalDirectories) != 0 {
					return fmt.Errorf("ACP session workspace identity differs")
				}
				matches++
			}
		}
		if result.NextCursor == nil || *result.NextCursor == "" {
			if matches != 1 {
				return fmt.Errorf("exact persisted ACP session not found for workspace")
			}
			return nil
		}
		next := *result.NextCursor
		if seenCursors[next] {
			return fmt.Errorf("ACP session/list cursor loop")
		}
		seenCursors[next] = true
		cursor = &next
	}
	return fmt.Errorf("ACP session/list pagination limit exceeded")
}
