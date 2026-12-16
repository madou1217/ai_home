package egress

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

// 本文件是 Node lib/account/zcode-egress-binding-store.js 的写侧移植：
// readAccountEgressBinding / writeAccountEgressBinding / mirrorPoolAssignment。
//
// 为什么写侧也在 Go：WebUI 的账号出口设置已划给 Go 权威。写入必须和读侧用同一套
// 归一化（mode / pool scope / retired 拒绝），否则 Node 读回时会看到一份自己写不出的
// 记录。分配投影和绑定在同一事务内更新，不能出现一半成功、另一半丢失范围。

// assignmentKeyPrefix 对应 Node egress-entity-store 的 ASSIGNMENT_KEY_PREFIX。
const assignmentKeyPrefix = "egress:entity:assignment:"

// ErrInvalidWriteBinding 等价于 Node writeAccountEgressBinding 抛出的
// invalid_account_egress_binding：调用方只把它当作 egress_binding_write_failed。
var ErrInvalidWriteBinding = errors.New("invalid_account_egress_binding")

// Store 读写账号级出口绑定。
//
// 无缓存：每次调用都现读/现写 app-state，与 Node 的 store 一致（出口变更不重启也生效）。
type Store struct {
	aiHomeDir string
	now       func() time.Time
}

// NewStore 创建绑定存储；aiHomeDir 为空时读写一律返回 ErrInvalidRoot。
func NewStore(aiHomeDir string) *Store {
	return &Store{aiHomeDir: strings.TrimSpace(aiHomeDir), now: time.Now}
}

// WithClock 覆盖时间源（测试用）。
func (store *Store) WithClock(now func() time.Time) *Store {
	if now != nil {
		store.now = now
	}
	return store
}

// Read 返回规范化后的绑定；found=false 表示没有绑定。
//
// 损坏记录返回 errInvalidBindingRecord（调用方归一化成 egress_binding_read_failed），
// 绝不静默当成未绑定。
func (store *Store) Read(ctx context.Context, accountRef string) (Binding, bool, error) {
	databasePath, err := appstate.DatabasePath(store.aiHomeDir)
	if err != nil {
		return Binding{}, false, err
	}
	key := bindingKey(accountRef)
	if key == "" {
		return Binding{}, false, nil
	}
	raw, found, err := appstate.ReadKV(ctx, databasePath, key)
	if err != nil {
		return Binding{}, false, err
	}
	if !found {
		return Binding{}, false, nil
	}
	return DecodeBinding(raw)
}

// DecodeBinding 让批量读取与单账号读取共用同一个空值、损坏记录和历史模式口径。
func DecodeBinding(raw string) (Binding, bool, error) {
	if strings.TrimSpace(raw) == "" {
		return Binding{}, false, nil
	}
	binding, err := parseBinding(raw)
	if err != nil {
		return Binding{}, false, err
	}
	return binding, true, nil
}

// Replace 写入一条绑定并同步分配投影。
//
// mode 必须是已知模式（调用方已在 HTTP 边界校验）；proxyUrl 只在 url 模式参与归一化，
// pool 模式改由 scope/strategy 决定。返回落盘后的规范记录，供调用方直接回给 WebUI。
func (store *Store) Replace(
	ctx context.Context,
	accountRef string,
	mode string,
	proxyURL string,
	scope any,
	strategy string,
) (Binding, error) {
	return store.replace(ctx, accountRef, mode, proxyURL, scope, strategy, PoolConstraints{})
}

// PoolConstraints carries only the fields absent from a legacy account binding.
type PoolConstraints struct {
	PoolGroupID, PoolID, PinnedNodeID, FallbackPolicy string
}

func (store *Store) ReplacePool(ctx context.Context, accountRef string, scope PoolScope, strategy string, constraints PoolConstraints) (Binding, error) {
	return store.replace(ctx, accountRef, ModePool, "", scope, strategy, constraints)
}

func (store *Store) replace(ctx context.Context, accountRef, mode, proxyURL string, scope any, strategy string, constraints PoolConstraints) (Binding, error) {
	normalizedMode := strings.ToLower(strings.TrimSpace(mode))
	if _, known := knownBindingModes[normalizedMode]; !known {
		return Binding{}, ErrInvalidWriteBinding
	}
	candidate := map[string]any{
		"mode":     normalizedMode,
		"proxyUrl": strings.TrimSpace(proxyURL),
	}
	if normalizedMode == ModePool {
		if scope != nil {
			candidate["scope"] = scope
		}
		if text := strings.TrimSpace(strategy); text != "" {
			candidate["strategy"] = text
		}
	}
	binding, err := parseBindingObject(candidate)
	if err != nil || binding.Retired {
		return Binding{}, ErrInvalidWriteBinding
	}
	now := store.now().UnixMilli()
	databasePath, err := appstate.DatabasePath(store.aiHomeDir)
	if err != nil {
		return Binding{}, err
	}
	encoded, err := encodeBinding(binding, now)
	if err != nil {
		return Binding{}, err
	}
	if err := commitBinding(ctx, databasePath, accountRef, encoded, &binding, constraints, now); err != nil {
		return Binding{}, err
	}
	binding.UpdatedAtMS = now
	return binding, nil
}

