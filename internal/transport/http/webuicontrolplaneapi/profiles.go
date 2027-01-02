package webuicontrolplaneapi

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	profilesKey  = "control-plane:profiles"
	storeVersion = 2
)

func nowMS() int64 { return time.Now().UnixMilli() }

func text(value any, max int) string {
	raw := ""
	if value != nil {
		raw = fmt.Sprint(value)
	}
	raw = strings.TrimSpace(raw)
	if max > 0 && len(raw) > max {
		raw = raw[:max]
	}
	return raw
}

func number(value any) int64 {
	switch typed := value.(type) {
	case float64:
		if typed > 0 && !math.IsInf(typed, 0) && !math.IsNaN(typed) {
			return int64(typed)
		}
	case int64:
		if typed > 0 {
			return typed
		}
	case int:
		if typed > 0 {
			return int64(typed)
		}
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err == nil && parsed > 0 && !math.IsInf(parsed, 0) {
			return int64(parsed)
		}
	}
	return 0
}

func positiveInt(value any) int {
	number := number(value)
	if number <= 0 {
		return 0
	}
	return int(number)
}

func boolValue(value any) bool {
	typed, ok := value.(bool)
	return ok && typed
}

func object(value any) map[string]any {
	typed, ok := value.(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return typed
}

func stringArray(value any, max int) []string {
	list, ok := value.([]any)
	if !ok {
		return []string{}
	}
	result := make([]string, 0, len(list))
	seen := map[string]struct{}{}
	for _, item := range list {
		text := text(item, max)
		if text == "" {
			continue
		}
		if _, exists := seen[text]; exists {
			continue
		}
		seen[text] = struct{}{}
		result = append(result, text)
	}
	return result
}

func normalizeEndpoint(value any) string {
	raw := strings.TrimRight(text(value, 2048), "/")
	if raw == "" {
		return ""
	}
	if !strings.HasPrefix(strings.ToLower(raw), "http://") && !strings.HasPrefix(strings.ToLower(raw), "https://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	parsed.Fragment = ""
	parsed.RawQuery = ""
	return strings.TrimRight(parsed.String(), "/")
}

// endpointKey 按 host:port 去重，loopback 的 localhost / ::1 归一为 127.0.0.1。
// 同一台 AIH Server 不论写成 http(s) 或带不带路径，都只保留一个 profile。
func endpointKey(value any) string {
	endpoint := normalizeEndpoint(value)
	if endpoint == "" {
		return ""
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" {
		return endpoint
	}
	host := strings.ToLower(parsed.Hostname())
	switch host {
	case "localhost", "::1":
		host = "127.0.0.1"
	}
	host = strings.Trim(host, "[]")
	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return host + ":" + port
}

func normalizeStableServerID(value any) string {
	raw := strings.ToLower(strings.TrimSpace(text(value, 64)))
	if len(raw) < 2 {
		return ""
	}
	for index, char := range raw {
		valid := (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '_' || char == '.' || char == '-'
		if !valid {
			return ""
		}
		if index == 0 && !((char >= 'a' && char <= 'z') || (char >= '0' && char <= '9')) {
			return ""
		}
	}
	return raw
}

func stableProfileID(endpoint string) string {
	hash := uint32(2166136261)
	for _, char := range endpoint {
		hash ^= uint32(char)
		hash *= 16777619
	}
	// JS Number.toString(36) 与 Go 的 36 进制一致（小写、无前缀）。
	return "cp-" + strings.ToLower(strconv.FormatUint(uint64(hash), 36))
}

// credentialServerIdentity mirrors web/src/services/server-routes/server-route-normalizer.ts:
// 旧数据缺少节点指纹时，同一 Management Key 仍归并为同一台逻辑 Server。
func credentialServerIdentity(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	hash := uint32(2166136261)
	for _, b := range []byte(trimmed) {
		hash ^= uint32(b)
		hash *= 16777619
	}
	return "key-" + strings.ToLower(strconv.FormatUint(uint64(hash), 36))
}

// endpointServerIdentity mirrors the legacy endpoint-derived stableServerId from
// web/src/services/server-routes/server-route-normalizer.ts. Such a value is not
// a logical server identity and must not block merging channels by credential.
func endpointServerIdentity(endpoint string) string {
	if strings.TrimSpace(endpoint) == "" {
		return ""
	}
	hash := uint32(2166136261)
	for _, char := range endpoint {
		hash ^= uint32(char)
		hash *= 16777619
	}
	return "server-" + strings.ToLower(strconv.FormatUint(uint64(hash), 36))
}

func isLearnedServerIdentity(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), "node-")
}

func logicalProfileName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	for _, pair := range [][2]string{{"(", ")"}, {"（", "）"}} {
		if !strings.HasSuffix(trimmed, pair[1]) {
			continue
		}
		index := strings.LastIndex(trimmed, pair[0])
		if index < 0 {
			continue
		}
		inner := trimmed[index+len(pair[0]) : len(trimmed)-len(pair[1])]
		if strings.TrimSpace(inner) == "" || strings.ContainsAny(inner, "()（）") {
			continue
		}
		stripped := strings.TrimSpace(trimmed[:index])
		if stripped != "" {
			return stripped
		}
	}
	return trimmed
}

