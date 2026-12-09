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
	"github.com/madou1217/ai_home/internal/runtime/wslhost"
)

const (
	defaultHeartbeat      = 15 * time.Second
	defaultRequestTimeout = 30 * time.Second
	defaultMaxConcurrent  = 32
	clientReadLimit       = 8 * 1024 * 1024
	clientWriteWait       = 30 * time.Second
	clientPingTimeout     = 20 * time.Second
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
	// WSL fields are required to enable isolated RemoteExec on a Windows
	// NTFS authority. WSL only receives a DrvFS execution view; it never owns
	// the authoritative file or journal handles.
	WSLDistribution       string
	WSLWorkspaceRootLinux string
	WSLStateDirLinux      string
	WSLSupervisorRoot     string
	EnableRemotePTY       bool
	ptyLifetime           *ptyPlane
	writeLifetime         *writeLifetime
	watchLifetime         *watchLifetime
	conflictLifetime      *conflictPlane
	// OnSession persists the authenticated identity before local plane setup.
	// It does not imply readiness; use SuperviseOptions.OnReady for that.
	OnSession func(Session) error
	// HTTPClient optionally overrides the HTTP client used for WebSocket
	// dialing (for example, a FabricHTTPTransport client). Redirect denial is
	// always enforced on a shallow copy; nil uses the standard direct client.
	HTTPClient *http.Client
}

type Session struct {
	RangeBinaryRead  bool
	MountBinaryWrite bool
	SessionID        string
	WorkspaceID      string
	ConnectorID      string
	SessionToken     string
	Endpoint         string
	Root             string
	Label            string
	Platform         string
	Capabilities     remoteconnector.Capabilities
}