// Clear deletes the binding and its assignment together.
func (store *Store) Clear(ctx context.Context, accountRef string) error {
	if bindingKey(accountRef) == "" {
		return nil
	}
	path, err := appstate.DatabasePath(store.aiHomeDir)
	if err != nil {
		return err
	}
	return commitBinding(ctx, path, accountRef, nil, nil, PoolConstraints{}, 0)
}

func commitBinding(ctx context.Context, path, ref string, encoded []byte, binding *Binding, constraints PoolConstraints, now int64) error {
	key := bindingKey(ref)
	if key == "" {
		return ErrInvalidWriteBinding
	}
	assignmentKey := assignmentKeyPrefix + strings.TrimSpace(ref)
	db, err := appstate.OpenWritable(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS app_kv (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at INTEGER NOT NULL)"); err != nil {
		return err
	}
	if binding == nil {
		_, err = appstate.DeleteRawKV(ctx, tx, key)
	} else {
		err = appstate.WriteRawKV(ctx, tx, key, string(encoded), now)
	}
	if err != nil {
		return err
	}
	if binding == nil || binding.Mode != ModePool {
		_, err = appstate.DeleteRawKV(ctx, tx, assignmentKey)
	} else {
		if constraints.FallbackPolicy == "" {
			constraints.FallbackPolicy = "none"
		}
		record := map[string]any{
			"accountRef": strings.TrimSpace(ref), "poolGroupId": constraints.PoolGroupID,
			"poolId": constraints.PoolID, "selectionMode": "auto", "strategy": binding.PoolStrategy,
			"scope": binding.PoolScope, "fallbackPolicy": constraints.FallbackPolicy, "updatedAt": now,
		}
		if constraints.PinnedNodeID != "" {
			record["selectionMode"] = "pinned"
			record["pinnedNodeId"] = constraints.PinnedNodeID
		}
		projection, encodeErr := json.Marshal(record)
		if encodeErr != nil {
			return encodeErr
		}
		err = appstate.WriteRawKV(ctx, tx, assignmentKey, string(projection), now)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// encodeBinding 产出 Node normalizeEgressBinding 的落盘形状：
// 普通模式 {mode, proxyUrl, updatedAt}；pool 模式把 proxyUrl 归一化为空并带 scope/strategy。
func encodeBinding(binding Binding, now int64) ([]byte, error) {
	document := map[string]any{
		"mode":      binding.Mode,
		"proxyUrl":  binding.ProxyURL,
		"updatedAt": now,
	}
	if binding.Mode == ModePool {
		scope := PoolScope{Kind: "all", Groups: []string{}, Nodes: []string{}}
		if binding.PoolScope != nil {
			scope = *binding.PoolScope
		}
		scope.Groups = nonNilStrings(scope.Groups)
		scope.Nodes = nonNilStrings(scope.Nodes)
		document["scope"] = scope
		document["strategy"] = binding.PoolStrategy
	}
	return json.Marshal(document)
}

// View 返回与 Node readAccountEgressBinding 一致的 WebUI 形状。
func (binding Binding) View() map[string]any {
	view := map[string]any{
		"mode":      binding.Mode,
		"proxyUrl":  binding.ProxyURL,
		"updatedAt": binding.UpdatedAtMS,
	}
	if binding.Retired {
		// Node 的形状固定带 nodeId / groupId（缺省为空串），前端按「有没有值」提示改绑。
		view["retired"] = true
		view["nodeId"] = binding.NodeID
		view["groupId"] = binding.GroupID
		return view
	}
	if binding.Mode == ModePool {
		scope := PoolScope{Kind: "all", Groups: []string{}, Nodes: []string{}}
		if binding.PoolScope != nil {
			scope = *binding.PoolScope
		}
		view["scope"] = PoolScope{
			Kind:   scope.Kind,
			Groups: nonNilStrings(scope.Groups),
			Nodes:  nonNilStrings(scope.Nodes),
		}
		view["strategy"] = binding.PoolStrategy
	}
	return view
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
