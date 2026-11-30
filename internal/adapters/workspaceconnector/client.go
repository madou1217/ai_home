package workspaceconnector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	"github.com/madou1217/ai_home/internal/remoteconnector"
)

const (
	defaultHeartbeat      = 15 * time.Second
	defaultRequestTimeout = 30 * time.Second
	defaultMaxConcurrent  = 4
	clientReadLimit       = 8 * 1024 * 1024
	clientWriteWait       = 10 * time.Second
	clientHandshakeWait   = 10 * time.Second
	clientReadIdle        = 90 * time.Second
)

type Config struct {
	Endpoint         string
	Root             string
	Label            string
	Token            string
	EnrollmentToken  string
	ResumeEnrollment bool
	WorkspaceID      string
	ConnectorID      string
	Heartbeat        time.Duration
	RequestTimeout   time.Duration
	MaxConcurrent    int
	// StateDir is where background jobs keep their spool (meta, status and
	// output). It must be stable across connector restarts; empty falls back to
	// a temp directory.
	StateDir string
	// ApprovalMode is never, destructive or all. Empty selects destructive.
	ApprovalMode string
	// DisableCommand opts this connector out of workspace.run_command. Command
	// execution is enabled by default because the connector process is started
	// by the local machine owner and runs with that user's own authority.
	DisableCommand bool
	// ExperimentalWriteStateDir opts in to a separately enrolled laboratory write plane.
	// Explicit native CLI enrollment is required. It must be private and outside Root.
	ExperimentalWriteStateDir string
	EnableRemoteWatch         bool
	EnableBinaryRead          bool
	EnableRemoteExec          bool
	RequireRemoteExecSandbox  bool
	EnableRemotePTY           bool
	ptyLifetime               *ptyPlane
	writeLifetime             *writeLifetime
	watchLifetime             *watchLifetime
	// AgentACP enables workspace.agent_acp. The connector, not the Server,
	// chooses AgentCommand; the Server may only ask for a cwd inside Root.
	AgentACP     bool
	AgentCommand string
	// OnSession persists the authenticated identity before local plane setup.
	// It does not imply readiness; use SuperviseOptions.OnReady for that.
	OnSession func(Session) error
}

type Session struct {
	SessionID    string
	WorkspaceID  string
	ConnectorID  string
	SessionToken string
	Endpoint     string
	Root         string
	Label        string
	Platform     string
	Capabilities remoteconnector.Capabilities
}

type Connector struct {
	ws          *websocket.Conn
	fs          *filesystem
	mount       *remotefs.Authority
	mountLeases *mountLeasePlane
	writePlane  writePlane
	watch       watchPlane
	remoteExec  *remoteExecPlane
	jobs        *jobManager
	approvals   *approvalManager
	agentACP    *agentACPManager
	config      Config
	session     Session

	writeMu sync.Mutex
}

