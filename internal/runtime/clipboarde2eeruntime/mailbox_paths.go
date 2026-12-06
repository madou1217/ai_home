package clipboarde2eeruntime

import (
	"context"
	"crypto/x509"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/core/network"
	nt "github.com/madou1217/ai_home/internal/adapters/networktransport"
	ec "github.com/madou1217/ai_home/internal/runtime/clipboarde2eeclient"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// MailboxPathCandidate registers only the independent clipboard sync service.
// Token and HTTPS paths must be separately registered and explicitly selected.
func MailboxPathCandidate(local, issuer network.NodeID, id network.PathID, endpoint, transport string) (network.Candidate, error) {
	c, e := KeyPathCandidate(local, issuer, id, endpoint, transport)
	if e != nil {
		return c, e
	}
	c.Service = network.ClipboardE2EESyncService
	return c, nil
}

func NewMailboxPaths(m *nf.Manager, reg *nf.Registry, issuer network.NodeID, httpsID, tokenID network.PathID, cfg *nt.TailscaleConfig) (*nf.ClipboardMailboxPaths, error) {
	if m == nil || reg == nil {
		return nil, network.ErrIdentity
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	versions, e := reg.Versions(ctx, httpsID, tokenID)
	if e != nil {
		return nil, e
	}
	h, t := versions[0].Candidate, versions[1].Candidate
	for _, c := range []network.Candidate{h, t} {
		if c.Source != m.NodeID() || c.Target != issuer {
			return nil, network.ErrIdentity
		}
		if c.Service != network.ClipboardE2EESyncService {
			return nil, network.ErrService
		}
		want, e := MailboxPathCandidate(m.NodeID(), issuer, c.ID, c.Endpoint, c.Transport)
		if e != nil {
			return nil, e
		}
		if want != c {
			return nil, network.ErrPathMode
		}
	}
	if h.Transport != t.Transport || h.Mode != t.Mode {
		return nil, network.ErrPathMode
	}
	var a nf.Transport
	switch h.Transport {
	case "tcp":
		if cfg != nil {
			return nil, network.ErrPathMode
		}
		a = nt.TCP{}
	case "tailscale":
		if cfg == nil || !filepath.IsAbs(cfg.Binary) || !nt.TailscaleSocketSupported(cfg.Socket) || cfg.PeerID == "" {
			return nil, network.ErrPath
		}
		selected := *cfg
		a = nt.Tailscale{Resolve: func(_ context.Context, c network.Candidate) (nt.TailscaleConfig, error) {
			if c != h && c != t {
				return nt.TailscaleConfig{}, network.ErrPath
			}
			return selected, nil
		}}
	default:
		return nil, network.ErrPathMode
	}
	d, e := nf.NewDialer(m, reg, map[string]nf.Transport{h.Transport: a})
	if e != nil {
		return nil, e
	}
	return nf.NewClipboardMailboxPathsVersioned(d, issuer, versions[0], versions[1])
}

// OpenMailboxPathCertificates admits a client certificate for the validated
// route's literal address, including overlay addresses. This does not open
// a listener or expand the direct TCP endpoint allowlist.
func OpenMailboxPathCertificates(ctx context.Context, store Identity, m *nf.Manager, paths *nf.ClipboardMailboxPaths, caPath, leafPath string) (*Certificates, error) {
	if m == nil || !paths.OwnedBy(m) {
		return nil, network.ErrIdentity
	}
	if e := paths.Check(ctx, 0); e != nil {
		return nil, e
	}
	ip := paths.HTTPSAddress().Addr()
	if !privateIP(ip) && !nt.IsTailscaleIP(ip) {
		return nil, network.ErrUnsafeEndpoint
	}
	return openCertificates(ctx, store, m.NodeID(), caPath, leafPath, ip, false)
}
func NewRegisteredDeviceClient(ctx context.Context, m *nf.Manager, paths *nf.ClipboardMailboxPaths, certs *Certificates) (*ec.Client, error) {
	if m == nil || !paths.OwnedBy(m) || certs == nil || certs.usage != x509.ExtKeyUsageClientAuth || certs.ip != paths.HTTPSAddress().Addr() {
		return nil, ErrEndpoint
	}
	if e := paths.Check(ctx, 0); e != nil {
		return nil, e
	}
	client, err := ec.NewRegisteredReloading(m, paths, certs.Current, certs.Roots())
	if err != nil {
		return nil, err
	}
	client.SetRootsSupplier(certs.Roots)
	return client, nil
}