type Connector struct {
	ws          *websocket.Conn
	writer      *remoteconnector.PriorityFrameWriter
	fs          *filesystem
	mount       *remotefs.Authority
	mountLeases *mountLeasePlane
	wslBroker   *wslMountBroker
	wslMount    *wslhost.MountProcess
	writePlane  writePlane
	watch       watchPlane
	conflicts   *conflictPlane
	remoteExec  *remoteExecPlane
	jobs        *jobManager
	approvals   *approvalManager

	config  Config
	session Session

	// beforeSendResponseForTest simulates a process exit after dispatch has
	// committed a mutation but before its WebSocket response is written.
	// It is nil in production.
	beforeSendResponseForTest func(remoteconnector.Message, remoteconnector.Message)

	writeMu sync.Mutex

	lifecycleMu sync.Mutex
	serving     bool
	closed      bool
	serveDone   chan struct{}
	serveCancel context.CancelFunc
	cleanupMu   sync.Mutex
	cleanupDone bool
	cleanupErr  error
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
func Dial(ctx context.Context, config Config) (_ *Connector, dialErr error) {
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
	dialClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if config.HTTPClient != nil {
		isolated := *config.HTTPClient
		isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		dialClient = &isolated
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, 15*time.Second)
	ws, _, err := websocket.Dial(dialCtx, connectURL, &websocket.DialOptions{
		HTTPClient:      dialClient,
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
	wslBackend := runtime.GOOS == "windows" && strings.TrimSpace(config.WSLDistribution) != ""
	if config.WSLDistribution != "" && runtime.GOOS != "windows" {
		closeOnError()
		return nil, errors.New("WSL execution backend is only available on Windows")
	}
	if runtime.GOOS == "windows" && experimental && config.EnableRemoteExec && !wslBackend {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "Windows RemoteExec requires an explicitly selected WSL2 sandbox")
	}
	if wslBackend && (!experimental || !config.EnableRemoteExec || !config.RequireRemoteExecSandbox || config.DisableCommand) {
		closeOnError()
		return nil, errors.New("WSL execution requires native write authority and mandatory sandboxing")
	}
	mountSupported := remotefs.MountSupported() && (runtime.GOOS != "windows" || experimental)
	remoteExecEnabled := config.EnableRemoteExec && experimental && mountSupported && !config.DisableCommand && (runtime.GOOS != "windows" || wslBackend)
	var wslInfo wslhost.RuntimeInfo
	if wslBackend {
		var inspectErr error
		wslInfo, inspectErr = wslhost.InspectWorkspace(ctx, config.WSLDistribution, config.Root, config.ExperimentalWriteStateDir)
		if inspectErr != nil || !wslInfo.ExecutionReady || !wslInfo.DrvFSVerified || !wslInfo.WorkspaceBindProbe || wslInfo.WorkspaceRootLinux != config.WSLWorkspaceRootLinux || wslInfo.StateDirLinux != config.WSLStateDirLinux {
			closeOnError()
			return nil, errors.New("WSL2 execution preflight or NTFS path mapping is not ready")
		}
		if !wslInfo.ExecutionBoundaryReady {
			closeOnError()
			return nil, errors.New("WSL2 authority execution boundary is not ready: " + wslInfo.ExecutionBoundaryBlocker)
		}
		stateRoot, prepareErr := wslhost.Prepare(ctx, config.WSLDistribution)
		if prepareErr != nil || stateRoot != config.WSLSupervisorRoot {
			closeOnError()
			return nil, errors.New("WSL private ext4 supervisor state is unavailable or changed")
		}
	}
	if config.RequireRemoteExecSandbox {
		if !remoteExecEnabled {
			closeOnError()
			return nil, errors.New("isolated command execution requires native remote exec")
		}
		if config.EnableRemotePTY && (config.ptyLifetime == nil || !config.ptyLifetime.isolated) {
			closeOnError()
			return nil, errors.New("isolated execution cannot use an unrestricted PTY supervisor")
		}
		if !wslBackend {
			if _, err := sandboxLauncher(); err != nil {
				closeOnError()
				return nil, err
			}
		}
	}
	ptyEnabled := config.EnableRemotePTY && remoteExecEnabled && config.ptyLifetime != nil && (!wslBackend || wslInfo.PTYReady)
	if config.EnableRemotePTY && !ptyEnabled && !(wslBackend && !wslInfo.PTYReady) {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "PTY requires explicit native supervisor")
	}
	if config.EnableRemoteExec && !remoteExecEnabled {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "remote exec requires isolated experimental state and explicit command enablement")
	}
	commands := !config.DisableCommand && !experimental

	capabilities := remoteconnector.NormalizeCapabilities(remoteconnector.Capabilities{
		RemotePTY: ptyEnabled, MountBinaryRead: config.EnableBinaryRead && mountSupported, RemoteExec: remoteExecEnabled, MountWatch: config.EnableRemoteWatch && mountSupported, MountWrite: experimental && mountSupported, MountLeaseProtocol: experimental && mountSupported, RemoteFSMount: mountSupported, RemoteFSRead: true, ReadFile: true, WriteFile: !experimental, ListDirectory: true, Search: !experimental,
		RunCommand: commands, Approval: commands || remoteExecEnabled,
		StartJob: commands, WatchJob: commands || remoteExecEnabled, InterruptJob: commands || remoteExecEnabled,
	})
	hello := remoteconnector.Hello{
		RangeBinaryRead:  true,
		MountBinaryWrite: experimental && mountSupported,
		Type:             remoteconnector.MessageHello,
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
	// The local declaration is an authorization ceiling for positive feature
	// flags and operation support. Server-owned lease enforcement is carried
	// forward from the accepted grant and cannot be downgraded by the client.
	granted := remoteconnector.IntersectCapabilities(accepted.Capabilities, capabilities)
	if accepted.Capabilities.MountLeaseRequired && (!granted.MountLeaseProtocol || !granted.MountLeaseRequired) {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "server requires managed mount lease v2 but the connector grant is incomplete")
	}
	if len(granted.NamesOrDerived()) == 0 {
		closeOnError()
		return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "no locally authorized connector capability")
	}
	session := Session{
		RangeBinaryRead:  accepted.RangeBinaryRead && remoteconnector.SupportsOperation(granted, remoteconnector.OperationRemoteFSRead),
		MountBinaryWrite: accepted.MountBinaryWrite && granted.MountWrite && remoteconnector.SupportsOperation(granted, remoteconnector.OperationMountWriteHandle),
		SessionID:        accepted.SessionID, WorkspaceID: accepted.WorkspaceID,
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
		if experimental {
			mount, err = remotefs.NewAuthorityWithState(files.sandbox.root, config.ExperimentalWriteStateDir)
		} else {
			mount, err = remotefs.NewAuthority(files.sandbox.root)
		}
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
		if wslBackend {
			if config.ptyLifetime == nil {
				mount.Close()
				closeOnError()
				return nil, errors.New("WSL PTY recovery plane is unavailable")
			}
			canceller, cancelErr := newWSLPTYRecoveryCanceller(config.WSLDistribution, config.WSLSupervisorRoot)
			if cancelErr == nil {
				cancelErr = config.ptyLifetime.recoverWSLBeforeMount(ctx, config.ExperimentalWriteStateDir, session.WorkspaceID, session.ConnectorID, md.Identity, files.sandbox.root, canceller)
			}
			if cancelErr != nil {
				mount.Close()
				closeOnError()
				return nil, fmt.Errorf("recover prior WSL PTY process families before mounting: %w", cancelErr)
			}
			if config.EnableRemotePTY && !wslInfo.PTYReady {
				recoveryErr := config.ptyLifetime.disconnectWSL()
				mount.Close()
				closeOnError()
				return nil, errors.Join(errors.New("WSL2 PTY preflight is not ready: "+wslInfo.PTYBlocker), recoveryErr)
			}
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
	var approvals *approvalManager
	if !remoteExecEnabled {
		approvals, err = openConnectorApprovals(config.ApprovalMode, config.StateDir, session.WorkspaceID, session.SessionID)
		if err != nil {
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
			return nil, fmt.Errorf("open workspace approval broker: %w", err)
		}
	}
	conflicts := config.conflictLifetime
	if conflicts == nil {
		conflicts = newConflictPlane()
	}
	if writer != nil {
		writer = wrapTrackedWritePlane(writer, conflicts, session.WorkspaceID, files.sandbox.root)
	}
	connector := &Connector{
		ws: ws, writer: remoteconnector.NewPriorityFrameWriter(ws, clientWriteWait, func(error) { _ = ws.CloseNow() }),
		fs: files, mount: mount,
		mountLeases: newMountLeasePlane(mount, writer, session.ConnectorID, session.Capabilities.MountLeaseRequired),
		writePlane:  writer, watch: watch, conflicts: conflicts, jobs: jobs, approvals: approvals,
		config: config, session: session,
	}
	defer func() {
		if dialErr != nil {
			dialErr = errors.Join(dialErr, connector.Close())
		}
	}()
	var remoteExec *remoteExecPlane
	if remoteExecEnabled {
		if !session.Capabilities.RemoteExec || mount == nil {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "experimental remote exec enrollment required")
		}
		raw, _ := json.Marshal(remoteconnector.MountPathRequest{Path: "."})
		v, err := mount.Execute(ctx, remoteconnector.OperationMountLookup, raw)
		if err != nil {
			return nil, err
		}
		md, ok := v.(remoteconnector.MountMetadata)
		if !ok || md.Identity == "" {
			return nil, errors.New("missing root authority identity")
		}
		jobs = newJobManager(files, filepath.Join(config.ExperimentalWriteStateDir, "exec-jobs"), executable)
		if config.RequireRemoteExecSandbox {
			jobs.isolationIdentity = md.Identity
		}
		connector.jobs = jobs
		if wslBackend {
			jobs.wsl = &wslExecutionConfig{Distribution: config.WSLDistribution, StateRoot: config.WSLSupervisorRoot, WorkspaceRootLinux: config.WSLWorkspaceRootLinux, WorkspaceID: session.WorkspaceID, StateDirLinux: config.WSLStateDirLinux, WindowsRoot: config.Root, WindowsState: config.ExperimentalWriteStateDir, AuthorityIdentity: md.Identity}
		}

		approvals, err = openConnectorApprovals(remoteconnector.ApprovalModeAll, config.ExperimentalWriteStateDir, session.WorkspaceID, session.SessionID)
		if err != nil {
			return nil, fmt.Errorf("open remote exec approval broker: %w", err)
		}
		connector.approvals = approvals
		remoteExec, err = newRemoteExecPlane(ctx, config.ExperimentalWriteStateDir, session.WorkspaceID, session.ConnectorID, md.Identity, jobs, approvals)
		if err != nil {
			return nil, err
		}
		connector.remoteExec = remoteExec
		if wslBackend {
			// Hold the execution journal's ownership lock while recovering
			// previous jobs, before publishing any new mount generation.
			if err = jobs.retireWSLJobs(); err != nil {
				return nil, errors.Join(errWSLRetirementUnconfirmed, err)
			}
		}
	}
	if wslBackend {
		broker, brokerErr := newWSLMountBroker(connector, wslInfo.WSLGateway)
		if brokerErr != nil {
			return nil, brokerErr
		}
		connector.wslBroker = broker
		mountHelper, helperErr := wslhost.StartMountHelper(ctx, config.WSLDistribution, broker.endpoint(), session.WorkspaceID, config.WSLSupervisorRoot, broker.credential(), broker.certificatePin())
		connector.wslMount = mountHelper
		if helperErr != nil {
			return nil, helperErr
		}
		jobs.wsl.ExecutionRootLinux = mountHelper.Root
	}
	if ptyEnabled {
		if !session.Capabilities.RemotePTY {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "PTY not granted")
		}
		raw, _ := json.Marshal(remoteconnector.MountPathRequest{Path: "."})
		v, err := mount.Execute(ctx, remoteconnector.OperationMountLookup, raw)
		if err != nil {
			return nil, err
		}
		md, ok := v.(remoteconnector.MountMetadata)
		if !ok || md.Identity == "" {
			return nil, errors.New("missing PTY root identity")
		}
		if config.ptyLifetime.conflicts == nil {
			config.ptyLifetime.conflicts = conflicts
		}
		if wslBackend {
			starter, starterErr := newWSLPTYStarter(wslPTYConfig{
				Distribution: config.WSLDistribution, StateRoot: config.WSLSupervisorRoot,
				WorkspaceRoot: connector.wslMount.Root, DrvFSRoot: config.WSLWorkspaceRootLinux,
				WorkspaceID: session.WorkspaceID, WindowsRoot: config.Root,
				WindowsState: config.ExperimentalWriteStateDir, StateDirLinux: config.WSLStateDirLinux,
				AuthorityIdentity: md.Identity,
			})
			if starterErr != nil {
				return nil, starterErr
			}
			err = config.ptyLifetime.bindWithStarter(ctx, config.ExperimentalWriteStateDir, session.WorkspaceID, session.ConnectorID, md.Identity, files.sandbox.root, starter)
		} else {
			err = config.ptyLifetime.bind(ctx, config.ExperimentalWriteStateDir, session.WorkspaceID, session.ConnectorID, md.Identity, files.sandbox.root)
		}
		if err != nil {
			return nil, err
		}
	}
	if accepted.ReadyHandshake {
		if err = connector.confirmReady(ctx); err != nil {
			return nil, err
		}
	}
	return connector, nil
}

