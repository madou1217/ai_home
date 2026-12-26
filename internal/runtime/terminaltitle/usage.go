package terminaltitle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

// UsageSnapshot is the read model behind the usage and account frames.
type UsageSnapshot struct {
	Frames []UsageFrame
	Email  string
	Plan   string
}

// MissingUsage reports the benign "no snapshot yet" errors. Callers treat it
// as an empty fact, not a failure.
func MissingUsage(err error) bool {
	return err == nil || errors.Is(err, sql.ErrNoRows) || errors.Is(err, os.ErrNotExist)
}

// ReadUsageSnapshot reads the latest account_usage_snapshots row. It never
// refreshes quota or performs network I/O; the server owns snapshot capture.
func ReadUsageSnapshot(ctx context.Context, home, accountRef string) (UsageSnapshot, error) {
	ref := strings.TrimSpace(accountRef)
	home = strings.TrimSpace(home)
	if ref == "" || home == "" {
		return UsageSnapshot{}, nil
	}
	databasePath, err := appstate.DatabasePath(home)
	if err != nil {
		return UsageSnapshot{}, err
	}
	readCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	db, err := appstate.OpenReadOnly(readCtx, databasePath)
	if err != nil {
		if MissingUsage(err) {
			return UsageSnapshot{}, nil
		}
		return UsageSnapshot{}, err
	}
	defer db.Close()

	var raw string
	if err := db.QueryRowContext(readCtx,
		`SELECT payload_json FROM account_usage_snapshots WHERE account_ref = ? ORDER BY captured_at_ms DESC LIMIT 1`,
		ref,
	).Scan(&raw); err != nil {
		if MissingUsage(err) {
			return UsageSnapshot{}, nil
		}
		return UsageSnapshot{}, err
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return UsageSnapshot{}, err
	}
	return snapshotFromPayload(doc), nil
}

func snapshotFromPayload(doc map[string]any) UsageSnapshot {
	snapshot := UsageSnapshot{}
	for _, name := range []string{"windows", "entries", "models"} {
		values, _ := doc[name].([]any)
		for _, value := range values {
			entry, ok := value.(map[string]any)
			if !ok {
				continue
			}
			pct, known := entry["remainingPct"].(float64)
			if !known {
				continue
			}
			label, _ := entry["label"].(string)
			if strings.TrimSpace(label) == "" {
				label, _ = entry["window"].(string)
			}
			if strings.TrimSpace(label) == "" {
				label, _ = entry["bucket"].(string)
			}
			reset, _ := entry["resetIn"].(string)
			remaining := pct
			snapshot.Frames = append(snapshot.Frames, UsageFrame{
				Label:        strings.TrimSpace(label),
				RemainingPct: &remaining,
				ResetIn:      strings.TrimSpace(reset),
			})
			if len(snapshot.Frames) >= 8 {
				break
			}
		}
	}
	if len(snapshot.Frames) == 0 {
		if pct, ok := doc["remainingPct"].(float64); ok {
			remaining := pct
			snapshot.Frames = append(snapshot.Frames, UsageFrame{RemainingPct: &remaining})
		}
	}
	if account, ok := doc["account"].(map[string]any); ok {
		snapshot.Email, _ = account["email"].(string)
		snapshot.Plan, _ = account["planType"].(string)
		if strings.TrimSpace(snapshot.Plan) == "" {
			snapshot.Plan, _ = account["planName"].(string)
		}
	}
	snapshot.Email = strings.TrimSpace(snapshot.Email)
	snapshot.Plan = strings.TrimSpace(snapshot.Plan)
	return snapshot
}
