// Package mackeychain 管理 macOS 隔离账号投影的 Keychain 策略。
//
// 当桌面客户端或官方 CLI 在隔离 HOME（profileDir）下运行时，macOS Security.framework
// 会从 $HOME/Library/Preferences/com.apple.security.plist 查找默认钥匙串。若该文件
// 缺失，系统会反复弹出 "A keychain cannot be found / 找不到钥匙串" 告警或返回
// errSecNoDefaultKeychain / errSecItemNotFound (-25300)。
//
// 本包用策略枚举把两类合法需求分开：
//   - ModeHostReference：绑定宿主登录钥匙串（适用于仅存放共享对称密钥、账号数据在
//     各自 user-data-dir 隔离的客户端，如 CodeBuddy / WorkBuddy）。
//   - ModeIsolated：为每个账号在 <profileDir>/Library/Keychains/aih-account.keychain-db
//     创建并解锁独立钥匙串（适用于直接按固定 service/account 写入会话或设备身份的
//     客户端，如 Doubao Desktop 与 doubao-cli，彻底杜绝多账号互相覆盖与宿主污染）。
package mackeychain

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Mode 声明隔离 HOME 在 macOS 上采用的钥匙串策略。
type Mode uint8

const (
	// ModeNone 表示不配置钥匙串（例如共享宿主 HOME 或显式规避钥匙串的客户端）。
	ModeNone Mode = iota
	// ModeHostReference 把隔离 HOME 的默认钥匙串指向宿主登录钥匙串。
	ModeHostReference
	// ModeIsolated 为该账号创建并解锁专属的隔离钥匙串，实现真正的多账号隔离。
	ModeIsolated
)

const (
	securityBinaryPath = "/usr/bin/security"
	// IsolatedKeychainFilename 刻意不用 login.keychain-db，避免与 macOS 对 login
	// 钥匙串名的特殊解析及符号链接路径产生冲突。
	IsolatedKeychainFilename = "aih-account.keychain-db"
	passphraseFilename       = ".aih-keychain-pass"
	defaultCommandTimeout    = 8 * time.Second
)

var (
	// ErrNotIsolated 表示调用方传入的 profileDir 为空或与宿主 HOME 相同。
	ErrNotIsolated = errors.New("mac_keychain_home_not_isolated")
	// ErrHostKeychainMissing 表示宿主没有可用的默认登录钥匙串。
	ErrHostKeychainMissing = errors.New("host_default_keychain_missing")
	// ErrDirectoryNotPrivate 表示钥匙串/偏好目录不是私有真实目录（例如符号链接）。
	ErrDirectoryNotPrivate = errors.New("mac_keychain_directory_not_private")
	// ErrReferenceFailed 表示写入隔离 HOME 的默认钥匙串配置失败。
	ErrReferenceFailed = errors.New("mac_keychain_reference_failed")
	// ErrReferenceVerifyFailed 表示写回后校验默认钥匙串未匹配目标路径。
	ErrReferenceVerifyFailed = errors.New("mac_keychain_reference_unavailable")
	// ErrIsolatedCreateFailed 表示创建或解锁账号隔离钥匙串失败。
	ErrIsolatedCreateFailed = errors.New("mac_isolated_keychain_create_failed")
)

// CommandResult 是单次执行 /usr/bin/security 的结果。
type CommandResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	Err      error
}

// Runner 抽象 /usr/bin/security 执行端口（DIP），便于桌面启动器与测试注入。
type Runner interface {
	Run(ctx context.Context, name string, args []string, env []string, timeout time.Duration) CommandResult
}

// RunnerFunc 允许用函数适配 Runner 接口。
type RunnerFunc func(ctx context.Context, name string, args []string, env []string, timeout time.Duration) CommandResult

