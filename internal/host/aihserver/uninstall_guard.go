package aihserver

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/admission"
	"github.com/madou1217/ai_home/application/gatewaytraffic"
	"github.com/madou1217/ai_home/internal/runtime/mailplugin"
	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
	"github.com/madou1217/ai_home/internal/runtime/scheduledtasks"
	"github.com/madou1217/ai_home/internal/runtime/serveridentity"
	"github.com/madou1217/ai_home/internal/runtime/sessionmodelalias"
	"github.com/madou1217/ai_home/internal/runtime/taskhub"
	"github.com/madou1217/ai_home/internal/transport/http/webuichatapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiwatchws"
)

// A preview is read-only. Only a local uninstall with a matching proof can
// reserve an idle host. It never shuts down the process or waits for a job.
type uninstallGuard struct {
	home         string
	authorizer   requestAuthorizer
	admission    *admission.Controller
	hub          *taskhub.Hub
	scheduled    *scheduledtasks.Service
	mail         *mailplugin.Service
	plugins      *pluginhost.Service
	chat         *webuichatapi.Handler
	requirements *requirementsRuntime
	mu           sync.Mutex
	active       int
	held         bool
}

func (g *uninstallGuard) attach(handler http.Handler, requirements *requirementsRuntime) {
	g.chat, _ = handler.(*webuichatapi.Handler)
	g.requirements = requirements
}

func uninstallWork(r *http.Request) bool {
	switch r.Method {
	case http.MethodHead, http.MethodOptions:
		return false
	case http.MethodGet:
		path := r.URL.Path
		if path == webuiwatchws.Path || path == webuiwatchws.PublicPath {
			return false
		}
		if r.Header.Get("Upgrade") != "" {
			return true
		}
		if _, stripped, ok := sessionmodelalias.SplitPath(path); ok {
			path = stripped
		}
		return gatewaytraffic.Endpoint(path) != ""
	default:
		return true
	}
}

func (g *uninstallGuard) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == serveridentity.UninstallPath {
			g.serve(w, r)
			return
		}
		if uninstallWork(r) {
			g.mu.Lock()
			if g.held {
				g.mu.Unlock()
				w.Header().Set("Retry-After", "1")
				http.Error(w, "uninstall_in_progress", http.StatusServiceUnavailable)
				return
			}
			g.active++
			g.mu.Unlock()
			defer func() { g.mu.Lock(); g.active--; g.mu.Unlock() }()
		}
		next.ServeHTTP(w, r)
	})
}

func (g *uninstallGuard) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() || r.Header.Get("Origin") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-For") != "" || !g.authorizer.Authorized(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	reserve := r.Method == http.MethodPost
	if !reserve && r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	name := r.Header.Get(serveridentity.UninstallHeader)
	var proof os.FileInfo
	if reserve {
		var ok bool
		if proof, ok = serveridentity.Reservation(g.home, name); !ok {
			http.Error(w, "local proof required", http.StatusForbidden)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 220*time.Millisecond)
	defer cancel()
	status := serveridentity.UninstallStatus{PID: os.Getpid()}
	release, busy, err := g.inspect(ctx, reserve)
	code := http.StatusOK
	switch {
	case err != nil:
		code = http.StatusServiceUnavailable
	case busy != "":
		code = http.StatusConflict
		status.Busy = busy
	case reserve:
		status.OK, status.Held = true, true
		go g.watch(name, proof, release)
	default:
		status.OK = true
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(status)
}

// Closing the response must not hold up http.Server.Shutdown. Watch the
// CLI-owned file instead; losing the CLI, a timeout or a failed stop unblocks
// the schedulers and admission without requiring a second management call.
func (g *uninstallGuard) watch(name string, proof os.FileInfo, release func()) {
	defer release()
	timer := time.NewTimer(serveridentity.ReservationTTL)
	defer timer.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-timer.C:
			return
		case <-tick.C:
			current, ok := serveridentity.Reservation(g.home, name)
			if !ok || !os.SameFile(current, proof) {
				return
			}
		}
	}
}

func (g *uninstallGuard) inspect(ctx context.Context, reserve bool) (release func(), busy string, err error) {
	g.mu.Lock()
	if g.active != 0 || g.held {
		g.mu.Unlock()
		return nil, "请求或连接", nil
	}
	g.held = reserve
	g.mu.Unlock()
	if reserve {
		var resumeTasks, resumeRequirements func()
		undo := func() {
			if resumeTasks != nil {
				resumeTasks()
			}
			if resumeRequirements != nil {
				resumeRequirements()
			}
			g.mu.Lock()
			g.held = false
			g.mu.Unlock()
		}
		defer func() {
			if release == nil {
				undo()
			}
		}()
		var ok bool
		if resumeRequirements, ok = g.requirements.scheduler.TryPause(); !ok {
			return nil, "需求调度", nil
		}
		if resumeTasks, ok = g.scheduled.TryPause(); !ok {
			return nil, "计划任务", nil
		}
		busy, err = g.work(ctx)
		if busy != "" || err != nil {
			return nil, busy, err
		}
		return undo, "", nil
	}
	if g.scheduled.Busy() {
		return nil, "计划任务", nil
	}
	busy, err = g.work(ctx)
	return nil, busy, err
}

func (g *uninstallGuard) work(ctx context.Context) (string, error) {
	if a := g.admission.Stats(); a.Running != 0 || a.Queued != 0 {
		return "推理或排队", nil
	}
	if len(g.hub.ListActive()) != 0 {
		return "后台任务", nil
	}
	if g.plugins != nil && g.plugins.Status(nil).ActiveLeases > 0 {
		return "插件租约", nil
	}
	snapshot, err := g.mail.Snapshot()
	if err != nil {
		return "", err
	}
	for _, r := range snapshot.Receipts {
		if r.Status == "queued" || r.Status == "sending" {
			return "邮件发送", nil
		}
	}
	if busy, err := g.chat.HasActiveWork(ctx); err != nil || busy {
		return "会话或待处理命令", err
	}
	if busy, err := g.requirements.store.HasActiveWork(ctx); err != nil || busy {
		return "需求执行或等待输入", err
	}
	return "", ctx.Err()
}