func (connector *Connector) Session() Session { return connector.session }

// Serve owns the connected session. It returns ctx.Err() on cancellation, a
// permanent protocol error when reconnecting cannot help, and a transport error
// otherwise.
func (connector *Connector) Serve(ctx context.Context) (serveErr error) {
	if connector == nil || connector.ws == nil {
		return errors.New("workspace connector is not connected")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	connector.lifecycleMu.Lock()
	if connector.closed || connector.serving {
		connector.lifecycleMu.Unlock()
		return errors.New("workspace connector is closed or already serving")
	}
	connCtx, cancel := context.WithCancel(ctx)
	connector.serving = true
	connector.serveDone = make(chan struct{})
	connector.serveCancel = cancel
	serveDone := connector.serveDone
	connector.lifecycleMu.Unlock()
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
					cancel()
					_ = connector.ws.CloseNow()
					return
				}
				pingCtx, pingCancel := context.WithTimeout(connCtx, clientPingTimeout)
				err := connector.ws.Ping(pingCtx)
				pingCancel()
				if err != nil {
					cancel()
					_ = connector.ws.CloseNow()
					return
				}
			}
		}
	}()

	totalCap := max(128, maxConcurrent*4)
	totalSem := make(chan struct{}, totalCap)
	controlSem := make(chan struct{}, 16)
	interactiveSem := make(chan struct{}, max(16, maxConcurrent))
	bulkSem := make(chan struct{}, max(1, min(8, maxConcurrent)))
	leaseDone := make(chan struct{})
	if connector.mountLeases != nil {
		go func() { defer close(leaseDone); connector.mountLeases.reapLoop(connCtx) }()
	} else {
		close(leaseDone)
	}
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
		<-leaseDone
		<-heartbeatDone
		cleanupErr := connector.cleanup()
		if connector.writer != nil {
			connector.writer.Close()
		}
		_ = connector.ws.CloseNow()
		if cleanupErr != nil {
			serveErr = errors.Join(serveErr, fmt.Errorf("workspace connector cleanup: %w", cleanupErr))
		}
		connector.lifecycleMu.Lock()
		connector.serving = false
		connector.closed = true
		connector.serveCancel = nil
		close(serveDone)
		connector.lifecycleMu.Unlock()
	}()

	for {
		frame, err := readServeMessage(connCtx, connector.ws, clientReadIdle, connector.session.MountBinaryWrite)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if connector.isClosed() {
				return nil
			}
			return errors.New("workspace connector session disconnected")
		}
		switch frame.Type {
		case remoteconnector.MessageRequest:
			if strings.TrimSpace(frame.ID) == "" {
				continue
			}
			select {
			case totalSem <- struct{}{}:
			case <-connCtx.Done():
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if connector.isClosed() {
					return nil
				}
				return errors.New("workspace connector session disconnected")
			}
			priority := remoteconnector.FramePriority(frame)
			laneSem := interactiveSem
			if priority == remoteconnector.PriorityControl {
				laneSem = controlSem
			} else if priority == remoteconnector.PriorityBulk {
				laneSem = bulkSem
			}
			workers.Add(1)
			go func(message remoteconnector.Message, lane chan struct{}) {
				defer workers.Done()
				defer func() { <-totalSem }()
				select {
				case lane <- struct{}{}:
				case <-connCtx.Done():
					return
				}
				defer func() { <-lane }()
				requestCtx, requestCancel := context.WithTimeout(connCtx, connector.requestBudget(message, requestTimeout))
				defer requestCancel()
				if requestCtx.Err() != nil {
					return
				}
				if remoteconnector.BinaryReadAllowed(message.Operation, connector.session.RangeBinaryRead, connector.session.Capabilities.MountBinaryRead) && !jsonOnlyRead(message.Payload) {
					out, err := connector.dispatch(requestCtx, message)
					if err == nil {
						if read, ok := out.(remoteconnector.RemoteFSReadResult); ok {
							if raw, encodeErr := remoteconnector.EncodeBinaryRead(message.ID, read); encodeErr == nil {
								respPriority := remoteconnector.PriorityInteractive
								if len(read.Data) > 64*1024 {
									respPriority = remoteconnector.PriorityBulk
								}
								if err = connector.sendBinary(connCtx, respPriority, raw); err != nil {
									cancel()
									_ = connector.ws.CloseNow()
								}
								return
							}
						}
						err = remoteconnector.NewProtocolError(remoteconnector.CodeInternal, "cannot encode binary read result")
					}
					response := operationError(message.ID, err)
					if message.Operation != remoteconnector.OperationRemoteFSRead {
						response.Error.Message = "binary read failed"
					}
					if err := connector.send(connCtx, response); err != nil {
						cancel()
						_ = connector.ws.CloseNow()
					}
					return
				}
				response := connector.execute(requestCtx, message)
				if hook := connector.beforeSendResponseForTest; hook != nil {
					hook(message, response)
				}
				if err := connector.send(connCtx, response); err != nil {
					cancel()
					_ = connector.ws.CloseNow()
				}
			}(frame, laneSem)
		case remoteconnector.MessageError:
			// A Server-side error frame is only terminal when it invalidates the
			// token or the protocol. Other errors are per-request and are delivered
			// through Call on the Server side.
			if frame.Error != nil && remoteconnector.IsPermanent(frame.Error.Code) {
				if frame.Error.Code == remoteconnector.CodeWorkspaceRevoked && connector.approvals != nil {
					revokeCtx, revokeCancel := context.WithTimeout(context.Background(), 2*time.Second)
					_ = connector.approvals.RevokeWorkspaceGrants(revokeCtx, "workspace_revoked")
					revokeCancel()
				}
				return remoteconnector.NewProtocolError(frame.Error.Code, frame.Error.Message)
			}
		case remoteconnector.MessageGoodbye:
			return errors.New("workspace connector server requested session close")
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
		return operationError(request.ID, err)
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

func operationError(id string, err error) remoteconnector.Message {
	response := remoteconnector.Message{Type: remoteconnector.MessageError, ID: id, Error: &remoteconnector.Error{Code: remoteconnector.ErrorCode(err)}}
	var protocolErr *remoteconnector.ProtocolError
	if errors.As(err, &protocolErr) {
		response.Error.Message = protocolErr.Message
	}
	return response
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

// New native command/PTY launches may write the authority tree outside the
// RemoteFS mutation API. They must not bypass an already-known recovery block.
// Existing process cancellation and status remain independent of this gate.
func (connector *Connector) executionWriteReady(ctx context.Context) error {
	if connector.config.ExperimentalWriteStateDir == "" {
		return nil
	}
	if connector.writePlane == nil {
		return remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "native write authority unavailable")
	}
	if err := connector.writePlane.WriteReady(ctx); err != nil {
		return remoteconnector.NewProtocolError(remoteconnector.CodeMutationUnresolved, "native write recovery blocks new execution")
	}
	return nil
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
		switch request.Operation {
		case remoteconnector.OperationPTYOpen, remoteconnector.OperationPTYOpenOwned, remoteconnector.OperationPTYOpenIsolated:
			if err := connector.executionWriteReady(ctx); err != nil {
				return nil, err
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
			res, err := connector.remoteExec.CancelLaunch(ctx, in)
			if err == nil {
				connector.conflicts.EndWindow(remoteconnector.StructuredJobID(in.ID))
			}
			return res, err
		}
		// Revalidate the pinned root before resolving an authority cwd.
		raw, _ := json.Marshal(remoteconnector.MountPathRequest{Path: "."})
		if _, err := connector.mount.Execute(ctx, remoteconnector.OperationMountLookup, raw); err != nil {
			return nil, remoteFSError(err)
		}
		if err := connector.executionWriteReady(ctx); err != nil {
			return nil, err
		}
		res, err := connector.remoteExec.Start(ctx, in)
		if err == nil && res.JobID != "" {
			connector.conflicts.BeginJobWindow(res.JobID, connector.session.WorkspaceID, in.Cwd)
		}
		return res, err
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
		if err == nil {
			connector.conflicts.AnnotateWatchResult(connector.session.WorkspaceID, connector.fs.sandbox.root, connector.jobs, &out)
		}
		return out, remoteFSError(err)
	}
	if request.Operation == remoteconnector.OperationWatchConflicts {
		if connector.watch == nil || !remoteconnector.SupportsOperation(connector.session.Capabilities, request.Operation) {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "remote watch is not granted")
		}
		return connector.conflicts.List(connector.session.WorkspaceID), nil
	}
	if request.Operation == remoteconnector.OperationClearWatchConflict {
		if connector.watch == nil || !remoteconnector.SupportsOperation(connector.session.Capabilities, request.Operation) {
			return nil, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "remote watch is not granted")
		}
		var in remoteconnector.ClearWatchConflictRequest
		if len(strings.TrimSpace(string(request.Payload))) > 0 {
			if err := decodePayload(request.Payload, &in); err != nil {
				return nil, err
			}
		}
		return connector.conflicts.Clear(connector.session.WorkspaceID, in.Path), nil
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
		res, err := connector.jobs.execute(ctx, request.Operation, request.Payload)
		if err == nil {
			switch v := res.(type) {
			case remoteconnector.StartJobResult:
				connector.conflicts.BeginJobWindow(v.JobID, connector.session.WorkspaceID, v.Cwd)
			case remoteconnector.WatchJobResult:
				if v.State != remoteconnector.JobRunning {
					connector.conflicts.EndWindow(v.JobID)
				}
			case remoteconnector.InterruptJobResult:
				connector.conflicts.EndWindow(v.JobID)
			}
		}
		return res, err
	case remoteconnector.OperationRunCommand:
		var input remoteconnector.RunCommandRequest
		_ = json.Unmarshal(request.Payload, &input)
		finish := connector.conflicts.BeginSyncExecWindow("cmd:"+request.ID, connector.session.WorkspaceID, input.Cwd)
		defer finish()
		return connector.fs.execute(ctx, request.Operation, request.Payload)
	case remoteconnector.OperationWriteFile:
		var input remoteconnector.WriteFileRequest
		_ = json.Unmarshal(request.Payload, &input)
		endInFlight := connector.conflicts.BeginInFlightMutation(connector.session.WorkspaceID, input.Path)
		defer endInFlight()
		res, err := connector.fs.execute(ctx, request.Operation, request.Payload)
		if err != nil {
			if remoteconnector.ErrorCode(err) == remoteconnector.CodeVersionConflict {
				connector.conflicts.RecordExternalConflict(connector.session.WorkspaceID, input.Path, input.ExpectedVersion, statVersion(connector.fs.sandbox.root, input.Path), "workspace.write_file optimistic version conflict")
			}
			return nil, err
		}
		if wrote, ok := res.(remoteconnector.WriteFileResult); ok {
			connector.conflicts.RecordRemoteFSMutation(connector.session.WorkspaceID, wrote.Path, request.ID, statVersion(connector.fs.sandbox.root, wrote.Path))
		}
		return res, nil
	default:
		return connector.fs.execute(ctx, request.Operation, request.Payload)
	}
}

