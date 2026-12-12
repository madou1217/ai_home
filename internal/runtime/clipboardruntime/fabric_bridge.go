package clipboardruntime

import (
	"context"

	"github.com/madou1217/ai_home/application/clipboard"
)

// PeerFabricInfo advertises a node's Network Fabric identity and active listeners
// over the authenticated clipboard sync management channel.
type PeerFabricInfo struct {
	Enabled              bool              `json:"enabled"`
	P2PEnabled           bool              `json:"p2pEnabled"`
	NodeID               string            `json:"nodeId,omitempty"`
	PublicKeyBase64      string            `json:"publicKey,omitempty"`
	Listeners            map[string]string `json:"listeners,omitempty"`
	LocalIPv4            string            `json:"localIpv4,omitempty"`
	LocalIPv6            string            `json:"localIpv6,omitempty"`
	LANIPs               []string          `json:"lanIps,omitempty"`
	TailscaleIP          string            `json:"tailscaleIp,omitempty"`
	TailscaleState       string            `json:"tailscaleState,omitempty"`
	TailscaleDetail      string            `json:"tailscaleDetail,omitempty"`
	WireGuardIP          string            `json:"wireguardIp,omitempty"`
	WireGuardIface       string            `json:"wireguardIface,omitempty"`
	HTTPPort             int               `json:"httpPort,omitempty"`
	HTTPOpen             bool              `json:"httpOpen,omitempty"`
	RendezvousAddr       string            `json:"rendezvousAddr,omitempty"`
	RelayAddr            string            `json:"relayAddr,omitempty"`
	PublicIPv4           string            `json:"publicIpv4,omitempty"`
	NATPortPreserving    bool              `json:"natPortPreserving,omitempty"`
	ExternalQUICAddr     string            `json:"externalQuicAddr,omitempty"`
	ExternalBulkQUICAddr string            `json:"externalBulkQuicAddr,omitempty"`
	ExternalTextQUICAddr string            `json:"externalTextQuicAddr,omitempty"`
}

// PeerTransportInfo is exchanged between paired AIH servers over authenticated
// /sync/peer-info and /sync/peer-pair routes.
type PeerTransportInfo struct {
	CoordinatorOnly bool           `json:"coordinatorOnly,omitempty"`
	DeviceID        string         `json:"deviceId"`
	DeviceName      string         `json:"deviceName"`
	Platform        string         `json:"platform"`
	Fabric          PeerFabricInfo `json:"fabric"`
}

// FabricPeerBinding represents an established mutual Fabric trust & candidate path set
// for the currently targeted clipboard sync peer.
type FabricPeerBinding struct {
	ProfileID      string
	PeerNodeID     string
	PeerDeviceID   string
	PeerDeviceName string
	Paired         bool
	DirectHTTPEnds []string
	PeerInfo       PeerTransportInfo
}

// BulkDeliveryResult summarizes a completed Network Fabric bulk clipboard transfer.
type BulkDeliveryResult struct {
	Transport  string
	Endpoint   string
	Lanes      int
	Bytes      int64
	DurationMs int64
	PathCounts map[string]int
}

// FabricBridge decouples clipboardruntime from the concrete aihserver Fabric host.
// Implementations own Fabric identity pairing, overlay/P2P probing, and Fabric
// text/bulk delivery without introducing circular imports.
type FabricBridge interface {
	LocalPeerInfo(ctx context.Context) PeerTransportInfo
	AutoPairPeer(ctx context.Context, profileID string, remote PeerTransportInfo) (FabricPeerBinding, error)
	ProbeTransports(ctx context.Context, binding *FabricPeerBinding, primaryEndpoint string, primaryRTTMs int64, primaryHealthy bool) []clipboard.TransportStatus
	SendBulkViaFabric(ctx context.Context, binding FabricPeerBinding, itemID string, preferred string, onProgress func(bytesDone, totalBytes int64, chunksDone, chunksTotal int, transport string)) (BulkDeliveryResult, error)
	SendTextViaFabric(ctx context.Context, binding FabricPeerBinding, itemID string, preferred string) (transport string, endpoint string, rttMs int64, err error)
}

// FabricTransportPrepare asks the authenticated destination to accept one
// bounded service connection through its locally configured coordinator.
// It carries no credentials, command, or authority to select a new host.
type FabricTransportPrepare struct {
	SourceNodeID      string `json:"sourceNodeId"`
	CoordinatorNodeID string `json:"coordinatorNodeId"`
	Endpoint          string `json:"endpoint"`
	Transport         string `json:"transport"`
	Service           string `json:"service"`
}

// A continuation replaces (never supplements) the original prepare intent.
// Only the destination holds that intent; it has not started a receiver yet.
type FabricPrepareRequest struct {
	FabricTransportPrepare
	Continuation string `json:"continuation,omitempty"`
}

type FabricPrepareReply struct {
	OK           bool   `json:"ok"`
	Continuation string `json:"continuation,omitempty"`
}
