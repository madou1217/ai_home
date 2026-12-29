package legacy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
)

// ClaudeTranscriptCache is scoped to one project-list handler, never to the
// permission lookup. No messages, history overrides or project lists are kept.
type ClaudeTranscriptCache struct {
	mu      sync.Mutex
	entries map[string]claudeTranscript
}

type claudeTranscript struct {
	info          os.FileInfo
	title, cwd    string
	missingCwd    string
	sawMainThread bool
}

func (cache *ClaudeTranscriptCache) read(path string) claudeTranscript {
	// Reopen even on hits: a permission change or replacement must be observed.
	file, err := regularnativefile.OpenReader(path)
	if err != nil {
		return claudeTranscript{title: UnnamedTitle}
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return claudeTranscript{title: UnnamedTitle}
	}
	if cache != nil {
		cache.mu.Lock()
		entry, ok := cache.entries[path]
		cache.mu.Unlock()
		if ok && os.SameFile(entry.info, info) && entry.info.Size() == info.Size() &&
			entry.info.Mode() == info.Mode() && entry.info.ModTime().Equal(info.ModTime()) &&
			sameClaudeChangeTime(entry.info, info) && entry.validCwd() {
			return entry
		}
	}
	entry, reusable := scanClaudeSession(file)
	entry.info = info
	aiTitle, err := readClaudeAITitle(file, info.Size())
	if aiTitle != "" {
		entry.title = aiTitle
	}
	if cache != nil && reusable && err == nil && regularnativefile.Verify(file, info, regularnativefile.Options{}) == nil {
		cache.store(path, entry)
	}
	return entry
}

// ReadClaudeSessionTitle 只解析一个 transcript 文件的标题，不读取整个项目或 history.jsonl。
func ReadClaudeSessionTitle(filePath string) string {
	file, err := regularnativefile.OpenReader(filePath)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	entry, _ := scanClaudeSession(file)
	title := entry.title
	if aiTitle, err := readClaudeAITitle(file, info.Size()); err == nil && aiTitle != "" {
		title = aiTitle
	}
	if title == "" || title == warmupTitle || title == UnnamedTitle {
		return ""
	}
	return title
}

// If a previously deleted cwd appears it can change both path and title:
// the reader stops when it has found a title and an existing directory.
func (entry claudeTranscript) validCwd() bool {
	if entry.missingCwd != "" && isDirectory(entry.missingCwd) {
		return false
	}
	return entry.cwd == "" || entry.cwd == entry.missingCwd || isDirectory(entry.cwd)
}

func (cache *ClaudeTranscriptCache) store(path string, entry claudeTranscript) {
	const limit = 2048
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.entries == nil {
		cache.entries = make(map[string]claudeTranscript)
	}
	if _, ok := cache.entries[path]; !ok && len(cache.entries) >= limit {
		// Don't evict in scan order: FIFO misses every time on a limit+1 directory.
		for victim := range cache.entries {
			delete(cache.entries, victim)
			break
		}
	}
	cache.entries[path] = entry
}

// scanClaudeSession 复刻 Node：16KB 头内逐行解析，取第一条主线程 user 文本作为标题。
// cwd 优先取真实存在的目录；全都已删除时保留第一个绝对 cwd，作为精确历史路径。
func scanClaudeSession(file *os.File) (claudeTranscript, bool) {
	var title string
	var sawMainThread bool
	var existingCwd, fallbackCwd string
	reusable := true
	reader := bufio.NewReaderSize(io.LimitReader(file, claudeMetaMaxBytes), 32*1024)
	for {
		line, readErr := reader.ReadString('\n')
		if readErr != nil && readErr != io.EOF {
			reusable = false
		}
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			var record claudeRecord
			if json.Unmarshal([]byte(trimmed), &record) == nil {
				// 先找存在的目录；找不到时再退回第一个绝对 cwd。后者可能已删除，
				// 但仍是当时的事实，比按 sanitized 目录名猜测准确。
				if record.Cwd != "" && filepath.IsAbs(record.Cwd) {
					cleaned := filepath.Clean(record.Cwd)
					if isDirectory(cleaned) {
						if existingCwd == "" {
							existingCwd = cleaned
						}
					} else if fallbackCwd == "" {
						fallbackCwd = cleaned
					} else if fallbackCwd != cleaned {
						// Only retain one negative directory dependency per file.
						reusable = false
					}
				}
				if !record.IsSidechain {
					sawMainThread = true
					// isMeta 是 CLI 自己写入的恢复/上下文记录，不是用户输入；
					// 把它当标题会让一批会话共用同一句合成文本。
					if record.Type == "user" && !record.IsMeta && record.Message != nil {
						if text := contentText(record.Message.Content); text != "" && !skipClaudeTitle(text) {
							title = truncateTitle(text)
						}
					}
				}
			}
		}
		// 标题已拿到时仍要继续找存在的 cwd；只有两者都拿到才提前结束。
		if (title != "" && existingCwd != "") || readErr != nil {
			break
		}
	}
	if title == "" {
		title = UnnamedTitle
	}
	// Conflicting observations of the same directory during a scan are
	// not a stable negative dependency (e.g. a concurrent rename).
	if existingCwd != "" && existingCwd == fallbackCwd {
		reusable = false
	}
	cwd := existingCwd
	if cwd == "" {
		cwd = fallbackCwd
	}
	return claudeTranscript{title: title, cwd: cwd, sawMainThread: sawMainThread, missingCwd: fallbackCwd}, reusable
}

// readClaudeAITitle 读取 Claude 自己生成的 session name。
// ai-title 记录写在 transcript 尾部（通常最后几十 KB），只读尾窗口并取最后一条。
func readClaudeAITitle(file *os.File, size int64) (string, error) {
	const tailBytes = 64 * 1024
	start := max(size-tailBytes, 0)
	raw := make([]byte, size-start)
	if _, err := file.ReadAt(raw, start); err != nil {
		return "", err
	}
	lines := bytes.Split(raw, []byte("\n"))
	if start > 0 && len(lines) > 1 {
		lines = lines[1:]
	}
	const marker = `"type":"ai-title"`
	title := ""
	for _, line := range lines {
		if !bytes.Contains(line, []byte(marker)) {
			continue
		}
		var record struct {
			AITitle string `json:"aiTitle"`
		}
		if json.Unmarshal(line, &record) == nil {
			if value := strings.TrimSpace(record.AITitle); value != "" {
				title = value
			}
		}
	}
	return truncateTitle(title), nil
}
