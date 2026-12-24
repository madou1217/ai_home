package codexagents

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

const (
	// GlobalKey 是在 app_kv 存储全局 Codex Agents 配置的唯一键。
	GlobalKey = "config:codex-agents"
	// AccountKeyPrefix 是在 app_kv 存储账号级 Codex Agents 覆盖的前缀。
	AccountKeyPrefix = "account:codex-agents:"
)

// ErrAccountRequired 表示必须提供有效的 Codex 账号引用。
var ErrAccountRequired = errors.New("codex_agents_account_required")

// AccountIdentity 描述单个 Codex 账号的基础元数据与认证类型。
type AccountIdentity struct {
	AccountRef  string `json:"accountRef"`
	ProviderID  string `json:"providerId"`
	AuthKind    string `json:"authKind"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email,omitempty"`
	Enabled     bool   `json:"enabled"`
}

// Store 负责读写 app_kv 中的全局与账号级 Codex Agents 配置。
type Store struct {
	aiHomeDir    string
	databasePath string
}

// NewStore 绑定单个 AIH 数据目录下的数据库。
func NewStore(aiHomeDir string) (*Store, error) {
	path, err := appstate.DatabasePath(aiHomeDir)
	if err != nil {
		return nil, err
	}
	return &Store{
		aiHomeDir:    strings.TrimSpace(aiHomeDir),
		databasePath: path,
	}, nil
}

// AIHomeDir 返回绑定的数据根目录。
func (s *Store) AIHomeDir() string {
	if s == nil {
		return ""
	}
	return s.aiHomeDir
}

// Global 读取全局 Codex Agents 配置；尚未配置时返回默认初始配置（全部关闭）。
func (s *Store) Global(ctx context.Context) (GlobalConfig, error) {
	if s == nil || s.databasePath == "" {
		return DefaultGlobalConfig(), nil
	}
	raw, found, err := appstate.ReadKV(ctx, s.databasePath, GlobalKey)
	if err != nil {
		return GlobalConfig{}, err
	}
	if !found || strings.TrimSpace(raw) == "" {
		return DefaultGlobalConfig(), nil
	}
	var cfg GlobalConfig
	if unmarshalErr := json.Unmarshal([]byte(raw), &cfg); unmarshalErr != nil {
		return DefaultGlobalConfig(), nil
	}
	return cfg.Normalize(), nil
}

// SaveGlobal 校验并持久化全局 Codex Agents 配置。
func (s *Store) SaveGlobal(ctx context.Context, cfg GlobalConfig, options ValidateOptions) (GlobalConfig, []ValidationIssue, error) {
	normalized := cfg.Normalize()
	if len(options.EmbeddedEffortModels) > 0 {
		normalized.Profiles.AIHServer = normalized.Profiles.AIHServer.ApplyEmbeddedEfforts(options.EmbeddedEffortModels)
		normalized.Profiles.OAuth = normalized.Profiles.OAuth.ApplyEmbeddedEfforts(options.EmbeddedEffortModels)
	}
	if issues := normalized.Validate(options); len(issues) > 0 {
		return GlobalConfig{}, issues, nil
	}
	normalized.UpdatedAt = time.Now().UnixMilli()
	raw, err := json.Marshal(normalized)
	if err != nil {
		return GlobalConfig{}, nil, err
	}
	if err := appstate.WriteKV(ctx, s.databasePath, GlobalKey, string(raw), normalized.UpdatedAt); err != nil {
		return GlobalConfig{}, nil, err
	}
	return normalized, nil, nil
}

// Account 读取指定账号的 Codex Agents 配置；未配置时返回 nil, false, nil。
func (s *Store) Account(ctx context.Context, accountRef string) (*AccountConfig, bool, error) {
	ref := strings.TrimSpace(accountRef)
	if s == nil || s.databasePath == "" || ref == "" {
		return nil, false, nil
	}
	raw, found, err := appstate.ReadKV(ctx, s.databasePath, AccountKeyPrefix+ref)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return nil, false, err
	}
	var cfg AccountConfig
	if unmarshalErr := json.Unmarshal([]byte(raw), &cfg); unmarshalErr != nil {
		return nil, false, nil
	}
	normalized := cfg.Normalize()
	return &normalized, true, nil
}

// SaveAccount 保存指定账号的覆盖配置；当 mode == inherit 时删除覆盖键以继承全局。
func (s *Store) SaveAccount(
	ctx context.Context,
	accountRef string,
	cfg AccountConfig,
	options ValidateOptions,
) (AccountConfig, []ValidationIssue, error) {
	ref := strings.TrimSpace(accountRef)
	if ref == "" {
		return AccountConfig{}, nil, ErrAccountRequired
	}
	normalized := cfg.Normalize()
	if normalized.Mode == OverrideInherit {
		if err := appstate.DeleteKV(ctx, s.databasePath, AccountKeyPrefix+ref); err != nil {
			return AccountConfig{}, nil, err
		}
		globalCfg, err := s.Global(ctx)
		if err != nil {
			return AccountConfig{}, nil, err
		}
		return DefaultAccountConfig(globalCfg), nil, nil
	}
	if len(options.EmbeddedEffortModels) > 0 {
		normalized.Profiles.AIHServer = normalized.Profiles.AIHServer.ApplyEmbeddedEfforts(options.EmbeddedEffortModels)
		normalized.Profiles.OAuth = normalized.Profiles.OAuth.ApplyEmbeddedEfforts(options.EmbeddedEffortModels)
	}
	if issues := normalized.Validate(options); len(issues) > 0 {
		return AccountConfig{}, issues, nil
	}
	normalized.UpdatedAt = time.Now().UnixMilli()
	raw, err := json.Marshal(normalized)
	if err != nil {
		return AccountConfig{}, nil, err
	}
	if err := appstate.WriteKV(ctx, s.databasePath, AccountKeyPrefix+ref, string(raw), normalized.UpdatedAt); err != nil {
		return AccountConfig{}, nil, err
	}
	return normalized, nil, nil
}

