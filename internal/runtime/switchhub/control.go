package switchhub

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/runtime/launchselection"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
)

type AccountSummary struct {
	AccountRef string `json:"account_ref"`
	AccountID  string `json:"account_id"`
	ProviderID string `json:"provider_id"`
}

type ProxyStatus struct {
	OK              bool           `json:"ok"`
	PID             int            `json:"pid"`
	ProxyKind       string         `json:"proxy_kind"`
	Current         AccountSummary `json:"current"`
	Inflight        int            `json:"inflight"`
	CooldownWaiters int            `json:"cooldown_waiters"`
}

type SwitchOutcome struct {
	OK                bool           `json:"ok"`
	Error             string         `json:"error,omitempty"`
	From              AccountSummary `json:"from"`
	To                AccountSummary `json:"to"`
	CancelledInflight int            `json:"cancelled_inflight"`
	WokeCooldown      bool           `json:"woke_cooldown"`
	CooldownWaiters   int            `json:"cooldown_waiters"`
}

type controlDescriptor struct {
	Version     int    `json:"version"`
	PID         int    `json:"pid"`
	LaunchToken string `json:"launch_token"`
	Provider    string `json:"provider"`
	ProxyKind   string `json:"proxy_kind"`
	URL         string `json:"url"`
	Token       string `json:"token"`
	UpdatedAtMs int64  `json:"updated_at_ms"`
}

// ControlClient talks to a pane's loopback auto-switch proxy control surface.
type ControlClient struct {
	home string
	http *http.Client
}

func NewControlClient(home string) *ControlClient {
	return &ControlClient{
		home: strings.TrimSpace(home),
		http: &http.Client{
			Transport: &http.Transport{Proxy: nil},
			Timeout:   4 * time.Second,
		},
	}
}

func (c *ControlClient) loadDescriptor(panePID int) (controlDescriptor, error) {
	if panePID <= 0 {
		return controlDescriptor{}, errors.New("无效的 pane PID")
	}
	path := filepath.Join(c.home, "run", "auto-switch-control", fmt.Sprintf("pane-%d.json", panePID))
	raw, err := os.ReadFile(path)
	if err != nil {
		return controlDescriptor{}, err
	}
	var desc controlDescriptor
	if json.Unmarshal(raw, &desc) != nil || desc.PID != panePID || strings.TrimSpace(desc.Token) == "" {
		return controlDescriptor{}, errors.New("控制描述不匹配当前 pane 进程")
	}
	if !strings.HasPrefix(desc.URL, "http://127.0.0.1:") && !strings.HasPrefix(desc.URL, "http://[::1]:") {
		return controlDescriptor{}, errors.New("控制地址不是环回地址")
	}
	return desc, nil
}

// Probe checks that a live manual-switch control server belongs to panePID.
func (c *ControlClient) Probe(ctx context.Context, panePID int) (ProxyStatus, bool) {
	desc, err := c.loadDescriptor(panePID)
	if err != nil {
		return ProxyStatus{}, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, desc.URL+"/__aih/switch-control/status", nil)
	if err != nil {
		return ProxyStatus{}, false
	}
	req.Header.Set("X-Aih-Control-Token", desc.Token)
	resp, err := c.http.Do(req)
	if err != nil {
		return ProxyStatus{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ProxyStatus{}, false
	}
	var st ProxyStatus
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&st) != nil || !st.OK || st.PID != panePID {
		return ProxyStatus{}, false
	}
	return st, true
}

