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
	"crypto/sha256"
	"encoding/base64"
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
	if existing := s.readDefaultKeychain(ctx, profileEnv); existing != "" {
		if _, statErr := os.Stat(existing); statErr == nil {
			return nil
		}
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

func isolatedKeychainDirAndBase(canonicalProfile string) (dir, base string) {
	parent := filepath.Dir(canonicalProfile)
	base = filepath.Base(canonicalProfile)
	return filepath.Join(parent, ".keychains"), base
}

// isolatedKeychainPaths 返回隔离钥匙串旧版固定文件名及配套口令文件的绝对路径。
//
// 关键：钥匙串刻意放在 profileDir（伪 HOME）之外的兄弟目录 `.keychains/`！
// macOS `security default-keychain -s` 会把位于 `$HOME/` 之下的路径自动折叠写成 `~/Library/Keychains/...`；
// 当某些系统组件按 passwd 真实主目录而非 `$HOME` 展开 `~` 时，就会报错 "A keychain cannot be found"。
// 放在 `$HOME` 之外可迫使 com.apple.security.plist 始终记录完整绝对路径，彻底消除该弹窗。
func isolatedKeychainPaths(canonicalProfile string) (keychainPath, passPath string) {
	dir, base := isolatedKeychainDirAndBase(canonicalProfile)
	return filepath.Join(dir, base+".keychain-db"), filepath.Join(dir, "."+base+".pass")
}

func isolatedKeychainActivePath(canonicalProfile string) string {
	dir, base := isolatedKeychainDirAndBase(canonicalProfile)
	return filepath.Join(dir, "."+base+".active")
}

func isolatedKeychainLockPath(canonicalProfile string) string {
	dir, base := isolatedKeychainDirAndBase(canonicalProfile)
	return filepath.Join(dir, "."+base+".lock")
}

func generationKeychainPath(canonicalProfile, tag string) string {
	dir, base := isolatedKeychainDirAndBase(canonicalProfile)
	return filepath.Join(dir, fmt.Sprintf("%s-%s.keychain-db", base, tag))
}

func contentTagHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:4])
}

func randomTagHex() string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err == nil {
		return hex.EncodeToString(buf)
	}
	return fmt.Sprintf("%08x", uint32(time.Now().UnixNano()))
}

func writeActiveKeychain(canonicalProfile, keychainPath string) error {
	name := filepath.Base(strings.TrimSpace(keychainPath))
	if name == "" {
		return nil
	}
	return atomicWritePrivateFile(isolatedKeychainActivePath(canonicalProfile), []byte(name+"\n"), 0o600)
}