func profileChannelLabel(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	for _, pair := range [][2]string{{"(", ")"}, {"（", "）"}} {
		if !strings.HasSuffix(trimmed, pair[1]) {
			continue
		}
		index := strings.LastIndex(trimmed, pair[0])
		if index < 0 {
			continue
		}
		inner := strings.TrimSpace(trimmed[index+len(pair[0]) : len(trimmed)-len(pair[1])])
		if inner != "" && !strings.ContainsAny(inner, "()（）") {
			return inner
		}
	}
	return trimmed
}

func normalizeRouteKind(value any) string {
	switch strings.ToLower(text(value, 32)) {
	case "direct", "direct-lan":
		return "direct"
	case "relay", "relay-via-server":
		return "relay-via-server"
	default:
		return ""
	}
}

func normalizeRouteHealth(value any) string {
	switch strings.ToLower(text(value, 32)) {
	case "healthy", "degraded", "offline", "unknown":
		return strings.ToLower(text(value, 32))
	default:
		return "unknown"
	}
}

func legacyHealthFromState(state string) string {
	switch state {
	case "ready":
		return "healthy"
	case "degraded":
		return "degraded"
	case "offline":
		return "offline"
	default:
		return "unknown"
	}
}

func floatValue(value any) float64 {
	switch typed := value.(type) {
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return 0
		}
		return typed
	case int64:
		return float64(typed)
	case int:
		return float64(typed)
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
			return parsed
		}
	}
	return 0
}

func normalizeRoute(value any) map[string]any {
	source := object(value)
	endpoint := normalizeEndpoint(source["endpoint"])
	kind := normalizeRouteKind(source["kind"])
	if endpoint == "" || kind == "" {
		return nil
	}
	viaServerID := normalizeStableServerID(source["viaServerId"])
	id := text(source["id"], 128)
	if id == "" {
		identity := kind + "|" + endpoint + "|" + viaServerID
		hash := uint32(2166136261)
		for _, b := range []byte(identity) {
			hash ^= uint32(b)
			hash *= 16777619
		}
		id = "route-" + strings.ToLower(strconv.FormatUint(uint64(hash), 36))
	}
	return map[string]any{
		"id":                  id,
		"kind":                kind,
		"label":               text(source["label"], 120),
		"endpoint":            endpoint,
		"viaServerId":         viaServerID,
		"health":              normalizeRouteHealth(source["health"]),
		"rttMs":               number(source["rttMs"]),
		"failureRate":         math.Max(0, math.Min(1, floatValue(source["failureRate"]))),
		"consecutiveFailures": number(source["consecutiveFailures"]),
		"lastCheckedAt":       number(source["lastCheckedAt"]),
		"lastSuccessAt":       number(source["lastSuccessAt"]),
		"lastFailureAt":       number(source["lastFailureAt"]),
		"lastError":           text(source["lastError"], 512),
		"updatedAt":           number(source["updatedAt"]),
	}
}

func routeIdentity(route map[string]any) string {
	return text(route["kind"], 32) + "|" + text(route["endpoint"], 2048) + "|" + text(route["viaServerId"], 64)
}

