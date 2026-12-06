package networktransport

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// OverlaySupported reports compiled platform support only, not installation,
// authorization, or reachability. Both current overlay adapters require
// platform-specific local daemon or interface semantics.
func OverlaySupported(transport string) bool {
	switch transport {
	case "tailscale":
		return runtime.GOOS == "darwin" || runtime.GOOS == "linux" || runtime.GOOS == "windows"
	case "wireguard":
		return runtime.GOOS == "darwin" || runtime.GOOS == "linux"
	default:
		return false
	}
}

func overlayEndpoint(c network.Candidate) (netip.AddrPort, error) {
	a, e := netip.ParseAddrPort(c.Endpoint)
	if e != nil || a.Port() == 0 || a.Addr().IsUnspecified() || a.Addr().IsMulticast() || a.Addr().IsLoopback() || a.Addr().Zone() != "" || network.IsFakeIP(a.Addr()) {
		return netip.AddrPort{}, network.ErrPath
	}
	return a, nil
}
func overlayObservation(c network.Candidate, source string) network.Observation {
	now := time.Now()
	return network.Observation{Source: c.Source, Target: c.Target, Service: c.Service, Path: c.ID, Mode: c.Mode, Observed: true, ObservedAt: now, ExpiresAt: now.Add(30 * time.Second), EvidenceSource: source}
}

// Binaries and daemon selectors come from a trusted local resolver, not a
// remote candidate or shell interpolation.
func checkBinary(path string) error {
	if !filepath.IsAbs(path) {
		return network.ErrPath
	}
	i, e := os.Stat(path)
	if e != nil || !i.Mode().IsRegular() {
		return network.ErrPath
	}
	return nil
}

type limitedOutput struct{ bytes.Buffer }

func (b *limitedOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 4<<20 {
		return 0, errors.New("overlay status output limit")
	}
	return b.Buffer.Write(p)
}
func commandOutput(ctx context.Context, binary string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	var out limitedOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
func endpointParts(a netip.AddrPort) (string, string) {
	return a.Addr().String(), strconv.Itoa(int(a.Port()))
}
func remoteMatches(c net.Conn, a netip.AddrPort) bool {
	t, ok := c.RemoteAddr().(*net.TCPAddr)
	return ok && t.AddrPort().Addr().Unmap() == a.Addr().Unmap() && t.Port == int(a.Port())
}