// ConnectURL derives the WebSocket endpoint from a Server profile endpoint.
// An existing path prefix is preserved for reverse-proxied deployments.
func ConnectURL(endpoint string) (string, error) {
	if err := network.ValidateEndpoint(endpoint); err != nil {
		return "", err
	}
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Host == "" {
		return "", errors.New("workspace connector endpoint is invalid")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http":
		parsed.Scheme = "ws"
	case "https":
		parsed.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", errors.New("workspace connector endpoint must be http(s) or ws(s)")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + remoteconnector.ConnectPath
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}

// Dial performs the hello handshake once. Call Serve to keep the session open;
// reconnects are the caller's decision so token rotation stays explicit.
func Dial(ctx context.Context, config Config) (*Connector, error) {
	root := strings.TrimSpace(config.Root)
	files, err := newFilesystem(root)
	if err != nil {
		return nil, err
	}
	connectURL, err := ConnectURL(config.Endpoint)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(config.Token) == "" {
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeInvalidToken, "workspace connector token is required")
	}
	if config.EnrollmentToken != "" {
		if config.ExperimentalWriteStateDir == "" || config.WorkspaceID != "" || !remoteconnector.ValidEnrollmentToken(config.EnrollmentToken) || (config.ResumeEnrollment && config.Token != config.EnrollmentToken) {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeInvalidPayload, "invalid recoverable native enrollment configuration")
		}
	} else if config.ResumeEnrollment {
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeInvalidPayload, "missing enrollment recovery token")
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, 15*time.Second)
	ws, _, err := websocket.Dial(dialCtx, connectURL, &websocket.DialOptions{
		HTTPClient:      &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		CompressionMode: websocket.CompressionDisabled,
		HTTPHeader:      http.Header{"User-Agent": []string{"aih-workspace-connector"}},
	})
	cancelDial()
	if err != nil {
		return nil, fmt.Errorf("connect workspace connector: %w", err)
	}
	ws.SetReadLimit(clientReadLimit)
	closeOnError := func() { _ = ws.CloseNow() }

	experimental := config.ExperimentalWriteStateDir != ""
	mountSupported := remotefs.MountSupported() && (runtime.GOOS != "windows" || experimental)
	if runtime.GOOS == "windows" && experimental && (config.EnableRemoteExec || config.EnableRemotePTY) {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "Windows native authority does not grant Mac-targeted command or PTY capability")
	}
	remoteExecEnabled := config.EnableRemoteExec && experimental && mountSupported && !config.DisableCommand
	if config.RequireRemoteExecSandbox {
		if !remoteExecEnabled {
			closeOnError()
			return nil, errors.New("isolated command execution requires native remote exec")
		}
		if config.EnableRemotePTY && (config.ptyLifetime == nil || !config.ptyLifetime.isolated) {
			closeOnError()
			return nil, errors.New("isolated execution cannot use an unrestricted PTY supervisor")
		}
		if _, err := sandboxLauncher(); err != nil {
			closeOnError()
			return nil, err
		}
	}
	ptyEnabled := config.EnableRemotePTY && remoteExecEnabled && config.ptyLifetime != nil
	if config.EnableRemotePTY && !ptyEnabled {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "PTY requires explicit native supervisor")
	}
	if config.EnableRemoteExec && !remoteExecEnabled {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "remote exec requires isolated experimental state and explicit command enablement")
	}
	commands := !config.DisableCommand && !experimental
	agentACPEnabled := config.AgentACP && strings.TrimSpace(config.AgentCommand) != "" && !experimental
	capabilities := remoteconnector.NormalizeCapabilities(remoteconnector.Capabilities{
		RemotePTY: ptyEnabled, MountBinaryRead: config.EnableBinaryRead && mountSupported, RemoteExec: remoteExecEnabled, MountWatch: config.EnableRemoteWatch && mountSupported, MountWrite: experimental && mountSupported, RemoteFSMount: mountSupported, RemoteFSRead: true, ReadFile: true, WriteFile: !experimental, ListDirectory: true, Search: !experimental,
		RunCommand: commands, Approval: commands || remoteExecEnabled,
		StartJob: commands, WatchJob: commands || remoteExecEnabled, InterruptJob: commands || remoteExecEnabled,
		AgentACP: agentACPEnabled,
	})
	hello := remoteconnector.Hello{
		Type:            remoteconnector.MessageHello,
		ReadyHandshake:  true,
		EnrollmentToken: config.EnrollmentToken, ResumeEnrollment: config.ResumeEnrollment,
		Token:        strings.TrimSpace(config.Token),
		WorkspaceID:  strings.TrimSpace(config.WorkspaceID),
		ConnectorID:  strings.TrimSpace(config.ConnectorID),
		RootLabel:    filepath.Base(files.sandbox.root),
		Platform:     runtime.GOOS,
		Capabilities: capabilities,
	}
	payload, _ := json.Marshal(hello)
	helloType := remoteconnector.MessageHello
	if config.EnrollmentToken != "" {
		helloType = remoteconnector.MessageHelloEnrollV2
	}
	if err := writeMessage(ctx, ws, remoteconnector.Message{
		Type: helloType, Payload: payload,
	}, nil); err != nil {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeConnectorDisconnected, "cannot send connector hello")
	}
	frame, err := readMessage(ctx, ws, clientHandshakeWait)
	if err != nil {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeConnectorDisconnected, "server did not accept the connector hello")
	}
	if frame.Type == remoteconnector.MessageError {
		closeOnError()
		return nil, messageError(frame)
	}
	if frame.Type != remoteconnector.MessageHelloAccepted {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "server returned an unexpected hello response")
	}
	var accepted remoteconnector.HelloAccepted
	if err := json.Unmarshal(frame.Payload, &accepted); err != nil {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "server returned an invalid hello acceptance")
	}
	if strings.TrimSpace(accepted.WorkspaceID) == "" || strings.TrimSpace(accepted.SessionID) == "" {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "server did not bind a workspace")
	}
	if config.EnrollmentToken != "" && (!accepted.EnrollmentRecovery || accepted.SessionToken != config.EnrollmentToken || !accepted.ReadyHandshake) {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "Hub did not confirm original recoverable enrollment identity")
	}
	token := strings.TrimSpace(accepted.SessionToken)
	if token == "" {
		token = strings.TrimSpace(config.Token)
	}
	connectorID := strings.TrimSpace(accepted.ConnectorID)
	if connectorID == "" {
		connectorID = strings.TrimSpace(config.ConnectorID)
	}
	// The local declaration is also an authorization ceiling: a remote
	// server cannot re-enable legacy shell/write or ACP on a native-only
	// connector by returning a broader hello acceptance.
	granted := remoteconnector.IntersectCapabilities(capabilities, accepted.Capabilities)
	if len(granted.NamesOrDerived()) == 0 {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "no locally authorized connector capability")
	}
	session := Session{
		SessionID: accepted.SessionID, WorkspaceID: accepted.WorkspaceID,
		ConnectorID: connectorID, SessionToken: token,
		Endpoint: config.Endpoint, Root: files.sandbox.root,
		Label: config.Label, Platform: runtime.GOOS,
		Capabilities: granted,
	}
	// Enrollment codes are single-use. Save the authenticated binding before
	// opening local planes, which may fail (lease, permissions, journal, watch).
	// Never report readiness until all those planes have initialized.
	if config.WorkspaceID != "" && (session.WorkspaceID != config.WorkspaceID || (config.ConnectorID != "" && session.ConnectorID != config.ConnectorID)) {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "server changed the saved connector identity")
	}
	if session.SessionToken == "" || session.ConnectorID == "" || (config.WorkspaceID == "" && accepted.SessionToken == "") {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "missing durable connector identity")
	}
	if config.OnSession != nil {
		if err := config.OnSession(session); err != nil {
			closeOnError()
			return nil, errors.Join(errSessionPersistence, fmt.Errorf("persist workspace connector session: %w", err))
		}
	}
	if experimental && !accepted.ReadyHandshake {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "native workspace requires a readiness-aware Hub")
	}
	var mount *remotefs.Authority
	if session.Capabilities.RemoteFSMount {
		mount, err = remotefs.NewAuthority(files.sandbox.root)
		if err != nil {
			closeOnError()
			return nil, fmt.Errorf("open remote filesystem authority: %w", err)
		}
	}
	var writer writePlane
	if experimental {
		if !session.Capabilities.MountWrite || mount == nil {
			if mount != nil {
				mount.Close()
			}
			closeOnError()
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "experimental mount write enrollment required")
		}
		raw, _ := json.Marshal(remoteconnector.MountPathRequest{Path: "."})
		v, lookupErr := mount.Execute(ctx, remoteconnector.OperationMountLookup, raw)
		md, ok := v.(remoteconnector.MountMetadata)
		if lookupErr != nil || !ok || md.Identity == "" {
			mount.Close()
			closeOnError()
			return nil, errors.Join(errWriteAuthorityChanged, lookupErr)
		}
		if config.writeLifetime != nil {
			writer, err = config.writeLifetime.bind(ctx, files.sandbox.root, config.ExperimentalWriteStateDir, session.WorkspaceID, md.Identity)
		} else {
			writer, err = newWritePlane(ctx, files.sandbox.root, config.ExperimentalWriteStateDir, session.WorkspaceID)
			if err == nil {
				if e := writer.ValidateAuthority(md.Identity); e != nil {
					_ = writer.Close()
					writer = nil
					err = errors.Join(errWriteAuthorityChanged, e)
				}
			}
		}
		if err != nil {
			mount.Close()
			closeOnError()
			return nil, fmt.Errorf("open experimental write plane: %w", err)
		}
	}
	var watch watchPlane
	if config.EnableRemoteWatch {
		if !session.Capabilities.MountWatch {
			if writer != nil {
				_ = writer.Close()
			}
			if mount != nil {
				mount.Close()
			}
			closeOnError()
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "remote watch not granted")
		}
		raw, _ := json.Marshal(remoteconnector.MountPathRequest{Path: "."})
		var md remoteconnector.MountMetadata
		if mount == nil {
			err = errWriteAuthorityChanged
		} else {
			v, e := mount.Execute(ctx, remoteconnector.OperationMountLookup, raw)
			var ok bool
			md, ok = v.(remoteconnector.MountMetadata)
			if e != nil || !ok || md.Identity == "" {
				err = errors.Join(errWriteAuthorityChanged, e)
			}
		}
		if err == nil {
			if config.watchLifetime != nil {
				watch, err = config.watchLifetime.bind(files.sandbox.root, session.WorkspaceID, md.Identity)
			} else {
				watch, err = openBoundWatch(files.sandbox.root, md.Identity)
			}
		}
		if err != nil {
			if writer != nil {
				_ = writer.Close()
			}
			if mount != nil {
				mount.Close()
			}
			closeOnError()
			return nil, fmt.Errorf("open remote watch: %w", err)
		}
	}
	executable, _ := os.Executable()
	jobs := newJobManager(files, config.StateDir, executable)
	approvals := newApprovalManager(config.ApprovalMode)
	var remoteExec *remoteExecPlane
	if remoteExecEnabled {
		cleanup := func() {
			if watch != nil {
				watch.Close()
			}
			if writer != nil {
				_ = writer.Close()
			}
			if mount != nil {
				mount.Close()
			}
			closeOnError()
		}
		if !session.Capabilities.RemoteExec || mount == nil {
			cleanup()
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "experimental remote exec enrollment required")
		}
		raw, _ := json.Marshal(remoteconnector.MountPathRequest{Path: "."})
		v, err := mount.Execute(ctx, remoteconnector.OperationMountLookup, raw)
		if err != nil {
			cleanup()
			return nil, err
		}
		md, ok := v.(remoteconnector.MountMetadata)
		if !ok || md.Identity == "" {
			cleanup()
			return nil, errors.New("missing root authority identity")
		}
		jobs = newJobManager(files, filepath.Join(config.ExperimentalWriteStateDir, "exec-jobs"), executable)
		if config.RequireRemoteExecSandbox {
			jobs.isolationIdentity = md.Identity
		}
		approvals = newApprovalManager(remoteconnector.ApprovalModeAll)
		remoteExec, err = newRemoteExecPlane(ctx, config.ExperimentalWriteStateDir, session.WorkspaceID, md.Identity, jobs, approvals)
		if err != nil {
			cleanup()
			return nil, err
		}
	}
	if ptyEnabled {
		cleanup := func() {
			if remoteExec != nil {
				remoteExec.Close()
			}
			if watch != nil {
				watch.Close()
			}
			if writer != nil {
				_ = writer.Close()
			}
			if mount != nil {
				mount.Close()
			}
			closeOnError()
		}
		if !session.Capabilities.RemotePTY {
			cleanup()
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "PTY not granted")
		}
		raw, _ := json.Marshal(remoteconnector.MountPathRequest{Path: "."})
		v, err := mount.Execute(ctx, remoteconnector.OperationMountLookup, raw)
		if err != nil {
			cleanup()
			return nil, err
		}
		md, ok := v.(remoteconnector.MountMetadata)
		if !ok || md.Identity == "" {
			cleanup()
			return nil, errors.New("missing PTY root identity")
		}
		if err = config.ptyLifetime.bind(ctx, config.ExperimentalWriteStateDir, session.WorkspaceID, md.Identity, files.sandbox.root); err != nil {
			cleanup()
			return nil, err
		}
	}
	var agentACP *agentACPManager
	if agentACPEnabled {
		agentACP = newAgentACPManager(files.sandbox.root, config.AgentCommand)
	}
	connector := &Connector{
		ws: ws, fs: files, mount: mount, mountLeases: newMountLeasePlane(mount, writer), writePlane: writer, watch: watch, remoteExec: remoteExec, jobs: jobs,
		approvals: approvals, agentACP: agentACP,
		config: config, session: session,
	}
	if accepted.ReadyHandshake {
		if err = connector.confirmReady(ctx); err != nil {
			connector.Close()
			if agentACP != nil {
				agentACP.closeAll()
			}
			return nil, err
		}
	}
	return connector, nil
}

