package desktopbuild

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	macLumenAppBundleID    = "com.meadeo.aihome.lumen"
	macLumenAppName        = "Lumen.app"
	macLumenExecutableName = "lumen-launcher"
	macLumenStampRel       = "Contents/Resources/.aih-lumen-launcher.sha256"
)

var errMacLumenAppNotOwned = errors.New("mac_lumen_app_not_owned")

// EnsureMacLumenLauncherApp installs or updates a lightweight visible ~/Applications/Lumen.app
// launcher stub on macOS (without LSUIElement) so Paste Lumen is discoverable in AIH Launch,
// macOS Launchpad, and Spotlight. Launching it forwards directly to AI Home.app --lumen
// (or AIH Translation.app --lumen when AI Home.app is absent) without disturbing TCC grants.
func EnsureMacLumenLauncherApp(ctx context.Context, userHome, aiHomeDir, translationApp string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	home := strings.TrimSpace(userHome)
	if home == "" {
		resolved, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(resolved) == "" {
			return "", fmt.Errorf("resolve macOS user home: %w", err)
		}
		home = resolved
	}
	resolvedAIHome := strings.TrimSpace(aiHomeDir)
	if resolvedAIHome == "" {
		resolvedAIHome = filepath.Join(home, ".ai_home")
	}

	appsDir := filepath.Join(home, "Applications")
	if err := os.MkdirAll(appsDir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Join(appsDir, macLumenAppName)
	if err := verifyMacLumenOwnership(target); err != nil {
		return "", err
	}

	version := readMacBundleShortVersion(translationApp)
	if version == "" {
		version = "1.0.0"
	}
	iconBytes := readMacLumenIconBytes(home, resolvedAIHome, translationApp)
	plistBytes := renderMacLumenInfoPlist(version, len(iconBytes) > 0)
	stringsBytes := []byte("\"CFBundleDisplayName\" = \"Lumen\";\n\"CFBundleName\" = \"Lumen 剪贴板\";\n")
	translationBin := ""
	if trimmedApp := strings.TrimSpace(translationApp); trimmedApp != "" {
		translationBin = filepath.Join(trimmedApp, "Contents", "MacOS", "aih-translation")
	}
	launcherScript := renderMacLumenLauncherScript(resolvedAIHome, translationBin)
	fingerprint := hashBytes(
		[]byte("mac-lumen-launcher-v1"),
		plistBytes,
		stringsBytes,
		launcherScript,
		iconBytes,
	)

	if macLumenLauncherUpToDate(target, fingerprint) {
		return target, nil
	}

	stageRoot, err := os.MkdirTemp(appsDir, ".lumen-app-stage-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stageRoot)

	stage := filepath.Join(stageRoot, macLumenAppName)
	if err := os.MkdirAll(filepath.Join(stage, "Contents", "MacOS"), 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(stage, "Contents", "Resources", "zh_CN.lproj"), 0o755); err != nil {
		return "", err
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stage, "Contents", "Info.plist"), plistBytes, 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stage, "Contents", "Resources", "zh_CN.lproj", "InfoPlist.strings"), stringsBytes, 0o644); err != nil {
		return "", err
	}
	if len(iconBytes) > 0 {
		if err := os.WriteFile(filepath.Join(stage, "Contents", "Resources", "AppIcon.icns"), iconBytes, 0o644); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(filepath.Join(stage, "Contents", "MacOS", macLumenExecutableName), launcherScript, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stage, filepath.FromSlash(macLumenStampRel)), []byte(fingerprint+"\n"), 0o644); err != nil {
		return "", err
	}

	if _, err := runTool(ctx, 15*time.Second, "", nil, "/usr/bin/codesign", "--force", "--sign", "-", "--identifier", macLumenAppBundleID, "-r", fmt.Sprintf(`=designated => identifier "%s"`, macLumenAppBundleID), stage); err != nil {
		return "", fmt.Errorf("codesign lumen launcher app: %w", err)
	}
	if _, err := runTool(ctx, 15*time.Second, "", nil, "/usr/bin/codesign", "--verify", "--strict", stage); err != nil {
		return "", fmt.Errorf("verify lumen launcher app signature: %w", err)
	}
	if err := publishDirectory(stage, target); err != nil {
		return "", err
	}
	const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
	_, _ = runTool(ctx, 10*time.Second, "", nil, lsregister, "-f", target)
	_ = os.Remove(filepath.Join(resolvedAIHome, "run", "appcatalog", "apps.json"))
	return target, nil
}

