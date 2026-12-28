package effortbindingwebui

import (
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/application/effortalign"
	"github.com/madou1217/ai_home/application/effortbinding"
	"github.com/madou1217/ai_home/core/inference"
)

type intentView struct {
	Source   string `json:"source"`
	Target   string `json:"target,omitempty"`
	Explicit bool   `json:"explicit"`
	Spec     string `json:"spec"`
}

type tierView struct {
	Priority int32                `json:"priority"`
	Rules    []effortbinding.Rule `json:"rules"`
}

type tierMatchView struct {
	TierIndex        int    `json:"tierIndex"`
	Priority         int32  `json:"priority"`
	TargetEffort     string `json:"targetEffort"`
	WireEffort       string `json:"wireEffort,omitempty"`
	Supported        bool   `json:"supported"`
	AdmissionAllowed bool   `json:"admissionAllowed"`
	Eligible         bool   `json:"eligible"`
}

type candidatePreviewView struct {
	AccountRef             string          `json:"accountRef"`
	Provider               string          `json:"provider"`
	CLIAccountID           string          `json:"cliAccountId,omitempty"`
	Label                  string          `json:"label"`
	AccountEnabled         bool            `json:"accountEnabled"`
	Ladder                 []string        `json:"ladder"`
	LadderKnown            bool            `json:"ladderKnown"`
	Matches                []tierMatchView `json:"matches"`
	FirstEligibleTierIndex int             `json:"firstEligibleTierIndex"`
	FirstWireEffort        string          `json:"firstWireEffort,omitempty"`
}

type previewPayload struct {
	Spec       *string `json:"spec"`
	Source     *string `json:"source"`
	Target     *string `json:"target"`
	Model      string  `json:"model"`
	Provider   string  `json:"provider"`
	AccountRef string  `json:"accountRef"`
}

func (handler *Handler) meta(response http.ResponseWriter, request *http.Request) {
	catalogMeta := CatalogMeta{}
	if handler.catalogMeta != nil {
		loaded, err := handler.catalogMeta(request.Context())
		if err != nil {
			writeError(response, http.StatusInternalServerError, "meta_unavailable", err.Error())
			return
		}
		catalogMeta = loaded
	}
	providers := catalogMeta.Providers
	if providers == nil {
		providers = []string{}
	}
	targets := catalogMeta.TargetsByProvider
	if targets == nil {
		targets = map[string][]string{}
	}
	accounts := catalogMeta.Accounts
	if accounts == nil {
		accounts = []AccountOption{}
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"ok":                true,
		"efforts":           canonicalEffortStrings(),
		"providers":         providers,
		"targetsByProvider": targets,
		"accounts":          accounts,
		"generation":        handler.service.Generation(),
	})
}

func (handler *Handler) preview(response http.ResponseWriter, request *http.Request) {
	var payload previewPayload
	if !decodeBody(response, request, &payload) {
		return
	}
	intent, err := resolvePreviewIntent(payload)
	if err != nil {
		writeServiceError(response, err)
		return
	}
	tiers := []effortbinding.Tier{}
	active := false
	if intent.Explicit {
		tiers = effortbinding.ExplicitTier(intent.Target)
		active = true
	} else {
		rules := make([]effortbinding.Rule, 0)
		for _, rule := range handler.service.List() {
			if rule.Enabled && rule.Source == string(intent.Source) {
				rules = append(rules, rule)
			}
		}
		if len(rules) > 0 {
			tiers = effortbinding.BuildTiers(rules)
			active = len(tiers) > 0
		}
	}
	tierViews := make([]tierView, 0, len(tiers))
	for _, tier := range tiers {
		tierViews = append(tierViews, tierView{Priority: tier.Priority, Rules: nonNilRules(tier.Rules)})
	}
	model := strings.TrimSpace(payload.Model)
	candidates := make([]candidatePreviewView, 0)
	if active && model != "" && handler.catalogMeta != nil {
		catalogMeta, metaErr := handler.catalogMeta(request.Context())
		if metaErr != nil {
			writeError(response, http.StatusInternalServerError, "meta_unavailable", metaErr.Error())
			return
		}
		candidates = handler.simulateCandidates(catalogMeta.Accounts, intent, tiers, model, payload.Provider, payload.AccountRef)
	}
	view := intentView{
		Source:   string(intent.Source),
		Target:   string(intent.Target),
		Explicit: intent.Explicit,
		Spec:     intent.Spec(),
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"ok":             true,
		"intent":         view,
		"active":         active,
		"model":          model,
		"tiers":          tierViews,
		"candidates":     candidates,
		"unboundDefault": !active,
		"note":           previewNote(active, model),
	})
}

