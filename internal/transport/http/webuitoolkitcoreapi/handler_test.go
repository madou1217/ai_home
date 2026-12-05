package webuitoolkitcoreapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/toolkit/apps"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/environment"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/mirrors"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/network"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/tools"
	"github.com/madou1217/ai_home/internal/transport/http/webuiopenappapi"
)

type stubAuth bool

func (a stubAuth) Authorized(*http.Request) bool { return bool(a) }

type stubExec struct {
	mu      sync.Mutex
	calls   []string
	handler func(ctx context.Context, command string, args []string, opts environment.ExecOptions) environment.RunResult
}

func (s *stubExec) Run(ctx context.Context, command string, args []string, opts environment.ExecOptions) environment.RunResult {
	s.mu.Lock()
	s.calls = append(s.calls, command+" "+strings.Join(args, " "))
	s.mu.Unlock()
	if s.handler != nil {
		return s.handler(ctx, command, args, opts)
	}
	return environment.RunResult{OK: true}
}

type stubLauncher struct {
	lastReq webuiopenappapi.Request
	result  webuiopenappapi.Result
	err     error
}

func (s *stubLauncher) Launch(_ context.Context, req webuiopenappapi.Request) (webuiopenappapi.Result, error) {
	s.lastReq = req
	return s.result, s.err
}

func doHTTP(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != "" {
		reader = bytes.NewReader([]byte(body))
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode json (%s): %v", rec.Body.String(), err)
	}
	return m
}

