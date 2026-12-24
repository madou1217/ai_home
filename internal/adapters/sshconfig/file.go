package sshconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Document 是 ~/.ssh/config 的一次快照：结构化 Host 视图 + 原文修订号。
type Document struct {
	path     string
	exists   bool
	raw      string
	revision string
	parsed   *config
}

// ConfigPath 返回主机的 ~/.ssh/config 路径；符号链接会跟随到真实文件，
// 保存时不会把用户的 dotfiles 软链替换成普通文件。
func ConfigPath(homeDir string) (string, error) {
	home := strings.TrimSpace(homeDir)
	if home == "" {
		return "", errors.New("主机家目录未知")
	}
	path := filepath.Join(home, ".ssh", "config")
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if target, evalErr := filepath.EvalSymlinks(path); evalErr == nil {
			return target, nil
		}
	}
	return path, nil
}

// Open 读取并解析当前 ~/.ssh/config（文件不存在视为空配置）。
func Open(homeDir string) (*Document, error) {
	path, err := ConfigPath(homeDir)
	if err != nil {
		return nil, err
	}
	document := &Document{path: path}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("读取 ~/.ssh/config 失败: %w", err)
		}
	} else {
		document.exists = true
		document.raw = string(raw)
	}
	document.parsed = parseRaw(document.raw)
	document.revision = RevisionOf(document.raw)
	return document, nil
}

// RevisionOf 返回配置内容的修订号（sha256）。
func RevisionOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func (document *Document) Path() string           { return document.path }
func (document *Document) Exists() bool           { return document.exists }
func (document *Document) Revision() string       { return document.revision }
func (document *Document) Hosts() []Host          { return document.parsed.hosts() }
func (document *Document) PreservedSections() int { return document.parsed.preservedSections() }
func (document *Document) Content() string        { return document.raw }

// Render 把提交的 Host 列表写回当前文档副本并返回新内容（不落盘）。
func (document *Document) Render(hosts []Host) (string, error) {
	normalized := NormalizeHosts(hosts)
	if err := ValidateHosts(normalized); err != nil {
		return "", err
	}
	return document.parsed.Render(normalized)
}

// Save 原子写入 ~/.ssh/config：新建 .ssh 目录用 0700，保留已有文件权限，
// 符号链接场景写入已解析的真实目标。返回新内容修订号。
func Save(homeDir, content string) (string, error) {
	path, err := ConfigPath(homeDir)
	if err != nil {
		return "", err
	}
	mode := os.FileMode(0o600)
	if info, statErr := os.Stat(path); statErr == nil {
		if !info.Mode().IsRegular() {
			return "", errors.New("~/.ssh/config 不是普通文件")
		}
		mode = info.Mode().Perm()
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建 ~/.ssh 目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".config.aih-tmp-*")
	if err != nil {
		return "", fmt.Errorf("创建临时配置文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.WriteString(content); err != nil {
		cleanup()
		return "", fmt.Errorf("写入临时配置文件失败: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return "", fmt.Errorf("设置配置文件权限失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return "", fmt.Errorf("同步配置文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("关闭临时配置文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("替换 ~/.ssh/config 失败: %w", err)
	}
	return RevisionOf(content), nil
}
