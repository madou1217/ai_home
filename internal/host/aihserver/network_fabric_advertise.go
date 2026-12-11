package aihserver

import (
	"net/netip"
	"strings"

	n "github.com/madou1217/ai_home/core/network"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// A cloud host binds its private address, but peers need its explicit public
// NAT mapping. A configured address never substitutes for authenticated probing.
func fabricAdvertisedEndpoint(raw string, listening bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	address, err := netip.ParseAddrPort(raw)
	if err != nil || !listening || address.Port() == 0 || address.Addr().Is4In6() || address.Addr().IsLoopback() || address.Addr().IsPrivate() || !address.Addr().IsGlobalUnicast() {
		return "", n.ErrPath
	}
	if err := nf.ValidateRendezvousIP(address.Addr()); err != nil {
		return "", err
	}
	return address.String(), nil
}
