package webuiworkspaceconnectorapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/runtime/workspaceconnector"
)

const (
	connectAuthTimeout  = 5 * time.Second
	connectReadyTimeout = 45 * time.Second
	connectIdleTimeout  = 60 * time.Second
	connectHeartbeat    = 15 * time.Second
	connectPingTimeout  = 20 * time.Second
	connectFirstFrame   = 16 * 1024
	connectReadLimit    = 8 * 1024 * 1024
	connectWriteTimeout = 30 * time.Second
)

func (handler *Handler) serveConnect(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(response, http.MethodGet)
		return
	}
	// Browser origins are never valid here: the connector is a CLI process. A
	// non-empty Origin therefore means a browser page attempted the handshake.
	if strings.TrimSpace(request.Header.Get("Origin")) != "" {
		writeError(response, http.StatusForbidden, "forbidden", "browser origins are not allowed for workspace connectors")
		return
	}
	ws, err := websocket.Accept(response, request, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(connectFirstFrame)
	defer func() { _ = ws.CloseNow() }()

	hello, err := readHello(request.Context(), ws)
	if err != nil {
		closeWithProtocolError(ws, err)
		return
	}
	workspace, sessionToken, err := handler.authenticateHello(request.Context(), hello)
	if err != nil {
		closeWithProtocolError(ws, err)
		return
	}
	capabilities := remoteconnector.IntersectCapabilities(workspace.Capabilities, hello.Capabilities)
	rangeBinaryRead := hello.RangeBinaryRead && remoteconnector.SupportsOperation(capabilities, remoteconnector.OperationRemoteFSRead)
	mountBinaryWrite := hello.MountBinaryWrite && capabilities.MountWrite && remoteconnector.SupportsOperation(capabilities, remoteconnector.OperationMountWriteHandle)
	if workspace.Capabilities.MountLeaseRequired && !capabilities.MountLeaseRequired {
		closeWithProtocolError(ws, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "connector does not satisfy the required managed mount lease v2 grant"))
		return
	}
	if len(capabilities.NamesOrDerived()) == 0 {
		closeWithProtocolError(ws, remoteconnector.NewProtocolError(remoteconnector.CodeCapabilityNotAllowed, "connector declared no granted capability"))
		return
	}
	rootLabel := sanitizeDisplay(hello.RootLabel, workspace.RootLabel)
	platform := sanitizeDisplay(hello.Platform, workspace.Platform)
	sessionID, err := newSessionID()
	if err != nil {
		closeWithProtocolError(ws, remoteconnector.NewProtocolError(remoteconnector.CodeInternal, "cannot generate connector session identity"))
		return
	}
	connection := workspaceconnector.NewConnection(ws, workspaceconnector.ConnectionInfo{
		RangeBinaryRead:  rangeBinaryRead,
		MountBinaryWrite: mountBinaryWrite,
		WorkspaceID:      workspace.ID,
		ConnectorID:      workspace.ConnectorID,
		SessionID:        sessionID,
		RootLabel:        rootLabel,
		Platform:         platform,
		Capabilities:     capabilities,
	})
	defer connection.Close("handler_exit")

	accepted := remoteconnector.HelloAccepted{
		RangeBinaryRead:    rangeBinaryRead,
		MountBinaryWrite:   mountBinaryWrite,
		Type:               remoteconnector.MessageHelloAccepted,
		ReadyHandshake:     hello.ReadyHandshake,
		EnrollmentRecovery: hello.EnrollmentToken != "",
		SessionID:          connection.Info().SessionID,
		WorkspaceID:        workspace.ID,
		ConnectorID:        workspace.ConnectorID,
		SessionToken:       sessionToken,
		Capabilities:       capabilities,
		HeartbeatSec:       int(connectHeartbeat / time.Second),
	}
	payload, _ := json.Marshal(accepted)
	if err := connection.Send(request.Context(), remoteconnector.Message{
		Type: remoteconnector.MessageHelloAccepted, SessionID: accepted.SessionID,
		WorkspaceID: workspace.ID, Payload: payload,
	}); err != nil {
		return
	}
	if hello.ReadyHandshake {
		// Do not publish this connection (or evict a healthy previous one)
		// until the client persisted its identity and initialized every
		// requested authority plane.
		if err = readReady(request.Context(), ws, workspace.ID, sessionID); err != nil {
			closeWithProtocolError(ws, err)
			return
		}
	}
	token := sessionToken
	if token == "" {
		token = hello.Token
	}
	generation, err := handler.attachReady(request.Context(), connection, token, hello.ReadyHandshake)
	if err != nil {
		closeWithProtocolError(ws, err)
		return
	}
	defer handler.hub.Detach(workspace.ID, generation)
	ws.SetReadLimit(connectReadLimit)

	connCtx, cancel := context.WithCancel(request.Context())
	pingDone := make(chan struct{})
	go func() {
		defer close(pingDone)
		ticker := time.NewTicker(connectHeartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-connCtx.Done():
				return
			case <-connection.Closed():
				return
			case <-ticker.C:
				// Avoid triggering a false heartbeat disconnect when active
				// bulk/control frames were just observed on this live session.
				if time.Since(connection.LastSeen()) < connectHeartbeat {
					continue
				}
				pingCtx, pingCancel := context.WithTimeout(connCtx, connectPingTimeout)
				err := ws.Ping(pingCtx)
				pingCancel()
				if err != nil {
					connection.Close("heartbeat_failed")
					return
				}
			}
		}
	}()
	defer func() {
		cancel()
		<-pingDone
	}()

	for {
		frameType, raw, readErr := readFrame(connCtx, ws, connectIdleTimeout)
		if readErr != nil {
			return
		}
		if frameType == websocket.MessageBinary && (rangeBinaryRead || capabilities.MountBinaryRead) {
			message, err := remoteconnector.DecodeBinaryRead(raw)
			if err != nil {
				return
			}
			connection.Touch()
			connection.Deliver(message)
			continue
		}
		if frameType != websocket.MessageText {
			_ = connection.Send(connCtx, remoteconnector.Message{
				Type:  remoteconnector.MessageError,
				Error: &remoteconnector.Error{Code: remoteconnector.CodeProtocolError, Message: "connector frames must be text"},
			})
			continue
		}
		var message remoteconnector.Message
		if err := json.Unmarshal(raw, &message); err != nil {
			_ = connection.Send(connCtx, remoteconnector.Message{
				Type:  remoteconnector.MessageError,
				Error: &remoteconnector.Error{Code: remoteconnector.CodeProtocolError, Message: "connector frame is not valid JSON"},
			})
			continue
		}
		connection.Touch()
		switch message.Type {
		case remoteconnector.MessageHeartbeat:
			_ = handler.store.Touch(connCtx, workspace.ID)
			_ = connection.Send(connCtx, remoteconnector.Message{Type: remoteconnector.MessageHeartbeatAck})
		case remoteconnector.MessageResponse, remoteconnector.MessageError:
			connection.Deliver(message)
		case remoteconnector.MessageGoodbye:
			return
		case remoteconnector.MessageRequest:
			_ = connection.Send(connCtx, remoteconnector.Message{
				Type: remoteconnector.MessageError, ID: message.ID,
				Error: &remoteconnector.Error{Code: remoteconnector.CodeServerUnsupported, Message: "the server does not accept connector requests"},
			})
		default:
			_ = connection.Send(connCtx, remoteconnector.Message{
				Type: remoteconnector.MessageError, ID: message.ID,
				Error: &remoteconnector.Error{Code: remoteconnector.CodeProtocolError, Message: "unsupported connector message type"},
			})
		}
	}
}