func (c *ControlClient) Switch(ctx context.Context, panePID int, accountRef string, cancelInflight bool) (SwitchOutcome, error) {
	desc, err := c.loadDescriptor(panePID)
	if err != nil {
		return SwitchOutcome{}, err
	}
	payload, _ := json.Marshal(map[string]any{
		"account_ref":     strings.TrimSpace(accountRef),
		"cancel_inflight": cancelInflight,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, desc.URL+"/__aih/switch-control/switch", bytes.NewReader(payload))
	if err != nil {
		return SwitchOutcome{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Aih-Control-Token", desc.Token)
	resp, err := c.http.Do(req)
	if err != nil {
		return SwitchOutcome{}, err
	}
	defer resp.Body.Close()
	var out SwitchOutcome
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if json.Unmarshal(raw, &out) != nil {
		return SwitchOutcome{}, errors.New("切号响应格式无效")
	}
	if !out.OK {
		if strings.TrimSpace(out.Error) == "" {
			out.Error = fmt.Sprintf("切号失败（HTTP %d）", resp.StatusCode)
		}
		return out, errors.New(out.Error)
	}
	return out, nil
}

// AccountItem is one selectable account in the popup picker.
type AccountItem struct {
	Ref           string
	ProviderID    string
	CLIID         string
	Plan          string
	UsageLabel    string
	RemainingPct  *float64
	ResetIn       string
	CooldownUntil time.Time
	CooldownKind  string
	Blocked       bool
	BlockLabel    string
	BlockReason   string
}

func accountPoolFor(provider string) []string {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		return nil
	}
	pool := launchselection.ProviderPool(p)
	if len(pool) == 0 {
		return []string{p}
	}
	return pool
}

// SupportsProxySwitch reports whether provider has an in-session proxy path.
func SupportsProxySwitch(provider string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	return p == "agy" || p == "codebuddy" || p == "codebuddycn" || p == "opencode"
}

// ListAccounts reads enabled accounts (references only, never credentials)
// together with quota and cooldown metadata for display in the popup.
func ListAccounts(ctx context.Context, home, provider string) ([]AccountItem, error) {
	pool := accountPoolFor(provider)
	if len(pool) == 0 {
		return nil, errors.New("无法识别当前会话 provider 的账号池")
	}
	dbPath, err := appstate.DatabasePath(strings.TrimSpace(home))
	if err != nil {
		return nil, err
	}
	db, err := appstate.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	placeholders := make([]string, 0, len(pool))
	args := make([]any, 0, len(pool))
	for _, member := range pool {
		placeholders = append(placeholders, "?")
		args = append(args, member)
	}
	rows, err := db.QueryContext(ctx,
		"SELECT account_ref, provider_id, cli_account_id FROM accounts WHERE enabled = 1 AND provider_id IN ("+
			strings.Join(placeholders, ",")+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]AccountItem, 0, 32)
	for rows.Next() {
		var (
			ref, providerID string
			cliIDRaw        sql.NullInt64
		)
		if scanErr := rows.Scan(&ref, &providerID, &cliIDRaw); scanErr != nil {
			continue
		}
		cliID := ""
		if cliIDRaw.Valid {
			cliID = strconv.FormatInt(cliIDRaw.Int64, 10)
		}
		items = append(items, AccountItem{Ref: ref, ProviderID: providerID, CLIID: cliID})
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, rowsErr
	}

	// Cooldowns from account_runtime_state (display hint only; manual switch can
	// still override transient cooldowns by user choice).
	cooldowns := make(map[string]struct {
		until time.Time
		kind  string
	})
	nowMS := time.Now().UnixMilli()
	if cRows, cErr := db.QueryContext(ctx,
		"SELECT account_ref, MAX(cooldown_until_ms) AS until_ms, COALESCE(MAX(cooldown_kind), '') FROM account_runtime_state WHERE cooldown_until_ms > ? GROUP BY account_ref",
		nowMS); cErr == nil {
		for cRows.Next() {
			var ref, kind string
			var untilMS int64
			if sErr := cRows.Scan(&ref, &untilMS, &kind); sErr == nil {
				cooldowns[ref] = struct {
					until time.Time
					kind  string
				}{until: time.UnixMilli(untilMS), kind: kind}
			}
		}
		cRows.Close()
	}

	blocks := make(map[string]struct{ label, reason string })
	if bRows, bErr := db.QueryContext(ctx,
		"SELECT account_ref, kind, reason, MAX(until_ms) FROM account_runtime_blocks WHERE until_ms > ? GROUP BY account_ref",
		nowMS); bErr == nil {
		for bRows.Next() {
			var ref, kind, reason string
			var untilMS int64
			if sErr := bRows.Scan(&ref, &kind, &reason, &untilMS); sErr == nil {
				label := "已封锁"
				if kind == "reauthentication_required" {
					label = "需重登"
				}
				blocks[ref] = struct{ label, reason string }{label, reason}
			}
		}
		bRows.Close()
	}

	for idx := range items {
		item := &items[idx]
		if b, ok := blocks[item.Ref]; ok {
			item.Blocked = true
			item.BlockLabel = b.label
			item.BlockReason = b.reason
		}
		if cd, ok := cooldowns[item.Ref]; ok {
			item.CooldownUntil = cd.until
			item.CooldownKind = cd.kind
		}
	}

	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		ai, aErr := strconv.Atoi(a.CLIID)
		bi, bErr := strconv.Atoi(b.CLIID)
		if aErr == nil && bErr == nil && ai != bi {
			return ai < bi
		}
		if a.ProviderID != b.ProviderID {
			return a.ProviderID < b.ProviderID
		}
		return a.CLIID < b.CLIID
	})
	return items, nil
}

// EnrichAccountsUsage fills Plan/UsageLabel/RemainingPct asynchronously-friendly.
// Callers should load ListAccounts first for instant first paint, then run this
// in a worker and update rows on completion (never block first frame).
func EnrichAccountsUsage(ctx context.Context, home string, items []AccountItem) []AccountItem {
	out := append([]AccountItem(nil), items...)
	for i := range out {
		if ctx.Err() != nil {
			return out
		}
		uCtx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
		snapshot, _ := terminaltitle.ReadUsageSnapshot(uCtx, home, out[i].Ref)
		cancel()
		out[i].Plan = snapshot.Plan
		if len(snapshot.Frames) > 0 {
			out[i].UsageLabel = snapshot.Frames[0].Label
			out[i].RemainingPct = snapshot.Frames[0].RemainingPct
			out[i].ResetIn = snapshot.Frames[0].ResetIn
		}
	}
	return out
}
