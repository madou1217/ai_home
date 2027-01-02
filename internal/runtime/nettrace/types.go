// Package nettrace provides unified, non-blocking per-request network route
// and speed observability across relay inference, native/relay CLI launches,
// and internal server requests (OAuth refresh, usage polling, model discovery,
// and egress probes). It never stores payloads, auth headers, or proxy secrets.
package nettrace

import (
	"context"
	"strings"
)

const (
	CategoryRelay          = "relay"
	CategoryNativeCLI      = "native_cli"
	CategoryInternalOAuth  = "internal_oauth"
	CategoryInternalUsage  = "internal_usage"
	CategoryInternalModels = "internal_models"
	CategoryInternalProbe  = "internal_probe"
	CategoryInternalOther  = "internal_other"
)

// Meta carries request attribution attached via Context or wrapper defaults.
type Meta struct {
	Category       string
	Provider       string
	AccountRef     string
	SessionID      string
	Model          string
	RequestID      string
	Endpoint       string
	Transport      string
	EgressMode     string
	EgressProxy    string
	EgressNodeID   string
	EgressNodeName string
	EgressExitIP   string
	EgressRegion   string
	HostRouteHint  string
}

type metaKey struct{}

// WithMeta attaches network trace attribution to ctx, merging non-empty fields
// over any existing Meta already stored on ctx.
func WithMeta(ctx context.Context, next Meta) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	merged := mergeMeta(MetaFromContext(ctx), next)
	return context.WithValue(ctx, metaKey{}, merged)
}

// MetaFromContext extracts network trace attribution from ctx.
func MetaFromContext(ctx context.Context) Meta {
	if ctx == nil {
		return Meta{}
	}
	m, _ := ctx.Value(metaKey{}).(Meta)
	return m
}

func mergeMeta(base, override Meta) Meta {
	out := base
	if v := strings.TrimSpace(override.Category); v != "" {
		out.Category = v
	}
	if v := strings.TrimSpace(override.Provider); v != "" {
		out.Provider = v
	}
	if v := strings.TrimSpace(override.AccountRef); v != "" {
		out.AccountRef = v
	}
	if v := strings.TrimSpace(override.SessionID); v != "" {
		out.SessionID = v
	}
	if v := strings.TrimSpace(override.Model); v != "" {
		out.Model = v
	}
	if v := strings.TrimSpace(override.RequestID); v != "" {
		out.RequestID = v
	}
	if v := strings.TrimSpace(override.Endpoint); v != "" {
		out.Endpoint = v
	}
	if v := strings.TrimSpace(override.Transport); v != "" {
		out.Transport = v
	}
	if v := strings.TrimSpace(override.EgressMode); v != "" {
		out.EgressMode = v
	}
	if v := strings.TrimSpace(override.EgressProxy); v != "" {
		out.EgressProxy = v
	}
	if v := strings.TrimSpace(override.EgressNodeID); v != "" {
		out.EgressNodeID = v
	}
	if v := strings.TrimSpace(override.EgressNodeName); v != "" {
		out.EgressNodeName = v
	}
	if v := strings.TrimSpace(override.EgressExitIP); v != "" {
		out.EgressExitIP = v
	}
	if v := strings.TrimSpace(override.EgressRegion); v != "" {
		out.EgressRegion = v
	}
	if v := strings.TrimSpace(override.HostRouteHint); v != "" {
		out.HostRouteHint = v
	}
	return out
}

