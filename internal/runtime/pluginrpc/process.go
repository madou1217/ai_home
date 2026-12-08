// Package pluginrpc 提供行分隔 JSON-RPC 进程插件的公共生命周期。
//
// 具体插件槽（egress.engine / profile.render）只负责描述符与操作语义；
// 进程启动、按需懒拉起、空闲自动退出、请求编号、超时与幂等关闭集中在
// 这里，避免无代理或空闲主机长期挂着多个编译型插件进程。
package pluginrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultIdleTimeout = 60 * time.Second

// DefaultIdleTimeout returns the idle auto-exit duration for lazy plugin
// processes (default 60s, overridable via AIH_PLUGINRPC_IDLE_SECONDS >= 2).
func DefaultIdleTimeout() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("AIH_PLUGINRPC_IDLE_SECONDS")); raw != "" {
		if seconds, err := strconv.Atoi(raw); err == nil && seconds >= 2 {
			return time.Duration(seconds) * time.Second
		}
	}
	return defaultIdleTimeout
}

// Manifest 是插件声明；具体槽位可将其作为 JSON 结构直接使用。
type Manifest struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Command  string   `json:"command"`
	Args     []string `json:"args,omitempty"`
	Priority int      `json:"priority,omitempty"`
}

type wireRequest struct {
	ID      int64  `json:"id"`
	Op      string `json:"op"`
	Request any    `json:"request,omitempty"`
}

type wireResponse struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type pendingCall struct {
	reply chan wireResponse
}

type runningChild struct {
	command   *exec.Cmd
	stdin     io.WriteCloser
	stdout    *bufio.Reader
	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[int64]*pendingCall
	nextID    int64
	exited    chan struct{}
	closeOnce sync.Once
}

// Process 管理单个 JSON-RPC 插件子进程，支持急切启动（Start）和按需懒启动 + 空闲自动退出（NewLazy）。
type Process struct {
	manifest    Manifest
	timeout     time.Duration
	idleTimeout time.Duration
	lazy        bool

	callMu    sync.Mutex
	child     *runningChild
	idleTimer *time.Timer
	idleGen   uint64
	closed    bool
}

