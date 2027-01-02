package sessionread

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// codebuddyStateLogTailBytes is the fast-path window. Compaction runs quietly
// for many minutes (COMPACT_STARTED -> COMPACT_ENDED/FAILED can take 20m) while
// other sessions keep appending megabytes to the shared project log, pushing
// the last transition for this session well past a 512KB tail. When the fast
// window finds no transition for the session we fall back to 16MB, which covers
// an entire rotated CodeBuddy .log file (~10MB).
const codebuddyStateLogTailBytes = 2 << 20
const codebuddyStateLogFullTailBytes = 16 << 20
const codebuddyStateLogMaxAge = 30 * time.Minute

var (
	codebuddyStateDateRe     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	codebuddyStateLineMark   = "[SessionRunStateMachine] transition |"
	codebuddyStateLineMarker = []byte(codebuddyStateLineMark)
)

// codebuddyRunState is the deterministic run-state the CodeBuddy CLI exports in
// its local log ("waiting for model" / "streaming" / ...). The TUI prefixes it
// with a random decorative gerund that rotates every 5s; the state itself is
// what actually describes the current work.
type codebuddyRunState struct {
	State     string
	Lifecycle string
	Busy      bool
	Since     time.Time
}

// CodebuddyLiveRunState is the exported snapshot of CodeBuddy's run-state
// machine from its local logs (used by stall detection to tell model waiting
// apart from tool execution or context compaction).
type CodebuddyLiveRunState struct {
	State     string
	Lifecycle string
	Busy      bool
	Since     time.Time
}

// ReadCodebuddyLiveRunState returns the latest run-state transition for sid.
func ReadCodebuddyLiveRunState(ctx context.Context, opts Options, provider, sessionID string) (CodebuddyLiveRunState, bool) {
	state, ok := readCodebuddyRunState(ctx, opts, provider, sessionID)
	if !ok {
		return CodebuddyLiveRunState{}, false
	}
	return CodebuddyLiveRunState{
		State: state.State, Lifecycle: state.Lifecycle, Busy: state.Busy, Since: state.Since,
	}, true
}

func readCodebuddyRunState(ctx context.Context, opts Options, provider, sessionID string) (codebuddyRunState, bool) {
	sid := strings.TrimSpace(sessionID)
	hostHome := strings.TrimSpace(opts.HostHomeDir)
	if sid == "" || hostHome == "" {
		return codebuddyRunState{}, false
	}
	now := time.Now()
	best := codebuddyRunState{}
	seenRoot := map[string]bool{}
	for _, dirName := range resolveCodebuddyConfigDirNames(provider) {
		if ctx != nil && ctx.Err() != nil {
			return codebuddyRunState{}, false
		}
		logsRoot := filepath.Join(hostHome, dirName, "logs")
		realRoot, err := filepath.EvalSymlinks(logsRoot)
		if err != nil || seenRoot[realRoot] {
			continue
		}
		seenRoot[realRoot] = true
		for _, candidate := range recentCodebuddyStateLogFiles(logsRoot, now) {
			state, ok := scanCodebuddyStateLog(candidate, sid)
			if ok && (best.State == "" || state.Since.After(best.Since)) {
				best = state
			}
		}
	}
	if best.State == "" {
		return codebuddyRunState{}, false
	}
	return best, true
}

func recentCodebuddyStateLogFiles(logsRoot string, now time.Time) []string {
	entries, err := os.ReadDir(logsRoot)
	if err != nil {
		return nil
	}
	dates := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && codebuddyStateDateRe.MatchString(entry.Name()) {
			dates = append(dates, entry.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dates)))
	if len(dates) > 2 {
		dates = dates[:2]
	}
	var files []string
	for _, date := range dates {
		dayDir := filepath.Join(logsRoot, date)
		dayEntries, err := os.ReadDir(dayDir)
		if err != nil {
			continue
		}
		for _, entry := range dayEntries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".log") || strings.HasSuffix(name, ".old.log") {
				continue
			}
			info, err := entry.Info()
			if err != nil || now.Sub(info.ModTime()) > codebuddyStateLogMaxAge {
				continue
			}
			files = append(files, filepath.Join(dayDir, name))
		}
	}
	return files
}