func previewNote(active bool, model string) string {
	if !active {
		return "该客户端档位没有启用的持久化绑定，运行时将走现有自动阶梯对齐算法。"
	}
	if model == "" {
		return "绑定已生效；选择一个预览目标模型可查看各账号在每层的目标档位、线上发送值与命中顺序。"
	}
	return "Priority 越大越先尝试，同层合池；仅当某层全部候选不可用才进入下一层。目标 ultra 只匹配声明 ultra 的目标，线上发送值安全收敛为 max。"
}

func resolvePreviewIntent(payload previewPayload) (effortbinding.Intent, error) {
	if payload.Spec != nil && strings.TrimSpace(*payload.Spec) != "" {
		return effortbinding.ParseSpec(*payload.Spec)
	}
	source := ""
	if payload.Source != nil {
		source = strings.TrimSpace(*payload.Source)
	}
	if payload.Target != nil && strings.TrimSpace(*payload.Target) != "" {
		return effortbinding.ParseSpec(source + ":" + strings.TrimSpace(*payload.Target))
	}
	return effortbinding.ParseSpec(source)
}

func (handler *Handler) simulateCandidates(
	accounts []AccountOption,
	intent effortbinding.Intent,
	tiers []effortbinding.Tier,
	model string,
	providerFilter string,
	accountFilter string,
) []candidatePreviewView {
	providerFilter = strings.ToLower(strings.TrimSpace(providerFilter))
	accountFilter = strings.TrimSpace(accountFilter)
	filtered := make([]AccountOption, 0, len(accounts))
	for _, account := range accounts {
		if providerFilter != "" && providerFilter != effortbinding.TargetProviderAuto && strings.ToLower(account.Provider) != providerFilter {
			continue
		}
		if accountFilter != "" && account.AccountRef != accountFilter {
			continue
		}
		filtered = append(filtered, account)
	}
	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].Provider != filtered[j].Provider {
			return filtered[i].Provider < filtered[j].Provider
		}
		li, ri := accountSortID(filtered[i]), accountSortID(filtered[j])
		if li != ri {
			return li < ri
		}
		return filtered[i].AccountRef < filtered[j].AccountRef
	})
	const maxCandidates = 80
	out := make([]candidatePreviewView, 0, minInt(len(filtered), maxCandidates))
	for _, account := range filtered {
		if len(out) >= maxCandidates && account.AccountRef != accountFilter {
			break
		}
		ladderStrings := []string{}
		ladderEfforts := []inference.ReasoningEffort(nil)
		ladderKnown := false
		if handler.lookupEfforts != nil {
			ladderStrings, ladderKnown = handler.lookupEfforts(account.AccountRef, account.Provider, model)
			if ladderStrings == nil {
				ladderStrings = []string{}
			}
			ladderEfforts = make([]inference.ReasoningEffort, 0, len(ladderStrings))
			for _, value := range ladderStrings {
				ladderEfforts = append(ladderEfforts, inference.ReasoningEffort(value))
			}
		}
		matches := make([]tierMatchView, 0)
		firstEligible := -1
		firstWire := ""
		for index, tier := range tiers {
			// 只检查该账号是否属于本层规则作用域：先用该层规则找匹配档位。
			targetEffort, matched := effortbinding.TargetEffortForAccount(tier, account.Provider, account.AccountRef)
			if !matched {
				continue
			}
			wire, supported := effortalign.ResolveTargetEffort(targetEffort, ladderEfforts, ladderKnown)
			wireText := ""
			if supported {
				wireText = string(wire)
			}
			admissionOK := true
			if handler.admissionAllowed != nil {
				admissionOK = handler.admissionAllowed(account.AccountRef, model, string(targetEffort))
			}
			eligible := supported && admissionOK && account.Enabled
			if eligible && firstEligible < 0 {
				firstEligible = index
				firstWire = wireText
			}
			matches = append(matches, tierMatchView{
				TierIndex:        index,
				Priority:         tier.Priority,
				TargetEffort:     string(targetEffort),
				WireEffort:       wireText,
				Supported:        supported,
				AdmissionAllowed: admissionOK,
				Eligible:         eligible,
			})
		}
		if len(matches) == 0 && account.AccountRef != accountFilter {
			continue
		}
		_ = intent
		out = append(out, candidatePreviewView{
			AccountRef:             account.AccountRef,
			Provider:               account.Provider,
			CLIAccountID:           account.CLIAccountID,
			Label:                  account.Label,
			AccountEnabled:         account.Enabled,
			Ladder:                 ladderStrings,
			LadderKnown:            ladderKnown,
			Matches:                matches,
			FirstEligibleTierIndex: firstEligible,
			FirstWireEffort:        firstWire,
		})
	}
	return out
}

func accountSortID(account AccountOption) int64 {
	if account.CLIAccountID != "" {
		if value, err := strconv.ParseInt(account.CLIAccountID, 10, 64); err == nil {
			return value
		}
	}
	return 1 << 30
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
