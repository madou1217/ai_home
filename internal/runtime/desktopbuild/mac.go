package desktopbuild

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/desktopversion"
)

//go:embed Info.plist.tmpl
var macInfoPlist string

var macSources = []string{
	"native/desktop/SharedWebKit.swift",
	"native/translation/SelectedText.swift",
	"native/translation/TranslationPanelContent.swift",
	"native/translation/TranslationPanel.swift",
	"native/translation/TranslationSettingsWindow.swift",
	"native/chat/ChatPanelContent.swift",
	"native/chat/ChatPanel.swift",
	"native/chat/QuickChatWindow.swift",
	"native/clipboard/LumenModels.swift",
	"native/clipboard/LumenInstance.swift",
	"native/clipboard/LumenScreenshot.swift",
	"native/clipboard/LumenContentIdentity.swift",
	"native/clipboard/LumenLocalConfig.swift",
	"native/clipboard/DesktopRelease.swift",
	"native/clipboard/LumenClipboardAPI.swift",
	"native/clipboard/LumenClipboardOperations.swift",
	"native/clipboard/LumenTheme.swift",
	"native/clipboard/LumenPreviewRegistry.swift",
	"native/clipboard/LumenPreviewRenderers.swift",
	"native/clipboard/LumenPreviewZipRenderer.swift",
	"native/clipboard/LumenPreviewURLRenderer.swift",
	"native/clipboard/LumenPreviewFolderRenderer.swift",
	"native/clipboard/v15/V15Tokens.swift",
	"native/clipboard/v15/V15Glyphs.swift",
	"native/clipboard/v15/V15Materials.swift",
	"native/clipboard/v15/V15OpticalDots.swift",
	"native/clipboard/v15/V15OrbitParticles.swift",
	"native/clipboard/v15/V15OrbitRail.swift",
	"native/clipboard/v15/V15OrbitController.swift",
	"native/clipboard/v15/V15LibraryTokens.swift",
	"native/clipboard/v15/V15LibrarySidebar.swift",
	"native/clipboard/v15/V15LibraryHistory.swift",
	"native/clipboard/v15/V15LibraryInspector.swift",
	"native/clipboard/v15/V15LibraryTransportPanel.swift",
	"native/clipboard/v15/V15LibrarySettings.swift",
	"native/clipboard/v15/V15LibraryWindow.swift",
	"native/clipboard/v15/V15QuickLookWindow.swift",
	"native/launcher/LauncherPanelModel.swift",
	"native/launcher/LauncherPanelViews.swift",
	"native/launcher/LauncherPanel.swift",
	"native/desktop/ShortcutRegistry.swift",
	"native/translation/main.swift",
}

