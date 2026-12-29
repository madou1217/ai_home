package proxyserve

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/autostart"
)

var (
	ErrInvalidServiceAction = autostart.ErrInvalidServiceAction
	ErrInvalidUnitContent   = autostart.ErrUnitContentInvalid
	ErrServiceUnitMissing   = autostart.ErrServiceUnitMissing
)

// UnitView 是服务单元文件视图（与 autostart.UnitFileView 合同一致）。
type UnitView = autostart.UnitFileView

// ServiceRequest 是常驻代理服务的安装参数。
type ServiceRequest struct {
	Selector  string `json:"selector"`
	NoSocks   bool   `json:"noSocks,omitempty"`
	HTTPPort  int    `json:"httpPort,omitempty"`
	SocksPort int    `json:"socksPort,omitempty"`
}

// ServiceView 是常驻服务的脱敏管理视图。
type ServiceView struct {
	Installed        bool   `json:"installed"`
	Loaded           bool   `json:"loaded"`
	Running          bool   `json:"running"`
	AutoStartEnabled bool   `json:"autoStartEnabled"`
	PID              int    `json:"pid,omitempty"`
	Label            string `json:"label,omitempty"`
	Platform         string `json:"platform,omitempty"`
	Backend          string `json:"backend,omitempty"`
	UnitKind         string `json:"unitKind,omitempty"`
	File             string `json:"file,omitempty"`
	Log              string `json:"log,omitempty"`
	Selector         string `json:"selector,omitempty"`
	NoSocks          bool   `json:"noSocks,omitempty"`
	HTTPPort         int    `json:"httpPort,omitempty"`
	SocksPort        int    `json:"socksPort,omitempty"`
	Error            string `json:"error,omitempty"`
}

type serviceConfig struct {
	Selector  string `json:"selector"`
	NoSocks   bool   `json:"noSocks"`
	HTTPPort  int    `json:"httpPort,omitempty"`
	SocksPort int    `json:"socksPort,omitempty"`
}

func (manager *Manager) serviceConfigPath() string {
	if manager == nil || strings.TrimSpace(manager.aiHomeDir) == "" {
		return ""
	}
	return filepath.Join(manager.aiHomeDir, "run", "proxy", "service-config.json")
}

func (manager *Manager) readServiceConfig() serviceConfig {
	path := manager.serviceConfigPath()
	if path == "" {
		return serviceConfig{}
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		return serviceConfig{}
	}
	var config serviceConfig
	if json.Unmarshal(payload, &config) != nil {
		return serviceConfig{}
	}
	return config
}

