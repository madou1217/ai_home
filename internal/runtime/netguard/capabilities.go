package netguard

// Capabilities describes what the current platform guard can enforce. Callers
// should use this instead of assuming a backend's behavior from GOOS.
type Capabilities struct {
	OS string `json:"os"`
	// Backend is the concrete mechanism selected for strict mode.
	Backend string `json:"backend"`
	// TransparentTCP means unmodified apps can be proxied without proxy flags.
	TransparentTCP bool `json:"transparentTcp"`
	// IPv6Redirect means transparent TCP also covers IPv6 destinations.
	IPv6Redirect bool `json:"ipv6Redirect"`
	// UDPBlock means external UDP/QUIC is fail-closed (not proxied).
	UDPBlock bool `json:"udpBlock"`
	// DNSStrict means system DNS is blocked for guarded processes.
	DNSStrict bool `json:"dnsStrict"`
	// NeedsElevation reports whether starting the guard typically requires an
	// administrator/root token.
	NeedsElevation bool `json:"needsElevation"`
}