func mergeRouteRecords(existing, incoming map[string]any) map[string]any {
	merged := cloneMapShallowOrJSON(existing)
	merged["id"] = existing["id"]
	if label := text(incoming["label"], 120); label != "" {
		merged["label"] = label
	}
	if via := text(incoming["viaServerId"], 64); via != "" {
		merged["viaServerId"] = via
	}
	useIncoming := number(incoming["updatedAt"]) >= number(existing["updatedAt"])
	if useIncoming {
		if health := text(incoming["health"], 32); health != "" && health != "unknown" {
			merged["health"] = health
		}
		for _, key := range []string{"rttMs", "failureRate", "consecutiveFailures", "lastError"} {
			merged[key] = incoming[key]
		}
		merged["updatedAt"] = number(incoming["updatedAt"])
	} else if text(merged["lastError"], 512) == "" {
		merged["lastError"] = text(incoming["lastError"], 512)
	}
	for _, key := range []string{"lastCheckedAt", "lastSuccessAt", "lastFailureAt"} {
		merged[key] = math.Max(float64(number(existing[key])), float64(number(incoming[key])))
	}
	return merged
}

func mergeRoutes(groups ...[]any) []map[string]any {
	merged := []map[string]any{}
	byID := map[string]int{}
	byIdentity := map[string]int{}
	for _, group := range groups {
		for _, item := range group {
			route := normalizeRoute(item)
			if route == nil {
				continue
			}
			identity := routeIdentity(route)
			index, ok := byID[text(route["id"], 128)]
			if !ok {
				index, ok = byIdentity[identity]
			}
			if !ok {
				index = len(merged)
				merged = append(merged, route)
			} else {
				merged[index] = mergeRouteRecords(merged[index], route)
			}
			byID[text(merged[index]["id"], 128)] = index
			byIdentity[routeIdentity(merged[index])] = index
		}
	}
	return merged
}

func normalizeBroker(value any) map[string]any {
	source := object(value)
	brokerEndpoint := normalizeEndpoint(source["brokerEndpoint"])
	serverID := text(source["serverId"], 128)
	proxyEndpoint := normalizeEndpoint(source["proxyEndpoint"])
	if brokerEndpoint == "" || serverID == "" || proxyEndpoint == "" {
		return nil
	}
	return map[string]any{"brokerEndpoint": brokerEndpoint, "serverId": serverID, "proxyEndpoint": proxyEndpoint}
}

func normalizeTransport(value any) map[string]any {
	source := object(value)
	id := text(source["id"], 96)
	nodeID := text(source["nodeId"], 96)
	kind := text(source["kind"], 64)
	if id == "" || nodeID == "" || kind == "" {
		return nil
	}
	routeRole := text(source["routeRole"], 64)
	if routeRole == "" {
		routeRole = "data-plane"
	}
	trustLevel := text(source["trustLevel"], 64)
	if trustLevel == "" {
		trustLevel = "managed"
	}
	return map[string]any{
		"id": id, "nodeId": nodeID, "kind": kind,
		"status": text(source["status"], 32),
		"score":  number(source["score"]), "latencyMs": number(source["latencyMs"]),
		"lastError": text(source["lastError"], 512),
		"disabled":  boolValue(source["disabled"]),
		"managedBy": text(source["managedBy"], 64),
		"provider":  text(source["provider"], 64),
		"routeRole": routeRole, "trustLevel": trustLevel,
		"createdAt": number(source["createdAt"]), "updatedAt": number(source["updatedAt"]),
	}
}

func normalizeConnection(value any) map[string]any {
	source := object(value)
	status := text(source["status"], 32)
	if status == "" {
		status = "unknown"
	}
	return map[string]any{
		"status":        status,
		"transportKind": text(source["transportKind"], 64),
		"transportId":   text(source["transportId"], 96),
		"sessionId":     text(source["sessionId"], 160),
		"remoteAddress": text(source["remoteAddress"], 256),
		"connectedAt":   number(source["connectedAt"]),
		"lastSeenAt":    number(source["lastSeenAt"]),
	}
}

func normalizeNode(value any) map[string]any {
	source := object(value)
	id := text(source["id"], 96)
	if id == "" {
		return nil
	}
	transports := []map[string]any{}
	if list, ok := source["transports"].([]any); ok {
		for _, item := range list {
			if normalized := normalizeTransport(item); normalized != nil {
				transports = append(transports, normalized)
			}
		}
	}
	name := text(source["name"], 120)
	if name == "" {
		name = id
	}
	role := text(source["role"], 64)
	if role == "" {
		role = "node"
	}
	return map[string]any{
		"id": id, "name": name, "role": role,
		"endpointPolicy":      text(source["endpointPolicy"], 64),
		"preferredTransports": stringArray(source["preferredTransports"], 64),
		"capabilities":        stringArray(source["capabilities"], 96),
		"fingerprint":         text(source["fingerprint"], 160),
		"tags":                stringArray(source["tags"], 64),
		"disabled":            boolValue(source["disabled"]),
		"lastSeenAt":          number(source["lastSeenAt"]),
		"connection":          normalizeConnection(source["connection"]),
		"createdAt":           number(source["createdAt"]), "updatedAt": number(source["updatedAt"]),
		"transports": transports,
	}
}

