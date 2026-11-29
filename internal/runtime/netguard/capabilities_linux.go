//go:build linux

package netguard

// Capabilities reports the Linux cgroup/nftables guard.
func DescribeCapabilities() Capabilities {
	return Capabilities{
		OS:             "linux",
		Backend:        "cgroup+nftables",
		TransparentTCP: true,
		IPv6Redirect:   true,
		UDPBlock:       true,
		DNSStrict:      false,
		NeedsElevation: true,
	}
}