func (manager *Manager) writeServiceConfig(config serviceConfig) error {
	path := manager.serviceConfigPath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	payload, err := json.Marshal(config)
	if err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, payload, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func (manager *Manager) serviceCLI() (string, error) {
	if manager != nil && strings.TrimSpace(manager.cliPath) != "" {
		return manager.cliPath, nil
	}
	return LocateCLI()
}

func (manager *Manager) proxyServiceLogPath() string {
	return filepath.Join(manager.aiHomeDir, "logs", "services", "proxy-serve.log")
}

// autostartOptions 组装与 aih proxy service install 一致的服务注册参数，进程内直调 autostart。
func (manager *Manager) autostartOptions(cfg serviceConfig) autostart.Options {
	home := manager.aiHomeDir
	hostHome, _ := os.UserHomeDir()
	if strings.TrimSpace(hostHome) == "" {
		hostHome = filepath.Dir(home)
	}
	bin, err := manager.serviceCLI()
	if err != nil || strings.TrimSpace(bin) == "" {
		if exe, exeErr := os.Executable(); exeErr == nil {
			bin = filepath.Join(filepath.Dir(exe), "aih-go")
		}
	}
	selector := strings.TrimSpace(cfg.Selector)
	if selector == "" {
		selector = "auto"
	}
	httpPort := cfg.HTTPPort
	if httpPort <= 0 {
		httpPort = 6152
	}
	socksPort := cfg.SocksPort
	if socksPort <= 0 {
		socksPort = 6153
	}
	keyFile := filepath.Join(home, "run", "proxy", "management.key")
	args := []string{"proxy", "serve", "--selector", selector, "--management-key-file", keyFile, "--exit-with-parent"}
	args = append(args, "--http-port", fmt.Sprint(httpPort))
	if !cfg.NoSocks {
		args = append(args, "--socks-port", fmt.Sprint(socksPort))
	}
	if strings.TrimSpace(manager.serverURL) != "" {
		args = append(args, "--server", manager.serverURL)
	}
	if cfg.NoSocks {
		args = append(args, "--no-socks")
	}
	return autostart.Options{
		Label:               autostart.ProxyServiceLabel,
		Home:                home,
		HostHome:            hostHome,
		ServerBinary:        bin,
		Args:                args,
		Description:         "AI Home proxy service",
		LogFile:             manager.proxyServiceLogPath(),
		PreferTaskScheduler: true,
		WorkingDir: func() string {
			if bin != "" {
				return filepath.Dir(bin)
			}
			return ""
		}(),
	}
}

func (manager *Manager) serviceViewFromControl(info autostart.ServiceControlInfo) ServiceView {
	cfg := manager.readServiceConfig()
	selector := cfg.Selector
	noSocks := cfg.NoSocks
	httpPort := cfg.HTTPPort
	if httpPort <= 0 {
		httpPort = 6152
	}
	socksPort := cfg.SocksPort
	if socksPort <= 0 {
		socksPort = 6153
	}
	// 优先以磁盘上真实单元文件里的参数为准（手工编辑 plist/unit 或外部 CLI 安装后，摘要行不会显示旧缓存参数）。
	if unitSel, unitHTTP, unitSocks, unitNoSocks, found := proxyFlagsFromUnitFile(info.File); found {
		if unitSel != "" {
			selector = unitSel
		}
		if unitHTTP > 0 {
			httpPort = unitHTTP
		}
		if unitSocks > 0 {
			socksPort = unitSocks
		}
		noSocks = unitNoSocks
	}
	label := info.Label
	if label == "" {
		label = autostart.ProxyServiceLabel
	}
	return ServiceView{
		Installed:        info.Installed,
		Loaded:           info.Loaded,
		Running:          info.Running,
		AutoStartEnabled: info.AutoStartEnabled,
		PID:              info.PID,
		Label:            label,
		Platform:         info.Platform,
		Backend:          info.Backend,
		UnitKind:         info.UnitKind,
		File:             info.File,
		Log:              manager.proxyServiceLogPath(),
		Selector:         selector,
		NoSocks:          noSocks,
		HTTPPort:         httpPort,
		SocksPort:        socksPort,
	}
}

// proxyFlagsFromUnitFile 从 plist XML、systemd ExecStart 或 Windows .cmd 脚本中提取 proxy serve 的端口/选择器参数。
func proxyFlagsFromUnitFile(file string) (selector string, httpPort, socksPort int, noSocks bool, found bool) {
	if strings.TrimSpace(file) == "" {
		return "", 0, 0, false, false
	}
	info, err := os.Stat(file)
	if err != nil || info.IsDir() || info.Size() > 512*1024 {
		return "", 0, 0, false, false
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", 0, 0, false, false
	}
	text := string(raw)
	var tokens []string
	switch {
	case strings.HasSuffix(strings.ToLower(file), ".plist") || strings.Contains(text, "<plist"):
		tokens = plistStringTokens(text)
	default:
		for _, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(strings.ToLower(trimmed), "execstart=") {
				tokens = append(tokens, splitQuotedFields(trimmed[len("execstart="):])...)
				continue
			}
			tokens = append(tokens, splitQuotedFields(trimmed)...)
		}
	}
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		nextVal := func() string {
			if i+1 < len(tokens) {
				return tokens[i+1]
			}
			return ""
		}
		switch {
		case tok == "--selector" && nextVal() != "":
			selector = nextVal()
			found = true
		case strings.HasPrefix(tok, "--selector=") && strings.TrimPrefix(tok, "--selector=") != "":
			selector = strings.TrimPrefix(tok, "--selector=")
			found = true
		case tok == "--http-port":
			if n, convErr := strconv.Atoi(nextVal()); convErr == nil && n > 0 {
				httpPort = n
				found = true
			}
		case strings.HasPrefix(tok, "--http-port="):
			if n, convErr := strconv.Atoi(strings.TrimPrefix(tok, "--http-port=")); convErr == nil && n > 0 {
				httpPort = n
				found = true
			}
		case tok == "--socks-port":
			if n, convErr := strconv.Atoi(nextVal()); convErr == nil && n > 0 {
				socksPort = n
				found = true
			}
		case strings.HasPrefix(tok, "--socks-port="):
			if n, convErr := strconv.Atoi(strings.TrimPrefix(tok, "--socks-port=")); convErr == nil && n > 0 {
				socksPort = n
				found = true
			}
		case tok == "--no-socks":
			noSocks = true
			found = true
		}
	}
	return selector, httpPort, socksPort, noSocks, found
}