func normalizeProfile(value any, previous map[string]any) (map[string]any, bool) {
	source := object(value)
	prior := previous
	if prior == nil {
		prior = map[string]any{}
	}
	endpoint := normalizeEndpoint(firstNonEmpty(source["endpoint"], prior["endpoint"]))
	if endpoint == "" {
		return nil, false
	}
	createdAt := number(firstNonEmpty(prior["createdAt"], source["createdAt"]))
	if createdAt == 0 {
		createdAt = nowMS()
	}
	updatedAt := number(source["updatedAt"])
	if updatedAt == 0 {
		updatedAt = nowMS()
	}
	nodes := []map[string]any{}
	if list, ok := source["nodes"].([]any); ok {
		for _, item := range list {
			if normalized := normalizeNode(item); normalized != nil {
				nodes = append(nodes, normalized)
			}
		}
	}
	state := strings.ToLower(text(source["state"], 32))
	if state != "ready" && state != "degraded" && state != "offline" {
		state = strings.ToLower(text(prior["state"], 32))
	}
	if state != "ready" && state != "degraded" && state != "offline" {
		state = "offline"
	}
	mode := strings.ToLower(text(firstNonEmpty(source["connectionMode"], prior["connectionMode"]), 32))
	if mode != "direct" && mode != "broker-proxy" {
		mode = "direct"
	}
	id := text(firstNonEmpty(source["id"], prior["id"]), 96)
	if id == "" {
		id = stableProfileID(endpoint)
	}
	name := text(firstNonEmpty(source["name"], prior["name"]), 120)
	if name == "" {
		name = endpoint
	}
	managementKey := text(firstNonEmpty(source["managementKey"], prior["managementKey"]), 4096)
	stableServerID := normalizeStableServerID(firstNonEmpty(source["stableServerId"], prior["stableServerId"]))
	endpointDerived := endpointServerIdentity(endpoint)
	if stableServerID != "" && stableServerID == endpointDerived {
		stableServerID = ""
	}
	if stableServerID == "" {
		stableServerID = credentialServerIdentity(managementKey)
	}
	if stableServerID == "" {
		stableServerID = endpointDerived
	}
	routeGroups := [][]any{}
	if routes := asAnyList(source["routes"]); len(routes) > 0 {
		routeGroups = append(routeGroups, routes)
	}
	if routes := asAnyList(prior["routes"]); len(routes) > 0 {
		routeGroups = append(routeGroups, routes)
	}
	routes := mergeRoutes(routeGroups...)
	hasEndpointRoute := false
	for _, route := range routes {
		if route["endpoint"] == endpoint {
			hasEndpointRoute = true
			break
		}
	}
	if !hasEndpointRoute {
		legacy := normalizeRoute(map[string]any{
			"kind":      "direct",
			"endpoint":  endpoint,
			"label":     profileChannelLabel(name),
			"health":    legacyHealthFromState(state),
			"lastError": text(source["lastError"], 512),
		})
		if legacy != nil {
			routes = mergeRoutes(asAnyList(routes), []any{legacy})
		}
	}
	activeRouteID := text(firstNonEmpty(source["activeRouteId"], prior["activeRouteId"]), 128)
	var activeRoute map[string]any
	for _, route := range routes {
		if activeRouteID != "" && route["id"] == activeRouteID {
			activeRoute = route
			break
		}
	}
	if activeRoute == nil {
		for _, route := range routes {
			if route["endpoint"] == endpoint {
				activeRoute = route
				break
			}
		}
	}
	if activeRoute == nil && len(routes) > 0 {
		activeRoute = routes[0]
	}
	if activeRoute != nil {
		activeRouteID = text(activeRoute["id"], 128)
		if activeEndpoint := text(activeRoute["endpoint"], 0); activeEndpoint != "" {
			endpoint = activeEndpoint
		}
	}
	record := map[string]any{
		"id": id, "stableServerId": stableServerID, "name": name, "endpoint": endpoint,
		"routes":                  routes,
		"activeRouteId":           activeRouteID,
		"connectionMode":          mode,
		"state":                   state,
		"managementKey":           managementKey,
		"nodes":                   nodes,
		"nodeCount":               int(math.Max(float64(len(nodes)), float64(number(firstNonEmpty(source["nodeCount"], prior["nodeCount"]))))),
		"accountCount":            number(firstNonEmpty(source["accountCount"], prior["accountCount"])),
		"activeAccountCount":      number(firstNonEmpty(source["activeAccountCount"], prior["activeAccountCount"])),
		"schedulableAccountCount": number(firstNonEmpty(source["schedulableAccountCount"], prior["schedulableAccountCount"])),
		"sessionCount":            number(firstNonEmpty(source["sessionCount"], prior["sessionCount"])),
		"lastStatusSyncAt":        number(firstNonEmpty(source["lastStatusSyncAt"], prior["lastStatusSyncAt"])),
		"lastAccountsSyncAt":      number(firstNonEmpty(source["lastAccountsSyncAt"], prior["lastAccountsSyncAt"])),
		"lastSessionsSyncAt":      number(firstNonEmpty(source["lastSessionsSyncAt"], prior["lastSessionsSyncAt"])),
		"lastCheckedAt":           number(firstNonEmpty(source["lastCheckedAt"], prior["lastCheckedAt"])),
		"lastError":               text(source["lastError"], 512),
		"createdAt":               createdAt, "updatedAt": updatedAt,
	}
	broker := normalizeBroker(firstNonEmpty(source["broker"], prior["broker"]))
	if broker != nil {
		record["broker"] = broker
	}
	if descriptor, ok := firstNonEmpty(source["descriptor"], prior["descriptor"]).(map[string]any); ok {
		if service := text(descriptor["service"], 0); service != "" {
			record["descriptor"] = descriptor
		}
	}
	if serverInfo := normalizeServerInfo(firstNonEmpty(source["serverInfo"], prior["serverInfo"])); serverInfo != nil {
		record["serverInfo"] = serverInfo
	}
	return record, true
}

