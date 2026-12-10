package network

// Canonical Network Fabric application Service IDs (C12).
// Every service requires independent peer trust authorization in TrustRecord.AllowedServices.
const (
	ServiceWorkspaceConnector ServiceID = "workspace-connector"
	ServiceWorkspaceRPC       ServiceID = "workspace-rpc"
	ServiceRemoteExec         ServiceID = "remote-exec"
	ServiceProxyBorrow        ServiceID = "proxy-borrow"
	ServiceAgentRPC           ServiceID = "agent-rpc"
	ServiceRemoteDesktop      ServiceID = "remote-desktop"
)

// CanonicalServices returns all canonical Fabric business service IDs.
func CanonicalServices() []ServiceID {
	return []ServiceID{
		ServiceWorkspaceConnector,
		ServiceWorkspaceRPC,
		ServiceRemoteExec,
		ServiceProxyBorrow,
		ServiceAgentRPC,
		ServiceRemoteDesktop,
	}
}

// IsCanonicalService reports whether id is one of the canonical Fabric
// application service IDs.
func IsCanonicalService(id ServiceID) bool {
	switch id {
	case ServiceWorkspaceConnector, ServiceWorkspaceRPC, ServiceRemoteExec, ServiceProxyBorrow, ServiceAgentRPC, ServiceRemoteDesktop:
		return true
	default:
		return false
	}
}
