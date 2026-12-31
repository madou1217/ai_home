package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/accounts/managementapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuicontrolplaneapi"
)

// lsListOrigin contains public provenance only, never a Management Key.
type lsListOrigin struct {
	Kind      string `json:"kind"`
	ProfileID string `json:"profileId"`
	Name      string `json:"name"`
}

type lsListSource struct {
	origin  *lsListOrigin
	client  *managementapi.Client
	home    string
	options lsOptions
	runtime commandRuntime
}

func newLSListSource(ctx context.Context, runtime commandRuntime, options lsOptions) (*lsListSource, error) {
	home, err := resolveAIHomeDir(runtime)
	if err != nil {
		return nil, err
	}
	source := &lsListSource{home: home, options: options, runtime: runtime}
	if options.Server == "" {
		return source, nil
	}
	store, err := webuicontrolplaneapi.ListProfiles(ctx, home)
	if err != nil {
		return nil, fmt.Errorf("读取已保存 Server 失败: %w", err)
	}
	requested := options.Server
	if strings.EqualFold(requested, "active") {
		requested = ""
	} else if findServerProfile(store, requested) == nil {
		// A short name is convenient, but ambiguous names never select a server.
		matches := []string{}
		for _, profile := range profileList(store) {
			if strings.Contains(strings.ToLower(textValueFromMap(profile, "name")), strings.ToLower(requested)) {
				matches = append(matches, textValueFromMap(profile, "id"))
			}
		}
		if len(matches) > 1 {
			return nil, errors.New("Server 名称匹配多个连接，请用 aih server ls 查看完整名称或 ID")
		}
		if len(matches) == 1 {
			requested = matches[0]
		}
	}
	profile, id, err := selectRemoteProfile(store, requested)
	if err != nil {
		return nil, err
	}
	source.client, err = managementapi.New(runtime.managementAPI, managementapi.Config{
		BaseURL: textValueFromMap(profile, "endpoint"), ManagementKey: textValueFromMap(profile, "managementKey"),
	})
	if err != nil {
		return nil, errors.New("所选 Server 缺少有效的管理连接，请检查 aih server ls")
	}
	source.origin = &lsListOrigin{Kind: "server", ProfileID: id, Name: lsCleanLine(textValueFromMap(profile, "name"))}
	return source, nil
}

func (source *lsListSource) load(ctx context.Context, detailed bool) (*lsData, error) {
	if source.client == nil {
		return loadLSDataMode(ctx, source.runtime, source.options, detailed)
	}
	// All requests are GETs against this fixed profile; no local fallback, no
	// credential export, no upstream quota refresh, and no profile activation.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	accounts := []*lsAccount{}
	warnings := []string{}
	seen := map[string]bool{}
	after := ""
	for page := 0; ; page++ {
		if page >= 100 {
			return nil, errors.New("远端账号列表超过读取上限，未返回截断结果")
		}
		result, err := source.client.ListAccountRows(ctx, after)
		if err != nil {
			return nil, fmt.Errorf("读取 Server %s 的账号失败（不会回退本机）: %w", source.origin.Name, err)
		}
		warnings = append(warnings, result.Warnings...)
		for _, row := range result.Accounts {
			if seen[row.AccountRef] {
				return nil, errors.New("远端账号分页重复，未返回混合结果")
			}
			seen[row.AccountRef] = true
			if !source.matches(row) {
				continue
			}
			accounts = append(accounts, buildLSRemoteAccount(row, time.Now()))
		}
		if !result.HasMore {
			break
		}
		after = result.AfterRef
	}
	if detailed {
		source.enrichRuntime(ctx, accounts)
		failed := 0
		for _, account := range accounts {
			if account.RuntimeReadFailed {
				failed++
			}
		}
		if failed > 0 {
			warnings = append(warnings, fmt.Sprintf("%d 个账号运行态未同步", failed))
		}
	}
	assignLSDuplicates(accounts)
	data, err := buildLSAccountData(accounts, source.options, time.Now())
	if err != nil {
		return nil, err
	}
	data.Source, data.Warnings = source.origin, warnings
	return data, nil
}

func (source *lsListSource) matches(row managementapi.AccountListRow) bool {
	if source.options.FilterID > 0 && row.DisplayID != fmt.Sprint(source.options.FilterID) {
		return false
	}
	if len(source.options.Providers) == 0 {
		return true
	}
	for _, provider := range source.options.Providers {
		if provider == row.Provider {
			return true
		}
	}
	return false
}

func (source *lsListSource) enrichRuntime(ctx context.Context, accounts []*lsAccount) {
	defer func() {
		for _, account := range accounts {
			if account.RuntimePending {
				account.RuntimePending, account.RuntimeReadFailed = false, true
			}
		}
	}()
	jobs := make(chan *lsAccount)
	var workers sync.WaitGroup
	for worker := 0; worker < minInt(4, len(accounts)); worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for account := range jobs {
				ref, err := accountcore.ParseAccountRef(account.Account.AccountRef)
				if err != nil {
					continue
				}
				requestCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
				state, err := source.client.GetAccountRuntimeState(requestCtx, ref)
				cancel()
				account.RuntimePending = false
				if err != nil || strings.TrimSpace(state.Status) == "" {
					var remote managementapi.RemoteError
					if errors.As(err, &remote) && remote.StatusCode == 404 && remote.Code == "account_not_found" {
						// The runtime endpoint also uses this code for an absent
						// runtime record. Keep it unobserved, never infer healthy.
						continue
					}
					account.RuntimeReadFailed = true
					continue
				}
				account.Runtime = lsRuntimeStatus{Status: state.Status, Reason: lsCleanLine(state.Reason)}
				if state.UntilMS > 0 {
					account.Runtime.Until = time.UnixMilli(state.UntilMS)
				}
				account.RuntimeBlocked = account.Runtime.blocked()
				account.Throttle = lsThrottleVariants(account.Account, account.Runtime, time.Now())
			}
		}()
	}
	for _, account := range accounts {
		select {
		case jobs <- account:
		case <-ctx.Done():
			close(jobs)
			workers.Wait()
			return
		}
	}
	close(jobs)
	workers.Wait()
}