func readHello(ctx context.Context, ws *websocket.Conn) (remoteconnector.Hello, error) {
	frameType, raw, err := readFrame(ctx, ws, connectAuthTimeout)
	if err != nil {
		return remoteconnector.Hello{}, remoteconnector.NewProtocolError(remoteconnector.CodeInvalidToken, "connector did not send a hello frame in time")
	}
	if frameType != websocket.MessageText {
		return remoteconnector.Hello{}, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "hello frame must be text")
	}
	var envelope remoteconnector.Message
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return remoteconnector.Hello{}, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "hello frame is not valid JSON")
	}
	if envelope.Type != remoteconnector.MessageHello && envelope.Type != remoteconnector.MessageHelloEnrollV2 {
		return remoteconnector.Hello{}, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "first frame must be hello")
	}
	var hello remoteconnector.Hello
	if len(envelope.Payload) > 0 {
		if err := json.Unmarshal(envelope.Payload, &hello); err != nil {
			return remoteconnector.Hello{}, remoteconnector.NewProtocolError(remoteconnector.CodeInvalidPayload, "hello payload is not valid JSON")
		}
	} else if err := json.Unmarshal(raw, &hello); err != nil {
		return remoteconnector.Hello{}, remoteconnector.NewProtocolError(remoteconnector.CodeInvalidPayload, "hello is not valid JSON")
	}
	hello.Token = strings.TrimSpace(hello.Token)
	hello.WorkspaceID = strings.TrimSpace(hello.WorkspaceID)
	hello.ConnectorID = strings.TrimSpace(hello.ConnectorID)
	hello.Capabilities = remoteconnector.NormalizeCapabilities(hello.Capabilities)
	if envelope.Type == remoteconnector.MessageHelloEnrollV2 {
		if hello.WorkspaceID != "" || hello.ConnectorID != "" || !hello.ReadyHandshake || !hello.Capabilities.MountWrite || !remoteconnector.ValidEnrollmentToken(hello.EnrollmentToken) || (hello.ResumeEnrollment && hello.Token != hello.EnrollmentToken) {
			return remoteconnector.Hello{}, remoteconnector.NewProtocolError(remoteconnector.CodeInvalidPayload, "invalid recoverable native enrollment")
		}
	} else if hello.EnrollmentToken != "" || hello.ResumeEnrollment {
		return remoteconnector.Hello{}, remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "recoverable enrollment requires versioned hello")
	}
	if hello.Token == "" {
		return remoteconnector.Hello{}, remoteconnector.NewProtocolError(remoteconnector.CodeInvalidToken, "connector token is missing")
	}
	return hello, nil
}