// TraceRecord is one finalized observed request or CLI launch route record.
type TraceRecord struct {
	ID             int64  `json:"id"`
	TimestampMS    int64  `json:"timestampMs"`
	StartedAtMS    int64  `json:"startedAtMs"`
	RequestID      string `json:"requestId"`
	Category       string `json:"category"`
	Provider       string `json:"provider"`
	AccountRef     string `json:"accountRef"`
	SessionID      string `json:"sessionId"`
	Model          string `json:"model"`
	Method         string `json:"method"`
	TargetHost     string `json:"targetHost"`
	Endpoint       string `json:"endpoint"`
	Transport      string `json:"transport"`
	EgressMode     string `json:"egressMode"`
	EgressProxy    string `json:"egressProxy"`
	EgressNodeID   string `json:"egressNodeId"`
	EgressNodeName string `json:"egressNodeName"`
	EgressExitIP   string `json:"egressExitIp"`
	EgressRegion   string `json:"egressRegion"`
	HostRouteHint  string `json:"hostRouteHint"`
	StatusCode     int    `json:"statusCode"`
	ErrorCode      string `json:"errorCode"`
	ErrorDetail    string `json:"errorDetail"`
	DurationMS     int64  `json:"durationMs"`
	DNSMs          int64  `json:"dnsMs"`
	TLSMs          int64  `json:"tlsMs"`
	TTFBMs         int64  `json:"ttfbMs"`
	TxBytes        int64  `json:"txBytes"`
	RxBytes        int64  `json:"rxBytes"`
	TxBps          int64  `json:"txBps"`
	RxBps          int64  `json:"rxBps"`
}

// InFlightView exposes one live in-progress request inside aih-server.
type InFlightView struct {
	ID             string `json:"id"`
	RequestID      string `json:"requestId"`
	Category       string `json:"category"`
	Provider       string `json:"provider"`
	AccountRef     string `json:"accountRef"`
	SessionID      string `json:"sessionId"`
	Model          string `json:"model"`
	Method         string `json:"method"`
	TargetHost     string `json:"targetHost"`
	Endpoint       string `json:"endpoint"`
	Transport      string `json:"transport"`
	EgressMode     string `json:"egressMode"`
	EgressProxy    string `json:"egressProxy"`
	EgressNodeID   string `json:"egressNodeId"`
	EgressNodeName string `json:"egressNodeName"`
	EgressExitIP   string `json:"egressExitIp"`
	EgressRegion   string `json:"egressRegion"`
	HostRouteHint  string `json:"hostRouteHint"`
	StartedAtMS    int64  `json:"startedAtMs"`
	ElapsedMS      int64  `json:"elapsedMs"`
	TTFBMs         int64  `json:"ttfbMs"`
	TxBytes        int64  `json:"txBytes"`
	RxBytes        int64  `json:"rxBytes"`
	TxBps          int64  `json:"txBps"`
	RxBps          int64  `json:"rxBps"`
}

// PoolConnectionView exposes one live TCP/UDP flow from sing-box/mihomo /connections.
type PoolConnectionView struct {
	ID          string   `json:"id"`
	AccountRef  string   `json:"accountRef"`
	Provider    string   `json:"provider"`
	Lane        string   `json:"lane"`
	LanePort    int      `json:"lanePort,omitempty"`
	NodeTag     string   `json:"nodeTag"`
	NodeID      string   `json:"nodeId"`
	NodeLabel   string   `json:"nodeLabel"`
	ExitIP      string   `json:"exitIp"`
	Region      string   `json:"region"`
	TargetHost  string   `json:"targetHost"`
	Destination string   `json:"destination"`
	Network     string   `json:"network"`
	Chains      []string `json:"chains"`
	Rule        string   `json:"rule"`
	StartedAtMS int64    `json:"startedAtMs"`
	Upload      int64    `json:"upload"`
	Download    int64    `json:"download"`
	UploadBps   int64    `json:"uploadBps"`
	DownloadBps int64    `json:"downloadBps"`
}

// HostNetworkSnapshot summarizes live host proxy/TUN/pool state without leaking secrets.
type HostNetworkSnapshot struct {
	PoolRunning        bool   `json:"poolRunning"`
	PoolCore           string `json:"poolCore"`
	PoolCoreVersion    string `json:"poolCoreVersion"`
	PoolNodesReady     int    `json:"poolNodesReady"`
	SystemProxyEnabled bool   `json:"systemProxyEnabled"`
	SystemProxyURL     string `json:"systemProxyUrl"`
	SystemProxySource  string `json:"systemProxySource"`
	ExternalTUNState   string `json:"externalTunState"`
	ExternalTUNOwner   string `json:"externalTunOwner"`
	UploadBps          int64  `json:"uploadBps"`
	DownloadBps        int64  `json:"downloadBps"`
	UploadTotal        int64  `json:"uploadTotal"`
	DownloadTotal      int64  `json:"downloadTotal"`
}

