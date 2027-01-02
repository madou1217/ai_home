package main

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/accounts/accountlistread"
	"github.com/madou1217/ai_home/internal/adapters/accounts/managementapi"
)

func buildLSRemoteAccount(row managementapi.AccountListRow, now time.Time) *lsAccount {
	id, _ := strconv.ParseInt(row.DisplayID, 10, 64) // validated at the API boundary
	raw := accountlistread.Account{
		AccountRef: row.AccountRef, Provider: row.Provider, CLIAccountID: id,
		Enabled: row.Enabled, HasProfile: true, DisplayName: row.DisplayName, Email: row.Email,
		AuthMode: row.AuthMode, SubscriptionKind: row.PlanType, IsDefault: row.IsDefault,
		UpdatedAt: time.UnixMilli(row.UpdatedAtMS),
	}
	var meta struct {
		Kind       string `json:"kind"`
		Source     string `json:"source"`
		CapturedAt int64  `json:"capturedAt"`
	}
	_ = json.Unmarshal(row.UsageSnapshot, &meta)
	raw.Snapshot = &accountlistread.UsageSnapshot{
		Kind: meta.Kind, Source: meta.Source, Payload: row.UsageSnapshot, CapturedAtMS: meta.CapturedAt,
		QuotaStatus: row.QuotaStatus, QuotaReason: row.QuotaReason,
	}
	if row.RemainingPct != nil {
		bps := int64(math.Round(*row.RemainingPct * 100))
		raw.Snapshot.RemainingBPS, raw.Snapshot.HasNumericRemaining = &bps, true
	}
	facts := lsIdentityFacts{BaseURL: row.BaseURL, PlanType: row.PlanType}
	for _, identity := range row.DisplayNames {
		switch strings.ToLower(identity.Type) {
		case "email":
			facts.Emails = append(facts.Emails, identity.Value)
		case "phone":
			facts.Phones = append(facts.Phones, identity.Value)
		default:
			facts.Nicknames = append(facts.Nicknames, identity.Value)
		}
	}
	account := &lsAccount{
		Account: raw, Configured: row.Configured, APIKeyMode: row.APIKeyMode,
		BaseURL: row.BaseURL, IsMobile: row.IsMobile, SharedAccountKey: row.SharedAccountKey,
		Runtime: lsRuntimeStatus{Status: "unknown"}, RuntimePending: true,
	}
	populateLSAccount(account, facts, now)
	// The shared constructor derives local runtime from SQL documents. A remote
	// runtime is unknown until the selected Server has answered its own GET.
	account.Runtime, account.RuntimeBlocked = lsRuntimeStatus{Status: "unknown"}, false
	account.Throttle = nil
	if account.PlanLabel == "" {
		account.PlanLabel = lsCleanLine(row.PlanName)
	}
	return account
}