func verifyMacLumenOwnership(target string) error {
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errMacLumenAppNotOwned
	}
	raw, err := os.ReadFile(filepath.Join(target, "Contents", "Info.plist"))
	if err != nil {
		return errMacLumenAppNotOwned
	}
	if readPlistStringValue(raw, "CFBundleIdentifier") != macLumenAppBundleID {
		return errMacLumenAppNotOwned
	}
	return nil
}

func macLumenLauncherUpToDate(target, fingerprint string) bool {
	stamp, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(macLumenStampRel)))
	if err != nil || strings.TrimSpace(string(stamp)) != fingerprint {
		return false
	}
	exeInfo, err := os.Stat(filepath.Join(target, "Contents", "MacOS", macLumenExecutableName))
	return err == nil && exeInfo.Mode().IsRegular() && exeInfo.Mode()&0o111 != 0
}

func readMacBundleShortVersion(appPath string) string {
	trimmed := strings.TrimSpace(appPath)
	if trimmed == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(trimmed, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	return readPlistStringValue(raw, "CFBundleShortVersionString")
}

func readPlistStringValue(data []byte, targetKey string) string {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dictDepth := 0
	arrayDepth := 0
	pendingKey := ""
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				return ""
			}
			return ""
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "dict":
				if dictDepth == 1 && arrayDepth == 0 {
					pendingKey = ""
				}
				dictDepth++
			case "array":
				if dictDepth == 1 && arrayDepth == 0 {
					pendingKey = ""
				}
				arrayDepth++
			case "key":
				if dictDepth == 1 && arrayDepth == 0 {
					var key string
					if err := dec.DecodeElement(&key, &t); err != nil {
						return ""
					}
					pendingKey = strings.TrimSpace(key)
				}
			case "string":
				if dictDepth == 1 && arrayDepth == 0 && pendingKey == targetKey {
					var value string
					if err := dec.DecodeElement(&value, &t); err != nil {
						return ""
					}
					return strings.TrimSpace(value)
				}
				if dictDepth == 1 && arrayDepth == 0 {
					pendingKey = ""
				}
			default:
				if dictDepth == 1 && arrayDepth == 0 {
					pendingKey = ""
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "dict":
				if dictDepth > 0 {
					dictDepth--
				}
			case "array":
				if arrayDepth > 0 {
					arrayDepth--
				}
			}
		}
	}
}

func readMacLumenIconBytes(userHome, aiHomeDir, translationApp string) []byte {
	candidates := []string{
		filepath.Join(aiHomeDir, "apps", "AI Home.app", "Contents", "Resources", "AIHome.icns"),
		filepath.Join(userHome, ".ai_home", "apps", "AI Home.app", "Contents", "Resources", "AIHome.icns"),
	}
	if trimmed := strings.TrimSpace(translationApp); trimmed != "" {
		candidates = append(candidates, filepath.Join(trimmed, "Contents", "Resources", "AppIcon.icns"))
	}
	candidates = append(candidates,
		filepath.Join(aiHomeDir, "run", "desktop-translation", "AIH Translation.app", "Contents", "Resources", "AppIcon.icns"),
		filepath.Join(userHome, ".ai_home", "run", "desktop-translation", "AIH Translation.app", "Contents", "Resources", "AppIcon.icns"),
	)
	for _, candidate := range candidates {
		raw, err := os.ReadFile(candidate)
		if err == nil && len(raw) > 0 {
			return raw
		}
	}
	return nil
}

