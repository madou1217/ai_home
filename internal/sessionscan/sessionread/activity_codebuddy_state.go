package sessionread

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const codebuddyStateLogTailBytes = 512 << 10
const codebuddyStateLogMaxAge = 30 * time.Minute

var (
	codebuddyStateDateRe   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	codebuddyStateLineMark = "[SessionRunStateMachine] transition |"
)

// codebuddyRunState is the deterministic run-state the CodeBuddy CLI exports in
// its local log ("waiting for model" / "streaming" / ...). The TUI prefixes it
// with a random decorative gerund that rotates every 5s; the state itself is
// what actually describes the current work.
type codebuddyRunState struct {
	State string
	Since time.Time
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
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return codebuddyRunState{}, false
	}
	raw, err := readFileTail(path, codebuddyStateLogTailBytes)
	if err != nil || len(raw) == 0 {
		return codebuddyRunState{}, false
	}
	lines := strings.Split(string(raw), "\n")
	if info.Size() > codebuddyStateLogTailBytes && len(lines) > 1 {
		// The tail window may start mid-line; drop the partial first line.
		lines = lines[1:]
	}
	best := codebuddyRunState{}
	for _, line := range lines {
		idx := strings.Index(line, codebuddyStateLineMark)
		if idx < 0 {
			continue
		}
		fields := parseCodebuddyStateFields(line[idx+len(codebuddyStateLineMark):])
		if fields["sessionId"] != sessionID || fields["to"] == "" {
			continue
		}
		since := parseCodebuddyStateLogTime(line[:idx])
		if !since.IsZero() && !best.Since.IsZero() && since.Before(best.Since) {
			continue
		}
		best = codebuddyRunState{State: fields["to"], Since: since}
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
// only uses the live run-state label to replace the generic "思考中" placeholder
// while the model is being awaited/streamed.
func mergeCodebuddyLiveState(ctx context.Context, opts Options, provider, sessionID string, transcript Activity) Activity {
	if transcript.Active && transcript.Kind != "thinking" {
		return transcript
	}
	state, ok := readCodebuddyRunState(ctx, opts, provider, sessionID)
	if !ok {
		return transcript
	}
	if live, active := codebuddyRunStateActivity(state); active {
		return live
	}
	return transcript
}
