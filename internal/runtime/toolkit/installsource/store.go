// Package installsource stores the installation chosen on this host for each
// Toolkit app. CLI startup and the management API read the same selection.
package installsource

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/madou1217/ai_home/internal/runtime/installpath"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
	"github.com/madou1217/ai_home/internal/runtime/distributionupdate/platform"
)

// Instance records which installer produced an otherwise ambiguous host path.
type Instance struct {
	Method   string `json:"method"`
	Path     string `json:"path"`
	Resolved string `json:"resolved"`
}

type Choice struct {
	RetireLegacyCodex bool       `json:"retireLegacyCodex,omitempty"`
	Instances         []Instance `json:"instances,omitempty"`
	Method            string     `json:"method"`
	Path              string     `json:"path,omitempty"`
	Resolved          string     `json:"resolved,omitempty"`
}

var ErrBusy = errors.New("安装来源正在使用，请等当前操作结束")

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,79}$`)

func recordPath(home, provider, kind string) (string, error) {
	if !namePattern.MatchString(provider) || kind != "cli" && kind != "desktop" {
		return "", errors.New("invalid toolkit app")
	}
	if home == "" {
		home = os.Getenv("AIH_HOST_HOME")
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if !filepath.IsAbs(home) {
		return "", errors.New("toolkit host home must be absolute")
	}
	dir := filepath.Join(home, ".local", "share", "aih-cli")
	if runtime.GOOS == "windows" {
		dir = filepath.Join(home, "AppData", "Local", "aih-cli")
	}
	return filepath.Join(dir, "toolkit", "install-sources", kind+"-"+provider+".json"), nil
}

func validChoice(c Choice) bool {
	return namePattern.MatchString(c.Method) && (c.Path == "" || filepath.IsAbs(c.Path) && !strings.ContainsRune(c.Path, 0))
}

// ExistingPath rejects missing paths and a launcher symlink retargeted to a
// different installation. A verified Toolkit update refreshes its identity.
func (c Choice) ExistingPath() (string, error) {
	if c.Path == "" {
		return "", fmt.Errorf("安装来源 %s 尚未选定已安装实例", c.Method)
	}
	if c.Method == "official" {
		if payload, recognized := codexruntime.ResolveStandaloneSelection(c.Path, c.Resolved); recognized {
			if payload == "" {
				return "", fmt.Errorf("所选 Codex 官方入口失效，请重新扫描并选择")
			}
			return c.Path, nil
		}
	}
	real, err := installpath.Resolve(c.Path)
	if err != nil {
		return "", err
	}
	if c.Resolved != "" && real != c.Resolved && !(runtime.GOOS == "windows" && strings.EqualFold(real, c.Resolved)) {
		return "", fmt.Errorf("安装入口 %s 已指向其他实例，请重新扫描并选择", c.Path)
	}
	return c.Path, nil
}

func Read(home, provider, kind string) (*Choice, error) {
	path, err := recordPath(home, provider, kind)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 131073))
	if err != nil {
		return nil, err
	}
	var choice Choice
	if len(data) > 131072 || json.Unmarshal(data, &choice) != nil || !validChoice(choice) {
		return nil, fmt.Errorf("%s 的安装来源记录无效，请重新选择安装来源", provider)
	}
	if provider == "codex" && kind == "cli" {
		// Earlier records treated the private npm staging prefix as a different
		// distributor. Resolve its verified receipt without changing the filesystem.
		if choice.Method == "aih-npm" {
			current, _, readErr := codexruntime.Current(home)
			if readErr != nil {
				return nil, readErr
			}
			choice.Method, choice.Path, choice.Resolved = "npm", current, current
		}
		if runtime.GOOS == "windows" && choice.Method == "manual" && strings.EqualFold(filepath.Base(choice.Path), "codex.exe") && strings.EqualFold(filepath.Base(filepath.Dir(choice.Path)), "bin") {
			if target, shim := installpath.ChocolateyShimTarget(choice.Path); shim {
				root := os.Getenv("ChocolateyInstall")
				if root == "" {
					root = filepath.Join(os.Getenv("ProgramData"), "chocolatey")
				}
				// A changed manager root or orphan shim cannot authorize launch or update.
				alias := choice.Path
				active, activeErr := choice.ExistingPath()
				choice.Path, choice.Resolved = "", ""
				if activeErr == nil && strings.EqualFold(filepath.Dir(active), filepath.Join(root, "bin")) {
					if entry := installpath.ChocolateyCodexPackage(root, target); entry != "" {
						if real, err := installpath.Resolve(entry); err == nil {
							choice.Method, choice.Path, choice.Resolved = "choco", entry, real
						}
					}
				}
				kept := choice.Instances[:0]
				for _, item := range choice.Instances {
					if !strings.EqualFold(item.Path, alias) && !(choice.Method == "choco" && item.Method == "choco") {
						kept = append(kept, item)
					}
				}
				choice.Instances = kept
				if choice.Path != "" {
					choice.Instances = append(kept, Instance{Method: "choco", Path: choice.Path, Resolved: choice.Resolved})
				}
			}
		}
		if choice.Method == "winget" {
			choice.Path = canonicalWinGetCodexPath(choice.Path, choice.Resolved)
		}
		if CodexBackupPath(choice.Path) || CodexBackupPath(choice.Resolved) {
			choice.Path, choice.Resolved = "", ""
		}
		kept := choice.Instances[:0]
		for _, item := range choice.Instances {
			if item.Method == "aih-npm" {
				item.Method = "npm"
			}
			if item.Method == "winget" {
				item.Path = canonicalWinGetCodexPath(item.Path, item.Resolved)
			}
			if !CodexBackupPath(item.Path) && !CodexBackupPath(item.Resolved) {
				kept = append(kept, item)
			}
		}
		choice.Instances = kept
	}
	return &choice, nil
}

// CodexBackupPath identifies files reserved by the AIH compatibility hook.
// A backup can be used to repair its original entry, never as a Toolkit source.
func CodexBackupPath(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	return strings.HasSuffix(name, ".aih-original") || strings.Contains(name, ".aih-original.")
}

// LockProvider normalizes providers that share a single host CLI binary onto
// one mutual-exclusion lock so concurrent install/update jobs never overwrite
// each other (e.g. codebuddy & codebuddycn both target ~/.local/bin/codebuddy).
func LockProvider(provider, kind string) string {
	normProvider := strings.ToLower(strings.TrimSpace(provider))
	normKind := strings.ToLower(strings.TrimSpace(kind))
	if normKind == "cli" {
		switch normProvider {
		case "codebuddy", "codebuddycn", "workbuddy", "workbuddycn":
			return "codebuddy-family"
		}
	}
	return normProvider
}

// LockKey returns the in-process mutual-exclusion key for a provider/kind pair.
func LockKey(provider, kind string) string {
	return strings.ToLower(strings.TrimSpace(kind)) + ":" + LockProvider(provider, kind)
}

// Acquire serializes selection changes and lifecycle mutations across the UI
// server and CLI. Providers sharing one host CLI binary contend on one lock.
func Acquire(home, provider, kind string) (func(), error) {
	if _, err := recordPath(home, provider, kind); err != nil {
		return nil, err
	}
	lockRecord, err := recordPath(home, LockProvider(provider, kind), kind)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(lockRecord), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockRecord+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = platform.Lock(f); err != nil {
		f.Close()
		if platform.Contended(err) {
			return nil, fmt.Errorf("%s: %w", provider, ErrBusy)
		}
		return nil, err
	}
	return func() { platform.Unlock(f); f.Close() }, nil
}

// Write must be called under Acquire. Each app has its own atomic record.
func Write(home, provider, kind string, choice Choice) error {
	if provider == "codex" && kind == "cli" && (choice.Method == "aih-npm" || CodexBackupPath(choice.Path) || CodexBackupPath(choice.Resolved)) {
		return errors.New("Codex 安装来源必须使用发行方式和正式入口")
	}
	if !validChoice(choice) {
		return errors.New("invalid toolkit install source")
	}
	path, err := recordPath(home, provider, kind)
	if err != nil {
		return err
	}
	if choice.Path != "" {
		choice.Resolved, err = installpath.Resolve(choice.Path)
		if err != nil {
			return err
		}
		if provider == "codex" && kind == "cli" {
			if CodexBackupPath(choice.Resolved) {
				return errors.New("Codex 备份不能作为安装入口")
			}
			if choice.Method == "official" {
				if payload, recognized := codexruntime.ResolveStandaloneSelection(choice.Path, ""); recognized {
					if payload == "" {
						return errors.New("Codex 官方入口未通过本机发布清单校验")
					}
					choice.Resolved = payload
				}
			}
		}
	}
	data, err := json.Marshal(choice)
	if err != nil {
		return err
	}
	if len(data) > 131072 {
		return errors.New("toolkit source record exceeds maximum size")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".source-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