// Run 实现 Runner。
func (fn RunnerFunc) Run(ctx context.Context, name string, args []string, env []string, timeout time.Duration) CommandResult {
	return fn(ctx, name, args, env, timeout)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args []string, env []string, timeout time.Duration) CommandResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = defaultCommandTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, name, args...)
	if len(env) > 0 {
		cmd.Env = env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return CommandResult{
		ExitCode: exitCode,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Err:      err,
	}
}

// Service 提供 macOS 隔离钥匙串与宿主钥匙串引用的统一操作。
type Service struct {
	Platform string
	Runner   Runner
	BaseEnv  []string
}

// NewDefaultService 返回绑定当前平台与系统 exec 的默认服务。
func NewDefaultService() *Service {
	return &Service{
		Platform: runtime.GOOS,
		Runner:   execRunner{},
		BaseEnv:  os.Environ(),
	}
}

func (s *Service) isDarwin() bool {
	if s == nil {
		return runtime.GOOS == "darwin"
	}
	p := strings.ToLower(strings.TrimSpace(s.Platform))
	if p == "" {
		return runtime.GOOS == "darwin"
	}
	return p == "darwin" || p == "macos"
}

func (s *Service) runner() Runner {
	if s != nil && s.Runner != nil {
		return s.Runner
	}
	return execRunner{}
}

func (s *Service) baseEnv() []string {
	if s != nil && len(s.BaseEnv) > 0 {
		return s.BaseEnv
	}
	return os.Environ()
}

// Ensure 按声明的 Mode 为 profileDir 准备好 macOS Keychain。非 macOS 恒为空操作。
func (s *Service) Ensure(ctx context.Context, mode Mode, profileDir, hostHomeDir string) error {
	switch mode {
	case ModeNone:
		return nil
	case ModeHostReference:
		return s.EnsureHostReference(ctx, profileDir, hostHomeDir)
	case ModeIsolated:
		_, err := s.EnsureIsolated(ctx, profileDir, hostHomeDir)
		return err
	default:
		return nil
	}
}

// EnsureHostReference 将 profileDir 的默认钥匙串绑定到宿主登录钥匙串。
// 若 hostHomeDir 自身没有默认钥匙串（例如服务在隔离 HOME 内启动），自动回落到
// 系统用户真实 passwd 目录查找，避免误报 keychain not found。
func (s *Service) EnsureHostReference(ctx context.Context, profileDir, hostHomeDir string) error {
	if !s.isDarwin() {
		return nil
	}
	profileRoot := strings.TrimSpace(profileDir)
	hostRoot := strings.TrimSpace(hostHomeDir)
	if profileRoot == "" || (hostRoot != "" && filepath.Clean(profileRoot) == filepath.Clean(hostRoot)) {
		return ErrNotIsolated
	}
	profileEnv := withIsolatedHomeEnv(s.baseEnv(), profileRoot)
	if s.readDefaultKeychain(ctx, profileEnv) != "" {
		return nil
	}
	hostKeychain := s.resolveHostDefaultKeychain(ctx, hostRoot)
	if hostKeychain == "" {
		return ErrHostKeychainMissing
	}
	for _, dir := range []string{
		profileRoot,
		filepath.Join(profileRoot, "Library"),
		filepath.Join(profileRoot, "Library", "Preferences"),
	} {
		if err := ensurePrivateDir(dir); err != nil {
			return err
		}
	}
	// 同时写入搜索列表与默认钥匙串，避免调用方按 search list 查询时找不到钥匙串。
	_ = s.runner().Run(ctx, securityBinaryPath, []string{"list-keychains", "-d", "user", "-s", hostKeychain}, profileEnv, defaultCommandTimeout)
	setOut := s.runner().Run(ctx, securityBinaryPath, []string{"default-keychain", "-d", "user", "-s", hostKeychain}, profileEnv, defaultCommandTimeout)
	if setOut.Err != nil || setOut.ExitCode != 0 {
		return ErrReferenceFailed
	}
	if s.readDefaultKeychain(ctx, profileEnv) != hostKeychain {
		return ErrReferenceVerifyFailed
	}
	return nil
}