func (connector *Connector) send(ctx context.Context, message remoteconnector.Message) error {
	if connector != nil && connector.writer != nil {
		encoded, err := json.Marshal(message)
		if err != nil {
			return err
		}
		return connector.writer.Enqueue(ctx, remoteconnector.FramePriority(message), websocket.MessageText, encoded)
	}
	return writeMessage(ctx, connector.ws, message, &connector.writeMu)
}

func (connector *Connector) sendBinary(ctx context.Context, priority int, raw []byte) error {
	if connector != nil && connector.writer != nil {
		return connector.writer.Enqueue(ctx, priority, websocket.MessageBinary, raw)
	}
	connector.writeMu.Lock()
	defer connector.writeMu.Unlock()
	writeCtx, cancel := context.WithTimeout(ctx, clientWriteWait)
	defer cancel()
	return connector.ws.Write(writeCtx, websocket.MessageBinary, raw)
}

func (connector *Connector) isClosed() bool {
	connector.lifecycleMu.Lock()
	defer connector.lifecycleMu.Unlock()
	return connector.closed
}

// A failed WSL retirement is not a completed cleanup. Keep the broker and
// authority alive until the guest process and mount retirement are confirmed.
var errWSLRetirementUnconfirmed = errors.New("WSL authority retirement unconfirmed")

