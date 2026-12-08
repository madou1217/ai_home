// Package codexlocalappserver owns the interactive TUI's caller-scoped appserver.
// It never resolves a gateway default account or assembles the shared database.
package codexlocalappserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/host/loopbackproxy"
	"github.com/madou1217/ai_home/internal/runtime/platform"
)

type Config struct {
	Command         string   `json:"command"`
	Args            []string `json:"args"`
	Cwd             string   `json:"cwd"`
	AuthToken       string   `json:"authToken"`
	InjectCwd       bool     `json:"injectCwd"`
	WindowsVerbatim bool     `json:"windowsVerbatim"`
	// Pooled 让同一身份的多个终端复用后端 app-server；缺省启用，显式 false 关闭。
	Pooled *bool `json:"pooled"`
	// CurrentAccountOnly 是启动器已解析的 /resume 账号范围（codexhistoryscope）；
	// 缺省表示原样透传 TUI 的值。按终端改写，不进入池化身份。
	CurrentAccountOnly *bool `json:"currentAccountOnly,omitempty"`
	// PreserveThreadProviderOnResume 在 thread/resume 上剥离可互换的 openai/aih_server
	// provider 覆盖，避免跨 provider 恢复被 Codex 0.174 拒绝；缺省启用。
	PreserveThreadProviderOnResume *bool `json:"preserveThreadProviderOnResume,omitempty"`
}

// Server 是在进程内 goroutine 运行的本地 Codex app-server loopback 代理。
// 调用方在 TUI 退出后调用 Close() 同步排空活跃连接并释放共享后端租约，无需额外 fork 进程。
type Server struct {
	Port   int
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// Start 在当前进程内启动本地 Codex app-server 代理并等待 127.0.0.1 监听就绪。
func Start(parent context.Context, config Config, env []string) (*Server, error) {
	if parent == nil {
		parent = context.Background()
	}
	if len(env) == 0 {
		env = os.Environ()
	}
	// 运行期上下文由 Close() 显式取消，不直接跟随启动器 ctx 强杀，
	// 保证 TUI 退出后连接排空与 defer lease.Release()/reapIdleBackends 完整完成。
	runCtx, cancel := context.WithCancel(context.Background())
	handler, err := newHandler(runCtx, config, env)
	if err != nil {
		cancel()
		return nil, err
	}
	ready := make(chan int, 1)
	failed := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runErr := loopbackproxy.Run(runCtx, loopbackproxy.Options{
			Host: "127.0.0.1",
			Ready: func(address net.Addr) error {
				ready <- address.(*net.TCPAddr).Port
				return nil
			},
		}, handler)
		select {
		case failed <- runErr:
		default:
		}
	}()
	select {
	case port := <-ready:
		return &Server{Port: port, cancel: cancel, done: done}, nil
	case err := <-failed:
		cancel()
		<-done
		if err == nil {
			err = errors.New("local_app_server_closed_before_ready")
		}
		return nil, err
	case <-parent.Done():
		cancel()
		<-done
		return nil, parent.Err()
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		return nil, errors.New("codex_local_ready_timeout")
	}
}

// Close 优雅停止进程内代理并等待共享后端租约释放完成。
func (server *Server) Close() {
	if server == nil {
		return
	}
	server.once.Do(func() {
		server.cancel()
		<-server.done
	})
}

func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 1 && args[0] == "--capabilities" {
		_, err := io.WriteString(stdout, "aih-codex-local-app-server-v1\n")
		return err
	}
	flags := flag.NewFlagSet("aih-server __codex-local-app-server", flag.ContinueOnError)
	flags.SetOutput(stderr)
	parent := flags.Int("parent-pid", os.Getppid(), "owning launcher PID")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *parent <= 0 || !platform.ProcessAlive(*parent) {
		return errors.New("local_app_server_parent_invalid")
	}
	type result struct {
		raw []byte
		err error
	}
	read := make(chan result, 1)
	go func() { data, err := bufio.NewReaderSize(stdin, 256<<10).ReadSlice('\n'); read <- result{data, err} }()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	var input result
readConfig:
	for {
		select {
		case input = <-read:
			break readConfig
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errors.New("local_app_server_config_timeout")
		case <-poll.C:
			if !platform.ProcessAlive(*parent) {
				return errors.New("local_app_server_parent_missing")
			}
		}
	}
	if input.err != nil || len(input.raw) > 256<<10 {
		return errors.New("local_app_server_config_invalid")
	}
	var config Config
	if json.Unmarshal(input.raw, &config) != nil {
		return errors.New("local_app_server_config_invalid")
	}
	handler, err := newHandler(ctx, config, os.Environ())
	if err != nil {
		return err
	}
	return loopbackproxy.Run(ctx, loopbackproxy.Options{Host: "127.0.0.1", ParentPID: *parent, Ready: func(address net.Addr) error {
		return json.NewEncoder(stdout).Encode(map[string]any{"ok": true, "host": "127.0.0.1", "port": address.(*net.TCPAddr).Port})
	}}, handler)
}