// resolveActiveKeychainPath 解析账号当前激活的隔离钥匙串绝对路径。
//
// 之所以采用按代际/内容哈希命名的 `<base>-<tag>.keychain-db`（由 `.<base>.active` 指向），
// 是因为 macOS securityd 会按文件绝对路径在登录会话内存中长期缓存 KeychainDatabase 与主密钥盐；
// 一旦在同一固定路径覆写不同口令的钥匙串（即便先调用 security delete-keychain），securityd
// 仍可能沿用旧缓存导致 `unlock-keychain exit=51`。每次新建或导入使用独立文件名可彻底规避该缓存污染。
func resolveActiveKeychainPath(canonicalProfile string) (keychainPath, passPath string) {
	dir, base := isolatedKeychainDirAndBase(canonicalProfile)
	legacyPath, passPath := isolatedKeychainPaths(canonicalProfile)
	if raw, err := os.ReadFile(isolatedKeychainActivePath(canonicalProfile)); err == nil {
		name := strings.TrimSpace(string(raw))
		if name != "" && !strings.ContainsAny(name, `/\`) &&
			strings.HasPrefix(name, base+"-") && strings.HasSuffix(name, ".keychain-db") {
			candidate := filepath.Join(dir, name)
			if info, statErr := os.Lstat(candidate); statErr == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
				return candidate, passPath
			}
		}
	}
	if info, statErr := os.Lstat(legacyPath); statErr == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return legacyPath, passPath
	}
	return "", passPath
}

func cleanupObsoleteKeychains(canonicalProfile, keepPath string) {
	dir, base := isolatedKeychainDirAndBase(canonicalProfile)
	keepClean := ""
	if strings.TrimSpace(keepPath) != "" {
		keepClean = filepath.Clean(keepPath)
	}
	legacyPath := filepath.Join(dir, base+".keychain-db")
	if keepClean == "" || filepath.Clean(legacyPath) != keepClean {
		_ = os.Remove(legacyPath)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, base+"-*.keychain-db"))
	for _, match := range matches {
		if keepClean != "" && filepath.Clean(match) == keepClean {
			continue
		}
		_ = os.Remove(match)
	}
}

func legacyIsolatedKeychainPaths(canonicalProfile string) (keychainPath, passPath string) {
	dir := filepath.Join(canonicalProfile, "Library", "Keychains")
	return filepath.Join(dir, IsolatedKeychainFilename), filepath.Join(dir, passphraseFilename)
}

// EnsureIsolated 为账号创建并解锁专属隔离钥匙串，返回规范化后的钥匙串绝对路径。
//
// 关键防弹窗设计：
//  1. 钥匙串文件放在伪 HOME 之外的兄弟 `.keychains/` 目录，确保 com.apple.security.plist
//     始终写入绝对路径而非 `~/...`，彻底消除 "A keychain cannot be found"；
//  2. 新建隔离钥匙串默认使用空口令（""）并设置无超时/休眠不锁定（set-keychain-settings），
//     避免系统意外弹密码框时要求用户输入未知的随机 48 位口令；
//  3. 若发现旧版 `<profileDir>/Library/Keychains/aih-account.keychain-db`，自动无损迁移。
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
	canonicalProfile := canonicalizeDir(profileRoot)
	kcDir, _ := isolatedKeychainDirAndBase(canonicalProfile)
	if err := ensurePrivateDir(kcDir); err != nil {
		return "", err
	}
	release := acquireKeychainLock(isolatedKeychainLockPath(canonicalProfile))
	defer release()
	return s.ensureIsolatedLocked(ctx, canonicalProfile)
}

// ensureIsolatedLocked 在已持有账号钥匙串文件锁的前提下完成建库、绑定、解锁与无超时配置。
//
// 严格顺序与防缓存污染保证（macOS Security.framework 关键约束）：
//  1. 每次新建/迁移使用独立 `<base>-<tag>.keychain-db` 文件名，规避 securityd 按路径缓存旧主密钥；
//  2. 先 list-keychains + default-keychain（仅修改 plist，不触发钥匙串加密头读写）；
//  3. 先 unlock-keychain（静默解锁，不弹 SecurityAgent 密码框）；若遇历史同路径导致的
//     securityd 缓存污染（exit=51），自动把完整字节迁往新文件名重试一次并自愈；
//  4. 仅在解锁成功之后，且新建库或当前尚未配置 no-timeout 时，才执行 set-keychain-settings。
func (s *Service) ensureIsolatedLocked(ctx context.Context, canonicalProfile string) (string, error) {
	keychainPath, passPath := resolveActiveKeychainPath(canonicalProfile)

	// 自动迁移旧版位于 $HOME/Library/Keychains/aih-account.keychain-db 的隔离钥匙串。
	if keychainPath == "" {
		legacyKC, legacyPass := legacyIsolatedKeychainPaths(canonicalProfile)
		if info, lerr := os.Lstat(legacyKC); lerr == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 && info.Size() > 0 && info.Size() <= maxKeychainSnapshotBytes {
			if rawDB, rerr := os.ReadFile(legacyKC); rerr == nil && len(rawDB) > 0 {
				migrated := generationKeychainPath(canonicalProfile, contentTagHex(rawDB))
				if atomicWritePrivateFile(migrated, rawDB, 0o600) == nil {
					if rawPass, perr := os.ReadFile(legacyPass); perr == nil {
						_ = atomicWritePrivateFile(passPath, rawPass, 0o600)
					}
					_ = writeActiveKeychain(canonicalProfile, migrated)
					keychainPath = migrated
				}
			}
		}
	}

	passphrase := readOptionalPassphrase(passPath)
	profileEnv := withIsolatedHomeEnv(s.baseEnv(), canonicalProfile)
	created := false

	if keychainPath == "" {
		created = true
		passphrase = ""
		keychainPath = generationKeychainPath(canonicalProfile, randomTagHex())
		_ = atomicWritePrivateFile(passPath, []byte("\n"), 0o600)
		_ = writeActiveKeychain(canonicalProfile, keychainPath)
		createOut := s.runner().Run(ctx, securityBinaryPath, []string{"create-keychain", "-p", passphrase, keychainPath}, profileEnv, defaultCommandTimeout)
		if createOut.Err != nil || createOut.ExitCode != 0 {
			return "", fmt.Errorf("%w: create-keychain exit=%d", ErrIsolatedCreateFailed, createOut.ExitCode)
		}
	}

	bindAndUnlock := func(targetKC string) (CommandResult, error) {
		listOut := s.runner().Run(ctx, securityBinaryPath, []string{"list-keychains", "-d", "user", "-s", targetKC}, profileEnv, defaultCommandTimeout)
		if listOut.Err != nil || listOut.ExitCode != 0 {
			return listOut, fmt.Errorf("%w: list-keychains exit=%d", ErrReferenceFailed, listOut.ExitCode)
		}
		defaultOut := s.runner().Run(ctx, securityBinaryPath, []string{"default-keychain", "-d", "user", "-s", targetKC}, profileEnv, defaultCommandTimeout)
		if defaultOut.Err != nil || defaultOut.ExitCode != 0 {
			return defaultOut, fmt.Errorf("%w: default-keychain exit=%d", ErrReferenceFailed, defaultOut.ExitCode)
		}
		return s.runner().Run(ctx, securityBinaryPath, []string{"unlock-keychain", "-p", passphrase, targetKC}, profileEnv, defaultCommandTimeout), nil
	}

	unlockOut, bindErr := bindAndUnlock(keychainPath)
	if bindErr != nil {
		return "", bindErr
	}
	// 自愈 macOS securityd 同路径主密钥缓存污染：当已存在文件遭遇 exit=51 时，
	// 原样复制字节到全新文件名重试一次；若新路径可正常解锁，则原子切换并清理旧污染路径。
	if !created && unlockOut.ExitCode == 51 {
		if rawDB, rerr := os.ReadFile(keychainPath); rerr == nil && len(rawDB) > 0 && len(rawDB) <= maxKeychainSnapshotBytes {
			freshPath := generationKeychainPath(canonicalProfile, randomTagHex())
			if atomicWritePrivateFile(freshPath, rawDB, 0o600) == nil {
				retryOut, retryBindErr := bindAndUnlock(freshPath)
				if retryBindErr == nil && retryOut.Err == nil && retryOut.ExitCode == 0 {
					_ = writeActiveKeychain(canonicalProfile, freshPath)
					cleanupObsoleteKeychains(canonicalProfile, freshPath)
					keychainPath = freshPath
					unlockOut = retryOut
				} else {
					_ = os.Remove(freshPath)
					_, _ = bindAndUnlock(keychainPath)
				}
			}
		}
	}
	if unlockOut.Err != nil || unlockOut.ExitCode != 0 {
		return "", fmt.Errorf("%w: unlock-keychain exit=%d", ErrIsolatedCreateFailed, unlockOut.ExitCode)
	}
	// 仅在钥匙串已解锁后，且尚未处于 no-timeout（无休眠锁定）状态时写入设置，
	// 既避免锁态调用引发 SecurityAgent 弹窗，又避免每次 CLI 启动都重复改写 .keychain-db。
	if created || !s.hasNoLockKeychainSettings(ctx, keychainPath, profileEnv) {
		_ = s.runner().Run(ctx, securityBinaryPath, []string{"set-keychain-settings", keychainPath}, profileEnv, defaultCommandTimeout)
	}
	actual := s.readDefaultKeychain(ctx, profileEnv)
	if actual == "" || filepath.Clean(actual) != filepath.Clean(keychainPath) {
		return "", ErrReferenceVerifyFailed
	}
	return keychainPath, nil
}

// hasNoLockKeychainSettings 查询已解锁钥匙串是否已配置 no-timeout 且无 lock-on-sleep。
// 仅可在 unlock-keychain 成功之后调用，避免对锁定钥匙串触发系统查询弹窗。
func (s *Service) hasNoLockKeychainSettings(ctx context.Context, keychainPath string, profileEnv []string) bool {
	infoOut := s.runner().Run(ctx, securityBinaryPath, []string{"show-keychain-info", keychainPath}, profileEnv, defaultCommandTimeout)
	if infoOut.Err != nil || infoOut.ExitCode != 0 {
		return false
	}
	combined := infoOut.Stdout + "\n" + infoOut.Stderr
	return strings.Contains(combined, "no-timeout") && !strings.Contains(combined, "lock-on-sleep")
}

// GenericPasswordItem 表示隔离钥匙串里按 service/account 保存的一条通用凭据项。
type GenericPasswordItem struct {
	Service string `json:"service"`
	Account string `json:"account"`
	Secret  string `json:"secret"`
}

// KeychainSnapshot 是账号隔离钥匙串的整库加密快照（<name>.keychain-db + 可选口令）。
//
// 某些 macOS 原生客户端（如官方 doubao-cli）写入钥匙串项时会绑定自身二进制 ACL，
// 拒绝 `/usr/bin/security find-generic-password -w` 跨进程读取明文。保存整库文件
// 与配套口令可在不触发系统授权弹窗的前提下 100% 无损保留条目与原始 ACL。
type KeychainSnapshot struct {
	DatabaseB64 string `json:"databaseB64"`
	Passphrase  string `json:"passphrase,omitempty"`
}

// IsValid 判断钥匙串快照是否完整可用（新创建的隔离钥匙串允许空口令，避免触发密码不匹配弹窗）。
func (snap KeychainSnapshot) IsValid() bool {
	return strings.TrimSpace(snap.DatabaseB64) != ""
}

const maxKeychainSnapshotBytes = 256 * 1024

var (
	dumpClassPattern = regexp.MustCompile(`^class:\s*"genp"`)
	dumpAttrPattern  = regexp.MustCompile(`^\s*"(svce|acct)"<blob>="(.*)"$`)
)

// ListServiceAccounts 仅读取隔离钥匙串里指定 service 下的 account 元数据列表。
// `security dump-keychain` 不读取秘密载荷，不会触发任何 macOS ACL 授权弹窗。
func (s *Service) ListServiceAccounts(ctx context.Context, profileDir, service string) ([]string, error) {
	if !s.isDarwin() {
		return nil, nil
	}
	service = strings.TrimSpace(service)
	if service == "" {
		return nil, nil
	}
	canonicalProfile := canonicalizeDir(strings.TrimSpace(profileDir))
	keychainPath, _ := resolveActiveKeychainPath(canonicalProfile)
	if keychainPath == "" {
		legacyKC, _ := legacyIsolatedKeychainPaths(canonicalProfile)
		if _, lerr := os.Stat(legacyKC); lerr != nil {
			return nil, nil
		}
		keychainPath = legacyKC
	}
	profileEnv := withIsolatedHomeEnv(s.baseEnv(), canonicalProfile)
	dumpOut := s.runner().Run(ctx, securityBinaryPath, []string{"dump-keychain", keychainPath}, profileEnv, defaultCommandTimeout)
	if dumpOut.Err != nil || dumpOut.ExitCode != 0 {
		return nil, nil
	}
	return parseDumpServiceAccounts(dumpOut.Stdout, service), nil
}

// HasServiceEntries 检查隔离钥匙串是否已存在指定 service 的任意条目（无 ACL 弹窗）。
func (s *Service) HasServiceEntries(ctx context.Context, profileDir, service string) bool {
	accounts, err := s.ListServiceAccounts(ctx, profileDir, service)
	return err == nil && len(accounts) > 0
}

// EnsureGenericPasswordAllowAll 在隔离钥匙串里幂等预置一条 `-A`（允许本机所有应用访问、
// 永不弹 ACL 授权框）的通用密码项。
//
// 典型用途：Chromium / Electron / 豆包桌面端多开影子 Bundle 启动前预置
// `Doubao Browser Safe Storage`，彻底消除影子 Bundle 修改 Info.plist 后触发的
// SecurityAgent 密钥访问密码框。
func (s *Service) EnsureGenericPasswordAllowAll(ctx context.Context, profileDir, service, account, hostHomeDir string) error {
	if !s.isDarwin() {
		return nil
	}
	service = strings.TrimSpace(service)
	account = strings.TrimSpace(account)
	if service == "" || account == "" {
		return nil
	}
	keychainPath, err := s.EnsureIsolated(ctx, profileDir, hostHomeDir)
	if err != nil || keychainPath == "" {
		return err
	}
	existing, _ := s.ListServiceAccounts(ctx, profileDir, service)
	for _, acct := range existing {
		if acct == account {
			return nil
		}
	}
	buf := make([]byte, 24)
	if _, rerr := rand.Read(buf); rerr != nil {
		return rerr
	}
	secret := hex.EncodeToString(buf)
	canonicalProfile := canonicalizeDir(strings.TrimSpace(profileDir))
	profileEnv := withIsolatedHomeEnv(s.baseEnv(), canonicalProfile)
	out := s.runner().Run(ctx, securityBinaryPath, []string{
		"add-generic-password", "-A", "-s", service, "-a", account, "-w", secret, keychainPath,
	}, profileEnv, defaultCommandTimeout)
	if out.Err != nil || out.ExitCode != 0 {
		return fmt.Errorf("mac_keychain_seed_failed: service=%s exit=%d", service, out.ExitCode)
	}
	return nil
}

// ExportSnapshot 导出隔离钥匙串的整库文件与口令，不读取任何条目明文、不触发 ACL 弹窗。
func (s *Service) ExportSnapshot(_ context.Context, profileDir string) (*KeychainSnapshot, error) {
	if !s.isDarwin() {
		return nil, nil
	}
	canonicalProfile := canonicalizeDir(strings.TrimSpace(profileDir))
	if canonicalProfile == "" {
		return nil, nil
	}
	keychainPath, passPath := resolveActiveKeychainPath(canonicalProfile)
	if keychainPath == "" {
		keychainPath, passPath = legacyIsolatedKeychainPaths(canonicalProfile)
	}
	info, err := os.Lstat(keychainPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxKeychainSnapshotBytes {
		return nil, nil
	}
	rawDB, err := os.ReadFile(keychainPath)
	if err != nil || len(rawDB) == 0 {
		return nil, err
	}
	passphrase := readOptionalPassphrase(passPath)
	return &KeychainSnapshot{
		DatabaseB64: base64.StdEncoding.EncodeToString(rawDB),
		Passphrase:  passphrase,
	}, nil
}

// ImportSnapshot 将钥匙串整库快照物化到账号隔离目录之外的兄弟 `.keychains/`，并绑定绝对路径且静默解锁。
func (s *Service) ImportSnapshot(ctx context.Context, profileDir string, snap KeychainSnapshot, hostHomeDir string) (string, error) {
	if !s.isDarwin() {
		return "", nil
	}
	if !snap.IsValid() {
		return s.EnsureIsolated(ctx, profileDir, hostHomeDir)
	}
	rawDB, err := base64.StdEncoding.DecodeString(strings.TrimSpace(snap.DatabaseB64))
	if err != nil || len(rawDB) == 0 || len(rawDB) > maxKeychainSnapshotBytes {
		return "", fmt.Errorf("%w: invalid keychain snapshot payload", ErrIsolatedCreateFailed)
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
	canonicalProfile := canonicalizeDir(profileRoot)
	kcDir, _ := isolatedKeychainDirAndBase(canonicalProfile)
	_, passPath := isolatedKeychainPaths(canonicalProfile)
	if err := ensurePrivateDir(kcDir); err != nil {
		return "", err
	}
	release := acquireKeychainLock(isolatedKeychainLockPath(canonicalProfile))
	defer release()

	// 按内容哈希分配独立代际文件名，避免在已被 macOS securityd 缓存的同路径上覆写导致 exit=51。
	targetPath := generationKeychainPath(canonicalProfile, contentTagHex(rawDB))
	if existing, rerr := os.ReadFile(targetPath); rerr == nil && !bytes.Equal(existing, rawDB) {
		targetPath = generationKeychainPath(canonicalProfile, randomTagHex())
	}

	if err := atomicWritePrivateFile(passPath, []byte(strings.TrimSpace(snap.Passphrase)+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("%w: write passphrase: %v", ErrIsolatedCreateFailed, err)
	}
	if _, statErr := os.Stat(targetPath); os.IsNotExist(statErr) {
		if err := atomicWritePrivateFile(targetPath, rawDB, 0o600); err != nil {
			return "", fmt.Errorf("%w: write keychain db: %v", ErrIsolatedCreateFailed, err)
		}
	}
	if err := writeActiveKeychain(canonicalProfile, targetPath); err != nil {
		return "", fmt.Errorf("%w: write active keychain marker: %v", ErrIsolatedCreateFailed, err)
	}
	activePath, err := s.ensureIsolatedLocked(ctx, canonicalProfile)
	if err != nil {
		return "", err
	}
	cleanupObsoleteKeychains(canonicalProfile, activePath)
	return activePath, nil
}

// RemoveIsolated 删除账号投影在兄弟 `.keychains/` 目录下对应的所有隔离钥匙串代际文件、口令、标记与锁文件（幂等）。
func (s *Service) RemoveIsolated(profileDir string) {
	if !s.isDarwin() || strings.TrimSpace(profileDir) == "" {
		return
	}
	cleaned := filepath.Clean(strings.TrimSpace(profileDir))
	canonicalProfile := filepath.Join(canonicalizeDir(filepath.Dir(cleaned)), filepath.Base(cleaned))
	_, passPath := isolatedKeychainPaths(canonicalProfile)
	cleanupObsoleteKeychains(canonicalProfile, "")
	_ = os.Remove(passPath)
	_ = os.Remove(isolatedKeychainActivePath(canonicalProfile))
	_ = os.Remove(isolatedKeychainLockPath(canonicalProfile))
}

func atomicWritePrivateFile(target string, data []byte, mode os.FileMode) error {
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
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

func readOptionalPassphrase(path string) string {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ""
	}
	raw, readErr := os.ReadFile(path)
	if readErr != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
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