func buildMac(ctx context.Context, opts Options, root string) (LaunchSpec, error) {
	if _, err := os.Stat(filepath.Join(opts.RepoRoot, "BUILD_INFO.json")); err == nil {
		return packagedMac(ctx, opts)
	} else if !os.IsNotExist(err) {
		return LaunchSpec{}, err
	}

	version, build := macVersion(ctx, opts.RepoRoot)
	agent := "<true/>"
	if opts.Mode == "full-app" {
		agent = "<false/>"
	}
	plist := []byte(strings.NewReplacer("{{VERSION}}", xmlText(version), "{{BUILD}}", xmlText(build), "{{AGENT}}", agent, "{{DESKTOP_KEY}}", xmlText(desktopversion.IdentityFromRoots(opts.RepoRoot).Key)).Replace(macInfoPlist))
	logo, err := os.ReadFile(filepath.Join(opts.RepoRoot, "assets", "brand", "ai-home-app-icon.png"))
	if err != nil {
		return LaunchSpec{}, fmt.Errorf("desktop_icon_missing: %w", err)
	}
	parts := [][]byte{[]byte("go-desktop-build-v1"), []byte(opts.Arch), []byte(opts.Mode), plist, logo}
	for _, source := range macSources {
		content, err := os.ReadFile(filepath.Join(opts.RepoRoot, filepath.FromSlash(source)))
		if err != nil {
			return LaunchSpec{}, fmt.Errorf("desktop_source_missing: %s: %w", source, err)
		}
		parts = append(parts, content)
	}
	porcelainFiles := []string{"index.html", "fonts/Inter.ttf", "fonts/NotoSansSC.ttf", "fonts/Inter-OFL.txt", "fonts/NotoSansSC-OFL.txt"}
	porcelainData := make([][]byte, 0, len(porcelainFiles))
	for _, name := range porcelainFiles {
		data, err := os.ReadFile(filepath.Join(opts.RepoRoot, "assets", "launcher", "porcelain", filepath.FromSlash(name)))
		if err != nil {
			return LaunchSpec{}, fmt.Errorf("launcher_porcelain_asset_missing: %s: %w", name, err)
		}
		porcelainData = append(porcelainData, data)
		parts = append(parts, []byte(name), data)
	}
	quickAssets, err := readQuickAssets(opts.RepoRoot)
	if err != nil {
		return LaunchSpec{}, err
	}
	for _, asset := range quickAssets {
		parts = append(parts, []byte(asset.name), asset.data)
	}
	fingerprint := hashBytes(parts...)
	app := filepath.Join(root, "AIH Translation.app")
	binaryRel := filepath.Join("Contents", "MacOS", "aih-translation")
	plistRel := filepath.Join("Contents", "Info.plist")
	logoRel := filepath.Join("Contents", "Resources", "ai-home-app-icon.png")
	iconRel := filepath.Join("Contents", "Resources", "AppIcon.icns")
	files := []string{binaryRel, plistRel, logoRel, iconRel, filepath.Join("Contents", "_CodeSignature", "CodeResources")}
	for _, name := range porcelainFiles {
		files = append(files, filepath.Join("Contents", "Resources", "launcher-porcelain", filepath.FromSlash(name)))
	}
	for _, asset := range quickAssets {
		files = append(files, filepath.Join("Contents", "Resources", "lingua-quick", filepath.FromSlash(asset.name)))
	}
	stampPath := filepath.Join(root, ".mac-go-build.json")
	if !cachedArtifactAt(app, stampPath, fingerprint, files...) {
		stageRoot, err := os.MkdirTemp(root, ".mac-build-")
		if err != nil {
			return LaunchSpec{}, err
		}
		defer os.RemoveAll(stageRoot)
		stage := filepath.Join(stageRoot, "AIH Translation.app")
		if err := os.MkdirAll(filepath.Join(stage, "Contents", "MacOS"), 0o700); err != nil {
			return LaunchSpec{}, err
		}
		if err := os.MkdirAll(filepath.Join(stage, "Contents", "Resources"), 0o700); err != nil {
			return LaunchSpec{}, err
		}
		args := []string{"swiftc", "-O", "-o", filepath.Join(stage, binaryRel)}
		for index, source := range macSources {
			copyPath := filepath.Join(stageRoot, "source", filepath.FromSlash(source))
			if err := os.MkdirAll(filepath.Dir(copyPath), 0o700); err != nil {
				return LaunchSpec{}, err
			}
			if err := os.WriteFile(copyPath, parts[5+index], 0o600); err != nil {
				return LaunchSpec{}, err
			}
			args = append(args, copyPath)
		}
		arch := opts.Arch
		if arch == "x64" {
			arch = "x86_64"
		}
		args = append(args, "-target", arch+"-apple-macosx12.0", "-module-cache-path", filepath.Join(stageRoot, "swift-cache"), "-framework", "AppKit", "-framework", "ApplicationServices", "-framework", "QuartzCore", "-framework", "PDFKit", "-framework", "AVFoundation", "-framework", "AVKit", "-framework", "WebKit", "-lsqlite3")
		if _, err := runTool(ctx, 10*time.Minute, opts.RepoRoot, nil, "/usr/bin/xcrun", args...); err != nil {
			return LaunchSpec{}, fmt.Errorf("desktop_swift_compile_failed: %w", err)
		}
		if err := os.WriteFile(filepath.Join(stage, plistRel), plist, 0o600); err != nil {
			return LaunchSpec{}, err
		}
		if err := os.WriteFile(filepath.Join(stage, logoRel), logo, 0o600); err != nil {
			return LaunchSpec{}, err
		}
		for i, name := range porcelainFiles {
			dest := filepath.Join(stage, "Contents", "Resources", "launcher-porcelain", filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
				return LaunchSpec{}, err
			}
			if err := os.WriteFile(dest, porcelainData[i], 0o600); err != nil {
				return LaunchSpec{}, err
			}
		}
		if err := writeQuickAssets(filepath.Join(stage, "Contents", "Resources", "lingua-quick"), quickAssets); err != nil {
			return LaunchSpec{}, err
		}
		if err := buildMacIcon(ctx, stageRoot, filepath.Join(stage, logoRel), filepath.Join(stage, iconRel)); err != nil {
			return LaunchSpec{}, err
		}
		if _, err := runTool(ctx, 15*time.Second, opts.RepoRoot, nil, "/usr/bin/codesign", "--force", "--sign", "-", "--identifier", "com.meadeo.translation", "-r", `=designated => identifier "com.meadeo.translation"`, stage); err != nil {
			return LaunchSpec{}, err
		}
		if _, err := runTool(ctx, 15*time.Second, opts.RepoRoot, nil, "/usr/bin/codesign", "--verify", "--strict", stage); err != nil {
			return LaunchSpec{}, err
		}
		stageStamp := filepath.Join(stageRoot, ".mac-go-build.json")
		if err := writeArtifactStampAt(stage, stageStamp, fingerprint, files...); err != nil {
			return LaunchSpec{}, err
		}
		if err := publishDirectory(stage, app); err != nil {
			return LaunchSpec{}, err
		}
		if err := os.Rename(stageStamp, stampPath); err != nil {
			return LaunchSpec{}, err
		}
	}
	executable := filepath.Join(app, binaryRel)
	if opts.Mode == "helper" {
		wrapper, err := buildMacInherit(ctx, opts, root)
		// Never silently change TCC responsibility by dropping the wrapper on a failed build.
		if err != nil {
			return LaunchSpec{}, err
		}
		return LaunchSpec{File: wrapper, Args: []string{executable}}, nil
	}
	return LaunchSpec{File: executable, Args: []string{}}, nil
}