func (connector *Connector) Session() Session { return connector.session }

// Serve owns the connected session. It returns ctx.Err() on cancellation, a
// permanent protocol error when reconnecting cannot help, and a transport error
// otherwise.
func (connector *Connector) Serve(ctx context.Context) error {
	if connector == nil || connector.ws == nil {
		return errors.New("workspace connector is not connected")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	heartbeat := connector.config.Heartbeat
	if heartbeat <= 0 {
		heartbeat = defaultHeartbeat
	}
	requestTimeout := connector.config.RequestTimeout
	if requestTimeout <= 0 {
		requestTimeout = defaultRequestTimeout
	}
	maxConcurrent := connector.config.MaxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = defaultMaxConcurrent
	}
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(heartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-connCtx.Done():
				return
			case <-ticker.C:
				if err := connector.send(connCtx, remoteconnector.Message{Type: remoteconnector.MessageHeartbeat}); err != nil {
					_ = connector.ws.CloseNow()
					return
				}
				pingCtx, pingCancel := context.WithTimeout(connCtx, 5*time.Second)
				err := connector.ws.Ping(pingCtx)
				pingCancel()
				if err != nil {
					_ = connector.ws.CloseNow()
					return
				}
			}
		}
	}()

	semaphore := make(chan struct{}, maxConcurrent)
	leaseDone := make(chan struct{})
	go func() { defer close(leaseDone); connector.mountLeases.reapLoop(connCtx) }()
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
		<-leaseDone
		connector.mountLeases.Close()
		if connector.remoteExec != nil {
			connector.remoteExec.Close()
		}
		if connector.watch != nil {
			connector.watch.Close()
		}
		if connector.writePlane != nil {
			_ = connector.writePlane.Close()
		}
		if connector.mount != nil {
			connector.mount.Close()
		}
		if connector.agentACP != nil {
			connector.agentACP.closeAll()
		}
		<-heartbeatDone
		_ = connector.ws.CloseNow()
	}()

	for {
		frame, err := readMessage(connCtx, connector.ws, clientReadIdle)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("workspace connector session disconnected")
		}
		switch frame.Type {
		case remoteconnector.MessageRequest:
			if strings.TrimSpace(frame.ID) == "" {
				continue
			}
			select {
			case semaphore <- struct{}{}:
			case <-connCtx.Done():
				return connCtx.Err()
			}
			workers.Add(1)
			go func(message remoteconnector.Message) {
				defer workers.Done()
				defer func() { <-semaphore }()
				requestCtx, requestCancel := context.WithTimeout(connCtx, connector.requestBudget(message, requestTimeout))
				defer requestCancel()
				if connector.session.Capabilities.MountBinaryRead && remoteconnector.BinaryReadOperation(message.Operation) && !jsonOnlyRead(message.Payload) {
					out, err := connector.dispatch(requestCtx, message)
					if err == nil {
						if read, ok := out.(remoteconnector.RemoteFSReadResult); ok {
							if raw, encodeErr := remoteconnector.EncodeBinaryRead(message.ID, read); encodeErr == nil {
								connector.writeMu.Lock()
								writeCtx, cancel := context.WithTimeout(connCtx, clientWriteWait)
								err = connector.ws.Write(writeCtx, websocket.MessageBinary, raw)
								cancel()
								connector.writeMu.Unlock()
								if err != nil {
									_ = connector.ws.CloseNow()
								}
								return
							}
						}
						err = remoteconnector.NewProtocolError(remoteconnector.CodeInternal, "cannot encode binary read result")
					}
					code := remoteconnector.ErrorCode(err)
					_ = connector.send(connCtx, remoteconnector.Message{Type: remoteconnector.MessageError, ID: message.ID, Error: &remoteconnector.Error{Code: code, Message: "binary read failed"}})
					return
				}
				response := connector.execute(requestCtx, message)
				_ = connector.send(connCtx, response)
			}(frame)
		case remoteconnector.MessageError:
			// A Server-side error frame is only terminal when it invalidates the
			// token or the protocol. Other errors are per-request and are delivered
			// through Call on the Server side.
			if frame.Error != nil && remoteconnector.IsPermanent(frame.Error.Code) {
				return remoteconnector.NewProtocolError(frame.Error.Code, frame.Error.Message)
			}
		case remoteconnector.MessageGoodbye:
			return nil
		}
	}
}