func TestNewHandlerFailClosedAndAuth(t *testing.T) {
	if _, err := NewHandler(Dependencies{}); err == nil {
		t.Fatal("expected NewHandler to fail without Authorizer")
	}
	h, err := NewHandler(Dependencies{Authorizer: stubAuth(false)})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	rec := doHTTP(t, h, http.MethodGet, MirrorsPath, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestMirrorsProxyAndConnectivityRoutes(t *testing.T) {
	execStub := &stubExec{
		handler: func(_ context.Context, command string, args []string, _ environment.ExecOptions) environment.RunResult {
			line := command + " " + strings.Join(args, " ")
			switch {
			case strings.Contains(line, "npm config get registry"):
				return environment.RunResult{OK: true, Stdout: "https://registry.npmjs.org\n"}
			case strings.Contains(line, "npm config set registry"):
				return environment.RunResult{OK: true}
			case strings.Contains(line, "git config --global --get"):
				return environment.RunResult{OK: true, Stdout: "http://127.0.0.1:7890\n"}
			default:
				return environment.RunResult{OK: true}
			}
		},
	}

	mirrorsMgr := mirrors.NewManager(mirrors.Options{
		Platform: "linux",
		Exec:     execStub,
		ResolveHost: func(_ context.Context, _ string) ([]string, error) {
			return []string{"93.184.216.34"}, nil
		},
		RequestAdapter: func(_ context.Context, _ string, _ time.Duration) (int, error) {
			return 200, nil
		},
	})
	networkMgr := network.NewManager(network.Options{
		GOOS: "linux",
		Exec: execStub,
		ConnectivityAdapter: func(_ context.Context, _ string, _ string, _ string, _ time.Duration) (int, error) {
			return 200, nil
		},
	})

	h, err := NewHandler(Dependencies{
		Authorizer:     stubAuth(true),
		Platform:       "linux",
		Executor:       execStub,
		MirrorsManager: mirrorsMgr,
		NetworkManager: networkMgr,
	})
	if err != nil {
		t.Fatal(err)
	}

	if rec := doHTTP(t, h, http.MethodGet, MirrorsPath, ""); rec.Code != 200 {
		t.Fatalf("GET mirrors: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, MirrorsSetPath, `{"type":"bad","url":"https://registry.npmjs.org"}`); rec.Code != 400 || decodeMap(t, rec)["error"] != "invalid_mirror_type" {
		t.Fatalf("POST mirrors/set invalid type: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, MirrorsSetPath, `{"type":"npm","url":"https://registry.npmmirror.com"}`); rec.Code != 200 {
		t.Fatalf("POST mirrors/set npm: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, MirrorsPingPath, `{}`); rec.Code != 400 || decodeMap(t, rec)["error"] != "url_required" {
		t.Fatalf("POST mirrors/ping empty: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, MirrorsPingPath, `{"url":"https://registry.npmjs.org"}`); rec.Code != 200 {
		t.Fatalf("POST mirrors/ping ok: %d %s", rec.Code, rec.Body.String())
	}

	if rec := doHTTP(t, h, http.MethodGet, ProxyPath, ""); rec.Code != 200 {
		t.Fatalf("GET proxy: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, ProxySetPath, `{"target":"unknown","proxyUrl":""}`); rec.Code != 400 || decodeMap(t, rec)["error"] != "invalid_proxy_target" {
		t.Fatalf("POST proxy/set invalid: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, ProxySetPath, `{"target":"git","proxyUrl":"http://127.0.0.1:7890"}`); rec.Code != 200 {
		t.Fatalf("POST proxy/set ok: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodGet, ConnectivityPath+"?route=direct&refresh=1", ""); rec.Code != 200 {
		t.Fatalf("GET connectivity: %d %s", rec.Code, rec.Body.String())
	}
}

func TestManagedToolsServiceAndTerminalsRoutes(t *testing.T) {
	tmp := t.TempDir()
	hostHome := filepath.Join(tmp, "home")
	aiHome := filepath.Join(tmp, "aihome")
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	frpcBin := filepath.Join(binDir, "frpc")
	if err := os.WriteFile(frpcBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	execStub := &stubExec{
		handler: func(_ context.Context, command string, _ []string, _ environment.ExecOptions) environment.RunResult {
			if command == frpcBin {
				return environment.RunResult{OK: true, Stdout: "0.61.0\n"}
			}
			return environment.RunResult{OK: true}
		},
	}

	h, err := NewHandler(Dependencies{
		Authorizer:  stubAuth(true),
		Platform:    "linux",
		Arch:        "amd64",
		HostHomeDir: hostHome,
		AIHomeDir:   aiHome,
		Env:         map[string]string{"HOME": hostHome, "PATH": binDir},
		Executor:    execStub,
		LookPath: func(name string) (string, error) {
			if name == "frpc" {
				return frpcBin, nil
			}
			return "", os.ErrNotExist
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Tools list + config CRUD + service confirmation gate + create config + logs.
	if rec := doHTTP(t, h, http.MethodGet, ToolsPath, ""); rec.Code != 200 || decodeMap(t, rec)["ok"] != true {
		t.Fatalf("GET tools: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, ToolsExecutePath, `{"toolId":"frpc","action":"install"}`); rec.Code != 428 || decodeMap(t, rec)["error"] != "confirmation_required" {
		t.Fatalf("expected 428 on unconfirmed tools/execute: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodGet, "/v1/management/webui/toolkit/tools/frpc/service", ""); rec.Code != 200 {
		t.Fatalf("GET frpc service: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, "/v1/management/webui/toolkit/tools/frpc/service", `{"action":"start"}`); rec.Code != 428 {
		t.Fatalf("expected 428 unconfirmed service control: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, "/v1/management/webui/toolkit/tools/frpc/service/config", `{}`); rec.Code != 200 {
		t.Fatalf("POST frpc service/config: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPut, "/v1/management/webui/toolkit/tools/frpc/service/settings", `{"autoStart":false,"autoRestart":false}`); rec.Code != 200 {
		t.Fatalf("PUT frpc service/settings: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodGet, "/v1/management/webui/toolkit/tools/frpc/service/logs?lines=10", ""); rec.Code != 200 {
		t.Fatalf("GET frpc service/logs: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPut, "/v1/management/webui/toolkit/tools/frpc/config", `{}`); rec.Code != 400 || decodeMap(t, rec)["error"] != "content_required" {
		t.Fatalf("expected 400 content_required: %d %s", rec.Code, rec.Body.String())
	}

	// Terminals list + plan + remote web_terminal_required + execute + SSE watch.
	if rec := doHTTP(t, h, http.MethodGet, TerminalsRootPath, ""); rec.Code != 200 || decodeMap(t, rec)["ok"] != true {
		t.Fatalf("GET /terminals: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodGet, ToolkitTerminalsPath, ""); rec.Code != 200 || decodeMap(t, rec)["ok"] != true {
		t.Fatalf("GET /toolkit/terminals: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, TerminalsOpenPath, `{"terminalId":"system-default","transport":"webui"}`); rec.Code != 409 || decodeMap(t, rec)["error"] != "web_terminal_required" {
		t.Fatalf("expected 409 web_terminal_required: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, TerminalsExecutePath, `{"terminalId":"wezterm","action":"install"}`); rec.Code != 428 {
		t.Fatalf("expected 428 unconfirmed terminals/execute: %d %s", rec.Code, rec.Body.String())
	}

	// Validate real HTTP SSE streaming on terminals job watch via httptest.Server.
	srv := httptest.NewServer(h)
	defer srv.Close()
	execRes := doHTTP(t, h, http.MethodPost, TerminalsExecutePath, `{"terminalId":"wezterm","action":"install","confirmed":true}`)
	if execRes.Code != 202 {
		t.Fatalf("expected 202 terminals/execute, got %d %s", execRes.Code, execRes.Body.String())
	}
	jobID, _ := decodeMap(t, execRes)["job"].(map[string]any)["id"].(string)
	if jobID == "" {
		t.Fatalf("missing job id in %s", execRes.Body.String())
	}
	watchResp, err := http.Get(srv.URL + "/v1/management/webui/toolkit/terminals/jobs/" + jobID + "/watch")
	if err != nil {
		t.Fatal(err)
	}
	defer watchResp.Body.Close()
	if !strings.HasPrefix(watchResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected SSE content-type, got %q", watchResp.Header.Get("Content-Type"))
	}
	scanner := bufio.NewScanner(watchResp.Body)
	var firstLines []string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			firstLines = append(firstLines, line)
			if len(firstLines) >= 2 {
				break
			}
		}
	}
	if len(firstLines) < 2 || !strings.Contains(firstLines[0], `"type":"connected"`) || !strings.Contains(firstLines[1], `"type":"terminal-job"`) {
		t.Fatalf("unexpected SSE frames: %v", firstLines)
	}
}

func TestAppsOpenPlanInstallAndSseWatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("受管 Codex 运行时夹具在 Windows 上未覆盖")
	}
	tmp := t.TempDir()
	// Codex 运行时把路径 canonicalize 到 /private/var，宿主目录也必须用同一形态，
	// 否则受管事务前缀与 EvalSymlinks 结果不一致，Activate 会判定越界。
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = resolved
	}
	hostHome := filepath.Join(tmp, "home")
	aiHome := filepath.Join(tmp, "aihome")
	binDir := filepath.Join(tmp, "bin")
	fixturePrefix := filepath.Join(hostHome, ".npm-global")
	triple, ok := fakeCodexTriple()
	if !ok {
		t.Skip("no fixture for this architecture")
	}
	if err := installFakeCodexRuntime(fixturePrefix); err != nil {
		t.Fatal(err)
	}
	fixturePath := filepath.Join(fixturePrefix, "lib", "node_modules", "@openai", "codex", "vendor", triple, "bin", "codex")
	// Source discovery also sees system installations. Pin the fixture to its
	// own package and refuse all writes outside its temporary prefix.
	fixtureEnv := map[string]string{"HOME": hostHome, "PATH": binDir, "NPM_CONFIG_PREFIX": fixturePrefix}

	var installedCli string
	execStub := &stubExec{
		handler: func(_ context.Context, command string, args []string, _ environment.ExecOptions) environment.RunResult {
			if strings.Contains(command, "npm") && len(args) > 0 && args[0] == "prefix" {
				return environment.RunResult{OK: true, Stdout: fixturePrefix}
			}
			if strings.Contains(command, "npm") && len(args) > 0 && args[0] == "install" {
				_ = os.MkdirAll(binDir, 0o755)
				installedCli = filepath.Join(binDir, "codex")
				_ = os.WriteFile(installedCli, []byte("#!/bin/sh\n"), 0o755)
				// 受管安装会校验 --prefix 下的官方 npm 布局与原生二进制，
				// 并用隔离沙箱拉起 `codex app-server` 等待 listening 签名。
				if codexPrefixArg(args) != fixturePrefix {
					return environment.RunResult{OK: false, Message: "fixture refused a non-test npm prefix"}
				}
				if err := installFakeCodexRuntime(fixturePrefix); err != nil {
					return environment.RunResult{OK: false, Message: "fixture: " + err.Error()}
				}
				return environment.RunResult{OK: true}
			}
			if command == installedCli {
				return environment.RunResult{OK: true, Stdout: "codex-cli 1.0.0\n"}
			}
			if strings.Contains(command, string(filepath.Separator)+"node_modules"+string(filepath.Separator)) {
				// 受管运行时的版本探测：保留低于 npm 最新版的版本以验证 check-update。
				return environment.RunResult{OK: true, Stdout: "codex-cli 1.0.0\n"}
			}
			if strings.Contains(command, "npm") && len(args) > 0 && args[0] == "view" {
				return environment.RunResult{OK: true, Stdout: "2.0.0\n"}
			}
			return environment.RunResult{OK: true}
		},
	}

	// 创建临时 codex 配置文件，测试 GET/PUT /toolkit/apps/{appId}/config。
	codexCfg := filepath.Join(hostHome, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(codexCfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexCfg, []byte("model = \"gpt-5\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	launcher := &stubLauncher{
		result: webuiopenappapi.Result{OK: false, Error: "cli_not_installed"},
	}
	lookPathFn := func(name string) (string, error) {
		if name == "npm" {
			return filepath.Join(binDir, name), nil
		}
		if name == "codex" && installedCli != "" {
			return installedCli, nil
		}
		return "", os.ErrNotExist
	}

	h, err := NewHandler(Dependencies{
		Authorizer:  stubAuth(true),
		Platform:    "linux",
		Arch:        "amd64",
		NodeVersion: "v22.21.0",
		HostHomeDir: hostHome,
		AIHomeDir:   aiHome,
		Env:         fixtureEnv,
		Executor:    execStub,
		LookPath:    lookPathFn,
		AppLauncher: launcher,
		DefaultAccountResolver: func(_ context.Context, provider string) string {
			if provider == "codex" {
				return "acct_default"
			}
			return ""
		},
		AppsBaseOpts: &apps.Options{
			HostHomeDir:      hostHome,
			AIHomeDir:        aiHome,
			Platform:         "linux",
			Arch:             "amd64",
			NodeVersion:      "v22.21.0",
			Env:              fixtureEnv,
			Executor:         execStub,
			LookPath:         lookPathFn,
			ProbeVersions:    "sync",
			VerifyRetries:    1,
			VerifyRetryDelay: 0,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	selectBody, err := json.Marshal(map[string]string{"method": "npm", "path": fixturePath})
	if err != nil {
		t.Fatal(err)
	}
	selected := doHTTP(t, h, http.MethodPut, AppsPath+"/codex/install-source", string(selectBody))
	if selected.Code != http.StatusOK {
		t.Fatalf("select fixture: %d %s", selected.Code, selected.Body.String())
	}

	// 1. GET /toolkit/apps + GET/PUT config + check-update 404 for unknown.
	if rec := doHTTP(t, h, http.MethodGet, AppsPath, ""); rec.Code != 200 || decodeMap(t, rec)["ok"] != true {
		t.Fatalf("GET /apps: %d %s", rec.Code, rec.Body.String())
	}
	cfgGet := doHTTP(t, h, http.MethodGet, "/v1/management/webui/toolkit/apps/codex/config", "")
	if cfgGet.Code != 200 {
		t.Fatalf("GET app config: %d %s", cfgGet.Code, cfgGet.Body.String())
	}
	rev, _ := decodeMap(t, cfgGet)["revision"].(string)
	if cfgPut := doHTTP(t, h, http.MethodPut, "/v1/management/webui/toolkit/apps/codex/config", `{"content":"model = \"gpt-5-codex\"\n","revision":"`+rev+`"}`); cfgPut.Code != 200 {
		t.Fatalf("PUT app config: %d %s", cfgPut.Code, cfgPut.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, "/v1/management/webui/toolkit/apps/nonexistent/check-update", `{}`); rec.Code != 404 {
		t.Fatalf("expected 404 check-update unknown: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Open CLI -> HostLauncher 报错 cli_not_installed 时应返回 428 installRequired + installAvailable=true。
	openMissing := doHTTP(t, h, http.MethodPost, "/v1/management/webui/toolkit/apps/codex/open", `{}`)
	if openMissing.Code != 428 {
		t.Fatalf("expected 428 on cli_not_installed, got %d %s", openMissing.Code, openMissing.Body.String())
	}
	missingBody := decodeMap(t, openMissing)
	if missingBody["installRequired"] != true || missingBody["installAvailable"] != true {
		t.Fatalf("expected installRequired/installAvailable in 428: %+v", missingBody)
	}
	if launcher.lastReq.AccountRef != "acct_default" {
		t.Fatalf("expected default account acct_default resolved, got %q", launcher.lastReq.AccountRef)
	}

	// 3. Plan + invalid empty action + AppInstall start + SSE watch.
	if rec := doHTTP(t, h, http.MethodPost, AppsPlanPath, `{"appId":"codex","action":""}`); rec.Code != 400 || decodeMap(t, rec)["error"] != "invalid_lifecycle_action" {
		t.Fatalf("expected 400 invalid_lifecycle_action on empty action: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doHTTP(t, h, http.MethodPost, AppsPlanPath, `{"appId":"codex"}`); rec.Code != 200 || decodeMap(t, rec)["ok"] != true {
		t.Fatalf("POST /apps/plan: %d %s", rec.Code, rec.Body.String())
	}

	srv := httptest.NewServer(h)
	defer srv.Close()

	startRec := doHTTP(t, h, http.MethodPost, AppInstallPath, `{"appId":"codex","kind":"cli","action":"install"}`)
	if startRec.Code != 202 {
		t.Fatalf("POST /app-install: %d %s", startRec.Code, startRec.Body.String())
	}
	jobID, _ := decodeMap(t, startRec)["job"].(map[string]any)["id"].(string)
	if jobID == "" {
		t.Fatal("expected non-empty app-install job id")
	}
	watchResp, err := http.Get(srv.URL + "/v1/management/webui/app-install/jobs/" + jobID + "/watch")
	if err != nil {
		t.Fatal(err)
	}
	defer watchResp.Body.Close()
	scanner := bufio.NewScanner(watchResp.Body)
	var succeeded bool
	var sawConnected, sawInstallJob bool
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		if strings.Contains(line, `"type":"connected"`) {
			sawConnected = true
			// connected 会带首帧快照；安装足够快时这里已经是 succeeded。
			// 终止判定只能看 install-job 事件，否则会在首帧提前 break，
			// 把紧随其后的 install-job 帧漏掉。
			continue
		}
		if strings.Contains(line, `"type":"install-job"`) {
			sawInstallJob = true
			if strings.Contains(line, `"status":"succeeded"`) {
				succeeded = true
				break
			}
		}
	}
	if !sawConnected || !sawInstallJob || !succeeded {
		t.Fatalf("unexpected app-install SSE stream: connected=%v installJob=%v succeeded=%v", sawConnected, sawInstallJob, succeeded)
	}

	// 安装完成后的 check-update 应返回 available 2.0.0。
	checkUpd := doHTTP(t, h, http.MethodPost, "/v1/management/webui/toolkit/apps/codex/check-update", `{}`)
	if checkUpd.Code != 200 || decodeMap(t, checkUpd)["status"] != "available" {
		t.Fatalf("unexpected check-update after install: %d %s", checkUpd.Code, checkUpd.Body.String())
	}

	// Hooks 验证。
	if rec := doHTTP(t, h, http.MethodPost, AppsHooksPath, `{"providers":["codex"],"action":"bad"}`); rec.Code != 400 || decodeMap(t, rec)["error"] != "invalid_hook_action" {
		t.Fatalf("expected 400 invalid_hook_action: %d %s", rec.Code, rec.Body.String())
	}
}

// codexPrefixArg 从 npm 安装参数里取出受管 --prefix。
func codexPrefixArg(args []string) string {
	for index, arg := range args {
		if arg == "--prefix" && index+1 < len(args) {
			return args[index+1]
		}
		if value, ok := strings.CutPrefix(arg, "--prefix="); ok {
			return value
		}
	}
	return ""
}

// fakeCodexTriple 返回 codexruntime.NativeFromPrefix 期望的平台三元组。
func fakeCodexTriple() (string, bool) {
	triple := "x86_64"
	if runtime.GOARCH == "arm64" {
		triple = "aarch64"
	}
	switch runtime.GOOS {
	case "darwin":
		return triple + "-apple-darwin", true
	case "linux":
		return triple + "-unknown-linux-musl", true
	case "windows":
		return triple + "-pc-windows-msvc", true
	default:
		return "", false
	}
}

// installFakeCodexRuntime 模拟 npm 在 --prefix 下落地官方包布局，并编译一份
// 真实原生可执行文件作为 codex：`app-server` 模式输出 listening 签名，其余输出
// 低于 npm 最新版的版本号。
func installFakeCodexRuntime(prefix string) error {
	modulesDir := filepath.Join(prefix, "lib", "node_modules")
	executable := "codex"
	if runtime.GOOS == "windows" {
		modulesDir = filepath.Join(prefix, "node_modules")
		executable = "codex.exe"
	}
	packageDir := filepath.Join(modulesDir, "@openai", "codex")
	if err := os.MkdirAll(packageDir, 0o755); err != nil {
		return err
	}
	triple, ok := fakeCodexTriple()
	if !ok {
		return errors.New("unsupported platform for fake Codex runtime")
	}
	entry := filepath.Join("vendor", triple, "bin", executable)
	metadata, err := json.Marshal(map[string]any{"name": "@openai/codex", "version": "1.0.0", "bin": map[string]string{"codex": filepath.ToSlash(entry)}})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(packageDir, "package.json"), metadata, 0o644); err != nil {
		return err
	}
	binaryDir := filepath.Join(packageDir, "vendor", triple, "bin")
	if err := os.MkdirAll(binaryDir, 0o755); err != nil {
		return err
	}
	sourceDir := filepath.Join(prefix, "fake-codex-src")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		return err
	}
	source := `package main

import (
	"fmt"
	"os"
	"time"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "app-server" {
		fmt.Println("listening on: ws://127.0.0.1:0")
		time.Sleep(5 * time.Second)
		return
	}
	fmt.Println("codex-cli 1.0.0")
}
`
	sourcePath := filepath.Join(sourceDir, "main.go")
	if err := os.WriteFile(sourcePath, []byte(source), 0o644); err != nil {
		return err
	}
	binaryPath := filepath.Join(binaryDir, executable)
	build := exec.Command("go", "build", "-o", binaryPath, sourcePath)
	if output, err := build.CombinedOutput(); err != nil {
		return errors.New("build fake codex: " + err.Error() + ": " + string(output))
	}
	return nil
}

// 确认 tools 包接口引用在编译期被覆蓋验证。
var _ = tools.ToolView{}
