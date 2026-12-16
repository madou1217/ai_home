package webuiremoteworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net"
	"net/http"
	"sync"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/sshhost"
	"github.com/madou1217/ai_home/internal/adapters/sshremote"
	"github.com/madou1217/ai_home/internal/adapters/sshtrust"
	"golang.org/x/crypto/ssh"
)

// The stable index coalesces concurrent first connections. A hit alone is
// never authority to run a command: each hop also needs the same trust pins.
type transportIdentity struct {
	source [32]byte
	pins   [maxJumpDepth + 1]hostPin
	logins [maxJumpDepth + 1]sshremote.LoginBinding
}

type hostPin struct {
	fingerprint string
	records     [32]byte
}

func configChanged() error {
	return &RemoteError{Status: http.StatusBadGateway, Code: "ssh_config_unavailable", Message: "SSH 连接配置已变化或无法验证，请重新连接"}
}

// Include the jump chain, credentials, key file changes and trust ledger.
// Do not retain any of the underlying data in the pool key.
func (p *Transports) identity(ctx context.Context, c Connection, home string) (transportIdentity, error) {
	var key transportIdentity
	db, err := appstate.DatabasePath(p.home)
	if err != nil {
		return key, err
	}
	raw, found, err := appstate.ReadKV(ctx, db, "ssh_known_hosts")
	if err != nil {
		return key, err
	}
	var ledger map[string]json.RawMessage
	if found && (json.Unmarshal([]byte(raw), &ledger) != nil || ledger == nil) {
		return key, configChanged()
	}
	for i, hop := 0, &c; hop != nil; i, hop = i+1, hop.Jump {
		if i >= len(key.pins) {
			return key, configChanged()
		}
		pin := &key.pins[i]
		matches := make(map[string]json.RawMessage)
		for id, entry := range ledger {
			if !sshtrust.MatchesHost(id, hop.Host, hop.Port) {
				continue
			}
			var record sshhost.HostKeyRecord
			if json.Unmarshal(entry, &record) != nil || record.Fingerprint == "" || (pin.fingerprint != "" && record.Fingerprint != pin.fingerprint) {
				return key, configChanged()
			}
			pin.fingerprint = record.Fingerprint
			matches[id] = entry
		}
		if len(matches) > 0 {
			data, err := json.Marshal(matches)
			if err != nil {
				return key, err
			}
			pin.records = sha256.Sum256(data)
		}
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode([]any{home, c}); err != nil {
		return key, err
	}
	cfg, err := sshConfig(c, home, true)
	if err != nil {
		return key, err
	}
	for i, hop := 0, &cfg; hop != nil; i, hop = i+1, hop.Jump {
		login, err := hop.LoginBinding(ctx)
		if err != nil {
			return key, err
		}
		key.logins[i] = login
		h.Write(login[:])
	}
	h.Sum(key.source[:0])
	return key, nil
}

// Only an absent pin may become an authenticated pin. Never substitute a
// replacement record, rotated key file or different jump for the original.
func (before transportIdentity) accepts(after transportIdentity) bool {
	if before.source != after.source {
		return false
	}
	for i, pin := range before.pins {
		if pin.fingerprint != "" && pin != after.pins[i] {
			return false
		}
	}
	return true
}

// A first handshake can add pins to the ledger. Only publish the resulting
// identity if every hop matches the key actually presented to the verifier.
func (p *Transports) dialVerified(ctx context.Context, c Connection, home string, before transportIdentity) (SessionRunner, transportIdentity, error) {
	cfg, err := ManagedSSHConfig(p.home, c, home)
	if err != nil {
		return nil, before, err
	}
	var observed [maxJumpDepth + 1]string
	for i, hop := 0, &cfg; hop != nil; i, hop = i+1, hop.Jump {
		hop.ExpectedLogin = &before.logins[i]
		verify := hop.HostKeyCallback
		// SSH can rekey later; the first observation is immutable.
		var first sync.Once
		hop.HostKeyCallback = func(host string, addr net.Addr, public ssh.PublicKey) error {
			actual := sshhost.FingerprintSHA256(public.Marshal())
			first.Do(func() { observed[i] = actual })
			if expected := before.pins[i].fingerprint; observed[i] != actual || (expected != "" && expected != actual) {
				return sshhost.ErrHostKeyMismatch
			}
			return verify(host, addr, public)
		}
	}
	client, err := dialWorkspace(ctx, cfg)
	if err != nil {
		return nil, before, translateSSHError(err)
	}
	after, err := p.identity(ctx, c, home)
	if err == nil && before.accepts(after) {
		valid := true
		for i, fp := range observed {
			if fp != after.pins[i].fingerprint {
				valid = false
				break
			}
		}
		if valid {
			return client, after, nil
		}
	}
	_ = client.Close()
	return nil, before, configChanged()
}
