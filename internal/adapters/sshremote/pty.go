package sshremote

import (
	"context"
	"io"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/madou1217/ai_home/internal/runtime/pty"
)

// PTYOptions 是远端交互 shell 的终端事实。
type PTYOptions struct {
	// DetachAfterStart limits ctx to setup. The caller then owns Close.
	DetachAfterStart bool
	Cols             uint16
	Rows             uint16
	Term             string
	Env              []string
}

// PTYSession 把一个 SSH session 的 pty 通道适配成 pty.Session。
//
// 读写直接落在 SSH channel 上；Resize 走 window-change；Close 同时关闭
// session 与底层连接；Wait 返回远端退出状态（非零退出是 *ssh.ExitError）。
type PTYSession struct {
	client  *Client
	session *ssh.Session
	stdin   io.WriteCloser
	stdout  io.Reader

	closeOnce sync.Once
	waitOnce  sync.Once
	done      chan struct{}
	waitErr   error
}

// OpenPTY 在已认证的 SSH 连接上申请 pty 并启动登录 shell。
func OpenPTY(ctx context.Context, config Config, options PTYOptions) (*PTYSession, error) {
	return openPTY(ctx, config, options, "")
}

// OpenPTYCommand 申请 pty 后执行指定远端命令（而不是登录 shell）。
// 命令由调用方负责引用；用于 WebUI 远程工作区进入固定目录/tmux。
func OpenPTYCommand(ctx context.Context, config Config, command string, options PTYOptions) (*PTYSession, error) {
	return openPTY(ctx, config, options, strings.TrimSpace(command))
}

func openPTY(ctx context.Context, config Config, options PTYOptions, command string) (*PTYSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	setup, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	client, err := Dial(setup, config, 0)
	if err != nil {
		return nil, err
	}
	// NewSession, RequestPty and Start have no context of their own.
	// Closing the SSH transport interrupts all three, including jump hosts.
	stop := closeOnCancel(setup, func() { _ = client.Close() })
	defer func() {
		if stop != nil && stop() {
			_ = client.Close()
		}
	}()
	session, err := client.client.NewSession()
	if err != nil {
		return nil, newError(CodeDialFailed, "无法创建 SSH 会话", err)
	}
	term := options.Term
	if term == "" {
		term = "xterm-256color"
	}
	cols := options.Cols
	if cols == 0 {
		cols = 80
	}
	rows := options.Rows
	if rows == 0 {
		rows = 24
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := session.RequestPty(term, int(rows), int(cols), modes); err != nil {
		return nil, newError(CodeDialFailed, "远端拒绝分配 PTY", err)
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		return nil, newError(CodeDialFailed, "无法打开远端输入", err)
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return nil, newError(CodeDialFailed, "无法打开远端输出", err)
	}
	for _, entry := range options.Env {
		if separator := strings.IndexByte(entry, '='); separator > 0 {
			_ = session.Setenv(entry[:separator], entry[separator+1:])
		}
	}
	if command != "" {
		if err := session.Start(command); err != nil {
			return nil, newError(CodeDialFailed, "无法启动远端命令", err)
		}
	} else if err := session.Shell(); err != nil {
		return nil, newError(CodeDialFailed, "无法启动远端 shell", err)
	}
	owned := stop()
	stop = nil
	if !owned || setup.Err() != nil {
		if owned {
			_ = client.Close()
		}
		return nil, setup.Err()
	}
	terminal := &PTYSession{
		client:  client,
		session: session,
		stdin:   stdin,
		stdout:  stdout,
		done:    make(chan struct{}),
	}
	go terminal.wait()
	if !options.DetachAfterStart {
		go func() {
			select {
			case <-ctx.Done():
				_ = terminal.Close()
			case <-terminal.done:
			}
		}()
	}
	return terminal, nil
}

func (terminal *PTYSession) wait() {
	terminal.waitOnce.Do(func() {
		terminal.waitErr = terminal.session.Wait()
		close(terminal.done)
	})
}

// transportAlive distinguishes a normal PTY channel close without an exit-status
// packet from a lost SSH transport. Windows OpenSSH can omit exit-status for a
// completed PTY command, while a broken TCP transport cannot answer this probe.
func (terminal *PTYSession) transportAlive(timeout time.Duration) bool {
	if terminal == nil || terminal.client == nil || terminal.client.client == nil {
		return false
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	probe := make(chan error, 1)
	go func() {
		_, _, err := terminal.client.client.SendRequest("keepalive@openssh.com", true, nil)
		probe <- err
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-probe:
		return err == nil
	case <-timer.C:
		// Do not leave a blocked keepalive goroutine holding a dead transport.
		_ = terminal.Close()
		return false
	}
}

// Read 读取远端 PTY 输出。
func (terminal *PTYSession) Read(buffer []byte) (int, error) {
	if terminal == nil || terminal.stdout == nil {
		return 0, io.EOF
	}
	return terminal.stdout.Read(buffer)
}

// Write 写入远端 PTY 输入。
func (terminal *PTYSession) Write(buffer []byte) (int, error) {
	if terminal == nil || terminal.stdin == nil {
		return 0, io.ErrClosedPipe
	}
	return terminal.stdin.Write(buffer)
}

// Resize 通过 window-change 调整远端终端大小。
func (terminal *PTYSession) Resize(size pty.Size) error {
	if terminal == nil || terminal.session == nil {
		return io.ErrClosedPipe
	}
	return terminal.session.WindowChange(int(size.Rows), int(size.Cols))
}

// Close 关闭会话与连接；可重复调用。
func (terminal *PTYSession) Close() error {
	if terminal == nil {
		return nil
	}
	terminal.closeOnce.Do(func() {
		if terminal.session != nil {
			_ = terminal.session.Close()
		}
		if terminal.client != nil {
			_ = terminal.client.Close()
		}
	})
	return nil
}

// Wait 等待远端 shell 退出。
func (terminal *PTYSession) Wait() error {
	if terminal == nil {
		return io.EOF
	}
	<-terminal.done
	return terminal.waitErr
}
