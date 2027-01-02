package webuiopenappapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/mackeychain"
)

const (
	doubaoBundleIDPrefix = "com.bot.pc.doubao.aih."
	doubaoShadowStamp    = ".aih-doubao-shadow.json"
	plistBuddyPath       = "/usr/libexec/PlistBuddy"
)

// DoubaoDesktopStrategy 实现豆包桌面客户端（Doubao.app）的多账号隔离启动策略。
//
// 2027-01-02 macOS 真机实测验证三项核心约束：
//  1. 独立解锁钥匙串：Doubao.app 会写入固定键名 `Doubao Browser Safe Storage` 与
//     `BDdr_doubao`。采用 ModeIsolated 为每个账号在 <profileDir>/Library/Keychains/
//     创建并解锁专属钥匙串，彻底消除 "keychain not found" 弹窗并防止多账号互相覆盖。
//  2. CFFIXED_USER_HOME + TMPDIR 隔离：Doubao.app（Saman 原生壳 + Chromium）通过
//     CoreFoundation 读取 ~/Library/Application Support/Doubao，必须同时设置
//     HOME 与 CFFIXED_USER_HOME 指向 profileDir。
//  3. 轻量影子 Bundle 直接拉起：Doubao.app 原生壳通过 runningApplicationsWithBundleIdentifier:
//     做单实例互斥，且 /usr/bin/open -n -a 会把软链解回 /Applications/Doubao.app 导致第 2 个
//     窗口退出。为每个账号构造仅 ~4 KB 的轻量影子 Bundle（复制 Info.plist 改写唯一
//     CFBundleIdentifier，其余目录软链回原 Bundle）并直接拉起其可执行文件，可同时稳定多开
//     任意数量的独立豆包账号窗口。
type DoubaoDesktopStrategy struct {
	DefaultDesktopStrategy
}

func init() {
	registerDesktopStrategy(DoubaoDesktopStrategy{
		DefaultDesktopStrategy: DefaultDesktopStrategy{
			Provider:        "doubao",
			Keychain:        mackeychain.ModeIsolated,
			KeychainErrCode: "desktop_keychain_unavailable",
		},
	})
}

// DecorateBaseEnv 为豆包桌面端注入完整隔离环境（含 CFFIXED_USER_HOME 与账号私有 TMPDIR）。
func (s DoubaoDesktopStrategy) DecorateBaseEnv(p *desktopPrepContext) {
	p.decorateIsolatedBaseEnv()
	p.setEnv("DOUBAO_USER_DATA_DIR", p.userDataDir)
	if p.platformKey == "darwin" {
		canonicalProfile := p.profileDir
		if resolved, err := filepath.EvalSymlinks(p.profileDir); err == nil && strings.TrimSpace(resolved) != "" {
			canonicalProfile = filepath.Clean(resolved)
		}
		p.setEnv("HOME", canonicalProfile)
		p.setEnv("CFFIXED_USER_HOME", canonicalProfile)
		p.setEnv("TMPDIR", filepath.Join(canonicalProfile, "tmp")+string(filepath.Separator))
	}
}

// PrepareProfile 准备账号独立解锁钥匙串及私有临时/应用支持目录。
func (s DoubaoDesktopStrategy) PrepareProfile(p *desktopPrepContext) *Result {
	for _, rel := range [][]string{
		{"tmp"},
		{"Library", "Application Support"},
		{"Library", "Application Support", "Doubao"},
		{".aih-runtime"},
	} {
		dir := filepath.Join(append([]string{p.profileDir}, rel...)...)
		if err := ensurePrivateDirectory(dir, "account_profile_unavailable"); err != nil {
			return &Result{
				OK:      false,
				Error:   "account_profile_unavailable",
				Reason:  err.Error(),
				Message: launchErrorMessage("account_profile_unavailable"),
			}
		}
	}
	if res := s.DefaultDesktopStrategy.PrepareProfile(p); res != nil {
		return res
	}
	// 预先写入允许本机应用无弹窗读取的 Doubao Browser Safe Storage 条目：
	// 影子 Bundle 改写 Info.plist 后会破坏原签名封条，若由 Chromium 自行创建带应用 ACL
	// 的条目，后续启动会触发 macOS SecurityAgent 密码框；`-A` 预置可彻底消除弹窗。
	if p.platformKey == "darwin" {
		_ = p.newMacKeychainService().EnsureGenericPasswordAllowAll(
			p.ctx,
			p.profileDir,
			"Doubao Browser Safe Storage",
			"Doubao Browser",
			p.hostHomeDir,
		)
	}
	return nil
}

// PrepareResolvedLaunch 在 macOS 上为该账号准备唯一 BundleID 的轻量影子 Doubao.app。
func (s DoubaoDesktopStrategy) PrepareResolvedLaunch(p *desktopPrepContext) *Result {
	if p.platformKey != "darwin" {
		return nil
	}
	sourceBundle := strings.TrimSpace(p.resolved.BundlePath)
	if sourceBundle == "" {
		return nil
	}
	shadowBundle, shadowExec, err := prepareDoubaoShadowBundle(p, sourceBundle)
	if err != nil {
		return &Result{
			OK:      false,
			Error:   "doubao_desktop_shadow_app_failed",
			Reason:  err.Error(),
			Message: launchErrorMessage("doubao_desktop_shadow_app_failed"),
		}
	}
	p.resolved.BundlePath = shadowBundle
	p.resolved.ExecutablePath = shadowExec
	return nil
}