func normalizeServerInfo(value any) map[string]any {
	source := object(value)
	if len(source) == 0 {
		return nil
	}
	out := map[string]any{}
	for _, key := range []string{
		"os", "osFamily", "osName", "osVersion", "arch", "hostname",
		"goVersion", "aihVersion", "gitCommit", "backend", "strategy", "providerMode",
		"aiHomeDir", "proxyUrlMasked", "modelCacheSync", "mcpBridgeSharing", "relayPortMode", "concurrencySummary",
	} {
		if v := text(source[key], 256); v != "" {
			out[key] = v
		}
	}
	for _, key := range []string{
		"cpuCount", "memoryTotalBytes", "memoryProcessBytes", "goroutines", "pid",
		"uptimeSec", "startedAtMs", "modelsCached", "providerCount", "totalRequests",
		"port", "modelsProbeAccounts", "maxAttempts", "largePasteChars",
	} {
		if n := number(source[key]); n > 0 {
			out[key] = n
		}
	}
	if sr := floatValue(source["successRate"]); sr > 0 {
		out["successRate"] = sr
	}
	for _, key := range []string{
		"openNetwork", "goCoreEnabled", "proxyConfigured", "windowActivation",
		"upstream429RetryEnabled", "apiKeyConfigured", "managementKeyConfigured",
	} {
		if _, exists := source[key]; exists {
			out[key] = boolValue(source[key])
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func asAnyList(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []map[string]any:
		result := make([]any, 0, len(typed))
		for _, item := range typed {
			result = append(result, item)
		}
		return result
	default:
		return nil
	}
}

func firstNonEmpty(values ...any) any {
	for _, value := range values {
		if value == nil {
			continue
		}
		if text, ok := value.(string); ok && strings.TrimSpace(text) == "" {
			continue
		}
		return value
	}
	return nil
}

func profilePreferenceScore(profile map[string]any) int {
	score := 0
	if text(profile["state"], 32) == "ready" {
		score += 2
	}
	if text(profile["managementKey"], 4096) != "" {
		score += 4
	}
	return score
}

func choosePreferredProfile(left, right map[string]any) (map[string]any, map[string]any) {
	leftScore := profilePreferenceScore(left)
	rightScore := profilePreferenceScore(right)
	if leftScore != rightScore {
		if leftScore > rightScore {
			return left, right
		}
		return right, left
	}
	leftUpdated := number(left["updatedAt"])
	rightUpdated := number(right["updatedAt"])
	if leftUpdated != rightUpdated {
		if leftUpdated > rightUpdated {
			return left, right
		}
		return right, left
	}
	if text(left["id"], 96) <= text(right["id"], 96) {
		return left, right
	}
	return right, left
}

func findRouteForProfile(routes []map[string]any, activeRouteID, endpoint string) map[string]any {
	for _, route := range routes {
		if activeRouteID != "" && text(route["id"], 128) == activeRouteID {
			return route
		}
	}
	for _, route := range routes {
		if endpoint != "" && text(route["endpoint"], 2048) == endpoint {
			return route
		}
	}
	if len(routes) > 0 {
		return routes[0]
	}
	return nil
}

func mergeProfileRecords(left, right map[string]any) map[string]any {
	preferred, secondary := choosePreferredProfile(left, right)
	routes := mergeRoutes(asAnyList(left["routes"]), asAnyList(right["routes"]))
	stableServerID := text(preferred["stableServerId"], 96)
	if !isLearnedServerIdentity(stableServerID) && isLearnedServerIdentity(text(secondary["stableServerId"], 96)) {
		stableServerID = text(secondary["stableServerId"], 96)
	}
	name := text(preferred["name"], 120)
	preferredBase := logicalProfileName(name)
	secondaryName := text(secondary["name"], 120)
	leftRouteCount := len(asAnyList(left["routes"]))
	rightRouteCount := len(asAnyList(right["routes"]))
	maxRouteCount := leftRouteCount
	if rightRouteCount > maxRouteCount {
		maxRouteCount = rightRouteCount
	}
	mergingDistinctChannels := name != secondaryName || len(routes) > maxRouteCount
	if mergingDistinctChannels && preferredBase != "" {
		name = preferredBase
	}
	managementKey := text(preferred["managementKey"], 4096)
	if managementKey == "" {
		managementKey = text(secondary["managementKey"], 4096)
	}
	state := text(preferred["state"], 32)
	if state == "" {
		state = text(secondary["state"], 32)
	}
	endpoint := text(preferred["endpoint"], 2048)
	activeRouteID := text(preferred["activeRouteId"], 128)
	activeRoute := findRouteForProfile(routes, activeRouteID, endpoint)
	if activeRoute != nil {
		activeRouteID = text(activeRoute["id"], 128)
		endpoint = text(activeRoute["endpoint"], 2048)
	}
	merged := cloneMapShallowOrJSON(preferred)
	merged["stableServerId"] = stableServerID
	merged["name"] = name
	merged["managementKey"] = managementKey
	merged["state"] = state
	merged["routes"] = routes
	merged["activeRouteId"] = activeRouteID
	merged["endpoint"] = endpoint
	if merged["serverInfo"] == nil && secondary["serverInfo"] != nil {
		merged["serverInfo"] = secondary["serverInfo"]
	}
	createdAt := number(left["createdAt"])
	if secondaryCreated := number(right["createdAt"]); secondaryCreated > 0 && (createdAt == 0 || secondaryCreated < createdAt) {
		createdAt = secondaryCreated
	}
	merged["createdAt"] = createdAt
	merged["updatedAt"] = math.Max(float64(number(left["updatedAt"])), float64(number(right["updatedAt"])))
	return merged
}

func profilesOverlap(left, right map[string]any) bool {
	leftID := text(left["id"], 96)
	if leftID != "" && leftID == text(right["id"], 96) {
		return true
	}
	leftStable := text(left["stableServerId"], 96)
	if leftStable != "" && leftStable == text(right["stableServerId"], 96) {
		return true
	}
	leftEndpoint := endpointKey(left["endpoint"])
	rightEndpoint := endpointKey(right["endpoint"])
	if leftEndpoint != "" && leftEndpoint == rightEndpoint {
		return true
	}
	rightRaw := text(right["endpoint"], 2048)
	for _, route := range asAnyList(left["routes"]) {
		if text(object(route)["endpoint"], 2048) == rightRaw {
			return true
		}
	}
	leftRaw := text(left["endpoint"], 2048)
	leftRoutes := map[string]bool{}
	for _, route := range asAnyList(left["routes"]) {
		if endpoint := text(object(route)["endpoint"], 2048); endpoint != "" {
			leftRoutes[endpoint] = true
		}
	}
	for _, route := range asAnyList(right["routes"]) {
		endpoint := text(object(route)["endpoint"], 2048)
		if endpoint == leftRaw || (endpoint != "" && leftRoutes[endpoint]) {
			return true
		}
	}
	return false
}

func reconcileServerIdentities(profiles []map[string]any) {
	learnedByKey := map[string]string{}
	for _, profile := range profiles {
		key := text(profile["managementKey"], 4096)
		stable := text(profile["stableServerId"], 96)
		if key != "" && isLearnedServerIdentity(stable) {
			if _, exists := learnedByKey[key]; !exists {
				learnedByKey[key] = stable
			}
		}
	}
	for _, profile := range profiles {
		key := text(profile["managementKey"], 4096)
		stable := text(profile["stableServerId"], 96)
		if key == "" || isLearnedServerIdentity(stable) {
			continue
		}
		if learned := learnedByKey[key]; learned != "" {
			profile["stableServerId"] = learned
		}
	}
}

func normalizeStore(input any) map[string]any {
	source := object(input)
	profiles := []map[string]any{}
	remap := map[string]string{}
	if list := asAnyList(source["profiles"]); list != nil {
		normalizedList := make([]map[string]any, 0, len(list))
		for _, item := range list {
			if normalized, ok := normalizeProfile(item, nil); ok {
				normalizedList = append(normalizedList, normalized)
			}
		}
		reconcileServerIdentities(normalizedList)
		for _, normalized := range normalizedList {
			normalizedID := text(normalized["id"], 96)
			replaceAt := -1
			for index, existing := range profiles {
				if profilesOverlap(existing, normalized) {
					replaceAt = index
					break
				}
			}
			if replaceAt >= 0 {
				existing := profiles[replaceAt]
				merged := mergeProfileRecords(existing, normalized)
				profiles[replaceAt] = merged
				mergedID := text(merged["id"], 96)
				existingID := text(existing["id"], 96)
				if existingID != "" {
					remap[existingID] = mergedID
				}
				if normalizedID != "" {
					remap[normalizedID] = mergedID
				}
				// 多次归并时旧 ID 的映射要跟随最终代表 ID，否则 activeProfileId 会指向已消失的中间 ID。
				for key, value := range remap {
					if value == existingID || value == normalizedID {
						remap[key] = mergedID
					}
				}
				continue
			}
			profiles = append(profiles, normalized)
			if normalizedID != "" {
				remap[normalizedID] = normalizedID
			}
		}
	}
	sort.SliceStable(profiles, func(left, right int) bool {
		leftUpdated := number(profiles[left]["updatedAt"])
		rightUpdated := number(profiles[right]["updatedAt"])
		if leftUpdated != rightUpdated {
			return leftUpdated > rightUpdated
		}
		return text(profiles[left]["name"], 0) < text(profiles[right]["name"], 0)
	})
	activeProfileID := text(source["activeProfileId"], 96)
	if mapped, ok := remap[activeProfileID]; ok {
		activeProfileID = mapped
	}
	active := ""
	for _, profile := range profiles {
		if profile["id"] == activeProfileID {
			active = activeProfileID
			break
		}
	}
	return map[string]any{"version": storeVersion, "activeProfileId": active, "profiles": profiles}
}

func decodeStore(raw string, found bool) (map[string]any, error) {
	if !found || strings.TrimSpace(raw) == "" {
		return normalizeStore(nil), nil
	}
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return nil, err
	}
	return normalizeStore(decoded), nil
}

func saveProfileInStore(store map[string]any, value any, options map[string]any) (map[string]any, map[string]any, error) {
	profiles := store["profiles"].([]map[string]any)
	probe := object(value)
	probeID := text(probe["id"], 96)
	probeEndpoint := normalizeEndpoint(probe["endpoint"])
	probeKey := endpointKey(probeEndpoint)
	probeStable := normalizeStableServerID(probe["stableServerId"])
	if probeStable == "" {
		probeStable = credentialServerIdentity(text(probe["managementKey"], 4096))
	}
	previous := map[string]any(nil)
	for _, profile := range profiles {
		if (probeID != "" && profile["id"] == probeID) ||
			(probeStable != "" && text(profile["stableServerId"], 96) == probeStable) ||
			(probeEndpoint != "" && profile["endpoint"] == probeEndpoint) ||
			(probeKey != "" && endpointKey(profile["endpoint"]) == probeKey) {
			previous = profile
			break
		}
	}
	// 同一台逻辑 Server（同指纹/同 Key）或同一 host:port 的重复添加一律更新已有记录。
	if previous != nil {
		cloned := make(map[string]any, len(probe))
		for key, item := range probe {
			cloned[key] = item
		}
		cloned["id"] = previous["id"]
		value = cloned
	}
	normalized, ok := normalizeProfile(value, previous)
	if !ok {
		return nil, nil, fmt.Errorf("invalid_control_plane_profile")
	}
	nextProfiles := make([]map[string]any, 0, len(profiles)+1)
	nextProfiles = append(nextProfiles, normalized)
	normalizedID := text(normalized["id"], 96)
	normalizedKey := endpointKey(normalized["endpoint"])
	normalizedStable := text(normalized["stableServerId"], 96)
	routeEndpoints := map[string]bool{}
	for _, route := range asAnyList(normalized["routes"]) {
		if endpoint := endpointKey(object(route)["endpoint"]); endpoint != "" {
			routeEndpoints[endpoint] = true
		}
	}
	for _, profile := range profiles {
		if profile["id"] == normalizedID ||
			(normalizedKey != "" && endpointKey(profile["endpoint"]) == normalizedKey) ||
			(normalizedStable != "" && text(profile["stableServerId"], 96) == normalizedStable) ||
			routeEndpoints[endpointKey(profile["endpoint"])] {
			continue
		}
		nextProfiles = append(nextProfiles, profile)
	}
	activeProfileID := text(store["activeProfileId"], 96)
	if options["active"] == true {
		activeProfileID = normalized["id"].(string)
	} else if candidate := text(options["activeProfileId"], 96); candidate != "" {
		activeProfileID = candidate
	}
	next := normalizeStore(map[string]any{"profiles": nextProfiles, "activeProfileId": activeProfileID})
	for _, profile := range next["profiles"].([]map[string]any) {
		if profile["id"] == normalized["id"] {
			return next, profile, nil
		}
	}
	return next, normalized, nil
}

func setActiveInStore(store map[string]any, profileID string) map[string]any {
	id := text(profileID, 96)
	active := ""
	for _, profile := range store["profiles"].([]map[string]any) {
		if profile["id"] == id {
			active = id
			break
		}
	}
	return normalizeStore(map[string]any{"profiles": store["profiles"], "activeProfileId": active})
}

// removeRouteFromStore deletes one route from a profile and keeps activeRouteId
// pointing at a route that still exists.
func removeRouteFromStore(store map[string]any, profileID, routeID string) map[string]any {
	id := text(profileID, 96)
	route := text(routeID, 96)
	if id == "" || route == "" {
		return normalizeStore(store)
	}
	profiles := store["profiles"].([]map[string]any)
	for index, profile := range profiles {
		if text(profile["id"], 96) != id {
			continue
		}
		routes := asAnyList(profile["routes"])
		remaining := make([]any, 0, len(routes))
		for _, item := range routes {
			candidate := object(item)
			if text(candidate["id"], 96) == route {
				continue
			}
			remaining = append(remaining, candidate)
		}
		if len(remaining) == len(routes) {
			return normalizeStore(store)
		}
		updated := make(map[string]any, len(profile))
		for key, value := range profile {
			updated[key] = value
		}
		updated["routes"] = remaining
		if text(updated["activeRouteId"], 96) == route {
			active := ""
			for _, item := range remaining {
				candidate := object(item)
				if text(candidate["endpoint"], 2048) != "" {
					active = text(candidate["id"], 96)
					break
				}
			}
			updated["activeRouteId"] = active
		}
		profiles[index] = updated
		store["profiles"] = profiles
		return normalizeStore(store)
	}
	return normalizeStore(store)
}

func removeFromStore(store map[string]any, profileID string) map[string]any {
	id := text(profileID, 96)
	profiles := []map[string]any{}
	for _, profile := range store["profiles"].([]map[string]any) {
		if profile["id"] == id {
			continue
		}
		profiles = append(profiles, profile)
	}
	active := store["activeProfileId"].(string)
	if active == id {
		active = ""
	}
	return normalizeStore(map[string]any{"profiles": profiles, "activeProfileId": active})
}