// EnsureIsolated 为账号创建并解锁专属隔离钥匙串，返回规范化后的钥匙串绝对路径。
//
// 每次启动都会幂等校验搜索列表、默认钥匙串、无超时设置与解锁状态，
// 即使系统重启后也能静默解锁、永不弹 "keychain not found" 或密码框。
func (s *Service) EnsureIsolated(ctx context.Context, profileDir, hostHomeDir string) (string, error) {
	if !s.isDarwin() {
		return "", nil
	}
	profileRoot := strings.TrimSpace(profileDir)
	hostRoot := strings.TrimSpace(hostHomeDir)
	if profileRoot == "" || (hostRoot != "" && filepath.Clean(profileRoot) == filepath.Clean(hostRoot)) {
		return "", ErrNotIsolated
	}
	if realHost := RealOSHomeDir(); realHost != "" && filepath.Clean(profileRoot) == filepath.Clean(realHost) {
		return "", ErrNotIsolated
	}
	for _, dir := range []string{
		profileRoot,
		filepath.Join(profileRoot, "Library"),
		filepath.Join(profileRoot, "Library", "Keychains"),
		filepath.Join(profileRoot, "Library", "Preferences"),
	} {
		if err := ensurePrivateDir(dir); err != nil {
			return "", err
		}
	}
	// 规范化路径（如 /tmp -> /private/tmp）：macOS security create/unlock 对符号链接前
	// 缀敏感，统一落成真实路径可避免 SecKeychainUnlock 误报密码错误。
	canonicalProfile := canonicalizeDir(profileRoot)
	keychainPath := filepath.Join(canonicalProfile, "Library", "Keychains", IsolatedKeychainFilename)
	passPath := filepath.Join(canonicalProfile, "Library", "Keychains", passphraseFilename)

	passphrase, err := ensureKeychainPassphrase(passPath)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrIsolatedCreateFailed, err)
	}
	profileEnv := withIsolatedHomeEnv(s.baseEnv(), canonicalProfile)

	if _, statErr := os.Stat(keychainPath); os.IsNotExist(statErr) {
		createOut := s.runner().Run(ctx, securityBinaryPath, []string{"create-keychain", "-p", passphrase, keychainPath}, profileEnv, defaultCommandTimeout)
		if createOut.Err != nil || createOut.ExitCode != 0 {
			return "", fmt.Errorf("%w: create-keychain exit=%d", ErrIsolatedCreateFailed, createOut.ExitCode)
		}
	} else if statErr != nil {
		return "", fmt.Errorf("%w: %v", ErrIsolatedCreateFailed, statErr)
	}

	// 取消自动锁定超时，避免长生命周期桌面应用或后台 CLI 服务半途被锁。
	_ = s.runner().Run(ctx, securityBinaryPath, []string{"set-keychain-settings", keychainPath}, profileEnv, defaultCommandTimeout)

	listOut := s.runner().Run(ctx, securityBinaryPath, []string{"list-keychains", "-d", "user", "-s", keychainPath}, profileEnv, defaultCommandTimeout)
	if listOut.Err != nil || listOut.ExitCode != 0 {
		return "", fmt.Errorf("%w: list-keychains exit=%d", ErrReferenceFailed, listOut.ExitCode)
	}
	defaultOut := s.runner().Run(ctx, securityBinaryPath, []string{"default-keychain", "-d", "user", "-s", keychainPath}, profileEnv, defaultCommandTimeout)
	if defaultOut.Err != nil || defaultOut.ExitCode != 0 {
		return "", fmt.Errorf("%w: default-keychain exit=%d", ErrReferenceFailed, defaultOut.ExitCode)
	}
	unlockOut := s.runner().Run(ctx, securityBinaryPath, []string{"unlock-keychain", "-p", passphrase, keychainPath}, profileEnv, defaultCommandTimeout)
	if unlockOut.Err != nil || unlockOut.ExitCode != 0 {
		return "", fmt.Errorf("%w: unlock-keychain exit=%d", ErrIsolatedCreateFailed, unlockOut.ExitCode)
	}
	actual := s.readDefaultKeychain(ctx, profileEnv)
	if actual == "" || filepath.Clean(actual) != filepath.Clean(keychainPath) {
		return "", ErrReferenceVerifyFailed
	}
	return keychainPath, nil
}