// ResolveSpawnPlan 在 macOS 上直接启动影子 Bundle 内的 Doubao 可执行文件，
// 避免 /usr/bin/open 解析软链退回宿主 com.bot.pc.doubao 破坏多开隔离。
func (s DoubaoDesktopStrategy) ResolveSpawnPlan(p *desktopPrepContext, env []string) (SpawnSpec, bool) {
	if p.platformKey != "darwin" {
		return SpawnSpec{}, false
	}
	args := make([]string, 0, 1+len(p.extraArgs)+2)
	args = append(args, "--user-data-dir="+p.userDataDir)
	args = append(args, p.extraArgs...)
	args = decorateChromiumEgressArgs(p.req.Provider, args, p.egress)
	return SpawnSpec{
		File:        p.resolved.ExecutablePath,
		Args:        args,
		Dir:         p.profileDir,
		Env:         env,
		WindowsHide: false,
	}, true
}

type doubaoShadowMetadata struct {
	SourceBundle string `json:"sourceBundle"`
	BundleID     string `json:"bundleId"`
	SourceMtime  int64  `json:"sourceMtime"`
}

func doubaoAccountBundleID(accountRef string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(accountRef)))
	return doubaoBundleIDPrefix + hex.EncodeToString(sum[:])[:12]
}

func prepareDoubaoShadowBundle(p *desktopPrepContext, sourceBundle string) (string, string, error) {
	sourceInfoPlist := filepath.Join(sourceBundle, "Contents", "Info.plist")
	plistStat, err := os.Stat(sourceInfoPlist)
	if err != nil {
		return "", "", fmt.Errorf("source Info.plist unavailable: %w", err)
	}
	bundleID := doubaoAccountBundleID(p.req.AccountRef)
	runtimeDir := filepath.Join(p.profileDir, ".aih-runtime")
	shadowBundle := filepath.Join(runtimeDir, "Doubao.app")
	shadowContents := filepath.Join(shadowBundle, "Contents")
	shadowInfoPlist := filepath.Join(shadowContents, "Info.plist")
	shadowExec := filepath.Join(shadowContents, "MacOS", "Doubao")
	stampPath := filepath.Join(runtimeDir, doubaoShadowStamp)

	wantMeta := doubaoShadowMetadata{
		SourceBundle: filepath.Clean(sourceBundle),
		BundleID:     bundleID,
		SourceMtime:  plistStat.ModTime().UnixNano(),
	}
	if isDoubaoShadowCurrent(stampPath, shadowInfoPlist, shadowExec, wantMeta) {
		return shadowBundle, shadowExec, nil
	}

	if err := os.RemoveAll(shadowBundle); err != nil {
		return "", "", fmt.Errorf("clean stale shadow bundle: %w", err)
	}
	if err := os.MkdirAll(shadowContents, 0o700); err != nil {
		return "", "", fmt.Errorf("mkdir shadow contents: %w", err)
	}

	rawPlist, err := os.ReadFile(sourceInfoPlist)
	if err != nil {
		return "", "", fmt.Errorf("read source Info.plist: %w", err)
	}
	if err := os.WriteFile(shadowInfoPlist, rawPlist, 0o600); err != nil {
		return "", "", fmt.Errorf("write shadow Info.plist: %w", err)
	}

	// 软链原 Bundle 其余只读目录，0 MB 复制大体积 Chromium Framework。
	for _, entry := range []string{"MacOS", "Frameworks", "Helpers", "Resources", "Library", "_CodeSignature", "PkgInfo"} {
		src := filepath.Join(sourceBundle, "Contents", entry)
		if _, statErr := os.Lstat(src); statErr != nil {
			continue
		}
		dst := filepath.Join(shadowContents, entry)
		if linkErr := os.Symlink(src, dst); linkErr != nil {
			return "", "", fmt.Errorf("symlink %s: %w", entry, linkErr)
		}
	}

	if p.deps.Runner == nil {
		return "", "", errors.New("runner unavailable")
	}
	setOut := p.deps.Runner.Run(p.ctx, plistBuddyPath, []string{
		"-c", "Set :CFBundleIdentifier " + bundleID, shadowInfoPlist,
	}, RunOptions{Timeout: 5 * time.Second})
	if setOut.Err != nil || setOut.ExitCode != 0 {
		return "", "", fmt.Errorf("PlistBuddy Set CFBundleIdentifier failed (exit=%d)", setOut.ExitCode)
	}

	if _, statErr := os.Stat(shadowExec); statErr != nil {
		return "", "", fmt.Errorf("shadow executable missing: %w", statErr)
	}
	if encoded, marshalErr := json.Marshal(wantMeta); marshalErr == nil {
		_ = writeBytesAtomic(stampPath, encoded, 0o600)
	}
	return shadowBundle, shadowExec, nil
}

func isDoubaoShadowCurrent(stampPath, infoPlistPath, execPath string, want doubaoShadowMetadata) bool {
	raw, err := os.ReadFile(stampPath)
	if err != nil {
		return false
	}
	var got doubaoShadowMetadata
	if json.Unmarshal(raw, &got) != nil {
		return false
	}
	if got != want {
		return false
	}
	if _, err := os.Stat(infoPlistPath); err != nil {
		return false
	}
	if _, err := os.Stat(execPath); err != nil {
		return false
	}
	return true
}
