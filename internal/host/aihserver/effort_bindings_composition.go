package aihserver

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/effortbinding"
	"github.com/madou1217/ai_home/application/modelmetadata"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/effortbindingkv"
	"github.com/madou1217/ai_home/internal/transport/http/effortbindingwebui"
)

// effortBindingRuntime 是 effort 绑定在宿主内的共享组合：Canonical、familyRelay 与
// 管理 API 共用同一个 Store，保证「保存即生效」且运行时读的是无锁内存快照。
type effortBindingRuntime struct {
	store *effortbinding.Store
	webUI http.Handler
}

func newEffortBindingRuntime(
	ctx context.Context,
	aiHomeDir string,
	catalog *providers.Catalog,
	accountStore *sqliteaccount.Store,
	capabilities modelmetadata.Catalog,
	authorizer effortbindingwebui.Authorizer,
) (*effortBindingRuntime, error) {
	databasePath, err := appstate.DatabasePath(aiHomeDir)
	if err != nil {
		return nil, fmt.Errorf("解析 effort 绑定数据库路径失败: %w", err)
	}
	ebStore := effortbinding.NewStore(effortbindingkv.Repository{DatabasePath: databasePath})
	if err := ebStore.Restore(ctx); err != nil {
		return nil, fmt.Errorf("恢复 effort 绑定规则失败: %w", err)
	}
	service, err := effortbinding.NewService(ebStore, catalog)
	if err != nil {
		return nil, fmt.Errorf("创建 effort 绑定服务失败: %w", err)
	}
	accountLadders, _ := capabilities.(modelmetadata.AccountLadderReader)
	webUI, err := effortbindingwebui.NewHandler(effortbindingwebui.Dependencies{
		Authorizer: authorizer,
		Service:    service,
		CatalogMeta: func(ctx context.Context) (effortbindingwebui.CatalogMeta, error) {
			return buildEffortBindingCatalogMeta(ctx, catalog, accountStore)
		},
		LookupEfforts: func(accountRef string, providerID string, modelID string) ([]string, bool) {
			if accountLadders == nil {
				return nil, false
			}
			ladder, found := accountLadders.LookupAccountReasoningEfforts(accountRef, providerID, modelID)
			out := make([]string, 0, len(ladder))
			for _, effort := range ladder {
				out = append(out, string(effort))
			}
			return out, found
		},
		AdmissionAllowed: func(accountRef string, modelID string, effort string) bool {
			if accountStore == nil {
				return true
			}
			ref, refErr := accountcore.ParseAccountRef(strings.TrimSpace(accountRef))
			model, modelErr := runtimecore.NewModelID(strings.TrimSpace(modelID))
			if refErr != nil || modelErr != nil {
				return false
			}
			return accountStore.RelayEffortAllowed(ref, model, inference.ReasoningEffort(effort))
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建 effort 绑定 WebUI 接口失败: %w", err)
	}
	return &effortBindingRuntime{store: ebStore, webUI: webUI}, nil
}

func buildEffortBindingCatalogMeta(
	ctx context.Context,
	catalog *providers.Catalog,
	accountStore *sqliteaccount.Store,
) (effortbindingwebui.CatalogMeta, error) {
	result := effortbindingwebui.CatalogMeta{
		Providers:         []string{},
		TargetsByProvider: map[string][]string{},
		Accounts:          []effortbindingwebui.AccountOption{},
	}
	if catalog != nil {
		result.Providers = providerIDs(catalog)
	}
	if accountStore != nil {
		if models, err := accountStore.ListRoutableModels(ctx); err == nil {
			result.TargetsByProvider = groupAliasTargets(models)
		}
		accounts, err := listEffortBindingAccounts(ctx, accountStore)
		if err != nil {
			return result, err
		}
		result.Accounts = accounts
	}
	return result, nil
}

func listEffortBindingAccounts(
	ctx context.Context,
	accountStore *sqliteaccount.Store,
) ([]effortbindingwebui.AccountOption, error) {
	options := make([]effortbindingwebui.AccountOption, 0)
	var afterRef accountcore.AccountRef
	for {
		query, err := accountapp.NewOverviewQuery(afterRef, accountapp.MaxOverviewLimit)
		if err != nil {
			return nil, err
		}
		overviews, err := accountStore.ListAccountOverviews(ctx, query)
		if err != nil {
			return nil, err
		}
		for _, overview := range overviews {
			account := overview.Account()
			if !overview.HasCredential() {
				continue
			}
			provider := strings.ToLower(strings.TrimSpace(account.ProviderID()))
			email := strings.TrimSpace(overview.Email())
			cliID := ""
			selector := strings.ReplaceAll(account.Ref().String(), "acct_", "")
			if id := account.CLIAccountID().Int64(); id > 0 {
				cliID = strconv.FormatInt(id, 10)
				selector = cliID
			}
			label := provider + ":" + selector
			if email != "" {
				label += " · " + email
			} else {
				shortRef := account.Ref().String()
				if len(shortRef) > 13 {
					shortRef = shortRef[:13] + "…"
				}
				label += " · " + shortRef
			}
			options = append(options, effortbindingwebui.AccountOption{
				AccountRef:   account.Ref().String(),
				Provider:     provider,
				CLIAccountID: cliID,
				Label:        label,
				Email:        email,
				Enabled:      account.Enabled(),
			})
		}
		if len(overviews) < accountapp.MaxOverviewLimit {
			break
		}
		lastRef := overviews[len(overviews)-1].Account().Ref()
		if !lastRef.IsValid() || lastRef == afterRef {
			break
		}
		afterRef = lastRef
	}
	sort.Slice(options, func(i, j int) bool {
		if options[i].Provider != options[j].Provider {
			return options[i].Provider < options[j].Provider
		}
		left, leftErr := strconv.ParseInt(options[i].CLIAccountID, 10, 64)
		right, rightErr := strconv.ParseInt(options[j].CLIAccountID, 10, 64)
		if leftErr == nil && rightErr == nil && left != right {
			return left < right
		}
		return options[i].Label < options[j].Label
	})
	return options, nil
}