// GenericPasswordItem 表示隔离钥匙串里按 service/account 保存的一条通用凭据项。
type GenericPasswordItem struct {
	Service string `json:"service"`
	Account string `json:"account"`
	Secret  string `json:"secret"`
}

var (
	dumpClassPattern = regexp.MustCompile(`^class:\s*"genp"`)
	dumpAttrPattern  = regexp.MustCompile(`^\s*"(svce|acct)"<blob>="(.*)"$`)
)

// ExportServiceItems 从隔离钥匙串导出指定 service 下的所有 generic password 项。
// 仅操作账号私有钥匙串，绝不读取宿主 login.keychain-db。
func (s *Service) ExportServiceItems(ctx context.Context, profileDir, service string) ([]GenericPasswordItem, error) {
	if !s.isDarwin() {
		return nil, nil
	}
	service = strings.TrimSpace(service)
	if service == "" {
		return nil, nil
	}
	keychainPath, err := s.EnsureIsolated(ctx, profileDir, "")
	if err != nil || keychainPath == "" {
		return nil, err
	}
	canonicalProfile := canonicalizeDir(profileDir)
	profileEnv := withIsolatedHomeEnv(s.baseEnv(), canonicalProfile)

	dumpOut := s.runner().Run(ctx, securityBinaryPath, []string{"dump-keychain", keychainPath}, profileEnv, defaultCommandTimeout)
	if dumpOut.Err != nil || dumpOut.ExitCode != 0 {
		return nil, nil
	}
	accounts := parseDumpServiceAccounts(dumpOut.Stdout, service)
	items := make([]GenericPasswordItem, 0, len(accounts))
	for _, acct := range accounts {
		findOut := s.runner().Run(ctx, securityBinaryPath, []string{
			"find-generic-password", "-s", service, "-a", acct, "-w", keychainPath,
		}, profileEnv, defaultCommandTimeout)
		if findOut.Err != nil || findOut.ExitCode != 0 {
			continue
		}
		secret := strings.TrimRight(findOut.Stdout, "\r\n")
		if secret == "" {
			continue
		}
		items = append(items, GenericPasswordItem{
			Service: service,
			Account: acct,
			Secret:  secret,
		})
	}
	return items, nil
}

// ImportServiceItems 将通用凭据项幂等写入账号隔离钥匙串（已存在同键时更新）。
func (s *Service) ImportServiceItems(ctx context.Context, profileDir string, items []GenericPasswordItem) error {
	if !s.isDarwin() || len(items) == 0 {
		return nil
	}
	keychainPath, err := s.EnsureIsolated(ctx, profileDir, "")
	if err != nil || keychainPath == "" {
		return err
	}
	canonicalProfile := canonicalizeDir(profileDir)
	profileEnv := withIsolatedHomeEnv(s.baseEnv(), canonicalProfile)
	for _, item := range items {
		svc := strings.TrimSpace(item.Service)
		acct := strings.TrimSpace(item.Account)
		if svc == "" || acct == "" || item.Secret == "" {
			continue
		}
		// -U：若已存在同 service+account 则更新；-A：允许同用户本机应用读取，避免弹窗。
		out := s.runner().Run(ctx, securityBinaryPath, []string{
			"add-generic-password", "-U", "-A", "-s", svc, "-a", acct, "-w", item.Secret, keychainPath,
		}, profileEnv, defaultCommandTimeout)
		if out.Err != nil || out.ExitCode != 0 {
			return fmt.Errorf("mac_keychain_import_failed: service=%s account=%s exit=%d", svc, acct, out.ExitCode)
		}
	}
	return nil
}

