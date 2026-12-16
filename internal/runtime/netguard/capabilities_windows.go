//go:build windows

package netguard

// Capabilities reports the Windows guard's enforced behavior. With the WFP
// driver the guard redirects TCP (v4/v6) transparently; without it the
// WinDivert fallback only blocks external traffic.
func DescribeCapabilities() Capabilities {
	backend := strictWindowsBackendName()
	wfp := (backend == "" || backend == "wfp") && wfpDeviceAvailable()
	capability := Capabilities{
		OS:             "windows",
		Backend:        "windivert",
		TransparentTCP: false,
		IPv6Redirect:   false,
		UDPBlock:       true,
		DNSStrict:      false,
		NeedsElevation: true,
	}
	if !wfp && backend != "" && backend != "windivert" {
		capability.Backend = "unavailable"
		capability.UDPBlock = false
	}
	if wfp {
		capability.Backend = "wfp"
		capability.TransparentTCP = true
		capability.IPv6Redirect = true
	}
	return capability
}