// ListAccountOverrides 一次读取全部已保存的账号覆盖映射（accountRef -> AccountConfig）。
func (s *Store) ListAccountOverrides(ctx context.Context) (map[string]AccountConfig, error) {
	out := make(map[string]AccountConfig)
	if s == nil || s.databasePath == "" {
		return out, nil
	}
	db, err := appstate.OpenReadOnly(ctx, s.databasePath)
	if err != nil {
		return out, nil
	}
	defer func() { _ = db.Close() }()
	rows, err := appstate.ReadRawKVPrefix(ctx, db, AccountKeyPrefix)
	if err != nil {
		return nil, err
	}
	for key, raw := range rows {
		ref := strings.TrimPrefix(key, AccountKeyPrefix)
		if ref == "" || strings.TrimSpace(raw) == "" {
			continue
		}
		var cfg AccountConfig
		if json.Unmarshal([]byte(raw), &cfg) != nil {
			continue
		}
		out[ref] = cfg.Normalize()
	}
	return out, nil
}

// Resolve 读取全局与账号覆盖，并返回按优先级裁决后的最终配置。
func (s *Store) Resolve(ctx context.Context, accountRef string, driveMode DriveMode) (Resolution, error) {
	globalCfg, err := s.Global(ctx)
	if err != nil {
		return Resolution{}, err
	}
	var accountCfg *AccountConfig
	if ref := strings.TrimSpace(accountRef); ref != "" {
		loaded, found, accErr := s.Account(ctx, ref)
		if accErr != nil {
			return Resolution{}, accErr
		}
		if found {
			accountCfg = loaded
		}
	}
	return Resolve(globalCfg, accountCfg, driveMode, accountRef), nil
}

// LookupAccount 查询账号是否存在、所属 Provider 及认证类型。
func (s *Store) LookupAccount(ctx context.Context, accountRef string) (AccountIdentity, bool, error) {
	ref := strings.TrimSpace(accountRef)
	if s == nil || s.databasePath == "" || ref == "" {
		return AccountIdentity{}, false, nil
	}
	db, err := appstate.OpenReadOnly(ctx, s.databasePath)
	if err != nil {
		return AccountIdentity{}, false, nil
	}
	defer func() { _ = db.Close() }()
	var item AccountIdentity
	var authKind, displayName, email sql.NullString
	var enabled int
	err = db.QueryRowContext(ctx, `
		SELECT a.account_ref, a.provider_id, a.enabled,
		       COALESCE(c.auth_kind, ''),
		       COALESCE(NULLIF(TRIM(u.display_name), ''), NULLIF(TRIM(p.display_name), ''), ''),
		       COALESCE(p.email, '')
		  FROM accounts a
		  LEFT JOIN account_credentials c ON c.account_ref = a.account_ref
		  LEFT JOIN account_profiles p ON p.account_ref = a.account_ref
		  LEFT JOIN account_ui_state u ON u.account_ref = a.account_ref
		 WHERE a.account_ref = ?`, ref).Scan(
		&item.AccountRef,
		&item.ProviderID,
		&enabled,
		&authKind,
		&displayName,
		&email,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AccountIdentity{}, false, nil
	}
	if err != nil {
		return AccountIdentity{}, false, fmt.Errorf("查询账号失败: %w", err)
	}
	item.Enabled = enabled == 1
	item.AuthKind = strings.ToLower(strings.TrimSpace(authKind.String))
	item.DisplayName = strings.TrimSpace(displayName.String)
	item.Email = strings.TrimSpace(email.String)
	return item, true, nil
}

// ListCodexAccounts 返回全部 Codex 账号元数据，供高级设置页渲染账号覆盖总览表。
func (s *Store) ListCodexAccounts(ctx context.Context) ([]AccountIdentity, error) {
	if s == nil || s.databasePath == "" {
		return nil, nil
	}
	db, err := appstate.OpenReadOnly(ctx, s.databasePath)
	if err != nil {
		return nil, nil
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(ctx, `
		SELECT a.account_ref, a.provider_id, a.enabled,
		       COALESCE(c.auth_kind, ''),
		       COALESCE(NULLIF(TRIM(u.display_name), ''), NULLIF(TRIM(p.display_name), ''), ''),
		       COALESCE(p.email, '')
		  FROM accounts a
		  LEFT JOIN account_credentials c ON c.account_ref = a.account_ref
		  LEFT JOIN account_profiles p ON p.account_ref = a.account_ref
		  LEFT JOIN account_ui_state u ON u.account_ref = a.account_ref
		 WHERE a.provider_id = 'codex'
		 ORDER BY a.cli_account_id ASC, a.account_ref ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]AccountIdentity, 0)
	for rows.Next() {
		var item AccountIdentity
		var enabled int
		if scanErr := rows.Scan(
			&item.AccountRef,
			&item.ProviderID,
			&enabled,
			&item.AuthKind,
			&item.DisplayName,
			&item.Email,
		); scanErr != nil {
			continue
		}
		item.Enabled = enabled == 1
		item.AuthKind = strings.ToLower(strings.TrimSpace(item.AuthKind))
		item.DisplayName = strings.TrimSpace(item.DisplayName)
		item.Email = strings.TrimSpace(item.Email)
		out = append(out, item)
	}
	return out, rows.Err()
}