// requestBudget lets a run_command call carry its own (bounded) timeout instead
// of inheriting the short file-operation budget. The extra grace covers process
// startup, output draining and the response frame.
func (connector *Connector) requestBudget(message remoteconnector.Message, fallback time.Duration) time.Duration {
	switch message.Operation {
	case remoteconnector.OperationRunCommand:
		var request remoteconnector.RunCommandRequest
		if len(message.Payload) > 0 {
			_ = json.Unmarshal(message.Payload, &request)
		}
		return remoteconnector.CommandTimeout(request.TimeoutMS) + 10*time.Second
	case remoteconnector.OperationWatchJob:
		var request remoteconnector.WatchJobRequest
		if len(message.Payload) > 0 {
			_ = json.Unmarshal(message.Payload, &request)
		}
		return remoteconnector.JobWait(request.WaitMS) + 10*time.Second
	case remoteconnector.OperationReadAgentACP:
		return 35 * time.Second
	default:
		return fallback
	}
}

// approvalGate stops a command before execution when the local policy requires
// an explicit decision. It runs before dispatch so neither run_command nor
// start_job can bypass approval.
func (connector *Connector) approvalGate(request remoteconnector.Message) error {
	switch request.Operation {
	case remoteconnector.OperationRunCommand:
		var input remoteconnector.RunCommandRequest
		if err := json.Unmarshal(request.Payload, &input); err != nil {
			return nil
		}
		return connector.approvals.Require(input.Command, input.Cwd, input.ApprovalID)
	case remoteconnector.OperationStartJob:
		var input remoteconnector.StartJobRequest
		if err := json.Unmarshal(request.Payload, &input); err != nil {
			return nil
		}
		return connector.approvals.Require(input.Command, input.Cwd, input.ApprovalID)
	default:
		return nil
	}
}