// Start 立即启动插件进程；调用方必须在 describe 失败时 Close。
func Start(manifest Manifest, timeout time.Duration) (*Process, error) {
	if strings.TrimSpace(manifest.ID) == "" || strings.TrimSpace(manifest.Command) == "" {
		return nil, errors.New("plugin_manifest_invalid")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	child, err := spawnChild(manifest)
	if err != nil {
		return nil, err
	}
	return &Process{
		manifest: manifest,
		timeout:  timeout,
		child:    child,
	}, nil
}

// NewLazy 创建按需懒加载插件句柄：此时不拉起任何子进程；首次 Call 时透明拉起，
// 连续 idleTimeout 无调用后自动优雅退出，不占用内存也不拖慢 server 启停。
func NewLazy(manifest Manifest, timeout, idleTimeout time.Duration) (*Process, error) {
	if strings.TrimSpace(manifest.ID) == "" || strings.TrimSpace(manifest.Command) == "" {
		return nil, errors.New("plugin_manifest_invalid")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if idleTimeout <= 0 {
		idleTimeout = DefaultIdleTimeout()
	}
	return &Process{
		manifest:    manifest,
		timeout:     timeout,
		idleTimeout: idleTimeout,
		lazy:        true,
	}, nil
}

func spawnChild(manifest Manifest) (*runningChild, error) {
	command := exec.Command(manifest.Command, manifest.Args...)
	command.Dir = filepath.Dir(manifest.Command)
	command.Stderr = io.Discard
	stdin, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := command.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	child := &runningChild{
		command: command,
		stdin:   stdin,
		stdout:  bufio.NewReader(stdout),
		pending: map[int64]*pendingCall{},
		exited:  make(chan struct{}),
	}
	go child.readLoop()
	return child, nil
}

func (c *runningChild) alive() bool {
	if c == nil || c.command == nil || c.command.Process == nil {
		return false
	}
	select {
	case <-c.exited:
		return false
	default:
		return true
	}
}

func (c *runningChild) call(ctx context.Context, timeout time.Duration, op string, payload any, target any) error {
	callCtx := ctx
	if callCtx == nil {
		callCtx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(callCtx, timeout)
	defer cancel()

	c.pendingMu.Lock()
	c.nextID++
	id := c.nextID
	reply := &pendingCall{reply: make(chan wireResponse, 1)}
	c.pending[id] = reply
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}()

	encoded, err := json.Marshal(wireRequest{ID: id, Op: op, Request: payload})
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	_, err = c.stdin.Write(append(encoded, '\n'))
	c.writeMu.Unlock()
	if err != nil {
		return fmt.Errorf("plugin_write_failed: %w", err)
	}
	select {
	case response := <-reply.reply:
		if response.Error != nil {
			return fmt.Errorf("%s: %s", response.Error.Code, response.Error.Message)
		}
		if target == nil || len(response.Result) == 0 {
			return nil
		}
		return json.Unmarshal(response.Result, target)
	case <-callCtx.Done():
		return fmt.Errorf("plugin_timeout: %w", callCtx.Err())
	}
}

func (c *runningChild) readLoop() {
	defer close(c.exited)
	decoder := json.NewDecoder(c.stdout)
	for {
		var response wireResponse
		if err := decoder.Decode(&response); err != nil {
			break
		}
		c.pendingMu.Lock()
		call := c.pending[response.ID]
		c.pendingMu.Unlock()
		if call != nil {
			select {
			case call.reply <- response:
			default:
			}
		}
	}
	// 进程退出时让所有等待者立即失败，而不是等满调用超时。
	c.pendingMu.Lock()
	for id, call := range c.pending {
		select {
		case call.reply <- wireResponse{ID: id, Error: &struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{Code: "plugin_exited", Message: "插件进程已退出"}}:
		default:
		}
	}
	c.pendingMu.Unlock()
}

func (c *runningChild) close(graceful bool) {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		if graceful && c.alive() && c.stdin != nil {
			c.writeMu.Lock()
			_, _ = c.stdin.Write([]byte("{\"id\":0,\"op\":\"shutdown\"}\n"))
			c.writeMu.Unlock()
		}
		if c.stdin != nil {
			_ = c.stdin.Close()
		}
		if c.command == nil || c.command.Process == nil {
			return
		}
		waitDone := make(chan struct{})
		go func() {
			_ = c.command.Wait()
			close(waitDone)
		}()
		if graceful {
			timer := time.NewTimer(300 * time.Millisecond)
			select {
			case <-waitDone:
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		_ = c.command.Process.Kill()
		<-waitDone
	})
}

// Call 发送一次请求并等待响应；同一进程的调用串行化，保持输出顺序可预测。
// 懒加载模式下按需拉起子进程并在空闲后自动回收。
func (p *Process) Call(ctx context.Context, op string, payload any, target any) error {
	if p == nil {
		return errors.New("plugin_not_running")
	}
	p.callMu.Lock()
	defer p.callMu.Unlock()
	if p.closed {
		return errors.New("plugin_not_running")
	}
	p.cancelIdleTimerLocked()

	reused := false
	if p.child != nil && !p.child.alive() {
		p.child.close(false)
		p.child = nil
	}
	if p.child != nil {
		reused = true
	} else if p.lazy {
		spawned, err := spawnChild(p.manifest)
		if err != nil {
			return err
		}
		p.child = spawned
	} else {
		return errors.New("plugin_not_running")
	}

	err := p.child.call(ctx, p.timeout, op, payload, target)
	if err != nil && p.lazy && reused && (ctx == nil || ctx.Err() == nil) && !p.child.alive() {
		// 热复用子进程恰好在调用前退出：透明重建并重试一次。
		p.child.close(false)
		p.child = nil
		spawned, spawnErr := spawnChild(p.manifest)
		if spawnErr == nil {
			p.child = spawned
			err = p.child.call(ctx, p.timeout, op, payload, target)
		}
	}
	if p.lazy && p.child != nil && !p.child.alive() {
		p.child.close(false)
		p.child = nil
	}
	if p.lazy && p.child != nil && p.idleTimeout > 0 {
		p.scheduleIdleTimerLocked()
	}
	return err
}

func (p *Process) cancelIdleTimerLocked() {
	p.idleGen++
	if p.idleTimer != nil {
		p.idleTimer.Stop()
		p.idleTimer = nil
	}
}

func (p *Process) scheduleIdleTimerLocked() {
	p.idleGen++
	gen := p.idleGen
	p.idleTimer = time.AfterFunc(p.idleTimeout, func() {
		p.stopIfIdle(gen)
	})
}

func (p *Process) stopIfIdle(gen uint64) {
	p.callMu.Lock()
	if p.closed || p.idleGen != gen {
		p.callMu.Unlock()
		return
	}
	child := p.child
	p.child = nil
	p.idleTimer = nil
	p.callMu.Unlock()
	if child != nil {
		child.close(true)
	}
}

// StopIdle 主动回收当前未在执行调用的懒加载子进程；句柄仍保持可用，下次 Call 自动拉起。
func (p *Process) StopIdle() {
	if p == nil || !p.lazy {
		return
	}
	p.callMu.Lock()
	if p.closed {
		p.callMu.Unlock()
		return
	}
	p.cancelIdleTimerLocked()
	child := p.child
	p.child = nil
	p.callMu.Unlock()
	if child != nil {
		child.close(true)
	}
}

// Close 永久关闭插件句柄及可能存活的子进程；幂等且快速。
func (p *Process) Close() error {
	if p == nil {
		return nil
	}
	p.callMu.Lock()
	if p.closed {
		p.callMu.Unlock()
		return nil
	}
	p.closed = true
	p.cancelIdleTimerLocked()
	child := p.child
	p.child = nil
	p.callMu.Unlock()
	if child != nil {
		child.close(false)
	}
	return nil
}

// SearchDirs 返回插件二进制的搜索目录，按优先级去重。
//
// 主体可执行文件目录排在最前：打包后插件与 aih-server 放在一起，
// 不依赖运行时数据目录是否被手工填充。
func SearchDirs(aiHomeDir string) []string {
	dirs := make([]string, 0, 4)
	if exe, err := os.Executable(); err == nil {
		if resolved, resolveErr := filepath.EvalSymlinks(exe); resolveErr == nil {
			exe = resolved
		}
		dirs = append(dirs, filepath.Dir(exe))
	}
	if root := strings.TrimSpace(aiHomeDir); root != "" {
		dirs = append(dirs, filepath.Join(root, "bin"))
		dirs = append(dirs, filepath.Join(root, "bin", "native", runtime.GOOS+"-"+runtime.GOARCH))
	}
	seen := map[string]struct{}{}
	out := dirs[:0]
	for _, dir := range dirs {
		abs, err := filepath.Abs(dir)
		if err != nil {
			continue
		}
		if _, exists := seen[abs]; exists {
			continue
		}
		seen[abs] = struct{}{}
		out = append(out, abs)
	}
	return out
}