func macVersion(ctx context.Context, repo string) (string, string) {
	version := "1.0.0"
	if raw, err := os.ReadFile(filepath.Join(repo, "package.json")); err == nil {
		var manifest struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(raw, &manifest) == nil && manifest.Version != "" {
			version = manifest.Version
		}
	}
	build := version
	raw, err := runTool(ctx, 5*time.Second, repo, nil, "git", "-C", repo, "log", "-1", "--format=%cd", "--date=format:%Y%m%d.%H%M", "--", "native/translation", "native/chat", "native/clipboard", "native/launcher", "native/desktop", "lib/desktop/translation")
	stamp := strings.TrimSpace(string(raw))
	if err == nil && regexp.MustCompile(`^\d{8}\.\d{4}$`).MatchString(stamp) {
		build = stamp
	}
	return version, build
}

func xmlText(value string) string {
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(value))
	return escaped.String()
}

func buildMacIcon(ctx context.Context, work, logo, target string) error {
	iconset := filepath.Join(work, "AppIcon.iconset")
	if err := os.Mkdir(iconset, 0o700); err != nil {
		return err
	}
	for _, size := range []int{16, 32, 128, 256, 512} {
		for _, scale := range []int{1, 2} {
			name := fmt.Sprintf("icon_%dx%d.png", size, size)
			if scale == 2 {
				name = fmt.Sprintf("icon_%dx%d@2x.png", size, size)
			}
			pixels := fmt.Sprint(size * scale)
			if _, err := runTool(ctx, 15*time.Second, work, nil, "/usr/bin/sips", "-z", pixels, pixels, logo, "--out", filepath.Join(iconset, name)); err != nil {
				return err
			}
		}
	}
	_, err := runTool(ctx, 15*time.Second, work, nil, "/usr/bin/iconutil", "-c", "icns", iconset, "-o", target)
	return err
}

func buildMacInherit(ctx context.Context, opts Options, root string) (string, error) {
	source := filepath.Join(opts.RepoRoot, "native", "translation", "inherit-launcher.c")
	raw, err := os.ReadFile(source)
	if err != nil {
		return "", err
	}
	fingerprint := hashBytes([]byte("go-inherit-v1"), []byte(opts.Arch), raw)
	dir := filepath.Join(root, "launcher")
	if cachedArtifact(dir, fingerprint, "aih-inherit") {
		return filepath.Join(dir, "aih-inherit"), nil
	}
	stage, err := os.MkdirTemp(root, ".launcher-build-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	arch := opts.Arch
	if arch == "x64" {
		arch = "x86_64"
	}
	copySource := filepath.Join(stage, "inherit-launcher.c")
	if err := os.WriteFile(copySource, raw, 0o600); err != nil {
		return "", err
	}
	if _, err := runTool(ctx, time.Minute, opts.RepoRoot, nil, "/usr/bin/xcrun", "clang", "-O2", "-arch", arch, "-o", filepath.Join(stage, "aih-inherit"), copySource); err != nil {
		return "", err
	}
	if err := writeArtifactStamp(stage, fingerprint, "aih-inherit"); err != nil {
		return "", err
	}
	if err := publishDirectory(stage, dir); err != nil {
		return "", err
	}
	return filepath.Join(dir, "aih-inherit"), nil
}

func registerMac(ctx context.Context, app, aiHomeDir string) error {
	const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	_, _ = runTool(ctx, 10*time.Second, "", nil, lsregister, "-u", filepath.Join(home, "Applications", "AIH Translation.app"))
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := runTool(ctx, 10*time.Second, "", nil, lsregister, "-f", app); err != nil {
		return err
	}
	if _, err := EnsureMacLumenLauncherApp(ctx, home, aiHomeDir, app); err != nil && !errors.Is(err, errMacLumenAppNotOwned) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	_, err = runTool(ctx, 10*time.Second, "", nil, "/System/Library/CoreServices/pbs", "-update")
	return err
}
