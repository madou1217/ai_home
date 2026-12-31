package managementapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strconv"

	accountcore "github.com/madou1217/ai_home/core/accounts"
)

// AccountListRow is the existing public, credential-free account-page contract.
// Keep this projection separate from both the SQL reader and the HTTP handler.
type AccountListRow struct {
	Provider         string          `json:"provider"`
	AccountRef       string          `json:"accountRef"`
	DisplayID        string          `json:"displayId"`
	Enabled          bool            `json:"enabled"`
	Configured       bool            `json:"configured"`
	APIKeyMode       bool            `json:"apiKeyMode"`
	IsDefault        bool            `json:"isDefault"`
	IsMobile         bool            `json:"isMobile"`
	DisplayName      string          `json:"displayName"`
	Email            string          `json:"email"`
	AuthMode         string          `json:"authMode"`
	BaseURL          string          `json:"baseUrl"`
	PlanType         string          `json:"planType"`
	PlanName         string          `json:"planName"`
	SharedAccountKey string          `json:"sharedAccountKey"`
	RemainingPct     *float64        `json:"remainingPct"`
	UsageSnapshot    json.RawMessage `json:"usageSnapshot"`
	QuotaStatus      string          `json:"quotaStatus"`
	QuotaReason      string          `json:"quotaReason"`
	UpdatedAtMS      int64           `json:"updatedAt"`
	DisplayNames     []struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	} `json:"displayNames"`
}

type AccountListPage struct {
	Accounts []AccountListRow
	HasMore  bool
	AfterRef string
	Warnings []string
}

// ListAccountRows only reads persisted public facts. It never exports accounts,
// reads credentials, refreshes upstream quota or changes a default relationship.
func (client *Client) ListAccountRows(ctx context.Context, after string) (AccountListPage, error) {
	if !client.isValid() || ctx == nil {
		return AccountListPage{}, ErrInvalidRequest
	}
	query := url.Values{"limit": {"200"}}
	if after != "" {
		if _, err := accountcore.ParseAccountRef(after); err != nil {
			return AccountListPage{}, ErrInvalidRequest
		}
		query.Set("after_ref", after)
	}
	body, err := client.doDocumentRequest(ctx, http.MethodGet, client.baseURL+"/v1/management/webui/accounts?"+query.Encode(), nil)
	if err != nil {
		return AccountListPage{}, err
	}
	var response struct {
		OK       bool             `json:"ok"`
		Accounts []AccountListRow `json:"accounts"`
		Warnings []string         `json:"warnings"`
		Page     struct {
			HasMore bool   `json:"has_more"`
			After   string `json:"next_after_ref"`
		} `json:"page"`
	}
	if json.Unmarshal(body, &response) != nil || !response.OK || response.Accounts == nil {
		return AccountListPage{}, ErrInvalidResponse
	}
	// Required booleans must not silently turn into false on older/malformed
	// servers. The caller must see an unsupported contract, not invented facts.
	var required struct {
		Accounts []struct {
			Enabled    *bool `json:"enabled"`
			Configured *bool `json:"configured"`
			APIKeyMode *bool `json:"apiKeyMode"`
		} `json:"accounts"`
	}
	if json.Unmarshal(body, &required) != nil {
		return AccountListPage{}, ErrInvalidResponse
	}
	for i, row := range response.Accounts {
		if required.Accounts[i].Enabled == nil || required.Accounts[i].Configured == nil || required.Accounts[i].APIKeyMode == nil {
			return AccountListPage{}, ErrInvalidResponse
		}
		_, refErr := accountcore.ParseAccountRef(row.AccountRef)
		id, idErr := strconv.ParseInt(row.DisplayID, 10, 64)
		if refErr != nil || idErr != nil || id <= 0 || !validProviderID(row.Provider) {
			return AccountListPage{}, ErrInvalidResponse
		}
		if p := row.RemainingPct; p != nil && (math.IsNaN(*p) || math.IsInf(*p, 0) || *p < 0 || *p > 100) {
			return AccountListPage{}, ErrInvalidResponse
		}
	}
	if response.Page.HasMore {
		if _, err := accountcore.ParseAccountRef(response.Page.After); err != nil || response.Page.After == after || len(response.Accounts) == 0 {
			return AccountListPage{}, ErrInvalidResponse
		}
	}
	return AccountListPage{Accounts: response.Accounts, HasMore: response.Page.HasMore, AfterRef: response.Page.After, Warnings: response.Warnings}, nil
}
