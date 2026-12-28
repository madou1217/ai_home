// Package effortbindingkv 用 aih.db 的 app_kv 表实现 effortbinding.Repository。
//
// 与 modelcatalogsettings 一样以「单键版本化 JSON 文档 + BEGIN IMMEDIATE 原子读改写」
// 落盘，无需新增表或迁移 schema，且 generation 在事务内单调递增。
package effortbindingkv

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/effortbinding"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

type document struct {
	Version    int                  `json:"version"`
	Generation int64                `json:"generation"`
	Rules      []effortbinding.Rule `json:"rules"`
	UpdatedAt  int64                `json:"updatedAt"`
}

// Repository 基于 aih.db 文件路径的仓储实现。
type Repository struct {
	DatabasePath string
}

func decodeDocument(raw string, found bool) document {
	doc := document{Version: effortbinding.DocumentVersion, Rules: []effortbinding.Rule{}}
	if !found || strings.TrimSpace(raw) == "" {
		return doc
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return document{Version: effortbinding.DocumentVersion, Rules: []effortbinding.Rule{}}
	}
	if doc.Rules == nil {
		doc.Rules = []effortbinding.Rule{}
	}
	return doc
}

func encodeDocument(doc document) (string, error) {
	encoded, err := json.Marshal(doc)
	return string(encoded), err
}

// Load 读取并做宽松归一：历史手改/损坏的单条记录被跳过，不让整份文档不可用；
// 集合级不变量（同层冲突）由 Store.Restore 把关，冲突时显式报错而非静默半套生效。
func (repo Repository) Load(ctx context.Context) ([]effortbinding.Rule, int64, error) {
	raw, found, err := appstate.ReadKV(ctx, strings.TrimSpace(repo.DatabasePath), effortbinding.DatabaseKey)
	if err != nil {
		return nil, 0, err
	}
	doc := decodeDocument(raw, found)
	rules := make([]effortbinding.Rule, 0, len(doc.Rules))
	seen := make(map[string]struct{}, len(doc.Rules))
	for _, rule := range doc.Rules {
		if strings.TrimSpace(rule.TargetProvider) == "" {
			rule.TargetProvider = effortbinding.TargetProviderAuto
		}
		rule.Source = strings.ToLower(strings.TrimSpace(rule.Source))
		rule.TargetEffort = strings.ToLower(strings.TrimSpace(rule.TargetEffort))
		rule.TargetProvider = strings.ToLower(strings.TrimSpace(rule.TargetProvider))
		if _, exists := seen[rule.ID]; exists || rule.ID == "" {
			continue
		}
		if err := effortbinding.ValidateRule(rule); err != nil {
			continue
		}
		seen[rule.ID] = struct{}{}
		rules = append(rules, rule)
	}
	return rules, doc.Generation, nil
}

// Save 在 app_kv 事务中原子替换规则并递增 generation。
func (repo Repository) Save(ctx context.Context, rules []effortbinding.Rule) (int64, error) {
	path := strings.TrimSpace(repo.DatabasePath)
	var savedGeneration int64
	err := appstate.UpdateKV(ctx, path, effortbinding.DatabaseKey, func(current string, found bool) (string, error) {
		doc := decodeDocument(current, found)
		doc.Version = effortbinding.DocumentVersion
		doc.Generation++
		doc.Rules = effortbinding.CloneRules(rules)
		doc.UpdatedAt = time.Now().UnixMilli()
		encoded, marshalErr := encodeDocument(doc)
		if marshalErr != nil {
			return "", marshalErr
		}
		savedGeneration = doc.Generation
		return encoded, nil
	})
	if err != nil {
		return 0, err
	}
	return savedGeneration, nil
}

var _ effortbinding.Repository = Repository{}
