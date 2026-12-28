package nativeusage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// stepTypeUserInput 对应 exa.cortex_pb.CortexStepType.CORTEX_STEP_TYPE_USER_INPUT。
const stepTypeUserInput = 14

// Summary 描述会话库 gen_metadata / steps 的当前水位与行数，供增量扫描判断截断/回退。
type Summary struct {
	GenCount      int64
	MaxGenIndex   int64
	MaxPromptStep int64
}

// ReadSummary 读取会话库当前水位。
func ReadSummary(ctx context.Context, db *sql.DB) (Summary, error) {
	if db == nil {
		return Summary{}, errors.New("agy nativeusage: nil db")
	}
	var out Summary
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(idx), 0) FROM gen_metadata`).Scan(&out.GenCount, &out.MaxGenIndex); err != nil {
		return Summary{}, err
	}
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(idx), 0) FROM steps WHERE step_type = ?`, stepTypeUserInput).Scan(&out.MaxPromptStep); err != nil {
		return Summary{}, err
	}
	return out, nil
}

// HasConversationTables 判断 DB 是否为带 gen_metadata / steps 的 agy 会话库。
func HasConversationTables(ctx context.Context, db *sql.DB) bool {
	if db == nil {
		return false
	}
	var found int
	for _, table := range []string{"gen_metadata", "steps"} {
		found = 0
		if err := db.QueryRowContext(ctx, `SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ? LIMIT 1`, table).Scan(&found); err != nil || found != 1 {
			return false
		}
	}
	return true
}

// ReadCWD 读取会话工作目录；缺失时返回空串。
func ReadCWD(ctx context.Context, db *sql.DB) string {
	if db == nil {
		return ""
	}
	var data []byte
	if err := db.QueryRowContext(ctx, `SELECT data FROM trajectory_metadata_blob LIMIT 1`).Scan(&data); err != nil || len(data) == 0 {
		return ""
	}
	return ParseWorkspaceCWD(data)
}

// ReadGenerations 读取 idx >= fromGenIndex 的模型代次用量，并从 steps 补齐完成时间戳。
// fallbackTSMS 用于极个别缺少步骤时间戳的行（如刚写入尚未落步骤）；传入 <=0 时跳过无时间戳行。
func ReadGenerations(ctx context.Context, db *sql.DB, fromGenIndex int64, fallbackTSMS int64) ([]GenerationUsage, error) {
	if db == nil {
		return nil, errors.New("agy nativeusage: nil db")
	}
	if fromGenIndex < 0 {
		fromGenIndex = 0
	}
	rows, err := db.QueryContext(ctx, `SELECT idx, data FROM gen_metadata WHERE idx >= ? ORDER BY idx ASC`, fromGenIndex)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var gens []GenerationUsage
	stepSet := make(map[int64]struct{})
	for rows.Next() {
		var (
			idx  int64
			data []byte
		)
		if scanErr := rows.Scan(&idx, &data); scanErr != nil {
			return nil, scanErr
		}
		if len(data) == 0 {
			continue
		}
		gen, pErr := ParseGeneratorMetadata(idx, data)
		if pErr != nil {
			continue
		}
		if strings.TrimSpace(gen.Model) == "" {
			continue
		}
		gens = append(gens, gen)
		for _, s := range gen.StepIndices {
			stepSet[s] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(gens) == 0 {
		return nil, nil
	}

	stepTimes, err := readStepTimes(ctx, db, stepSet)
	if err != nil {
		return nil, err
	}
	out := make([]GenerationUsage, 0, len(gens))
	for _, gen := range gens {
		var ts int64
		for _, si := range gen.StepIndices {
			if st, ok := stepTimes[si]; ok && st.EndMS() > ts {
				ts = st.EndMS()
			}
		}
		if ts <= 0 {
			ts = fallbackTSMS
		}
		if ts <= 0 {
			continue
		}
		gen.TimestampMS = ts
		out = append(out, gen)
	}
	return out, nil
}

func readStepTimes(ctx context.Context, db *sql.DB, stepSet map[int64]struct{}) (map[int64]StepTimes, error) {
	out := make(map[int64]StepTimes, len(stepSet))
	if len(stepSet) == 0 {
		return out, nil
	}
	indices := make([]int64, 0, len(stepSet))
	for idx := range stepSet {
		indices = append(indices, idx)
	}
	const chunkSize = 500
	for start := 0; start < len(indices); start += chunkSize {
		end := start + chunkSize
		if end > len(indices) {
			end = len(indices)
		}
		part := indices[start:end]
		args := make([]any, len(part))
		placeholders := make([]string, len(part))
		for i, v := range part {
			args[i] = v
			placeholders[i] = "?"
		}
		q := `SELECT idx, metadata FROM steps WHERE idx IN (` + strings.Join(placeholders, ",") + `)`
		rows, err := db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var (
				idx  int64
				meta []byte
			)
			if scanErr := rows.Scan(&idx, &meta); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			out[idx] = ParseStepTimes(meta)
		}
		rErr := rows.Err()
		_ = rows.Close()
		if rErr != nil {
			return nil, rErr
		}
	}
	return out, nil
}

// ReadPrompts 读取 idx >= fromStepIndex 的用户输入步骤。
func ReadPrompts(ctx context.Context, db *sql.DB, fromStepIndex int64) ([]PromptUsage, error) {
	if db == nil {
		return nil, errors.New("agy nativeusage: nil db")
	}
	if fromStepIndex < 0 {
		fromStepIndex = 0
	}
	rows, err := db.QueryContext(ctx, `SELECT idx, metadata FROM steps WHERE step_type = ? AND idx >= ? ORDER BY idx ASC`, stepTypeUserInput, fromStepIndex)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []PromptUsage
	for rows.Next() {
		var (
			idx  int64
			meta []byte
		)
		if scanErr := rows.Scan(&idx, &meta); scanErr != nil {
			return nil, scanErr
		}
		ts := ParseStepTimes(meta).CreatedMS
		if ts <= 0 {
			continue
		}
		out = append(out, PromptUsage{StepIndex: idx, TimestampMS: ts})
	}
	return out, rows.Err()
}
