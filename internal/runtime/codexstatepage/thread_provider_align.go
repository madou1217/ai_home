package codexstatepage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
)

// IsInterchangeableProvider reports whether provider belongs to the OpenAI
// Responses provider family managed by AIH (built-in openai, aih, aih_server,
// or legacy/account-scoped aih_* providers).
func IsInterchangeableProvider(provider string) bool {
	normalized := strings.ToLower(strings.TrimSpace(provider))
	return normalized == "openai" ||
		normalized == "aih" ||
		normalized == "aih_server" ||
		strings.HasPrefix(normalized, "aih_")
}

// AlignThreadModelProvider aligns the persisted model_provider of threadID in
// Codex's local state_*.sqlite (under sqliteHome) to targetProvider when both
// the persisted and target providers belong to the interchangeable AIH/OpenAI
// family. It returns aligned=true when the thread matches targetProvider
// (already matched or updated), and aligned=false when the thread is not found
// or uses a non-interchangeable provider (such as bedrock or ollama).
func AlignThreadModelProvider(ctx context.Context, sqliteHome, threadID, targetProvider string) (bool, error) {
	home := strings.TrimSpace(sqliteHome)
	tid := strings.TrimSpace(threadID)
	target := strings.TrimSpace(targetProvider)
	if home == "" || !filepath.IsAbs(home) || tid == "" || !IsInterchangeableProvider(target) {
		return false, nil
	}
	paths, err := discover(home)
	if err != nil {
		return false, err
	}
	var lastErr error
	for _, candidate := range paths {
		if ctx != nil && ctx.Err() != nil {
			return false, ctx.Err()
		}
		aligned, found, alignErr := alignThreadModelProviderInDB(ctx, candidate, tid, target)
		if alignErr != nil {
			lastErr = alignErr
			continue
		}
		if found {
			return aligned, nil
		}
	}
	return false, lastErr
}

func alignThreadModelProviderInDB(ctx context.Context, path, threadID, targetProvider string) (aligned bool, found bool, err error) {
	realPath, evalErr := filepath.EvalSymlinks(path)
	if evalErr != nil {
		realPath = path
	}
	info, statErr := os.Stat(realPath)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return false, false, nil
		}
		return false, false, statErr
	}
	if !info.Mode().IsRegular() {
		return false, false, nil
	}
	uri := sqlitefile.URL(realPath)
	query := uri.Query()
	query.Set("mode", "rw")
	query.Add("_pragma", "busy_timeout(5000)")
	uri.RawQuery = query.Encode()

	db, openErr := sql.Open("sqlite", uri.String())
	if openErr != nil {
		return false, false, openErr
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	hasColumn, colErr := dbHasThreadModelProviderColumn(ctx, db)
	if colErr != nil || !hasColumn {
		return false, false, colErr
	}

	var rawProvider sql.NullString
	scanErr := db.QueryRowContext(ctx, "SELECT model_provider FROM threads WHERE id = ?", threadID).Scan(&rawProvider)
	if errors.Is(scanErr, sql.ErrNoRows) {
		return false, false, nil
	}
	if scanErr != nil {
		return false, false, scanErr
	}

	persisted := strings.TrimSpace(rawProvider.String)
	if persisted == targetProvider {
		return true, true, nil
	}
	if persisted != "" && !IsInterchangeableProvider(persisted) {
		// Preserve non-OpenAI/non-AIH providers (e.g. bedrock, vertex, ollama).
		return false, true, nil
	}

	var result sql.Result
	var execErr error
	if rawProvider.Valid {
		result, execErr = db.ExecContext(ctx, "UPDATE threads SET model_provider = ? WHERE id = ? AND model_provider = ?", targetProvider, threadID, rawProvider.String)
	} else {
		result, execErr = db.ExecContext(ctx, "UPDATE threads SET model_provider = ? WHERE id = ? AND model_provider IS NULL", targetProvider, threadID)
	}
	if execErr != nil {
		return false, true, execErr
	}
	if affected, _ := result.RowsAffected(); affected > 0 {
		return true, true, nil
	}

	// Re-read in case a concurrent process aligned the row to targetProvider.
	var after sql.NullString
	if err := db.QueryRowContext(ctx, "SELECT model_provider FROM threads WHERE id = ?", threadID).Scan(&after); err != nil {
		return false, true, err
	}
	return strings.TrimSpace(after.String) == targetProvider, true, nil
}

