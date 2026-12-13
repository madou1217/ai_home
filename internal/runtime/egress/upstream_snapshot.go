package egress

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

type readDocument func(key string, target any) bool

func upstreamReader(ctx context.Context, home string) readDocument {
	return func(key string, target any) bool {
		found, err := readJSONKV(ctx, home, key, target)
		return err == nil && found
	}
}

// 上游矩阵只打开一次只读事务。作用域证据仅扫描一次；历史证据按所选主机读取。
// 事务在组装节点矩阵、读取外部网络状态之前释放，不在请求之间缓存策略。
func (m *Manager) viewDecisions(ctx context.Context, upstreams []*UpstreamInfo, cfg ServerConfigEgress) (map[string]*UpstreamDecisionContext, error) {
	out := make(map[string]*UpstreamDecisionContext, len(upstreams))
	if len(upstreams) == 0 {
		return out, nil
	}
	path, err := appStateDBPath(m.aiHomeDir)
	if err != nil {
		return nil, err
	}
	db, err := appstate.OpenReadOnly(ctx, path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	kv, err := appstate.ReadRawKVPrefix(ctx, tx, scopedEvidencePrefix)
	if err != nil {
		return nil, err
	}
	byHost := make(map[string][]UpstreamEvidenceEntry)
	for _, entry := range filterScopedEvidence(kv, ScopedEvidenceQuery{}) {
		byHost[entry.UpstreamID] = append(byHost[entry.UpstreamID], entry)
	}
	read := func(key string, target any) bool {
		if err != nil {
			return false
		}
		var raw string
		var found bool
		raw, found, err = appstate.ReadRawKV(ctx, tx, key)
		return err == nil && found && json.Unmarshal([]byte(raw), target) == nil
	}
	for _, upstream := range upstreams {
		dc := upstreamDecision(upstream, cfg, read)
		if err != nil {
			return nil, err
		}
		dc.ScopedEvidence = byHost[strings.ToLower(strings.TrimSpace(upstream.ID))]
		out[upstream.ID] = dc
	}
	return out, nil
}