func (handler *Handler) authenticateHello(ctx context.Context, hello remoteconnector.Hello) (workspaceconnector.Workspace, string, error) {
	if hello.ResumeEnrollment {
		return handler.store.RecoverEnrollment(ctx, hello)
	}
	if hello.WorkspaceID == "" {
		workspace, token, err := handler.store.ClaimEnrollment(ctx, hello.Token, hello)
		if err != nil {
			return workspaceconnector.Workspace{}, "", err
		}
		return workspace, token, nil
	}
	workspace, err := handler.store.Authenticate(ctx, hello.WorkspaceID, hello.Token)
	if err != nil {
		return workspaceconnector.Workspace{}, "", err
	}
	if hello.ConnectorID != "" && hello.ConnectorID != workspace.ConnectorID {
		return workspaceconnector.Workspace{}, "", remoteconnector.NewProtocolError(remoteconnector.CodeInvalidToken, "connector identity does not match the enrolled workspace")
	}
	return workspace, "", nil
}

func readFrame(ctx context.Context, ws *websocket.Conn, timeout time.Duration) (websocket.MessageType, []byte, error) {
	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return ws.Read(readCtx)
}

func closeWithProtocolError(ws *websocket.Conn, err error) {
	code := remoteconnector.ErrorCode(err)
	message := ""
	if protocolErr := asProtocolError(err); protocolErr != nil {
		message = protocolErr.Message
	}
	payload, _ := json.Marshal(remoteconnector.Message{
		Type:  remoteconnector.MessageError,
		Error: &remoteconnector.Error{Code: code, Message: message},
	})
	writeCtx, cancel := context.WithTimeout(context.Background(), connectWriteTimeout)
	_ = ws.Write(writeCtx, websocket.MessageText, payload)
	cancel()
	status := websocket.StatusPolicyViolation
	if code == remoteconnector.CodeInternal {
		status = websocket.StatusInternalError
	}
	_ = ws.Close(status, code)
}

func sanitizeDisplay(primary, fallback string) string {
	if value := strings.TrimSpace(primary); value != "" {
		return value
	}
	return strings.TrimSpace(fallback)
}

func newSessionID() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return "ss-" + hex.EncodeToString(buffer), nil
}

func readReady(ctx context.Context, ws *websocket.Conn, workspace, session string) error {
	kind, raw, err := readFrame(ctx, ws, connectReadyTimeout)
	if err != nil {
		return remoteconnector.NewProtocolError(remoteconnector.CodeConnectorDisconnected, "connector local initialization did not finish")
	}
	var m remoteconnector.Message
	if kind != websocket.MessageText || json.Unmarshal(raw, &m) != nil || m.Type != remoteconnector.MessageReady ||
		m.WorkspaceID != workspace || m.SessionID != session || m.ID != "" || m.Operation != "" || len(m.Payload) != 0 || m.Error != nil {
		return remoteconnector.NewProtocolError(remoteconnector.CodeProtocolError, "invalid connector readiness frame")
	}
	return nil
}

// Revocation and publication are serialized. Recheck the durable token
// after local initialization, not merely the earlier hello. Send the ACK
// before publishing so no RPC can precede it on the wire; a failed attach
// closes the acknowledged connection and it reconnects with saved identity.
func (h *Handler) attachReady(ctx context.Context, c *workspaceconnector.Connection, token string, ready bool) (uint64, error) {
	h.admissionMu.Lock()
	defer h.admissionMu.Unlock()
	info := c.Info()
	w, err := h.store.Authenticate(ctx, info.WorkspaceID, token)
	if err != nil {
		return 0, err
	}
	if w.ConnectorID != info.ConnectorID {
		return 0, remoteconnector.NewProtocolError(remoteconnector.CodeInvalidToken, "connector identity changed before admission")
	}
	if ready {
		budget, cancel := context.WithTimeout(ctx, 5*time.Second)
		err = c.Send(budget, remoteconnector.Message{Type: remoteconnector.MessageReadyAck, WorkspaceID: info.WorkspaceID, SessionID: info.SessionID})
		cancel()
		if err != nil {
			return 0, err
		}
	}
	g, err := h.hub.Attach(c)
	if err != nil {
		return 0, remoteconnector.NewProtocolError(remoteconnector.CodeConnectorDisconnected, "hub unavailable during readiness")
	}
	return g, nil
}
