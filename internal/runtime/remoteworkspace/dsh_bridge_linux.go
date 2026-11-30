//go:build linux

package remoteworkspace

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

//go:embed assets/dsh-native.mjs
var dshAuthorityPlugin []byte

const dshFrameLimit = 4 * 1024 * 1024

type dshBridgeRequest struct {
	Nonce     string
	Action    string
	SessionID string
	CallID    string
	Tool      string
	Arguments json.RawMessage
}
type dshBridgeResult struct {
	Success bool   `json:"success"`
	Text    string `json:"text"`
}
type dshToolBridge struct {
	ctx                               context.Context
	cancel                            context.CancelFunc
	tools                             *authorityToolHost
	dir, socket, nonce, plugin, patch string
	listener                          *net.UnixListener
	ready                             chan struct{}
	mu                                sync.Mutex
	calls                             map[string]bool
	isReady, isAdmitted, busy         bool
	sessionID                         string
	turnCtx                           context.Context
	once                              sync.Once
	wg                                sync.WaitGroup
	closeErr                          error
}

func openDSHToolBridge(ctx context.Context, w *NativeWorkspace) (*dshToolBridge, error) {
	files, err := os.OpenRoot(w.Root())
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("/tmp", "aih-dsh-")
	if err != nil {
		files.Close()
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	b := &dshToolBridge{ctx: lifetime, cancel: cancel, tools: &authorityToolHost{root: w.Root(), files: files, host: w.Terminals()}, dir: dir, socket: filepath.Join(dir, "tools.sock"), plugin: filepath.Join(dir, "authority.mjs"), patch: filepath.Join(dir, "authority.yml"), nonce: uuid.NewString(), ready: make(chan struct{}), calls: make(map[string]bool)}
	fail := func(err error) (*dshToolBridge, error) { return nil, errors.Join(err, b.Close()) }
	if err = os.WriteFile(b.plugin, dshAuthorityPlugin, 0600); err != nil {
		return fail(err)
	}
	// JSON is valid YAML. This is a separate launch-owned overlay, not
	// a modification of any installed profile or existing project file.
	patch := []any{
		map[string]any{"id": "hmr", "disabled": true},
		map[string]any{"id": "tools", "config": map[string]any{"mode": "native"}},
		map[string]any{"id": "agent-loop", "config": map[string]any{"agents": []any{}}},
		map[string]any{"insert": []any{map[string]any{"id": "aih-native-authority", "name": b.plugin}}},
	}
	data, err := json.Marshal(patch)
	if err != nil {
		return fail(err)
	}
	if err = os.WriteFile(b.patch, data, 0600); err != nil {
		return fail(err)
	}
	b.listener, err = net.ListenUnix("unix", &net.UnixAddr{Name: b.socket, Net: "unix"})
	if err != nil {
		return fail(err)
	}
	if err = os.Chmod(b.socket, 0600); err != nil {
		return fail(err)
	}
	b.wg.Add(1)
	go b.serve()
	return b, nil
}
func (b *dshToolBridge) serve() {
	defer b.wg.Done()
	slots := make(chan struct{}, 4)
	for {
		conn, err := b.listener.AcceptUnix()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		b.wg.Add(1)
		go func() { defer b.wg.Done(); defer func() { <-slots; conn.Close() }(); b.handle(conn) }()
	}
}
func (b *dshToolBridge) handle(conn *net.UnixConn) {
	if !sameUID(conn) {
		return
	}
	stop := context.AfterFunc(b.ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReaderSize(conn, dshFrameLimit+1)
	frame, err := reader.ReadSlice('\n')
	if err != nil || len(frame) > dshFrameLimit {
		return
	}
	var r dshBridgeRequest
	if strictClaudeJSON(frame, &r) != nil || r.Nonce != b.nonce {
		return
	}
	send := func(result dshBridgeResult) error {
		raw, err := json.Marshal(result)
		if err != nil || len(raw) >= dshFrameLimit {
			return errors.New("DSH tool response exceeds frame")
		}
		raw = append(raw, '\n')
		n, err := conn.Write(raw)
		if err == nil && n != len(raw) {
			return errors.New("short DSH tool response")
		}
		return err
	}
	if r.Action == "ready" {
		b.mu.Lock()
		if b.isReady || r.SessionID != "" || r.CallID != "" || r.Tool != "" || len(r.Arguments) != 0 {
			b.mu.Unlock()
			return
		}
		b.isReady = true
		b.mu.Unlock()
		if send(dshBridgeResult{true, "aih-dsh-tools-v1"}) != nil {
			b.cancel()
			return
		}
		close(b.ready)
		return
	}
	if r.Action != "call" || !validCodexID(r.CallID) || !codexToolAllowed(r.Tool) || len(r.Arguments) == 0 {
		return
	}
	b.mu.Lock()
	if !b.isReady || !b.isAdmitted || r.SessionID != b.sessionID || b.turnCtx == nil || b.turnCtx.Err() != nil || b.ctx.Err() != nil || b.busy || b.calls[r.CallID] || len(b.calls) >= 4096 {
		b.mu.Unlock()
		_ = send(dshBridgeResult{false, "authority call not admitted; no dispatch"})
		return
	}
	b.busy = true
	b.calls[r.CallID] = true
	parent := b.turnCtx
	b.mu.Unlock()
	_ = conn.SetDeadline(time.Now().Add(31 * time.Minute))
	call, cancel := context.WithTimeout(parent, bridgeStreamLifetime+15*time.Second)
	defer cancel()
	stopCall := context.AfterFunc(b.ctx, cancel)
	defer stopCall()
	// EOF or unexpected additional bytes cancel the exact call. A caller
	// vanishing during mutation stops the session rather than retrying.
	disconnected := make(chan struct{})
	go func() { var buf [1]byte; _, _ = reader.Read(buf[:]); close(disconnected); cancel() }()
	result := b.tools.tool(call, r.Tool, r.Arguments)
	// Serialize result publication and the turn completion check.
	b.mu.Lock()
	defer b.mu.Unlock()
	defer func() { b.busy = false }()
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if result.Fatal != nil {
		_ = send(dshBridgeResult{false, result.Fatal.Error()})
		b.cancel()
		return
	}
	select {
	case <-disconnected:
		b.cancel()
		return
	default:
	}
	if call.Err() != nil || send(dshBridgeResult{result.Success, result.Text}) != nil {
		b.cancel()
	}
}
func (b *dshToolBridge) admit(ctx context.Context, sessionID string) error {
	if !validCodexID(sessionID) {
		return errors.New("invalid DSH session identity")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.ctx.Done():
		return b.ctx.Err()
	case <-b.ready:
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil {
		return b.ctx.Err()
	}
	if b.isAdmitted {
		return errors.New("DSH bridge already admitted")
	}
	b.isAdmitted = true
	b.sessionID = sessionID
	return nil
}
func (b *dshToolBridge) Close() error {
	b.once.Do(func() {
		b.cancel()
		if b.listener != nil {
			_ = b.listener.Close()
		}
		b.wg.Wait()
		b.closeErr = errors.Join(b.closeErr, b.tools.files.Close())
		// Only files created by this bridge in its exclusive temp directory.
		for _, name := range []string{b.socket, b.patch, b.plugin, b.dir} {
			if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
				b.closeErr = errors.Join(b.closeErr, err)
			}
		}
	})
	return b.closeErr
}

func (b *dshToolBridge) beginTurn(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.isAdmitted || b.ctx.Err() != nil || ctx.Err() != nil || b.busy || b.turnCtx != nil {
		return errors.New("DSH turn not admitted")
	}
	b.turnCtx = ctx
	return nil
}
func (b *dshToolBridge) endTurn() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.turnCtx = nil
	if b.busy || b.ctx.Err() != nil {
		b.cancel()
		return errors.New("DSH tool settlement unconfirmed")
	}
	return nil
}
