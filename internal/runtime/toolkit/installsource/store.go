// Package installsource stores the installation chosen on this host for each
// Toolkit app. CLI startup and the management API read the same selection.
package installsource

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/distributionupdate/platform"
)

// Instance records which installer produced an otherwise ambiguous host path.
type Instance struct {
	Method   string `json:"method"`
	Path     string `json:"path"`
	Resolved string `json:"resolved"`
}

type Choice struct {
	Instances []Instance `json:"instances,omitempty"`
	Method    string     `json:"method"`
	Path      string     `json:"path,omitempty"`
	Resolved  string     `json:"resolved,omitempty"`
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
	real, err := filepath.EvalSymlinks(c.Path)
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
	return &choice, nil
}

// Acquire serializes selection changes and lifecycle mutations across the UI
// server and CLI. A running operation owns only this app on this host.
func Acquire(home, provider, kind string) (func(), error) {
	path, err := recordPath(home, provider, kind)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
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
	if !validChoice(choice) {
		return errors.New("invalid toolkit install source")
	}
	path, err := recordPath(home, provider, kind)
	if err != nil {
		return err
	}
	if choice.Path != "" {
		choice.Resolved, err = filepath.EvalSymlinks(choice.Path)
		if err != nil {
			return err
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