func scanCodebuddyStateLog(path, sessionID string) (codebuddyRunState, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || sessionID == "" {
		return codebuddyRunState{}, false
	}
	sid := []byte(sessionID)
	for _, maxBytes := range []int64{codebuddyStateLogTailBytes, codebuddyStateLogFullTailBytes} {
		state, ok := scanCodebuddyStateLogTail(path, info.Size(), maxBytes, sid)
		if ok || info.Size() <= maxBytes {
			return state, ok
		}
	}
	return codebuddyRunState{}, false
}

func scanCodebuddyStateLogTail(path string, size, maxBytes int64, sid []byte) (codebuddyRunState, bool) {
	if maxBytes <= 0 {
		return codebuddyRunState{}, false
	}
	raw, err := readFileTail(path, maxBytes)
	if err != nil || len(raw) == 0 {
		return codebuddyRunState{}, false
	}
	lines := bytes.Split(raw, []byte{'\n'})
	if size > maxBytes && len(lines) > 1 {
		// The tail window may start mid-line; drop the partial first line.
		lines = lines[1:]
	}
	best := codebuddyRunState{}
	for _, line := range lines {
		if !bytes.Contains(line, sid) {
			continue
		}
		idx := bytes.Index(line, codebuddyStateLineMarker)
		if idx < 0 {
			continue
		}
		fields := parseCodebuddyStateFields(string(line[idx+len(codebuddyStateLineMarker):]))
		if fields["sessionId"] != string(sid) || fields["to"] == "" {
			continue
		}
		since := parseCodebuddyStateLogTime(string(line[:idx]))
		if !since.IsZero() && !best.Since.IsZero() && since.Before(best.Since) {
			continue
		}
		best = codebuddyRunState{
			State:     fields["to"],
			Lifecycle: fields["lifecycle"],
			Busy:      fields["busy"] == "true",
			Since:     since,
		}
	}
	if best.State == "" {
		return codebuddyRunState{}, false
	}
	return best, true
}

func parseCodebuddyStateFields(rest string) map[string]string {
	fields := map[string]string{}
	for _, part := range strings.Split(rest, " | ") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		fields[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	return fields
}

func parseCodebuddyStateLogTime(prefix string) time.Time {
	start := strings.IndexByte(prefix, '[')
	if start < 0 {
		return time.Time{}
	}
	rest := prefix[start+1:]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return time.Time{}
	}
	stamp := strings.TrimSpace(rest[:end])
	for _, layout := range []string{"1/2/2006, 3:04:05 PM.000", "1/2/2006, 3:04:05 PM"} {
		if parsed, err := time.ParseInLocation(layout, stamp, time.Local); err == nil {
			return parsed
		}
	}
	return time.Time{}
}

func codebuddyRunStateActivity(state codebuddyRunState) (Activity, bool) {
	var kind, text string
	switch state.State {
	case "preparing":
		kind, text = "waiting", "准备请求"
	case "pending":
		kind, text = "waiting", "等待调度"
	case "agent_running":
		kind, text = "waiting", "准备推理"
	case "model_requesting":
		kind, text = "waiting", "等待模型响应"
	case "model_streaming":
		kind, text = "streaming", "模型输出中"
	case "compacting":
		kind, text = "compacting", "压缩上下文中"
	default:
		return Activity{}, false
	}
	return Activity{Active: true, Kind: kind, Text: text, Since: state.Since}, true
}

// mergeCodebuddyLiveState keeps concrete transcript activity (a running tool
// or the latest reasoning summary, mirroring Codex reasoning summaries) and
// uses the live run-state label to replace generic thinking/streaming labels.
// Context compaction is the exception: transcript records do not advance while
// compacting, so pre-compact tool/reasoning records are stale and must not hide
// the live compacting state.
func mergeCodebuddyLiveState(ctx context.Context, opts Options, provider, sessionID string, transcript Activity) Activity {
	state, ok := readCodebuddyRunState(ctx, opts, provider, sessionID)
	if ok && state.State == "compacting" {
		if live, active := codebuddyRunStateActivity(state); active {
			return live
		}
	}
	if transcript.Active && transcript.Kind != "thinking" {
		return transcript
	}
	if ok {
		if live, active := codebuddyRunStateActivity(state); active {
			return live
		}
	}
	return transcript
}
