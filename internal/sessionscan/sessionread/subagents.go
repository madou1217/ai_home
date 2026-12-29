package sessionread

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/sessionscan/codebuddy"
)

const (
	// subagentActiveWindow bounds how long a subagent transcript with a
	// non-terminal tail may still be considered running. Subagents that died
	// without writing a final record stop counting once they go quiet.
	subagentActiveWindow = 10 * time.Minute
	subagentTailBytes    = 128 * 1024
	codexTailBytes       = 256 * 1024
	maxSubagentFilesScan = 128
)

type subagentTailRecord struct {
	Type       string          `json:"type"`
	Role       string          `json:"role"`
	Status     string          `json:"status"`
	TaskStatus string          `json:"taskStatus"`
	Content    json.RawMessage `json:"content"`
	Message    struct {
		StopReason string          `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
	} `json:"message"`
}

// ActiveSubagentCount counts subagents that are still running for one native
// session by reading their on-disk transcripts. It needs no hook registration
// and works for already-running sessions across account projections.
func ActiveSubagentCount(ctx context.Context, opts Options, provider, sessionID string, now time.Time) int {
	if ctx == nil || ctx.Err() != nil {
		return 0
	}
	norm := NormalizeProvider(provider)
	sid := strings.TrimSpace(sessionID)
	if sid == "" || !IsSafePathSegment(sid) {
		return 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	homes := subagentSearchHomes(opts, norm)
	if len(homes) == 0 {
		return 0
	}
	switch {
	case IsCodebuddyFamilyProvider(norm):
		return activeTranscriptSubagents(ctx, homes, now, func(home string) string {
			path, ok := codebuddy.SessionFilePath(home, norm, sid)
			if !ok {
				return ""
			}
			return path
		})
	case norm == "claude":
		return activeTranscriptSubagents(ctx, homes, now, func(home string) string {
			return ResolveClaudeSessionPath(home, sid, "")
		})
	case norm == "codex":
		return activeCodexSubagents(ctx, homes, sid, now)
	}
	return 0
}

func subagentSearchHomes(opts Options, normProvider string) []string {
	candidates := []string{strings.TrimSpace(opts.HostHomeDir)}
	if aiHome := strings.TrimSpace(opts.AIHomeDir); aiHome != "" {
		if ref := strings.TrimSpace(opts.AccountRef); ref != "" {
			candidates = append(candidates, ResolveAccountRuntimeDir(aiHome, normProvider, ref))
		}
	}
	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, home := range candidates {
		home = strings.TrimSpace(home)
		if home == "" {
			continue
		}
		key := filepath.Clean(home)
		if resolved, err := filepath.EvalSymlinks(home); err == nil {
			key = resolved
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, home)
	}
	return out
}

func activeTranscriptSubagents(ctx context.Context, homes []string, now time.Time, locate func(home string) string) int {
	subDirs := make(map[string]string)
	for _, home := range homes {
		if ctx.Err() != nil {
			return 0
		}
		transcript := locate(home)
		if transcript == "" {
			continue
		}
		dir := strings.TrimSuffix(transcript, ".jsonl") + "/subagents"
		key := filepath.Clean(dir)
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			key = resolved
		}
		subDirs[key] = dir
	}

	type candidate struct {
		path  string
		mtime time.Time
	}
	active := make(map[string]bool)
	for _, dir := range subDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		files := make([]candidate, 0, len(entries))
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".jsonl") || strings.HasPrefix(name, ".") {
				continue
			}
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() || !withinSubagentActiveWindow(info.ModTime(), now) {
				continue
			}
			files = append(files, candidate{path: filepath.Join(dir, name), mtime: info.ModTime()})
		}
		sort.Slice(files, func(i, j int) bool { return files[i].mtime.After(files[j].mtime) })
		if len(files) > maxSubagentFilesScan {
			files = files[:maxSubagentFilesScan]
		}
		for idx, file := range files {
			if idx%16 == 0 && ctx.Err() != nil {
				return len(active)
			}
			if subagentTranscriptFinished(file.path) {
				continue
			}
			active[filepath.Base(file.path)] = true
		}
	}
	return len(active)
}

func withinSubagentActiveWindow(mtime, now time.Time) bool {
	if mtime.After(now.Add(2 * time.Minute)) {
		return false
	}
	return now.Sub(mtime) <= subagentActiveWindow
}

func subagentTranscriptFinished(path string) bool {
	metaPath := strings.TrimSuffix(path, ".jsonl") + ".meta.json"
	if metaRaw, err := readSubagentSmallFile(metaPath, 64*1024); err == nil && len(metaRaw) > 0 {
		var meta map[string]any
		if json.Unmarshal(metaRaw, &meta) == nil {
			if finished, ok := meta["finished"].(bool); ok && finished {
				return true
			}
		}
	}

	tail, offset, ok := readSubagentTail(path, subagentTailBytes)
	if !ok || len(tail) == 0 {
		return false
	}
	lines := bytes.Split(tail, []byte{byte(10)})
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 || (i == 0 && offset > 0) {
			continue
		}
		var rec subagentTailRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		switch rec.Type {
		case "session-meta", "summary", "file-history-snapshot":
			continue
		case "turn-metrics", "result":
			return true
		case "message":
			if strings.EqualFold(rec.Role, "assistant") && strings.EqualFold(rec.Status, "completed") && !subagentContentHasToolUse(rec.Content) {
				return true
			}
		case "assistant":
			if rec.Message.StopReason != "" && rec.Message.StopReason != "tool_use" {
				return true
			}
		}
		// First non-metadata record is not a final answer: subagent is mid-turn.
		return false
	}
	// Tail held only metadata lines; mtime already confirmed recent activity.
	return false
}

func subagentContentHasToolUse(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	isToolType := func(t string) bool {
		t = strings.ToLower(t)
		return strings.Contains(t, "tool_use") || strings.Contains(t, "tool_call") || t == "function_call"
	}
	if trimmed[0] == '[' {
		var items []struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(trimmed, &items) != nil {
			return false
		}
		for _, item := range items {
			if isToolType(item.Type) {
				return true
			}
		}
		return false
	}
	var single struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(trimmed, &single) == nil {
		return isToolType(single.Type)
	}
	return false
}

func activeCodexSubagents(ctx context.Context, homes []string, sessionID string, now time.Time) int {
	codexDirs := make([]string, 0, len(homes))
	for _, home := range homes {
		codexDirs = append(codexDirs, filepath.Join(home, providerroot.ConfigDir("codex")))
	}
	readCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()

	paths := make(map[string]string)
	for _, codexDir := range codexDirs {
		if readCtx.Err() != nil {
			break
		}
		descriptors := readCodexChildThreadDescriptors(readCtx, codexDir, sessionID)
		for _, desc := range descriptors {
			if readCtx.Err() != nil {
				break
			}
			rollout := ""
			for _, dbPath := range ListCodexStateDBPaths(codexDir) {
				rollout = resolveCodexPathFromStateDB(readCtx, codexDir, dbPath, desc.SessionID)
				if rollout != "" {
					break
				}
			}
			if rollout == "" {
				continue
			}
			key := filepath.Clean(rollout)
			if resolved, err := filepath.EvalSymlinks(rollout); err == nil {
				key = resolved
			}
			paths[key] = rollout
		}
	}

	running := 0
	for _, path := range paths {
		if running >= maxSubagentFilesScan {
			break
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || !withinSubagentActiveWindow(info.ModTime(), now) {
			continue
		}
		if codexSubagentRolloutActive(path) {
			running++
		}
	}
	return running
}

func codexSubagentRolloutActive(path string) bool {
	tail, offset, ok := readSubagentTail(path, codexTailBytes)
	if !ok || len(tail) == 0 {
		return false
	}
	lines := bytes.Split(tail, []byte{byte(10)})
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 || (i == 0 && offset > 0) {
			continue
		}
		var rec struct {
			Type    string `json:"type"`
			Payload struct {
				Type string `json:"type"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		switch rec.Payload.Type {
		case "task_started":
			return true
		case "task_complete", "turn_aborted", "turn_failed", "turn_completed":
			return false
		}
	}
	// Buffer saturated with non-boundary activity (or a tiny freshly created
	// rollout before its first boundary): mtime already confirmed recent writes.
	return true
}

func readSubagentTail(path string, maxBytes int64) ([]byte, int64, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, 0, false
	}
	size := info.Size()
	if size <= 0 {
		return nil, 0, true
	}
	offset := int64(0)
	if size > maxBytes {
		offset = size - maxBytes
	}
	buf := make([]byte, size-offset)
	if _, err := f.ReadAt(buf, offset); err != nil && err != io.EOF {
		return nil, 0, false
	}
	return buf, offset, true
}

func readSubagentSmallFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxBytes))
}
