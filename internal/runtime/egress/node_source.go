package egress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/subaggregator"
)

// ProxySubscription 描述 proxy-pool.json 中的订阅源条目。
type ProxySubscription struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled *bool  `json:"enabled,omitempty"`
}

// IsEnabled 返回订阅源是否启用（缺省视作 true）。
func (sub ProxySubscription) IsEnabled() bool {
	if sub.Enabled == nil {
		return true
	}
	return *sub.Enabled
}

// ProxyNode 表示 proxy-pool.json 里的原始代理节点，不向外暴露敏感凭据。
type ProxyNode struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Protocol       string `json:"protocol"`
	Server         string `json:"server"`
	Port           int    `json:"port"`
	CountryCode    string `json:"countryCode"`
	CountryName    string `json:"countryName"`
	CountryFlag    string `json:"countryFlag"`
	SubscriptionID string `json:"subscriptionId"`
	LatencyMS      int64  `json:"latencyMs"`
	LastChecked    int64  `json:"lastChecked"`
	UUID           string `json:"uuid,omitempty"`
	Password       string `json:"password,omitempty"`
	Username       string `json:"username,omitempty"`
	// Raw 保留原始 JSON 字段供 mihomo 节点编译器使用，永不对外序列化。
	Raw             map[string]any `json:"-"`
	managedVerified bool
}

// EnabledFlag 判断该节点所属订阅是否启用（由订阅列表推导，单测也可直接构造）。
func (node ProxyNode) CredentialTag() string {
	if strings.TrimSpace(node.UUID) != "" {
		return strings.TrimSpace(node.UUID)
	}
	if strings.TrimSpace(node.Password) != "" {
		return strings.TrimSpace(node.Password)
	}
	return strings.TrimSpace(node.Username)
}

type proxyPoolStoreDoc struct {
	Version       int                 `json:"version"`
	Nodes         []json.RawMessage   `json:"nodes"`
	Subscriptions []ProxySubscription `json:"subscriptions"`
}

// ProxyPoolData 汇总节点库读取结果。
type ProxyPoolData struct {
	Nodes         []ProxyNode
	Subscriptions []ProxySubscription
	DisabledSubs  map[string]bool
}

// ReadProxyPoolData 读取 <aiHomeDir>/proxy-pool.json。不存在返回空数据，格式错误返回错误。
func ReadProxyPoolData(aiHomeDir string) (ProxyPoolData, error) {
	trimmedHome := strings.TrimSpace(aiHomeDir)
	if trimmedHome == "" {
		return ProxyPoolData{}, errors.New("egress_pool_ai_home_missing")
	}
	filePath := filepath.Join(trimmedHome, "proxy-pool.json")
	raw, err := os.ReadFile(filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ProxyPoolData{DisabledSubs: map[string]bool{}}, nil
		}
		return ProxyPoolData{}, fmt.Errorf("egress_pool_store_unavailable:%w", err)
	}
	var doc proxyPoolStoreDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ProxyPoolData{}, fmt.Errorf("egress_pool_nodes_read_failed:%w", err)
	}
	disabled := make(map[string]bool)
	for _, sub := range doc.Subscriptions {
		if sub.ID != "" && !sub.IsEnabled() {
			disabled[sub.ID] = true
		}
	}
	var registry *managedSSHRegistry
	nodes := make([]ProxyNode, 0, len(doc.Nodes))
	for _, item := range doc.Nodes {
		node, ok := decodeProxyNode(item)
		if ok {
			if node.ID == "" || IsRuntimeNodeName(node.ID) {
				delete(node.Raw, "id")
				node.ID = subaggregator.DeterministicNodeID(subaggregator.ProxyNode(node.Raw), node.SubscriptionID)
			}
			if node.Raw["managedBy"] == "sshproxy" {
				if registry == nil {
					registry = readManagedSSHRegistry(trimmedHome)
				}
				if !registry.verified(node) {
					continue
				}
				node.managedVerified = true
			} else if strings.HasPrefix(node.ID, "ssh:") {
				continue
			}
			nodes = append(nodes, node)
		}
	}
	return ProxyPoolData{
		Nodes:         nodes,
		Subscriptions: doc.Subscriptions,
		DisabledSubs:  disabled,
	}, nil
}