func (connector *Connector) cleanup() error {
	if connector == nil {
		return nil
	}
	connector.cleanupMu.Lock()
	defer connector.cleanupMu.Unlock()
	if connector.cleanupDone {
		return connector.cleanupErr
	}
	if connector.remoteExec != nil {
		connector.remoteExec.quiesce()
	}
	if connector.config.WSLDistribution != "" && connector.config.ptyLifetime != nil {
		if err := connector.config.ptyLifetime.disconnectWSL(); err != nil {
			return errors.Join(errWSLRetirementUnconfirmed, err)
		}
	}
	if connector.remoteExec != nil && connector.jobs != nil && connector.jobs.wsl != nil {
		if err := connector.jobs.retireWSLJobs(); err != nil {
			return errors.Join(errWSLRetirementUnconfirmed, err)
		}
	}
	if connector.wslMount != nil {
		if err := connector.wslMount.Close(); err != nil {
			return errors.Join(errWSLRetirementUnconfirmed, err)
		}
		connector.wslMount = nil
	}
	if connector.wslBroker != nil {
		connector.cleanupErr = errors.Join(connector.cleanupErr, connector.wslBroker.Close())
	}
	if connector.mountLeases != nil {
		connector.cleanupErr = errors.Join(connector.cleanupErr, connector.mountLeases.Close())
	}
	if connector.remoteExec != nil {
		connector.remoteExec.Close()
	}
	if connector.watch != nil {
		connector.watch.Close()
	}
	if connector.writePlane != nil {
		connector.cleanupErr = errors.Join(connector.cleanupErr, connector.writePlane.Close())
	}
	if connector.mount != nil {
		connector.mount.Close()
	}
	if connector.writer != nil {
		connector.writer.Close()
	}
	if connector.approvals != nil {
		connector.cleanupErr = errors.Join(connector.cleanupErr, connector.approvals.Close())
	}
	connector.cleanupDone = true
	return connector.cleanupErr
}