func parseDumpServiceAccounts(dumpStdout, targetService string) []string {
	var accounts []string
	seen := make(map[string]struct{})
	inGenp := false
	curService := ""
	curAccount := ""
	flush := func() {
		if inGenp && curService == targetService && curAccount != "" {
			if _, ok := seen[curAccount]; !ok {
				seen[curAccount] = struct{}{}
				accounts = append(accounts, curAccount)
			}
		}
		curService = ""
		curAccount = ""
	}
	for _, rawLine := range strings.Split(dumpStdout, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if strings.HasPrefix(line, "keychain:") {
			flush()
			inGenp = false
			continue
		}
		if dumpClassPattern.MatchString(strings.TrimSpace(line)) {
			inGenp = true
			continue
		}
		if !inGenp {
			continue
		}
		if match := dumpAttrPattern.FindStringSubmatch(line); len(match) == 3 {
			switch match[1] {
			case "svce":
				curService = match[2]
			case "acct":
				curAccount = match[2]
			}
		}
	}
	flush()
	sort.Strings(accounts)
	return accounts
}

func (s *Service) resolveHostDefaultKeychain(ctx context.Context, hostHomeDir string) string {
	candidates := make([]string, 0, 2)
	if trimmed := strings.TrimSpace(hostHomeDir); trimmed != "" {
		candidates = append(candidates, trimmed)
	}
	if realHome := RealOSHomeDir(); realHome != "" {
		dup := false
		for _, c := range candidates {
			if filepath.Clean(c) == filepath.Clean(realHome) {
				dup = true
				break
			}
		}
		if !dup {
			candidates = append(candidates, realHome)
		}
	}
	for _, home := range candidates {
		env := withIsolatedHomeEnv(s.baseEnv(), home)
		if kc := s.readDefaultKeychain(ctx, env); kc != "" {
			return kc
		}
	}
	return ""
}

func (s *Service) readDefaultKeychain(ctx context.Context, env []string) string {
	out := s.runner().Run(ctx, securityBinaryPath, []string{"default-keychain", "-d", "user"}, env, defaultCommandTimeout)
	if out.Err != nil || out.ExitCode != 0 {
		return ""
	}
	var val string
	if json.Unmarshal([]byte(strings.TrimSpace(out.Stdout)), &val) != nil {
		return ""
	}
	if filepath.IsAbs(val) {
		return val
	}
	return ""
}

// RealOSHomeDir 返回当前 OS 账号在 passwd/DirectoryService 中的真实主目录，
// 不受进程 HOME 环境变量被改写成隔离投影的影响。
func RealOSHomeDir() string {
	if current, err := user.Current(); err == nil && strings.TrimSpace(current.HomeDir) != "" {
		return filepath.Clean(strings.TrimSpace(current.HomeDir))
	}
	return ""
}

func canonicalizeDir(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && strings.TrimSpace(resolved) != "" {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(dir)
}

func ensurePrivateDir(dirPath string) error {
	if info, err := os.Lstat(dirPath); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return ErrDirectoryNotPrivate
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.MkdirAll(dirPath, 0o700)
}

func ensureKeychainPassphrase(path string) (string, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", ErrDirectoryNotPrivate
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return "", readErr
		}
		if pass := strings.TrimSpace(string(raw)); len(pass) >= 16 {
			return pass, nil
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	pass := hex.EncodeToString(buf)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(pass+"\n"), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return pass, nil
}

// withIsolatedHomeEnv 同时设置 HOME 与 CFFIXED_USER_HOME，确保 macOS Security.framework
// 与 CoreFoundation (NSSearchPathForDirectoriesInDomains) 一律解析到指定主目录。
func withIsolatedHomeEnv(base []string, homeDir string) []string {
	out := make([]string, 0, len(base)+2)
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if k == "HOME" || k == "CFFIXED_USER_HOME" {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "HOME="+homeDir, "CFFIXED_USER_HOME="+homeDir)
	return out
}