func dbHasThreadModelProviderColumn(ctx context.Context, db *sql.DB) (bool, error) {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info("threads")`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	hasID := false
	hasProvider := false
	for rows.Next() {
		var cid, notnull, pk int
		var column, kind string
		var def any
		if err := rows.Scan(&cid, &column, &kind, &notnull, &def, &pk); err != nil {
			return false, err
		}
		if column == "id" {
			hasID = true
		} else if column == "model_provider" {
			hasProvider = true
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return hasID && hasProvider, nil
}

// AlignDirectResumeProvider aligns a thread's persisted model_provider in local
// state_*.sqlite when a direct Codex CLI invocation (such as `exec resume <uuid>`
// or `--yolo resume <uuid>`) explicitly specifies both a thread UUID and an
// interchangeable `-c model_provider=...` override. Best-effort: never blocks startup.
func AlignDirectResumeProvider(ctx context.Context, hostHomeDir string, args, env []string) {
	targetProvider := extractCodexModelProviderOverride(args)
	if !IsInterchangeableProvider(targetProvider) {
		return
	}
	threadID := extractCodexExplicitResumeThreadID(args)
	if threadID == "" {
		return
	}
	sqliteHome := resolveCodexSQLiteHomeFromEnv(hostHomeDir, env)
	if sqliteHome == "" {
		return
	}
	alignCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, _ = AlignThreadModelProvider(alignCtx, sqliteHome, threadID, targetProvider)
}

func extractCodexModelProviderOverride(args []string) string {
	provider := ""
	for index := 0; index < len(args); index++ {
		token := strings.TrimSpace(args[index])
		if token == "--" {
			break
		}
		raw := ""
		switch {
		case token == "-c" || token == "--config":
			if index+1 >= len(args) {
				continue
			}
			raw = strings.TrimSpace(args[index+1])
			index++
		case strings.HasPrefix(token, "--config="):
			raw = strings.TrimSpace(strings.TrimPrefix(token, "--config="))
		default:
			continue
		}
		key, value, ok := strings.Cut(raw, "=")
		if !ok || strings.TrimSpace(key) != "model_provider" {
			continue
		}
		value = strings.TrimSpace(value)
		if unquoted, err := strconv.Unquote(value); err == nil {
			value = strings.TrimSpace(unquoted)
		} else if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
			value = strings.TrimSpace(value[1 : len(value)-1])
		}
		if value != "" {
			provider = value
		}
	}
	return provider
}

var codexResumeValueFlags = map[string]bool{
	"-c": true, "--config": true,
	"-m": true, "--model": true,
	"-C": true, "--cd": true,
	"-p": true, "--profile": true,
	"-s": true, "--sandbox": true,
	"-a": true, "--ask-for-approval": true,
	"-i": true, "--image": true,
	"-o": true, "--output-last-message": true,
	"--output-schema":         true,
	"--add-dir":               true,
	"--enable":                true,
	"--disable":               true,
	"--local-provider":        true,
	"--remote":                true,
	"--remote-auth-token-env": true,
	"--color":                 true,
}

func extractCodexExplicitResumeThreadID(args []string) string {
	positionals := make([]string, 0, 4)
	afterDoubleDash := false
	for index := 0; index < len(args); index++ {
		token := strings.TrimSpace(args[index])
		if afterDoubleDash {
			positionals = append(positionals, token)
			continue
		}
		if token == "--" {
			afterDoubleDash = true
			continue
		}
		if codexResumeValueFlags[token] {
			index++
			continue
		}
		if strings.HasPrefix(token, "-") {
			continue
		}
		positionals = append(positionals, token)
	}
	if len(positionals) < 2 {
		return ""
	}
	candidate := ""
	switch {
	case positionals[0] == "resume":
		candidate = positionals[1]
	case positionals[0] == "exec" && positionals[1] == "resume" && len(positionals) >= 3:
		candidate = positionals[2]
	default:
		return ""
	}
	parsed, err := uuid.Parse(candidate)
	if err != nil {
		return ""
	}
	return parsed.String()
}

func resolveCodexSQLiteHomeFromEnv(hostHomeDir string, env []string) string {
	codexSQLite := ""
	codexHome := ""
	home := strings.TrimSpace(hostHomeDir)
	for _, entry := range env {
		key, val, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch key {
		case "CODEX_SQLITE_HOME":
			codexSQLite = strings.TrimSpace(val)
		case "CODEX_HOME":
			codexHome = strings.TrimSpace(val)
		case "HOME":
			if home == "" {
				home = strings.TrimSpace(val)
			}
		}
	}
	if codexSQLite != "" {
		return codexSQLite
	}
	if codexHome != "" {
		return codexHome
	}
	if home != "" {
		return filepath.Join(home, providerroot.ConfigDir("codex"))
	}
	return ""
}
