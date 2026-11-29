//go:build darwin

package netguard

// Capabilities reports the macOS sandbox guard. The sandbox blocks external
// sockets and system DNS, but does not transparently redirect traffic.
func DescribeCapabilities() Capabilities {
	return Capabilities{
		OS:             "darwin",
		Backend:        "sandbox-exec",
		TransparentTCP: false,
		IPv6Redirect:   false,
		UDPBlock:       true,
		DNSStrict:      true,
		NeedsElevation: false,
	}
}
