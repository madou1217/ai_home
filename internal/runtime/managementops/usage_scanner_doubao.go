package managementops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/runtime/mackeychain"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

const (
	doubaoSessionUsageSourceKind = "native_doubao_session_estimated"
	doubaoScanListLimit          = 50
	doubaoScanListTimeout        = 15 * time.Second
	doubaoScanExportTimeout      = 10 * time.Second
)

type doubaoSessionListEnvelope struct {
	Type    string `json:"type"`
	IsError bool   `json:"is_error"`
	Result  struct {
		Type     string `json:"type"`
		Sessions []struct {
			SessionID string `json:"session_id"`
			Title     string `json:"title"`
			UpdatedAt string `json:"updated_at"`
			CWD       string `json:"cwd"`
		} `json:"sessions"`
	} `json:"result"`
}

type doubaoExportedTurn struct {
	Query    string `json:"query"`
	Response string `json:"response"`
}

// scanDoubaoProvider 增量扫描各豆包账号隔离投影下的官方 doubao-cli 会话，
// 按 `session_id + updated_at` 跳过未变更会话，将本地直连对话估算写入 UsageStore。
func scanDoubaoProvider(ctx context.Context, store *UsageStore, aiHomeDir string) providerScanCounters {
	if store == nil || strings.TrimSpace(aiHomeDir) == "" {
		return providerScanCounters{}
	}
	binaryPath, err := providercli.ResolveBinary("doubao", "doubao")
	if err != nil || strings.TrimSpace(binaryPath) == "" {
		return providerScanCounters{Reason: "doubao_cli_unavailable"}
	}
	projRoot := filepath.Join(strings.TrimSpace(aiHomeDir), "run", "auth-projections", "doubao")
	entries, err := os.ReadDir(projRoot)
	if err != nil {
		return providerScanCounters{}
	}
	accountDirs := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "acct_") {
			continue
		}
		dir := filepath.Join(projRoot, entry.Name())
		accountFile := filepath.Join(dir, "Library", "Application Support", "doubao_cli", "doubao-cli-pc-login", "account")
		if info, statErr := os.Stat(accountFile); statErr == nil && info.Mode().IsRegular() && info.Size() > 0 {
			accountDirs = append(accountDirs, dir)
		}
	}
	sort.Strings(accountDirs)
	if len(accountDirs) == 0 {
		return providerScanCounters{}
	}

	kcSvc := mackeychain.NewDefaultService()
	hostHomeDir := mackeychain.RealOSHomeDir()
	counters := providerScanCounters{}

	for _, dir := range accountDirs {
		if ctx.Err() != nil {
			break
		}
		accountRef := filepath.Base(dir)
		canonicalDir := dir
		if resolved, rerr := filepath.EvalSymlinks(dir); rerr == nil && strings.TrimSpace(resolved) != "" {
			canonicalDir = filepath.Clean(resolved)
		}
		if _, kerr := kcSvc.EnsureIsolated(ctx, canonicalDir, hostHomeDir); kerr != nil {
			counters.Errors++
			continue
		}
		env := doubaoScanIsolatedEnv(canonicalDir)
		sessions, lerr := listDoubaoSessions(ctx, binaryPath, env)
		if lerr != nil {
			counters.Errors++
			continue
		}
		for _, sess := range sessions {
			if ctx.Err() != nil {
				break
			}
			sessionID := strings.TrimSpace(sess.SessionID)
			if sessionID == "" {
				continue
			}
			counters.Files++
			updatedAtMS := parseDoubaoTimestampMS(sess.UpdatedAt)
			if updatedAtMS <= 0 {
				updatedAtMS = time.Now().UnixMilli()
			}
			stateKey := "doubao-session://" + accountRef + "/" + sessionID
			prevState, stErr := store.GetFileState(ctx, stateKey)
			if stErr == nil && prevState.Offset > 0 && prevState.Offset == updatedAtMS {
				counters.Skipped++
				continue
			}

			turns, eerr := exportDoubaoSessionTurns(ctx, binaryPath, env, sessionID)
			if eerr != nil {
				counters.Errors++
				continue
			}
			if len(turns) == 0 {
				_ = store.SetFileState(ctx, stateKey, UsageFileState{
					FilePath: stateKey,
					Size:     0,
					Offset:   updatedAtMS,
				})
				continue
			}

			cwd := strings.TrimSpace(sess.CWD)
			project := inferProjectFromCwd(cwd, sessionID)
			records := make([]UsageRecordInput, 0, len(turns))
			prompts := make([]UsagePromptEventInput, 0, len(turns))
			for idx, turn := range turns {
				inTok := estimateDoubaoTextTokens(turn.Query)
				outTok := estimateDoubaoTextTokens(turn.Response)
				if inTok == 0 && outTok == 0 {
					continue
				}
				records = append(records, UsageRecordInput{
					EventKey:     fmt.Sprintf("doubao:session:%s:%s:turn:%d", accountRef, sessionID, idx),
					Provider:     "doubao",
					AccountRef:   accountRef,
					SourceKind:   doubaoSessionUsageSourceKind,
					SessionID:    sessionID,
					Model:        "doubao",
					InputTokens:  inTok,
					OutputTokens: outTok,
					TotalTokens:  inTok + outTok,
					TimestampMS:  updatedAtMS,
					Project:      project,
					CWD:          cwd,
				})
				if strings.TrimSpace(turn.Query) != "" {
					prompts = append(prompts, UsagePromptEventInput{
						EventKey:    fmt.Sprintf("doubao:session:%s:%s:prompt:%d", accountRef, sessionID, idx),
						Provider:    "doubao",
						SessionID:   sessionID,
						TimestampMS: updatedAtMS,
					})
				}
			}

			if len(records) > 0 {
				inserted, insErr := store.InsertUsageBatch(ctx, records)
				if insErr != nil {
					counters.Errors++
					continue
				}
				counters.Records += inserted
			}
			if len(prompts) > 0 {
				insertedPrompts, _ := store.InsertPromptEvents(ctx, prompts)
				counters.Prompts += insertedPrompts
			}
			_, _ = store.UpsertSessions(ctx, []UsageSessionInput{{
				Provider:    "doubao",
				SessionID:   sessionID,
				Project:     project,
				CWD:         cwd,
				StartedAtMS: updatedAtMS,
				UpdatedAtMS: updatedAtMS,
				PromptCount: len(prompts),
			}})
			_ = store.SetFileState(ctx, stateKey, UsageFileState{
				FilePath: stateKey,
				Size:     int64(len(turns)),
				Offset:   updatedAtMS,
			})
		}
	}
	return counters
}