// LiveSnapshot is returned by GET /network/traffic/live.
type LiveSnapshot struct {
	GeneratedAtMS   int64                `json:"generatedAtMs"`
	Host            HostNetworkSnapshot  `json:"host"`
	InFlight        []InFlightView       `json:"inFlight"`
	PoolConnections []PoolConnectionView `json:"poolConnections"`
}

// LiveEvent is pushed over SSE /network/traffic/watch.
type LiveEvent struct {
	Type   string       `json:"type"`
	AtMS   int64        `json:"atMs"`
	Record *TraceRecord `json:"record,omitempty"`
}

// QueryFilter controls pagination and filtering for GET /network/traffic.
type QueryFilter struct {
	FromMS     int64
	ToMS       int64
	Category   string // "", "all", "internal", or exact Category*
	Provider   string
	AccountRef string
	EgressMode string
	Status     string // "", "all", "ok", "failed"
	Search     string
	Cursor     string // "<timestamp_ms>:<id>"
	Limit      int
}

// CategoryCount holds aggregated counts for one traffic category.
type CategoryCount struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
}

// Summary aggregates metrics for the entire filtered query window.
type Summary struct {
	Total        int             `json:"total"`
	Succeeded    int             `json:"succeeded"`
	Failed       int             `json:"failed"`
	AvgTTFBMs    int64           `json:"avgTtfbMs"`
	TotalTxBytes int64           `json:"totalTxBytes"`
	TotalRxBytes int64           `json:"totalRxBytes"`
	AvgTxBps     int64           `json:"avgTxBps"`
	AvgRxBps     int64           `json:"avgRxBps"`
	ByCategory   []CategoryCount `json:"byCategory"`
	ByEgressMode []CategoryCount `json:"byEgressMode"`
}

// QueryResult is returned by GET /network/traffic.
type QueryResult struct {
	Items      []TraceRecord `json:"items"`
	NextCursor string        `json:"nextCursor"`
	Summary    Summary       `json:"summary"`
}

// NodeEnrichment describes the resolved runtime egress node for an account or tag.
type NodeEnrichment struct {
	NodeID    string
	NodeLabel string
	ExitIP    string
	Region    string
	Account   string
	Provider  string
}

// EgressEnricher decouples nettrace from internal/runtime/egress internals.
type EgressEnricher interface {
	EnrichAccountEgress(accountRef, proxyURL string) NodeEnrichment
	EnrichNodeTag(nodeTag string) NodeEnrichment
	EnrichAccount(accountRef string) (provider string)
	HostNetworkSummary(ctx context.Context) HostNetworkSnapshot
}

// VerifyModeEntry captures one mode's live self-test outcome.
type VerifyModeEntry struct {
	Mode      string `json:"mode"`
	Label     string `json:"label"`
	Status    string `json:"status"` // "ok" | "fail_closed" | "unavailable" | "error"
	Detail    string `json:"detail"`
	Route     string `json:"route"`
	ProxyUsed string `json:"proxyUsed"`
	ExitIP    string `json:"exitIp"`
	Region    string `json:"region"`
	LatencyMS int64  `json:"latencyMs"`
	SpeedBps  int64  `json:"speedBps"`
	Caveat    string `json:"caveat"`
}

// VerifyModesResult is returned by POST /network/traffic/verify-modes.
type VerifyModesResult struct {
	OK          bool              `json:"ok"`
	CheckedAtMS int64             `json:"checkedAtMs"`
	Modes       []VerifyModeEntry `json:"modes"`
}
