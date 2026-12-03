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
	State          string `json:"state"`
	Reason         string `json:"reason,omitempty"`
	RootFile       string `json:"rootFile"`
	LeafSHA256     string `json:"leafSha256,omitempty"`
	LeafExpiresAt  int64  `json:"leafExpiresAt,omitempty"`
	ChainExpiresAt int64  `json:"chainExpiresAt,omitempty"`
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

// Status reuses the same leaf verification as Current. A changed CA file
// is reported but never replaces the immutable root pool of this owner.
func (s *Certificates) Status() CertificateStatus {
	st := CertificateStatus{State: "invalid", Reason: "certificate_invalid", RootFile: "invalid"}
	if s == nil {
		return st
	}
	if ca, e := readCerts(s.caPath); e == nil {
		if fp, e := rootSet(ca); e == nil {
			st.RootFile = "restart_required"
			if fp == s.rootFingerprint {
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
		}
		return st
	}
	st.State = "valid"
	st.Reason = ""
	fp := sha256.Sum256(c.Leaf.Raw)
	st.LeafSHA256 = hex.EncodeToString(fp[:])
	st.LeafExpiresAt = c.Leaf.NotAfter.Unix()
	st.ChainExpiresAt = until.Unix()
	remaining := until.Sub(now)
	if remaining <= 24*time.Hour {
		st.State = "critical"
	} else if remaining <= 7*24*time.Hour {
		st.State = "expiring"
	}
	return st
}

// Monitor emits an initial status, transitions, and a bounded heartbeat.
// Caller owns the context and joins before closing Certificates. No polling
// changes certificates, roots, trust, retry budgets or network listeners.
func (s *Certificates) Monitor(ctx context.Context, interval time.Duration, emit func(CertificateStatus) error) error {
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
		}
	}
	return ctx.Err()
}