func (connector *Connector) execute(ctx context.Context, request remoteconnector.Message) remoteconnector.Message {
	result, err := connector.dispatch(ctx, request)
	if err != nil {
		code := remoteconnector.ErrorCode(err)
		message := ""
		var protocolErr *remoteconnector.ProtocolError
		if errors.As(err, &protocolErr) {
			message = protocolErr.Message
		}
		return remoteconnector.Message{
			Type: remoteconnector.MessageError, ID: request.ID,
			Error: &remoteconnector.Error{Code: code, Message: message},
		}
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return remoteconnector.Message{
			Type: remoteconnector.MessageError, ID: request.ID,
			Error: &remoteconnector.Error{Code: remoteconnector.CodeInternal, Message: "cannot encode operation result"},
		}
	}
	return remoteconnector.Message{Type: remoteconnector.MessageResponse, ID: request.ID, Payload: encoded}
}

func (connector *Connector) dispatch(ctx context.Context, request remoteconnector.Message) (any, error) {
	if remoteconnector.IsMountReadOperation(request.Operation) || remoteconnector.IsMountWriteOperation(request.Operation) {
		if !remoteconnector.SupportsOperation(connector.session.Capabilities, request.Operation) {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "mount operation not granted")
		}
		return connector.mountLeases.dispatch(ctx, request, connector.dispatchCore)
	}
	return connector.dispatchCore(ctx, request)
}
func (connector *Connector) dispatchCore(ctx context.Context, request remoteconnector.Message) (any, error) {
	if connector.config.ExperimentalWriteStateDir != "" && !remoteconnector.SupportsOperation(connector.session.Capabilities, request.Operation) {
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "operation is not granted for experimental workspace")
	}
	if remoteconnector.IsPTYOperation(request.Operation) {
		if connector.config.ptyLifetime == nil || !remoteconnector.SupportsOperation(connector.session.Capabilities, request.Operation) {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "PTY not granted")
		}
		if request.Operation != remoteconnector.OperationPTYCancelOwned {
			raw, _ := json.Marshal(remoteconnector.MountPathRequest{Path: "."})
			if _, err := connector.mount.Execute(ctx, remoteconnector.OperationMountLookup, raw); err != nil {
				return nil, remoteFSError(err)
			}
		}
		return connector.config.ptyLifetime.dispatch(ctx, connector.fs, connector.approvals, request)
	}
	if request.Operation == remoteconnector.OperationRemoteExecInspect || request.Operation == remoteconnector.OperationRemoteExecStartOwned || request.Operation == remoteconnector.OperationRemoteExecStart || request.Operation == remoteconnector.OperationRemoteExecCancelOwned || request.Operation == remoteconnector.OperationRemoteExecCancelLaunch {
		if connector.remoteExec == nil || !remoteconnector.SupportsOperation(connector.session.Capabilities, request.Operation) {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "remote exec not granted")
		}
		if request.Operation == remoteconnector.OperationRemoteExecInspect {
			return connector.remoteExec.Identity()
		}
		var in remoteconnector.RemoteExecStartRequest
		if err := decodePayload(request.Payload, &in); err != nil {
			return nil, err
		}
		if (request.Operation == remoteconnector.OperationRemoteExecStartOwned || request.Operation == remoteconnector.OperationRemoteExecCancelOwned) && in.AuthorityJournal == "" {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeInvalidPayload, "owned launch requires journal identity")
		}
		// Cancellation owns an exact journal fingerprint and spool, not a
		// pathname in the exported root. It must remain possible after root loss.
		if request.Operation == remoteconnector.OperationRemoteExecCancelOwned || request.Operation == remoteconnector.OperationRemoteExecCancelLaunch {
			return connector.remoteExec.CancelLaunch(ctx, in)
		}
		// Revalidate the pinned root before resolving an authority cwd.
		raw, _ := json.Marshal(remoteconnector.MountPathRequest{Path: "."})
		if _, err := connector.mount.Execute(ctx, remoteconnector.OperationMountLookup, raw); err != nil {
			return nil, remoteFSError(err)
		}
		return connector.remoteExec.Start(ctx, in)
	}
	if remoteconnector.IsMountWriteOperation(request.Operation) {
		if connector.writePlane == nil || !remoteconnector.SupportsOperation(connector.session.Capabilities, request.Operation) {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "experimental mount write is not granted")
		}
		return dispatchWritePlane(ctx, connector.writePlane, request)
	}
	if request.Operation == remoteconnector.OperationMountWatch {
		if connector.watch == nil || !remoteconnector.SupportsOperation(connector.session.Capabilities, request.Operation) {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "remote watch is not granted")
		}
		var in remoteconnector.MountWatchRequest
		if err := decodePayload(request.Payload, &in); err != nil {
			return nil, err
		}
		out, err := connector.watch.Poll(ctx, in)
		return out, remoteFSError(err)
	}
	if request.Operation == remoteconnector.OperationMountReadConditional {
		return connector.readConditional(ctx, request.Payload)
	}
	if request.Operation == remoteconnector.OperationMountLookupBatch {
		return connector.lookupBatch(ctx, request.Payload)
	}
	if remoteconnector.IsMountReadOperation(request.Operation) {
		if connector.mount == nil || !remoteconnector.SupportsOperation(connector.session.Capabilities, request.Operation) {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "remote mount reads are not granted")
		}
		result, err := connector.mount.Execute(ctx, request.Operation, request.Payload)
		return result, remoteFSError(err)
	}
	if (request.Operation == remoteconnector.OperationRemoteFSStat || request.Operation == remoteconnector.OperationRemoteFSRead) &&
		!remoteconnector.SupportsOperation(connector.session.Capabilities, request.Operation) {
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "remote filesystem reads are not granted")
	}
	if err := connector.approvalGate(request); err != nil {
		return nil, err
	}
	switch request.Operation {
	case remoteconnector.OperationListApprovals:
		return connector.approvals.List(), nil
	case remoteconnector.OperationDecideApproval:
		var input remoteconnector.DecideApprovalRequest
		if err := decodePayload(request.Payload, &input); err != nil {
			return nil, err
		}
		view, err := connector.approvals.Decide(input.ID, input.Approve)
		if err != nil {
			return nil, err
		}
		return remoteconnector.DecideApprovalResult{Approval: view}, nil
	case remoteconnector.OperationStartJob, remoteconnector.OperationWatchJob, remoteconnector.OperationInterruptJob:
		return connector.jobs.execute(ctx, request.Operation, request.Payload)
	case remoteconnector.OperationStartAgentACP, remoteconnector.OperationWriteAgentACP,
		remoteconnector.OperationReadAgentACP, remoteconnector.OperationCloseAgentACP:
		if connector.agentACP == nil {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "agent_acp is not enabled")
		}
		switch request.Operation {
		case remoteconnector.OperationStartAgentACP:
			return connector.agentACP.start(ctx, request.Payload)
		case remoteconnector.OperationWriteAgentACP:
			return nil, connector.agentACP.write(request.Payload)
		case remoteconnector.OperationReadAgentACP:
			return connector.agentACP.read(ctx, request.Payload)
		default:
			return nil, connector.agentACP.close(request.Payload)
		}
	default:
		return connector.fs.execute(ctx, request.Operation, request.Payload)
	}
}

