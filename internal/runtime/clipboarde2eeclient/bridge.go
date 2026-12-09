package clipboarde2eeclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/application/clipboard"
	app "github.com/madou1217/ai_home/application/clipboarde2ee"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/runtime/clipboardio"
)

const (
	DefaultBridgePollInterval = 750 * time.Millisecond
	MinBridgePollInterval     = 250 * time.Millisecond
	MaxBridgePollInterval     = 30 * time.Second
	DefaultBridgeMaxTextBytes = 256 << 10
	DefaultBridgeTTL          = time.Hour
	maxBridgeSeenEntries      = 2048
	maxBridgeScanPages        = 64
)

var (
	ErrBridgeConfig  = errors.New("clipboard_e2ee_bridge_config_invalid")
	ErrBridgeRunning = errors.New("clipboard_e2ee_bridge_running")
)

// BridgeEvent reports non-secret operational milestones for the OS clipboard
// bridge. Plaintext is never included in any event field.
type BridgeEvent struct {
	Event     string `json:"event"`
	Direction string `json:"direction,omitempty"`
	Peer      string `json:"peer,omitempty"`
	MessageID string `json:"messageId,omitempty"`
	Bytes     int    `json:"bytes,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

// BridgeConfig configures an explicit opt-in OS clipboard bridge.
// Neither AutoCapture nor AutoPaste runs unless explicitly enabled.
type BridgeConfig struct {
	IO             clipboardio.IO
	Sender         *Sender
	Codec          *app.Codec
	Receiver       *app.Receiver
	Recipients     []network.NodeID
	AutoCapture    bool
	AutoPaste      bool
	CaptureInitial bool
	PollInterval   time.Duration
	MaxTextBytes   int
	TTL            time.Duration
	OnEvent        func(BridgeEvent)
}

// OSBridge connects the local OS clipboard to an already-authenticated E2EE
// Sender and/or Receiver with hash-based deduplication and echo-loop prevention.
type OSBridge struct {
	cfg     BridgeConfig
	running atomic.Bool

	mu              sync.Mutex
	lastCaptured    [32]byte
	hasLastCaptured bool
	lastPasted      [32]byte
	hasLastPasted   bool
	seenInbound     map[string]struct{}
	seenOrder       []string
}

// NewOSBridge validates an opt-in bridge configuration without starting any work.
func NewOSBridge(cfg BridgeConfig) (*OSBridge, error) {
	if !cfg.AutoCapture && !cfg.AutoPaste {
		return nil, ErrBridgeConfig
	}
	if cfg.IO == nil {
		cfg.IO = clipboardio.NewSystem()
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = DefaultBridgePollInterval
	}
	if cfg.PollInterval < MinBridgePollInterval || cfg.PollInterval > MaxBridgePollInterval {
		return nil, ErrBridgeConfig
	}
	if cfg.MaxTextBytes == 0 {
		cfg.MaxTextBytes = DefaultBridgeMaxTextBytes
	}
	if cfg.MaxTextBytes < 1 || cfg.MaxTextBytes > wire.MaxPlaintext {
		return nil, ErrBridgeConfig
	}
	if cfg.TTL == 0 {
		cfg.TTL = DefaultBridgeTTL
	}
	if cfg.TTL < time.Minute || cfg.TTL > wire.MaxLifetime {
		return nil, ErrBridgeConfig
	}
	if cfg.AutoCapture {
		if cfg.Sender == nil || cfg.Codec == nil || len(cfg.Recipients) == 0 {
			return nil, ErrBridgeConfig
		}
		dedup := make([]network.NodeID, 0, len(cfg.Recipients))
		seen := make(map[network.NodeID]struct{}, len(cfg.Recipients))
		for _, peer := range cfg.Recipients {
			if !network.ValidNodeID(peer) || peer == cfg.Sender.client.local || peer == cfg.Sender.client.issuer {
				return nil, network.ErrIdentity
			}
			if _, ok := seen[peer]; ok {
				continue
			}
			seen[peer] = struct{}{}
			dedup = append(dedup, peer)
		}
		cfg.Recipients = dedup
	}
	if cfg.AutoPaste && cfg.Receiver == nil {
		return nil, ErrBridgeConfig
	}
	return &OSBridge{
		cfg:         cfg,
		seenInbound: make(map[string]struct{}),
	}, nil
}

// Run executes the synchronous OS clipboard bridge loop until ctx is canceled.
func (b *OSBridge) Run(ctx context.Context) error {
	if !b.running.CompareAndSwap(false, true) {
		return ErrBridgeRunning
	}
	defer b.running.Store(false)

	capStatus := b.cfg.IO.Probe()
	if !capStatus.Supported {
		return clipboardio.ErrUnsupported
	}

	// Seed baseline hashes so startup does not re-broadcast pre-existing local
	// clipboard secrets or overwrite the local clipboard with old inbox history.
	if b.cfg.AutoCapture && !b.cfg.CaptureInitial {
		b.seedLocalClipboard(ctx)
	}
	if b.cfg.AutoPaste {
		b.seedInboundInbox(ctx)
	}
	b.emit(BridgeEvent{
		Event:     "bridge_ready",
		Timestamp: time.Now().Unix(),
	})

	ticker := time.NewTicker(b.cfg.PollInterval)
	defer ticker.Stop()

	for ctx.Err() == nil {
		if b.cfg.AutoPaste {
			b.pollInbound(ctx)
		}
		if b.cfg.AutoCapture {
			b.pollOutbound(ctx)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	return ctx.Err()
}

// StepOnce runs one deterministic bridge cycle (inbound paste check then
// outbound capture check). Intended for synchronous driving by callers.
func (b *OSBridge) StepOnce(ctx context.Context) {
	if b.cfg.AutoPaste {
		b.pollInbound(ctx)
	}
	if b.cfg.AutoCapture {
		b.pollOutbound(ctx)
	}
}

func (b *OSBridge) seedLocalClipboard(ctx context.Context) {
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	text, ok, err := b.cfg.IO.ReadText(readCtx, b.cfg.MaxTextBytes)
	if err != nil || !ok || len(text) == 0 || !utf8.ValidString(text) {
		return
	}
	sum := sha256.Sum256([]byte(text))
	b.mu.Lock()
	b.lastCaptured = sum
	b.hasLastCaptured = true
	b.mu.Unlock()
}

func (b *OSBridge) seedInboundInbox(ctx context.Context) {
	scanCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var after *wire.InboxPosition
	for page := 0; page < maxBridgeScanPages && scanCtx.Err() == nil; page++ {
		res, err := b.cfg.Receiver.ListInbox(scanCtx, after)
		if err != nil {
			return
		}
		for _, entry := range res.Entries {
			b.markSeen(entry.Position)
		}
		if res.Next == nil {
			break
		}
		next := *res.Next
		after = &next
	}
}

func (b *OSBridge) pollOutbound(ctx context.Context) {
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	text, ok, err := b.cfg.IO.ReadText(readCtx, b.cfg.MaxTextBytes)
	cancel()
	if err != nil {
		if errors.Is(err, clipboard.ErrItemTooLarge) {
			b.emit(BridgeEvent{
				Event:     "capture_skipped",
				Direction: "outbound",
				Reason:    "item_too_large",
				Timestamp: time.Now().Unix(),
			})
			return
		}
		if ctx.Err() == nil {
			b.emit(BridgeEvent{
				Event:     "capture_error",
				Direction: "outbound",
				Reason:    "os_read_failed",
				Timestamp: time.Now().Unix(),
			})
		}
		return
	}
	if !ok || len(text) == 0 || len(text) > b.cfg.MaxTextBytes || !utf8.ValidString(text) {
		return
	}
	raw := []byte(text)
	defer clear(raw)
	sum := sha256.Sum256(raw)

	b.mu.Lock()
	if b.hasLastCaptured && sum == b.lastCaptured {
		b.mu.Unlock()
		return
	}
	// Suppress echo loop when local clipboard reflects what we just auto-pasted.
	if b.hasLastPasted && sum == b.lastPasted {
		b.lastCaptured = sum
		b.hasLastCaptured = true
		b.mu.Unlock()
		return
	}
	b.lastCaptured = sum
	b.hasLastCaptured = true
	b.mu.Unlock()

	digestHex := hex.EncodeToString(sum[:])
	for _, peer := range b.cfg.Recipients {
		if ctx.Err() != nil {
			return
		}
		opCtx, opCancel := context.WithTimeout(ctx, 5*time.Second)
		env, sealErr := b.cfg.Codec.Seal(opCtx, peer, raw, b.cfg.TTL)
		if sealErr != nil {
			opCancel()
			b.emit(BridgeEvent{
				Event:     "capture_error",
				Direction: "outbound",
				Peer:      string(peer),
				Reason:    "seal_failed",
				Timestamp: time.Now().Unix(),
			})
			continue
		}
		status, enqErr := b.cfg.Sender.Enqueue(opCtx, env)
		opCancel()
		if enqErr != nil {
			b.emit(BridgeEvent{
				Event:     "capture_error",
				Direction: "outbound",
				Peer:      string(peer),
				Reason:    "enqueue_failed",
				Timestamp: time.Now().Unix(),
			})
			continue
		}
		b.emit(BridgeEvent{
			Event:     "captured",
			Direction: "outbound",
			Peer:      string(peer),
			MessageID: status.MessageID,
			Bytes:     len(raw),
			SHA256:    digestHex,
			Timestamp: time.Now().Unix(),
		})
	}
}

func (b *OSBridge) pollInbound(ctx context.Context) {
	scanCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var after *wire.InboxPosition
	var newest *wire.InboxEntry
	nowUnix := time.Now().Unix()

	for page := 0; page < maxBridgeScanPages && scanCtx.Err() == nil; page++ {
		res, err := b.cfg.Receiver.ListInbox(scanCtx, after)
		if err != nil {
			if ctx.Err() == nil {
				b.emit(BridgeEvent{
					Event:     "paste_error",
					Direction: "inbound",
					Reason:    "inbox_list_failed",
					Timestamp: time.Now().Unix(),
				})
			}
			return
		}
		for _, entry := range res.Entries {
			if b.isSeen(entry.Position) {
				continue
			}
			b.markSeen(entry.Position)
			if entry.ExpiresAt <= nowUnix {
				continue
			}
			candidate := entry
			if newest == nil || candidate.ExpiresAt >= newest.ExpiresAt {
				newest = &candidate
			}
		}
		if res.Next == nil {
			break
		}
		next := *res.Next
		after = &next
	}
	if newest == nil || ctx.Err() != nil {
		return
	}

	readCtx, readCancel := context.WithTimeout(ctx, 5*time.Second)
	plaintext, err := b.cfg.Receiver.Read(readCtx, newest.Position.Sender, newest.Position.MessageID)
	readCancel()
	defer clear(plaintext)
	if err != nil {
		b.emit(BridgeEvent{
			Event:     "paste_error",
			Direction: "inbound",
			Peer:      string(newest.Position.Sender),
			MessageID: newest.Position.MessageID,
			Reason:    "decrypt_failed",
			Timestamp: time.Now().Unix(),
		})
		return
	}
	if len(plaintext) == 0 || len(plaintext) > b.cfg.MaxTextBytes || !utf8.Valid(plaintext) {
		b.emit(BridgeEvent{
			Event:     "paste_skipped",
			Direction: "inbound",
			Peer:      string(newest.Position.Sender),
			MessageID: newest.Position.MessageID,
			Reason:    "invalid_or_oversized_text",
			Timestamp: time.Now().Unix(),
		})
		return
	}
	sum := sha256.Sum256(plaintext)
	b.mu.Lock()
	if (b.hasLastPasted && sum == b.lastPasted) || (b.hasLastCaptured && sum == b.lastCaptured) {
		b.mu.Unlock()
		return
	}
	// Record hash before OS write so concurrent/next capture poll never loops it back.
	prevLastPasted, prevHasLastPasted := b.lastPasted, b.hasLastPasted
	prevLastCaptured, prevHasLastCaptured := b.lastCaptured, b.hasLastCaptured
	b.lastPasted = sum
	b.hasLastPasted = true
	b.lastCaptured = sum
	b.hasLastCaptured = true
	b.mu.Unlock()

	writeCtx, writeCancel := context.WithTimeout(ctx, 5*time.Second)
	err = b.cfg.IO.WriteText(writeCtx, string(plaintext))
	writeCancel()
	if err != nil {
		b.mu.Lock()
		if b.hasLastPasted && b.lastPasted == sum {
			b.lastPasted, b.hasLastPasted = prevLastPasted, prevHasLastPasted
		}
		if b.hasLastCaptured && b.lastCaptured == sum {
			b.lastCaptured, b.hasLastCaptured = prevLastCaptured, prevHasLastCaptured
		}
		b.mu.Unlock()
		b.emit(BridgeEvent{
			Event:     "paste_error",
			Direction: "inbound",
			Peer:      string(newest.Position.Sender),
			MessageID: newest.Position.MessageID,
			Reason:    "os_write_failed",
			Timestamp: time.Now().Unix(),
		})
		return
	}
	b.emit(BridgeEvent{
		Event:     "pasted",
		Direction: "inbound",
		Peer:      string(newest.Position.Sender),
		MessageID: newest.Position.MessageID,
		Bytes:     len(plaintext),
		SHA256:    hex.EncodeToString(sum[:]),
		Timestamp: time.Now().Unix(),
	})
}

func inboxKey(pos wire.InboxPosition) string {
	return string(pos.Sender) + ":" + pos.MessageID
}

func (b *OSBridge) isSeen(pos wire.InboxPosition) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.seenInbound[inboxKey(pos)]
	return ok
}

func (b *OSBridge) markSeen(pos wire.InboxPosition) {
	key := inboxKey(pos)
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.seenInbound[key]; exists {
		return
	}
	if len(b.seenOrder) >= maxBridgeSeenEntries {
		evict := b.seenOrder[0]
		b.seenOrder = b.seenOrder[1:]
		delete(b.seenInbound, evict)
	}
	b.seenInbound[key] = struct{}{}
	b.seenOrder = append(b.seenOrder, key)
}

func (b *OSBridge) emit(ev BridgeEvent) {
	if b.cfg.OnEvent != nil {
		b.cfg.OnEvent(ev)
	}
}