func decodeProxyNode(raw json.RawMessage) (ProxyNode, bool) {
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return ProxyNode{}, false
	}
	delete(fields, "runtimeVerified")
	node := ProxyNode{
		ID:             stringField(fields["id"]),
		Name:           stringField(fields["name"]),
		Protocol:       NormalizeProtocol(stringField(fields["protocol"])),
		Server:         stringField(fields["server"]),
		Port:           ParsePortAny(fields["port"]),
		CountryCode:    strings.ToUpper(stringField(fields["countryCode"])),
		CountryName:    stringField(fields["countryName"]),
		CountryFlag:    stringField(fields["countryFlag"]),
		SubscriptionID: stringField(fields["subscriptionId"]),
		LatencyMS:      int64Field(fields["latencyMs"]),
		LastChecked:    int64Field(fields["lastChecked"]),
		UUID:           stringField(fields["uuid"]),
		Password:       stringField(fields["password"]),
		Username:       stringField(fields["username"]),
		Raw:            fields,
	}
	if node.LastChecked == 0 {
		node.LastChecked = int64Field(fields["latencyAt"])
	}
	return node, true
}

func stringField(value any) string {
	s, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func int64Field(value any) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	case json.Number:
		n, _ := strconv.ParseInt(typed.String(), 10, 64)
		return n
	default:
		return 0
	}
}

// IsUsableNode 校验节点至少具备可路由主机与合法端口。
func IsUsableNode(node ProxyNode) bool {
	return (IsRoutableServer(node.Server) || node.managedVerified) && NormalizePort(node.Port) > 0
}

// ReadProxyPoolNodes 返回启用订阅下可出网、去重后的可用节点列表。
func ReadProxyPoolNodes(aiHomeDir string) ([]ProxyNode, error) {
	data, err := ReadProxyPoolData(aiHomeDir)
	if err != nil {
		return nil, err
	}
	nodes := usablePoolNodes(data)
	if len(nodes) == 0 {
		return nil, errors.New("egress_pool_no_nodes")
	}
	return nodes, nil
}

// Credentials, TLS options and transports can differ behind the same endpoint.
// Never merge independent source IDs. Conflicting duplicate IDs fail closed.
func usablePoolNodes(data ProxyPoolData) []ProxyNode {
	counts := make(map[string]int, len(data.Nodes))
	for _, node := range data.Nodes {
		counts[node.ID]++
	}
	usable := make([]ProxyNode, 0, len(data.Nodes))
	for _, node := range data.Nodes {
		if counts[node.ID] != 1 || data.DisabledSubs[node.SubscriptionID] || !IsUsableNode(node) || IsInformationalNode(node.Name) {
			continue
		}
		if enabled, ok := node.Raw["enabled"].(bool); ok && !enabled {
			continue
		}
		usable = append(usable, node)
	}
	return usable
}

// CatalogGroup 描述订阅聚合器中的一个自建分组（供 scope.kind=groups 展开成出口身份集合）。
type CatalogGroup struct {
	ID          string   `json:"id"`
	ProfileID   string   `json:"profileId"`
	ProfileName string   `json:"profileName"`
	GroupID     string   `json:"groupId"`
	Name        string   `json:"name"`
	Identities  []string `json:"-"`
}

// CatalogResult 汇总节点与自建分组目录。
type CatalogResult struct {
	Nodes  []ProxyNode
	Groups []CatalogGroup
}

// ReadEgressPoolCatalog 读取可用节点与订阅聚合自建分组（分组读失败不阻断节点目录）。
func ReadEgressPoolCatalog(aiHomeDir string) (CatalogResult, error) {
	data, err := ReadProxyPoolData(aiHomeDir)
	if err != nil {
		return CatalogResult{}, err
	}
	nodes := usablePoolNodes(data)
	if len(nodes) == 0 {
		return CatalogResult{}, errors.New("egress_pool_no_nodes")
	}
	return CatalogResult{Nodes: nodes, Groups: readAggregatorCatalogGroups(aiHomeDir, data, nodes)}, nil
}