func (connector *Connector) send(ctx context.Context, message remoteconnector.Message) error {
	return writeMessage(ctx, connector.ws, message, &connector.writeMu)
}

func (connector *Connector) Close() {
	if connector == nil || connector.ws == nil {
		return
	}
	goodbye, _ := json.Marshal(remoteconnector.Message{Type: remoteconnector.MessageGoodbye})
	writeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	_ = connector.ws.Write(writeCtx, websocket.MessageText, goodbye)
	cancel()
	_ = connector.ws.Close(websocket.StatusNormalClosure, "client_stop")
	if connector.remoteExec != nil {
		connector.remoteExec.Close()
	}
	if connector.watch != nil {
		connector.watch.Close()
	}
	if connector.writePlane != nil {
		_ = connector.writePlane.Close()
	}
	if connector.mount != nil {
		connector.mount.Close()
	}
}

func writeMessage(ctx context.Context, ws *websocket.Conn, message remoteconnector.Message, mutex *sync.Mutex) error {
	encoded, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if mutex != nil {
		mutex.Lock()
		defer mutex.Unlock()
	}
	writeCtx, cancel := context.WithTimeout(ctx, clientWriteWait)
	defer cancel()
	return ws.Write(writeCtx, websocket.MessageText, encoded)
}

func readMessage(ctx context.Context, ws *websocket.Conn, timeout time.Duration) (remoteconnector.Message, error) {
	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	frameType, raw, err := ws.Read(readCtx)
	if err != nil {
		return remoteconnector.Message{}, err
	}
	if frameType != websocket.MessageText {
		return remoteconnector.Message{}, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "server frame must be text")
	}
	var message remoteconnector.Message
	if err := json.Unmarshal(raw, &message); err != nil {
		return remoteconnector.Message{}, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "server frame is not valid JSON")
	}
	return message, nil
}

func messageError(message remoteconnector.Message) error {
	if message.Error == nil {
		return remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "server rejected the connector")
	}
	return remoteconnector.NewProtocolError(message.Error.Code, message.Error.Message)
}

func jsonOnlyRead(raw json.RawMessage) bool {
	var r struct {
		JSONOnly bool `json:"jsonOnly"`
	}
	_ = json.Unmarshal(raw, &r)
	return r.JSONOnly
}