func renderMacLumenInfoPlist(version string, hasIcon bool) []byte {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	b.WriteString("  <key>CFBundleDevelopmentRegion</key><string>zh_CN</string>\n")
	b.WriteString("  <key>CFBundleExecutable</key><string>" + macLumenExecutableName + "</string>\n")
	b.WriteString("  <key>CFBundleIdentifier</key><string>" + macLumenAppBundleID + "</string>\n")
	b.WriteString("  <key>CFBundleName</key><string>Paste Lumen</string>\n")
	b.WriteString("  <key>CFBundleDisplayName</key><string>Lumen</string>\n")
	b.WriteString("  <key>CFBundlePackageType</key><string>APPL</string>\n")
	b.WriteString("  <key>CFBundleShortVersionString</key><string>" + xmlText(version) + "</string>\n")
	b.WriteString("  <key>CFBundleVersion</key><string>1</string>\n")
	if hasIcon {
		b.WriteString("  <key>CFBundleIconFile</key><string>AppIcon.icns</string>\n")
	}
	b.WriteString("  <key>LSMinimumSystemVersion</key><string>13.0</string>\n")
	b.WriteString("  <key>NSHighResolutionCapable</key><true/>\n")
	b.WriteString("</dict>\n</plist>\n")
	return []byte(b.String())
}

func posixSingleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func renderMacLumenLauncherScript(aiHomeDir, translationBin string) []byte {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("set -eu\n")
	b.WriteString("AIH_HOME=\"${AIH_HOME:-" + posixSingleQuote(aiHomeDir) + "}\"\n")
	b.WriteString("if [ ! -d \"$AIH_HOME\" ] && [ -n \"${HOME:-}\" ]; then\n")
	b.WriteString("  AIH_HOME=\"$HOME/.ai_home\"\n")
	b.WriteString("fi\n")
	b.WriteString("for bin in \\\n")
	b.WriteString("  \"$AIH_HOME/apps/AI Home.app/Contents/MacOS/ai-home\" \\\n")
	b.WriteString("  \"${HOME:-}/.ai_home/apps/AI Home.app/Contents/MacOS/ai-home\" \\\n")
	b.WriteString("  \"$AIH_HOME/run/desktop-translation/AIH Translation.app/Contents/MacOS/aih-translation\" \\\n")
	b.WriteString("  \"${HOME:-}/.ai_home/run/desktop-translation/AIH Translation.app/Contents/MacOS/aih-translation\"")
	if strings.TrimSpace(translationBin) != "" {
		b.WriteString(" \\\n  " + posixSingleQuote(translationBin))
	}
	b.WriteString("; do\n")
	b.WriteString("  if [ -n \"$bin\" ] && [ -x \"$bin\" ]; then\n")
	b.WriteString("    nohup \"$bin\" --lumen >/dev/null 2>&1 </dev/null &\n")
	b.WriteString("    exit 0\n")
	b.WriteString("  fi\n")
	b.WriteString("done\n")
	b.WriteString("for cli in \\\n")
	b.WriteString("  \"${HOME:-}/.local/bin/aih\" \\\n")
	b.WriteString("  \"/usr/local/bin/aih\" \\\n")
	b.WriteString("  \"/opt/homebrew/bin/aih\"; do\n")
	b.WriteString("  if [ -x \"$cli\" ]; then\n")
	b.WriteString("    nohup \"$cli\" clip orbit --workspace >/dev/null 2>&1 </dev/null &\n")
	b.WriteString("    exit 0\n")
	b.WriteString("  fi\n")
	b.WriteString("done\n")
	b.WriteString("if command -v aih >/dev/null 2>&1; then\n")
	b.WriteString("  nohup aih clip orbit --workspace >/dev/null 2>&1 </dev/null &\n")
	b.WriteString("  exit 0\n")
	b.WriteString("fi\n")
	b.WriteString("exit 1\n")
	return []byte(b.String())
}
