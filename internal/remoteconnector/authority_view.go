package remoteconnector

// AuthorityView is a non-secret snapshot of an admitted live Connector.
// It is advisory for launch admission, not a durable permission grant.
// Every subsequent RPC is still authorized by the current Hub/Connector.
type AuthorityView struct {
	WorkspaceID  string
	ConnectorID  string
	SessionID    string
	Platform     string
	Capabilities Capabilities
}
