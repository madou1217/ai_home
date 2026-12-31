package nativeterminal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

const titleReadLimit = 2 << 20

type cachedTitleFile struct {
	path, signature string
	data            []byte
}

func fileSignature(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return "missing"
	}
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
}
func (file *cachedTitleFile) read(path string) []byte {
	signature := fileSignature(path)
	if path == file.path && signature == file.signature {
		return file.data
	}
	file.path, file.signature, file.data = path, signature, nil
	handle, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer handle.Close()
	if info, err := handle.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > titleReadLimit {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(handle, titleReadLimit+1))
	if err == nil && len(data) <= titleReadLimit {
		file.data = data
	}
	return file.data
}

type titleCache struct {
	labels, correlation, state, route cachedTitleFile
	labelSignature, labelValue        string
	labelAt                           int64
	usageSignature                    string
	usageAt                           time.Time
	usage                             terminaltitle.UsageSnapshot
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// context builds the shared title context. Only read models are consumed: no
// quota refresh or network calls happen here.
func (cache *titleCache) context(ctx context.Context, home string, entry Entry) terminaltitle.Context {
	label := entry.Label
	rawLabels := cache.labels.read(persistent.SessionCachePath(home))
	if cache.labels.signature != cache.labelSignature {
		cache.labelSignature = cache.labels.signature
		cache.labelValue, cache.labelAt = "", 0
		var labels struct {
			At   int64                          `json:"at"`
			Rows []persistent.SessionCacheEntry `json:"rows"`
		}
		if json.Unmarshal(rawLabels, &labels) == nil {
			cache.labelAt = labels.At
			for _, row := range labels.Rows {
				if row.Name == entry.Session && row.Provider == entry.Provider && row.Title != "" {
					cache.labelValue = row.Title
					break
				}
			}
		}
	}
	if cache.labelValue != "" && time.Now().UnixMilli()-cache.labelAt <= 30*60*1000 {
		label = cache.labelValue
	}
	if label == "" {
		label = filepath.Base(entry.CWD)
	}

	result := terminaltitle.Context{
		Provider:      entry.Provider,
		ProviderLabel: terminaltitle.ProviderLabel(entry.Provider),
		AccountID:     identityAccountID(entry),
		Model:         entry.Model,
		SessionLabel:  label,
	}

	var correlation struct {
		Version int    `json:"version"`
		Key     string `json:"key"`
	}
	nativeID, activityProvider := strings.TrimSpace(entry.NativeSessionID), ""
	correlationPath := filepath.Join(home, "run", "provider-session-correlations", digest(entry.CorrelationID)+".json")
	var state sessionevents.SessionState
	if json.Unmarshal(cache.correlation.read(correlationPath), &correlation) == nil && correlation.Key != "" {
		var binding struct {
			Provider  string `json:"provider"`
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal([]byte(correlation.Key), &binding) == nil {
			if id := strings.TrimSpace(binding.SessionID); id != "" {
				nativeID = id
				activityProvider = strings.TrimSpace(binding.Provider)
			}
		}
		if json.Unmarshal(cache.state.read(filepath.Join(home, "run", "provider-session-state", digest(correlation.Key)+".json")), &state) == nil {
			if state.Question != nil {
				result.Question = state.Question.Question
			}
			result.TurnState = state.TurnState
			nowMs := time.Now().UnixMilli()
			for _, ts := range state.ActiveSubagents {
				if ts > 0 && (nowMs <= ts || nowMs-ts <= 15*60*1000) {
					result.SubagentsRunning++
				}
			}
			if state.Error != nil {
				result.ErrorMessage = state.Error.Message
			}
			if state.Retry != nil {
				result.RetryAttempt = int(numberValue(state.Retry["attempt"]))
				result.RetryMax = int(numberValue(state.Retry["maxAttempts"]))
			}
			if state.Statusline != nil {
				if pct, ok := numberPointer(state.Statusline["contextPct"]); ok {
					result.ContextPct = pct
				}
				result.Tokens = int64(numberValue(state.Statusline["tokens"]))
			}
		}
	}
	if nativeID != "" {
		if activityProvider == "" {
			activityProvider = entry.Provider
		}
		activity := sessionread.ReadActivity(ctx, sessionread.Options{
			AIHomeDir:   home,
			HostHomeDir: titleHostHome(home),
			AccountRef:  entry.AccountRef,
		}, activityProvider, nativeID, "")
		if !activity.Active {
			activity = sessionread.WorkingFallbackActivity(activityProvider, state.TurnState, sessionevents.WorkingSince(state))
		}
		if activity.Active {
			result.Activity = activity.Text
			result.ActivityKind = activity.Kind
			if !activity.Since.IsZero() {
				result.ActivityElapsed = terminaltitle.FormatActivityElapsed(time.Since(activity.Since))
			}
		}
	}
	if entry.Provider != entry.IdentityProvider {
		var route struct {
			AccountID  string `json:"accountId"`
			AccountRef string `json:"accountRef"`
			Model      string `json:"model"`
			At         int64  `json:"at"`
		}
		if json.Unmarshal(cache.route.read(filepath.Join(home, "run", "route-observation", entry.CorrelationID+".json")), &route) == nil && route.At > 0 && time.Now().UnixMilli()-route.At < 30*60*1000 {
			result.RouteAccountID = strings.TrimSpace(route.AccountID)
			if result.RouteAccountID == "" {
				result.RouteAccountID = shortAccountRef(route.AccountRef)
			}
			result.RouteModel = strings.TrimSpace(route.Model)
		}
	}

	// At most one account-scoped SELECT per 30s, only after DB/WAL signatures change.
	// An idle title rotation does not open SQLite or rescan native sessions.
	database := filepath.Join(home, "aih.db")
	signature := fileSignature(database) + "/" + fileSignature(database+"-wal")
	if cache.usageAt.IsZero() || time.Since(cache.usageAt) >= 30*time.Second {
		cache.usageAt = time.Now()
		if signature != cache.usageSignature {
			snapshot, readErr := terminaltitle.ReadUsageSnapshot(ctx, home, entry.AccountRef)
			if readErr == nil {
				cache.usage = snapshot
				cache.usageSignature = signature
			} else {
				// Stable diagnostic only; do not include SQL/provider payload or credentials.
				_, _ = fmt.Fprintln(os.Stderr, "aih native terminal: usage title unavailable")
			}
		}
	}
	if intentField(os.Getenv("AIH_RUNTIME_USAGE"), "show") != "0" {
		result.Usage = cache.usage.Frames
	}
	if intentField(os.Getenv("AIH_RUNTIME_USAGE"), "identity") == "1" {
		result.ShowAccountIdentity = true
		result.AccountEmail = cache.usage.Email
		result.AccountPlan = cache.usage.Plan
	}
	return result
}

func titleHostHome(home string) string {
	if value := strings.TrimSpace(os.Getenv("AIH_HOST_HOME")); value != "" {
		return value
	}
	if value, err := os.UserHomeDir(); err == nil && strings.TrimSpace(value) != "" {
		return value
	}
	return filepath.Dir(filepath.Clean(home))
}

func identityAccountID(entry Entry) string {
	if entry.CLIAccountID <= 0 {
		return ""
	}
	return fmt.Sprintf("%d", entry.CLIAccountID)
}

func numberValue(value any) float64 {
	number, _ := value.(float64)
	return number
}

func numberPointer(value any) (*float64, bool) {
	number, ok := value.(float64)
	if !ok {
		return nil, false
	}
	return &number, true
}

// shortAccountRef is the display fallback when a route observation carries a
// reference instead of a CLI number.
func shortAccountRef(value string) string {
	text := strings.TrimSpace(value)
	if len(text) <= 6 {
		return text
	}
	return text[len(text)-6:]
}
