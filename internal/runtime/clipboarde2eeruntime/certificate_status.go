package clipboarde2eeruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"sort"
	"time"
)

// CertificateStatus is local operator telemetry, not a trust decision or
// a proof that the remote endpoint is reachable. It contains only public
// certificate metadata and fixed reason codes, never paths, keys or tokens.
type CertificateStatus struct {
	State            string `json:"state"`
	Reason           string `json:"reason,omitempty"`
	Warning          string `json:"warning,omitempty"`
	RootFile         string `json:"rootFile"`
	LeafSHA256       string `json:"leafSha256,omitempty"`
	LeafExpiresAt    int64  `json:"leafExpiresAt,omitempty"`
	ChainExpiresAt   int64  `json:"chainExpiresAt,omitempty"`
	RemainingSeconds int64  `json:"remainingSeconds,omitempty"`
	RootReloadCount  uint64 `json:"rootReloadCount,omitempty"`
	LastRootReloadAt int64  `json:"lastRootReloadAt,omitempty"`
}

const CertificateMonitorInterval = 30 * time.Second
const certificateHeartbeat = 5 * time.Minute

// rootSet identifies the explicitly loaded, unordered set of CA certificates.
// PEM formatting, order and duplicate blocks do not change the trust set.
func rootSet(certs []*x509.Certificate) ([32]byte, error) {
	var zero [32]byte
	if len(certs) == 0 {
		return zero, ErrCertificate
	}
	seen := map[[32]byte]bool{}
	hashes := make([][32]byte, 0, len(certs))
	for _, c := range certs {
		if !c.IsCA || !c.BasicConstraintsValid || c.KeyUsage&x509.KeyUsageCertSign == 0 || c.CheckSignatureFrom(c) != nil {
			return zero, ErrCertificate
		}
		h := sha256.Sum256(c.Raw)
		if !seen[h] {
			seen[h] = true
			hashes = append(hashes, h)
		}
	}
	sort.Slice(hashes, func(i, j int) bool { return bytes.Compare(hashes[i][:], hashes[j][:]) < 0 })
	h := sha256.New()
	for _, v := range hashes {
		_, _ = h.Write(v[:])
	}
	copy(zero[:], h.Sum(nil))
	return zero, nil
}

// Status reuses the same leaf verification as Current and emits structured
// expiry warnings and root CA reload telemetry.
func (s *Certificates) Status() CertificateStatus {
	st := CertificateStatus{State: "invalid", Reason: "certificate_invalid", Warning: "certificate_invalid", RootFile: "invalid"}
	if s == nil {
		return st
	}
	s.mu.RLock()
	activeFP := s.rootFingerprint
	reloadCount := s.rootReloadCount
	lastReload := s.lastRootReloadAt
	s.mu.RUnlock()

	st.RootReloadCount = reloadCount
	if !lastReload.IsZero() {
		st.LastRootReloadAt = lastReload.Unix()
	}

	if ca, e := readCerts(s.caPath); e == nil {
		if fp, e := rootSet(ca); e == nil {
			st.RootFile = "reload_available"
			if fp == activeFP {
				st.RootFile = "unchanged"
			}
		}
	}
	now := time.Now()
	c, until, e := s.current(now)
	if e != nil {
		var invalid x509.CertificateInvalidError
		if errors.As(e, &invalid) && invalid.Reason == x509.Expired {
			st.Reason = "certificate_time_invalid"
			st.Warning = "certificate_expired"
		}
		return st
	}
	st.State = "valid"
	st.Reason = ""
	st.Warning = ""
	fp := sha256.Sum256(c.Leaf.Raw)
	st.LeafSHA256 = hex.EncodeToString(fp[:])
	st.LeafExpiresAt = c.Leaf.NotAfter.Unix()
	st.ChainExpiresAt = until.Unix()
	remaining := until.Sub(now)
	st.RemainingSeconds = int64(remaining.Seconds())
	if remaining <= 24*time.Hour {
		st.State = "critical"
		st.Warning = "certificate_expiring_within_24h"
	} else if remaining <= 7*24*time.Hour {
		st.State = "expiring"
		st.Warning = "certificate_expiring_within_7d"
	} else if st.RootFile == "reload_available" {
		st.Warning = "root_ca_bundle_changed_send_sighup_or_reload"
	}
	return st
}

// Monitor emits an initial status, transitions, and a bounded heartbeat.
// Caller owns the context and joins before closing Certificates.
func (s *Certificates) Monitor(ctx context.Context, interval time.Duration, emit func(CertificateStatus) error) error {
	return s.MonitorWithReload(ctx, interval, nil, emit)
}

// MonitorWithReload extends Monitor with live root CA bundle reloads triggered
// via reloadCh (for example SIGHUP via NotifyRootReloadSignal or explicit triggers).
func (s *Certificates) MonitorWithReload(ctx context.Context, interval time.Duration, reloadCh <-chan struct{}, emit func(CertificateStatus) error) error {
	if s == nil || emit == nil || interval < 250*time.Millisecond || interval > time.Minute {
		return ErrCertificate
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var prev CertificateStatus
	var last time.Time
	for ctx.Err() == nil {
		current := s.Status()
		now := time.Now()
		if last.IsZero() || current != prev || now.Sub(last) >= certificateHeartbeat {
			if e := emit(current); e != nil {
				return e
			}
			prev = current
			last = now
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		case _, ok := <-reloadCh:
			if !ok {
				reloadCh = nil
				continue
			}
			reloaded, err := s.ReloadRoots()
			if err != nil {
				reloaded.RootFile = "reload_failed"
				reloaded.Warning = "root_ca_reload_failed"
			}
			if e := emit(reloaded); e != nil {
				return e
			}
			prev = reloaded
			last = time.Now()
		}
	}
	return ctx.Err()
}