func plistStringTokens(content string) []string {
	decoder := xml.NewDecoder(strings.NewReader(content))
	var out []string
	for {
		tok, err := decoder.Token()
		if err != nil {
			return out
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "string" {
			var s string
			if err := decoder.DecodeElement(&s, &se); err == nil {
				out = append(out, s)
			}
		}
	}
}

// splitQuotedFields 按 shell 风格切分参数：仅当 \ 后紧跟引号/反斜杠时视作转义（保留 Windows 路径中的 \），空白包含 \r\n。
func splitQuotedFields(line string) []string {
	var fields []string
	var cur strings.Builder
	inQuote := false
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '\\' && i+1 < len(runes) && (runes[i+1] == '"' || runes[i+1] == '\\') {
			cur.WriteRune(runes[i+1])
			i++
			continue
		}
		if r == '"' {
			inQuote = !inQuote
			continue
		}
		if (r == ' ' || r == '\t' || r == '\r' || r == '\n') && !inQuote {
			if cur.Len() > 0 {
				fields = append(fields, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		fields = append(fields, cur.String())
	}
	return fields
}

// ServiceStatus 进程内读取 OS 服务管理器状态（避免每次状态查询都 spawn 子进程，满足 100ms 预算）。
func (manager *Manager) ServiceStatus(ctx context.Context) (ServiceView, error) {
	info, err := autostart.InspectService(ctx, manager.autostartOptions(manager.readServiceConfig()))
	if err != nil {
		return ServiceView{}, err
	}
	return manager.serviceViewFromControl(info), nil
}

// ControlService 非破坏性地启停/重启或开关登录自启（保留服务单元与配置，不删除）。
func (manager *Manager) ControlService(ctx context.Context, action string) (ServiceView, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	info, err := autostart.ControlService(ctx, manager.autostartOptions(manager.readServiceConfig()), action)
	if err != nil {
		return ServiceView{}, err
	}
	return manager.serviceViewFromControl(info), nil
}

// InstallService 安装或更新 launchd plist / systemd user unit / Windows 登录任务。
func (manager *Manager) InstallService(ctx context.Context, request ServiceRequest) (ServiceView, error) {
	selector := strings.TrimSpace(request.Selector)
	if selector == "" || strings.ContainsAny(selector, "\r\n\x00") {
		return ServiceView{}, ErrSelectorInvalid
	}
	if strings.TrimSpace(manager.serverURL) == "" {
		return ServiceView{}, ErrServerURL
	}
	if request.HTTPPort < 0 || request.HTTPPort > 65535 || request.SocksPort < 0 || request.SocksPort > 65535 {
		return ServiceView{}, fmt.Errorf("端口超出有效范围（1–65535）")
	}
	selector, err := (Options{ServerURL: manager.serverURL, ManagementKey: manager.managementKey}).StableSelector(ctx, selector)
	if err != nil {
		return ServiceView{}, err
	}
	cfg := serviceConfig{Selector: selector, NoSocks: request.NoSocks, HTTPPort: request.HTTPPort, SocksPort: request.SocksPort}
	if err := manager.writeServiceConfig(cfg); err != nil {
		return ServiceView{}, err
	}
	opts := manager.autostartOptions(cfg)
	if _, err := autostart.Install(ctx, opts); err != nil {
		return ServiceView{}, fmt.Errorf("%w: %v", ErrStartFailed, err)
	}
	return manager.ServiceStatus(ctx)
}

// UninstallService 停止并删除常驻服务单元文件（显式卸载路径；日常停用请用 ControlService stop/disable）。
func (manager *Manager) UninstallService(ctx context.Context) (ServiceView, error) {
	opts := manager.autostartOptions(manager.readServiceConfig())
	if err := autostart.Uninstall(ctx, opts); err != nil {
		return ServiceView{}, err
	}
	if path := manager.serviceConfigPath(); path != "" {
		_ = os.Remove(path)
	}
	return manager.ServiceStatus(ctx)
}

func (manager *Manager) ServiceUnit(ctx context.Context) (UnitView, error) {
	return autostart.ReadUnitFile(ctx, manager.autostartOptions(manager.readServiceConfig()))
}

func (manager *Manager) ServiceUnitDefault(ctx context.Context) (UnitView, error) {
	return autostart.BuildDefaultUnitFile(ctx, manager.autostartOptions(manager.readServiceConfig()))
}

func (manager *Manager) SaveServiceUnit(ctx context.Context, content string, apply bool) (ServiceView, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	if _, err := autostart.WriteUnitFile(ctx, manager.autostartOptions(manager.readServiceConfig()), content, apply); err != nil {
		if errors.Is(err, autostart.ErrUnitContentInvalid) {
			return ServiceView{}, err
		}
		return ServiceView{}, err
	}
	return manager.ServiceStatus(ctx)
}
