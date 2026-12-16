package proxyserve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/managementproxy"
	"github.com/madou1217/ai_home/internal/runtime/proxyendpoints"
	"github.com/madou1217/ai_home/internal/runtime/proxyingress"
)

const defaultInProcessIdleTimeout = 5 * time.Minute

func inProcessIdleTimeout() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("AIH_PROXY_LEASE_IDLE_SECONDS")); raw != "" {
		if seconds, err := strconv.Atoi(raw); err == nil {
			if seconds <= 0 {
				return 0
			}
			return time.Duration(seconds) * time.Second
		}
	}
	return defaultInProcessIdleTimeout
}

type activation struct {
	done chan struct{}
	err  error
}

type inProcessLease struct {
	client    *managementproxy.Client
	selector  string
	anonymous bool

	mu               sync.Mutex
	id               string
	name             string
	ingress          *proxyingress.Ingress
	ensureMu         sync.Mutex
	activation       *activation
	closed           bool
	lastActivityNano atomic.Int64
	renewed          atomic.Int64
}

func (l *inProcessLease) leaseID() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.id
}

func (l *inProcessLease) leaseName() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.name
}

func (l *inProcessLease) touch() {
	l.lastActivityNano.Store(time.Now().UnixNano())
}

func (l *inProcessLease) ensureActive(ctx context.Context) error {
	l.touch()
	if l.leaseID() != "" {
		return nil
	}
	l.ensureMu.Lock()
	if l.closed {
		l.ensureMu.Unlock()
		return context.Canceled
	}
	if l.leaseID() != "" {
		l.ensureMu.Unlock()
		return nil
	}
	if round := l.activation; round != nil {
		l.ensureMu.Unlock()
		select {
		case <-round.done:
			return round.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	round := &activation{done: make(chan struct{})}
	l.activation = round
	l.ensureMu.Unlock()

	raw, err := l.client.LeaseWorking(ctx, l.selector, 8)
	if err == nil {
		creds, credErr := parseLeaseCredentials(raw.ProxyURL)
		if credErr != nil {
			l.client.Release(raw.ID)
			err = credErr
		} else if upErr := l.ingress.UpdateUpstream(creds, l.dial); upErr != nil {
			l.client.Release(raw.ID)
			err = upErr
		} else {
			l.mu.Lock()
			l.id = raw.ID
			l.name = raw.Name
			l.renewed.Store(time.Now().UnixMilli())
			l.mu.Unlock()
			l.touch()
		}
	}

	l.ensureMu.Lock()
	round.err = err
	l.activation = nil
	close(round.done)
	l.ensureMu.Unlock()
	return err
}

func (l *inProcessLease) dial(ctx context.Context) (io.ReadWriteCloser, error) {
	l.touch()
	id := l.leaseID()
	if id == "" {
		if err := l.ensureActive(ctx); err != nil {
			return nil, err
		}
		id = l.leaseID()
	}
	stream, err := l.client.Connect(ctx, id)
	if err == nil {
		l.touch()
		return stream, nil
	}
	if ctx.Err() != nil || !l.anonymous || !errors.Is(err, managementproxy.ErrLeaseLost) {
		return nil, err
	}
	// 原地恢复一次失效租约，避免服务端重建或租约过期导致首包 502。
	l.invalidate(id)
	if reacquireErr := l.ensureActive(ctx); reacquireErr != nil {
		return nil, reacquireErr
	}
	l.touch()
	return l.client.Connect(ctx, l.leaseID())
}

func parseLeaseCredentials(rawURL string) (proxyingress.Credentials, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed == nil || parsed.Scheme != "http" || parsed.User == nil {
		return proxyingress.Credentials{}, errors.New("代理 lease 未返回有效的认证入口")
	}
	username := parsed.User.Username()
	password, ok := parsed.User.Password()
	if username == "" || !ok || password == "" {
		return proxyingress.Credentials{}, errors.New("代理 lease 未返回有效的认证入口")
	}
	return proxyingress.Credentials{Username: username, Password: password}, nil
}

// startInProcess 在当前 aih-server 进程内用协程承载本机代理入口，免去额外
// fork 一个 aih-go 子进程，并在无连接空闲后自动释放 sing-box 租约。
func (manager *Manager) startInProcess(ctx context.Context, request Request, selector string) (View, error) {
	finished := false
	finishStart := func() {
		if finished {
			return
		}
		finished = true
		manager.mu.Lock()
		manager.starting = false
		manager.mu.Unlock()
	}
	defer finishStart()
	managementKey := ""
	if manager.managementKey != nil {
		managementKey = strings.TrimSpace(manager.managementKey())
	}
	directAPI := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			MaxIdleConns:    16,
			IdleConnTimeout: 60 * time.Second,
		},
	}
	client, err := managementproxy.New(managementproxy.Config{
		BaseURL:       manager.serverURL,
		ManagementKey: managementKey,
		HTTPClient:    directAPI,
	})
	if err != nil {
		finishStart()
		return View{}, fmt.Errorf("%w: %v", ErrStartFailed, err)
	}
	anonymous := request.Anonymous == nil || *request.Anonymous
	selector, err = managementproxy.StableSelector(ctx, selector, managementproxy.Config{BaseURL: manager.serverURL, ManagementKey: managementKey, HTTPClient: directAPI})
	if err != nil {
		return View{}, err
	}
	raw, err := client.LeaseWorking(ctx, selector, 8)
	if err != nil {
		finishStart()
		return View{}, fmt.Errorf("%w: %s", ErrStartFailed, sanitizeDiagnostic(err.Error(), managementKey))
	}
	creds, err := parseLeaseCredentials(raw.ProxyURL)
	if err != nil {
		client.Release(raw.ID)
		finishStart()
		return View{}, fmt.Errorf("%w: %v", ErrStartFailed, err)
	}

	lease := &inProcessLease{
		client:    client,
		selector:  selector,
		anonymous: anonymous,
		id:        raw.ID,
		name:      raw.Name,
	}
	lease.touch()
	lease.renewed.Store(time.Now().UnixMilli())

	runCtx, cancel := context.WithCancel(context.Background())
	httpPort := request.HTTPPort
	socksPort := request.SocksPort
	httpExplicit := httpPort > 0
	socksExplicit := socksPort > 0
	if request.ForceRandomPort {
		httpPort = 0
		socksPort = 0
		httpExplicit = false
		socksExplicit = false
	} else {
		if httpPort == 0 {
			httpPort = 6152
		}
		if socksPort == 0 && !request.NoSocks {
			socksPort = 6153
		}
	}
	listenAddr := func(port int) string {
		if port <= 0 {
			return ""
		}
		return fmt.Sprintf("127.0.0.1:%d", port)
	}
	startIngress := func(httpListen, socksListen string) (*proxyingress.Ingress, error) {
		return proxyingress.Start(runCtx, proxyingress.Config{
			Credentials:        creds,
			HTTP:               true,
			DialTimeout:        30 * time.Second,
			SOCKS5:             !request.NoSocks,
			AllowAnonymous:     anonymous,
			HTTPListenAddress:  httpListen,
			SOCKSListenAddress: socksListen,
			EnsureUpstream: func(reqCtx context.Context) error {
				if !anonymous {
					lease.touch()
					return nil
				}
				return lease.ensureActive(reqCtx)
			},
			Dial: lease.dial,
		})
	}
	ingress, ingressErr := startIngress(listenAddr(httpPort), listenAddr(socksPort))
	if ingressErr != nil && !httpExplicit && !socksExplicit {
		ingress, ingressErr = startIngress("", "")
	}
	if ingressErr != nil {
		cancel()
		client.Release(raw.ID)
		finishStart()
		return View{}, fmt.Errorf("%w: %v", ErrStartFailed, ingressErr)
	}
	lease.ingress = ingress

	var unpublish func()
	if manager.aiHomeDir != "" {
		if cleanup, pubErr := proxyendpoints.Publish(manager.aiHomeDir, ingress.HTTPURL(), raw.Name, selector); pubErr == nil {
			unpublish = cleanup
		}
	}

	view := View{
		Running:   true,
		PID:       os.Getpid(),
		Selector:  selector,
		Name:      raw.Name,
		HTTPURL:   ingress.HTTPURL(),
		SOCKS5URL: ingress.SOCKS5URL(),
		StartedAt: time.Now().UnixMilli(),
		Transport: "server",
	}
	var closeControl func()
	if manager.aiHomeDir != "" && !request.ForceRandomPort {
		// A resident CLI can already own control.json. Never replace it.
		var err error
		closeControl, err = lease.control(view).Start(manager.aiHomeDir)
		if err != nil {
			view.Error = "proxy_control_unavailable"
		}
	}
	current := &session{
		liveName: lease.leaseName,
		view:     view,
		exited:   make(chan struct{}),
		stopFn:   cancel,
	}

	manager.mu.Lock()
	manager.current = current
	manager.starting = false
	finished = true
	manager.mu.Unlock()

	go func() {
		defer close(current.exited)
		defer func() {
			if closeControl != nil {
				closeControl()
			}
			if unpublish != nil {
				unpublish()
			}
			_ = ingress.Close()
			lease.ensureMu.Lock()
			lease.closed = true
			pending := lease.activation
			lease.ensureMu.Unlock()
			if pending != nil {
				<-pending.done
			}
			if id := lease.leaseID(); id != "" {
				client.Release(id)
			}
			manager.mu.Lock()
			if manager.current == current {
				manager.current = nil
				current.view.Running = false
				current.view.HTTPURL = ""
				current.view.SOCKS5URL = ""
				manager.last = current.view
			}
			manager.mu.Unlock()
		}()

		renewTicker := time.NewTicker(time.Minute)
		defer renewTicker.Stop()

		idleTimeout := inProcessIdleTimeout()
		var idleTicker *time.Ticker
		var idleCh <-chan time.Time
		if anonymous && idleTimeout > 0 {
			step := idleTimeout / 2
			if step > 30*time.Second {
				step = 30 * time.Second
			}
			if step < time.Second {
				step = time.Second
			}
			idleTicker = time.NewTicker(step)
			idleCh = idleTicker.C
			defer idleTicker.Stop()
		}

		for {
			select {
			case <-runCtx.Done():
				return
			case <-renewTicker.C:
				renewCtx, renewCancel := context.WithTimeout(runCtx, 10*time.Second)
				err := lease.renew(renewCtx, false)
				renewCancel()
				if !anonymous && errors.Is(err, managementproxy.ErrLeaseLost) {
					return
				}
			case <-idleCh:
				if lease.leaseID() == "" || ingress.ActiveConnections() > 0 {
					continue
				}
				if time.Since(time.Unix(0, lease.lastActivityNano.Load())) < idleTimeout {
					continue
				}
				lease.ensureMu.Lock()
				if lease.activation != nil || ingress.ActiveConnections() > 0 ||
					time.Since(time.Unix(0, lease.lastActivityNano.Load())) < idleTimeout {
					lease.ensureMu.Unlock()
					continue
				}
				lease.mu.Lock()
				oldID := lease.id
				lease.id = ""
				lease.mu.Unlock()
				lease.ensureMu.Unlock()
				if oldID != "" {
					go client.Release(oldID)
				}
			}
		}
	}()

	return view, nil
}