// Close cancels admission and terminates the transport. When Serve owns the session, Serve
// drains all admitted workers and performs the authoritative cleanup pass.
// A pre-Serve close performs cleanup directly. Repeated/concurrent Close calls
// wait for the same shutdown instead of closing backing planes under active RPCs.
func (connector *Connector) Close() error {
	if connector == nil {
		return nil
	}
	connector.lifecycleMu.Lock()
	if connector.closed {
		done, serving := connector.serveDone, connector.serving
		connector.lifecycleMu.Unlock()
		if serving && done != nil {
			<-done
		}
		return connector.cleanup()
	}
	connector.closed = true
	serving, done, cancelServe := connector.serving, connector.serveDone, connector.serveCancel
	connector.lifecycleMu.Unlock()

	// A full request semaphore can leave Serve waiting outside socket Read.
	// Cancel its context explicitly rather than relying on transport closure.
	if cancelServe != nil {
		cancelServe()
	}
	if connector.ws != nil {
		writeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = connector.send(writeCtx, remoteconnector.Message{Type: remoteconnector.MessageGoodbye})
		cancel()
		if connector.writer != nil {
			connector.writer.Close()
		}
		_ = connector.ws.Close(websocket.StatusNormalClosure, "client_stop")
	}
	if serving && done != nil {
		<-done
		return connector.cleanup()
	}
	return connector.cleanup()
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
	return readServeMessage(ctx, ws, timeout, false)
}

func readServeMessage(ctx context.Context, ws *websocket.Conn, timeout time.Duration, allowBinaryWrite bool) (remoteconnector.Message, error) {
	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	frameType, raw, err := ws.Read(readCtx)
	if err != nil {
		return remoteconnector.Message{}, err
	}
	if frameType == websocket.MessageBinary && allowBinaryWrite {
		msg, decErr := remoteconnector.DecodeBinaryWrite(raw, true)
		if decErr != nil {
			return remoteconnector.Message{}, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "server binary frame is invalid")
		}
		return msg, nil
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