// The exporter owns filtering, naming, deduplication and nested groups. Using
// its plan here makes the picker and the actual subscription agree exactly.
func readAggregatorCatalogGroups(home string, data ProxyPoolData, usable []ProxyNode) []CatalogGroup {
	doc, err := subaggregator.NewStore(home).ReadAggregatorStore()
	if err != nil || len(doc.Profiles) == 0 {
		return nil
	}
	pool := subaggregator.ProxyPoolStoreData{}
	for _, sub := range data.Subscriptions {
		pool.Subscriptions = append(pool.Subscriptions, subaggregator.Subscription{ID: sub.ID, Name: sub.Name, Enabled: sub.IsEnabled()})
	}
	for _, node := range data.Nodes {
		pool.Nodes = append(pool.Nodes, node.ToSubaggregatorNode())
	}
	available := indexSourceNodes(usable)
	var groups []CatalogGroup
	for _, profile := range doc.Profiles {
		if len(profile.Groups.Custom) == 0 {
			continue
		}
		plan := subaggregator.BuildAggregationPlan(profile, pool)
		ids := make(map[string]string, len(plan.Nodes))
		for _, node := range plan.Nodes {
			ids[node.Name] = node.ID
		}
		byID := make(map[string]subaggregator.PlannedGroup)
		for _, group := range plan.Groups {
			if group.CustomID != "" {
				byID[group.CustomID] = group
			}
		}
		flatten := subaggregator.NewGroupFlattener(plan.Groups)
		for _, custom := range profile.Groups.Custom {
			group := CatalogGroup{ID: profile.ID + ":" + custom.ID, ProfileID: profile.ID, ProfileName: profile.Name, GroupID: custom.ID, Name: custom.Name}
			for _, ref := range flatten(byID[custom.ID]) {
				id := ids[ref.Name]
				if _, ok := available.byID[id]; ok && ref.Kind == "node" {
					group.Identities = append(group.Identities, id)
				}
			}
			groups = append(groups, group)
		}
	}
	return groups
}

// ToSubaggregatorNode 将 ProxyNode 转为 subaggregator.ProxyNode 供 CompileMihomoProxy 编译出站配置。
func (node ProxyNode) ToSubaggregatorNode() subaggregator.ProxyNode {
	out := make(subaggregator.ProxyNode, len(node.Raw)+8)
	for k, v := range node.Raw {
		out[k] = v
	}
	if node.ID != "" {
		out["id"] = node.ID
	}
	if node.Name != "" {
		out["name"] = node.Name
	}
	if _, exists := out["protocol"]; !exists && node.Protocol != "" {
		out["protocol"] = node.Protocol
	}
	if node.Server != "" {
		out["server"] = node.Server
	}
	if node.Port > 0 {
		out["port"] = node.Port
	}
	if node.UUID != "" {
		out["uuid"] = node.UUID
	}
	if node.Password != "" {
		out["password"] = node.Password
	}
	if node.Username != "" {
		out["username"] = node.Username
	}
	return out.Clone()
}

// HasAnyEgressPoolBinding 检查当前是否至少存在一条未退役的 pool 出口绑定或分配投影，
// 用于决定服务启动时是否自动拉起出口池内核。
func HasAnyEgressPoolBinding(ctx context.Context, aiHomeDir string) bool {
	bindings, err := ReadAccountEgressBindings(ctx, aiHomeDir)
	if err == nil {
		for _, item := range bindings {
			if !item.Binding.Retired && strings.EqualFold(strings.TrimSpace(item.Binding.Mode), "pool") {
				return true
			}
		}
	}
	assignments := NewAssignmentService(aiHomeDir, NewEntityStore(aiHomeDir, nil)).ListAssignments(ctx)
	return len(assignments) > 0
}