func listDoubaoSessions(ctx context.Context, binaryPath string, env []string) ([]struct {
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updated_at"`
	CWD       string `json:"cwd"`
}, error) {
	runCtx, cancel := context.WithTimeout(ctx, doubaoScanListTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, binaryPath, "--list", "--limit", fmt.Sprintf("%d", doubaoScanListLimit), "--json")
	cmd.Env = env
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil && stdout.Len() == 0 {
		return nil, err
	}
	lines := strings.Split(stdout.String(), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") || !strings.HasSuffix(line, "}") {
			continue
		}
		var envDoc doubaoSessionListEnvelope
		if json.Unmarshal([]byte(line), &envDoc) != nil {
			continue
		}
		if envDoc.Type == "result" && envDoc.Result.Type == "session_list" {
			if envDoc.IsError {
				return nil, fmt.Errorf("doubao session list returned error")
			}
			return envDoc.Result.Sessions, nil
		}
	}
	return nil, fmt.Errorf("doubao session list json not found")
}

func exportDoubaoSessionTurns(ctx context.Context, binaryPath string, env []string, sessionID string) ([]doubaoExportedTurn, error) {
	runCtx, cancel := context.WithTimeout(ctx, doubaoScanExportTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, binaryPath, "--export", sessionID)
	cmd.Env = env
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil && stdout.Len() == 0 {
		return nil, err
	}
	trimmed := bytes.TrimSpace(stdout.Bytes())
	if len(trimmed) == 0 {
		return nil, nil
	}
	var turns []doubaoExportedTurn
	if err := json.Unmarshal(trimmed, &turns); err != nil {
		return nil, err
	}
	return turns, nil
}

func parseDoubaoTimestampMS(raw string) int64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return parsed.UnixMilli()
		}
	}
	return 0
}

func estimateDoubaoTextTokens(text string) int64 {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	var cjkCount, otherRunes int64
	for _, r := range text {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			cjkCount++
		} else {
			otherRunes++
		}
	}
	est := (cjkCount*2+2)/3 + (otherRunes+3)/4
	if est <= 0 && utf8.RuneCountInString(text) > 0 {
		return 1
	}
	return est
}

func doubaoScanIsolatedEnv(rootDir string) []string {
	stripped := map[string]struct{}{
		"HOME":                       {},
		"USERPROFILE":                {},
		"CFFIXED_USER_HOME":          {},
		"TMPDIR":                     {},
		"DOUBAO_USER_ID":             {},
		"DOUBAO_CLI_EVAL_UID":        {},
		"DOUBAO_CLI_EVAL_SESSION_ID": {},
	}
	base := os.Environ()
	out := make([]string, 0, len(base)+4)
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, skip := stripped[k]; skip {
			continue
		}
		out = append(out, kv)
	}
	tmpDir := filepath.Join(rootDir, "tmp") + string(filepath.Separator)
	_ = os.MkdirAll(filepath.Join(rootDir, "tmp"), 0o700)
	out = append(out,
		"HOME="+rootDir,
		"USERPROFILE="+rootDir,
		"CFFIXED_USER_HOME="+rootDir,
		"TMPDIR="+tmpDir,
	)
	return out
}
