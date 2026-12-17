package webuiclientkeysapi

// 并发/速率的配置预览与账号覆盖读写。
//
// 并发与 RPM/TPM/每日 token 均由 application/admission 执行；effective 值用于 UI
// 展示与解释拒绝原因，不再只是“下一轮实现”的占位。

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/admission"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	coreclientkeys "github.com/madou1217/ai_home/core/clientkeys"
	"github.com/madou1217/ai_home/core/concurrency"
)

// ServeEffectiveConcurrency 返回某个 provider/账号/模型/Key 组合的生效值预览。
func (handler *Handler) ServeEffectiveConcurrency(response http.ResponseWriter, request *http.Request) {
	if !handler.authorize(response, request) {
		return
	}
	if request.Method != http.MethodGet {
		response.Header().Set("Allow", "GET")
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	controller := admission.Current()
	if controller == nil {
		writeError(response, http.StatusServiceUnavailable, "admission_unavailable")
		return
	}
	query := request.URL.Query()
	provider := strings.ToLower(strings.TrimSpace(query.Get("provider")))
	accountRef := strings.TrimSpace(query.Get("account"))
	if accountRef != "" {
		var ok bool
		provider, ok = handler.accountProvider(response, request, provider, accountRef)
		if !ok {
			return
		}
	}
	keyID := strings.TrimSpace(query.Get("key"))
	live := controller.Preview(admission.Request{Provider: provider, AccountRef: accountRef, Model: query.Get("model"), KeyID: keyID})
	if keyID != "" && keyID != coreclientkeys.MasterKeyID && !live.KeyKnown {
		writeError(response, http.StatusNotFound, "active_key_not_found")
		return
	}
	config, key := live.Config, live.Key
	writeJSON(response, http.StatusOK, map[string]any{
		"ok":                 true,
		"enforced":           true,
		"config":             config,
		"modelMax":           live.ModelLimit,
		"rateLimitsEnforced": true,
		"systemMax":          config.SystemMax,
		"accountMax":         live.AccountLimit,
		"keyMax":             key.MaxConcurrency,
		"accountRpmLimit":    live.AccountRPM,
		"accountTpmLimit":    live.AccountTPM,
		"keyRpmLimit":        key.RPMLimit,
		"keyTpmLimit":        key.TPMLimit,
		"keyDailyTokenLimit": key.DailyTokenLimit,
		"providerDefault":    config.ProviderDefaults[provider],
		"accountDefault":     config.AccountDefault,
		"effective":          live.Effective,
		"queueLimit":         config.QueueLimit,
		"queueWaitTimeoutMs": config.QueueWaitTimeoutMS,
		"retryAfterSeconds":  config.RetryAfterSeconds,
		"inFlight": map[string]any{
			"system":  live.SystemInFlight,
			"account": live.AccountInFlight,
			"model":   live.ModelInFlight,
			"key":     live.KeyInFlight,
		},
	})
}

// ServeAccountConcurrency 读写账号/账号+模型的并发覆盖。
func (handler *Handler) ServeAccountConcurrency(response http.ResponseWriter, request *http.Request) {
	if !handler.authorize(response, request) {
		return
	}
	if handler.limits == nil {
		writeError(response, http.StatusServiceUnavailable, "limits_unavailable")
		return
	}
	accountRef := strings.TrimSpace(request.PathValue("accountRef"))
	if accountRef == "" {
		writeError(response, http.StatusBadRequest, "invalid_account")
		return
	}
	if _, ok := handler.accountProvider(response, request, request.PathValue("provider"), accountRef); !ok {
		return
	}
	switch request.Method {
	case http.MethodGet:
		limits, err := handler.limits.ListAccountConcurrencyLimits(request.Context())
		if err != nil {
			writeError(response, http.StatusInternalServerError, "limits_read_failed")
			return
		}
		filtered := make([]concurrency.AccountLimit, 0, len(limits))
		for _, limit := range limits {
			if limit.AccountRef == accountRef {
				filtered = append(filtered, limit)
			}
		}
		writeJSON(response, http.StatusOK, map[string]any{"ok": true, "limits": filtered})
	case http.MethodPut:
		var payload struct {
			ModelID        string `json:"modelId"`
			MaxConcurrency int    `json:"maxConcurrency"`
			RPMLimit       int    `json:"rpmLimit"`
			TPMLimit       int    `json:"tpmLimit"`
			Delete         bool   `json:"delete"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(response, request.Body, 1<<20)).Decode(&payload); err != nil {
			writeError(response, http.StatusBadRequest, "invalid_payload")
			return
		}
		payload.ModelID = strings.TrimSpace(payload.ModelID)
		if payload.Delete {
			if _, err := handler.limits.DeleteAccountConcurrencyLimit(request.Context(), accountRef, payload.ModelID); err != nil {
				writeError(response, http.StatusInternalServerError, "limits_write_failed")
				return
			}
			writeJSON(response, http.StatusOK, map[string]any{"ok": true, "deleted": true, "applied": handler.refreshLimits(request)})
			return
		}
		if payload.MaxConcurrency < 0 || payload.RPMLimit < 0 || payload.TPMLimit < 0 {
			writeError(response, http.StatusBadRequest, "invalid_limits")
			return
		}
		limit := concurrency.AccountLimit{
			AccountRef:     accountRef,
			ModelID:        payload.ModelID,
			MaxConcurrency: payload.MaxConcurrency,
			RPMLimit:       payload.RPMLimit,
			TPMLimit:       payload.TPMLimit,
		}
		if err := handler.limits.SetAccountConcurrencyLimit(request.Context(), limit); err != nil {
			writeError(response, http.StatusInternalServerError, "limits_write_failed")
			return
		}
		writeJSON(response, http.StatusOK, map[string]any{"ok": true, "limit": limit, "applied": handler.refreshLimits(request)})
	default:
		response.Header().Set("Allow", "GET, PUT")
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed")
	}
}

// Resolve the account on the selected server before reading or writing an override.
func (handler *Handler) accountProvider(w http.ResponseWriter, r *http.Request, provider, raw string) (string, bool) {
	if handler.limits == nil {
		writeError(w, http.StatusServiceUnavailable, "limits_unavailable")
		return "", false
	}
	ref, err := accountcore.ParseAccountRef(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_account")
		return "", false
	}
	account, err := handler.limits.GetByRef(r.Context(), ref)
	if err != nil && !errors.Is(err, accountapp.ErrAccountNotFound) {
		writeError(w, http.StatusInternalServerError, "account_read_failed")
		return "", false
	}
	if err != nil || account.Ref() != ref || provider != "" && account.ProviderID() != provider {
		writeError(w, http.StatusNotFound, "account_not_found")
		return "", false
	}
	return account.ProviderID(), true
}

func (handler *Handler) refreshLimits(request *http.Request) bool {
	controller := admission.Current()
	return controller != nil && controller.RefreshAccountLimits(request.Context(), handler.limits) == nil
}
