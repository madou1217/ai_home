// Package sessionprotocol dispatches messages directly over native session
// control protocols (Claude UDS, Codex app-server, Canonical Chat Runtime, and
// AGY persistent sessions) with protocol-level receipts instead of a mailbox.
package sessionprotocol

import (
	"context"
	"errors"
	"regexp"

	"github.com/madou1217/ai_home/internal/runtime/agysession"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

const (
	ProtocolClaudeUDS      = "claude-uds"
	ProtocolCodexAppServer = "codex-app-server"
	ProtocolCanonicalChat  = "canonical-chat"
	ProtocolAGYSession     = "agy-session"

	ReceiptAccepted    = "accepted"
	ReceiptSteered     = "steered"
	ReceiptHeld        = "held"
	ReceiptUnconfirmed = "unconfirmed"

	maxBodyBytes     = 32768
	maxPerTargetLog  = 50
	maxTrackedTarget = 200
)

var (
	ErrInvalidRequest      = errors.New("invalid_protocol_request")
	ErrSessionNotFound     = errors.New("protocol_session_not_found")
	ErrProtocolUnsupported = errors.New("protocol_unsupported")
	ErrTargetNotReady      = errors.New("protocol_target_not_ready")
	ErrTargetBusy          = errors.New("protocol_target_busy")
	ErrRequestConflict     = errors.New("protocol_request_conflict")
	ErrProtocolFailed      = errors.New("protocol_send_failed")

	safeRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	nativeKeyPattern     = regexp.MustCompile(`^native:[0-9a-f]{40}$`)
)

// CapabilityView is the public, JSON-safe description of a live session's
// native protocol channel. Never include tokens, socket paths, or file paths.
type CapabilityView struct {
	Protocol      string   `json:"protocol"`
	Label         string   `json:"label"`
	TargetKey     string   `json:"targetKey"`
	TargetID      string   `json:"targetId,omitempty"`
	State         string   `json:"state,omitempty"`
	SupportsSteer bool     `json:"supportsSteer,omitempty"`
	Features      []string `json:"features,omitempty"`
}

// LocalCodexServerInfo is the host-neutral view of a live local Codex
// app-server proxy record.
type LocalCodexServerInfo struct {
	URL         string
	Token       string
	ParentPID   int
	TmuxSocket  string
	TmuxSession string
	TmuxPane    string
}

// Endpoint combines public capability metadata with private transport fields.
type Endpoint struct {
	CapabilityView

	pid         int
	socketPath  string
	configDir   string
	controlURL  string
	authToken   string
	threadID    string
	turnID      string
	sessionID   string
	supportsQ   bool
	canSteerNow bool
	intervene   string
}

// SendRequest describes one protocol-level intervention message.
type SendRequest struct {
	TargetKey string `json:"targetKey"`
	Body      string `json:"body"`
	RequestID string `json:"requestId"`
	From      string `json:"from,omitempty"`
	Mode      string `json:"mode,omitempty"`
}

// SendReceipt reports the protocol-level outcome returned by the target runtime.
type SendReceipt struct {
	OK                bool   `json:"ok"`
	Protocol          string `json:"protocol"`
	ReceiptStatus     string `json:"receiptStatus"`
	ProtocolMessageID string `json:"protocolMessageId,omitempty"`
	TargetSessionID   string `json:"targetSessionId,omitempty"`
	TurnID            string `json:"turnId,omitempty"`
	SentAt            string `json:"sentAt"`
	Detail            string `json:"detail,omitempty"`
}

// DeliveryRecord is one entry in the bounded in-memory per-target delivery log.
// It is not a mailbox and never represents a pending recipient ACK.
type DeliveryRecord struct {
	ID                string `json:"id"`
	RequestID         string `json:"requestId"`
	From              string `json:"from"`
	Body              string `json:"body"`
	Protocol          string `json:"protocol"`
	ReceiptStatus     string `json:"receiptStatus"`
	ProtocolMessageID string `json:"protocolMessageId,omitempty"`
	TargetSessionID   string `json:"targetSessionId,omitempty"`
	TurnID            string `json:"turnId,omitempty"`
	SentAt            string `json:"sentAt"`
	Detail            string `json:"detail,omitempty"`
}

// LiveSessionCollector probes currently alive managed tmux sessions.
type LiveSessionCollector interface {
	CollectLiveSessions(context.Context) ([]persistent.SessionRow, error)
}

// LocalCodexServerSource enumerates live AIH-managed local Codex proxies.
type LocalCodexServerSource func(aiHomeDir string) []LocalCodexServerInfo

// CanonicalChatPort is the narrow in-process contract for Canonical Chat Runtime.
type CanonicalChatPort interface {
	GetSnapshot(ctx context.Context, sessionID string) (*chatruntime.Snapshot, error)
	ListSessions(ctx context.Context, filter chatruntime.ListSessionsFilter) ([]chatruntime.Session, error)
	DispatchCommand(ctx context.Context, sessionID string, input map[string]any) (map[string]any, error)
}

// AGYSessionPort is the narrow in-process contract for persistent AGY sessions.
type AGYSessionPort interface {
	List() ([]agysession.View, error)
	Get(id string) (agysession.View, error)
	Submit(ctx context.Context, id, content string) (int64, error)
}
