package managementproxy

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

const poolPath = "/v1/management/webui/egress-pool"

// PoolPage intentionally omits account history, controller URLs, work dirs
// and other fields that are not part of the CLI's resource view.
type PoolPage struct {
	OK        bool `json:"ok"`
	Available bool `json:"available"`
	Status    *struct {
		Ready                  bool     `json:"ready"`
		LaneSlots              *int     `json:"laneSlots,omitempty"`
		LaneCount              *int     `json:"laneCount,omitempty"`
		LaneOverflowAccounts   []string `json:"laneOverflowAccounts,omitempty"`
		ReducedSessionAccounts []string `json:"reducedSessionAccounts,omitempty"`
		SharedFallbackAccounts []string `json:"sharedFallbackAccounts,omitempty"`
		ActiveNodeID           string   `json:"activeNodeId"`
		ActiveNodeLabel        string   `json:"activeNodeLabel"`
	} `json:"status"`
	Pools []struct {
		ID        string `json:"poolId"`
		Name      string `json:"name"`
		GroupName string `json:"groupName"`
		Enabled   bool   `json:"enabled"`
		NodeCount int    `json:"nodeCount"`
	} `json:"pools"`
	Nodes []struct {
		ID      string   `json:"nodeId"`
		Label   string   `json:"label"`
		PoolIDs []string `json:"poolIds"`
		Blocked bool     `json:"blocked"`
		Cooling bool     `json:"cooling"`
	} `json:"nodes"`
	Pagination *struct {
		Page      int `json:"page"`
		PageCount int `json:"pageCount"`
		Total     int `json:"total"`
	} `json:"pagination"`
}

func (client *Client) PoolPage(ctx context.Context, poolID, query string, page int) (*PoolPage, error) {
	params := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {"50"}, "poolId": {poolID}, "query": {query}}
	var result PoolPage
	if err := client.call(ctx, http.MethodGet, poolPath+"?"+params.Encode(), nil, &result); err != nil {
		return nil, err
	}
	if !result.OK || result.Pools == nil || (result.Available && result.Pagination == nil) {
		return nil, errors.New("服务端未返回代理池目录，请确认服务版本")
	}
	if poolID != "" {
		found := false
		for _, p := range result.Pools {
			if p.ID == poolID {
				found = true
				break
			}
		}
		if !found {
			return nil, errors.New("代理池不存在或已删除，请用 aih proxy pool 核对池 ID")
		}
		for _, n := range result.Nodes {
			if !slices.Contains(n.PoolIDs, poolID) {
				return nil, errors.New("服务端返回了所选代理池以外的节点")
			}
		}
	}
	return &result, nil
}
