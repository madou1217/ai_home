// Package sshtrust owns the persistent SSH host identity policy.
package sshtrust

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/sshhost"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const sshKnownHostsKey = "ssh_known_hosts"

// AppStateHostKeyCallback uses the AIH-managed host-key ledger for managed SSH
// paths. First use is durably recorded; a later key change is rejected. The
// update is serialized with BEGIN IMMEDIATE so concurrent first-use handshakes
// cannot overwrite one another or silently replace a different key.
func AppStateHostKeyCallback(aiHomeDir string, hostHomes ...string) ssh.HostKeyCallback {
	databasePath, pathErr := appstate.DatabasePath(aiHomeDir)
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if pathErr != nil {
			return fmt.Errorf("ssh_host_key_store_unavailable: %w", pathErr)
		}
		host, port, err := sshHostIdentity(hostname, remote)
		if err != nil {
			return err
		}
		identifier := sshhost.HostID(host, port)
		actual := sshhost.FingerprintSHA256(key.Marshal())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return appstate.UpdateKV(ctx, databasePath, sshKnownHostsKey, func(current string, found bool) (string, error) {
			records := map[string]json.RawMessage{}
			if found {
				if err := json.Unmarshal([]byte(current), &records); err != nil {
					return "", fmt.Errorf("ssh_known_hosts_invalid: %w", err)
				}
			}
			if records == nil {
				return "", fmt.Errorf("ssh_known_hosts_invalid: null ledger")
			}
			matched := false
			for storedID, rawRecord := range records {
				if !MatchesHost(storedID, host, port) {
					continue
				}
				matched = true
				var record sshhost.HostKeyRecord
				if err := json.Unmarshal(rawRecord, &record); err != nil || strings.TrimSpace(record.Fingerprint) == "" {
					return "", fmt.Errorf("ssh_known_hosts_invalid_record: %s", identifier)
				}
				if subtle.ConstantTimeCompare([]byte(record.Fingerprint), []byte(actual)) != 1 {
					return "", fmt.Errorf("%w: %s expected %s actual %s", sshhost.ErrHostKeyMismatch, identifier, record.Fingerprint, actual)
				}
			}
			if matched {
				return current, nil
			}
			if err := checkExistingKnownHost(hostHomes, host, port, remote, key); err != nil {
				return "", err
			}
			newRecord, err := json.Marshal(sshhost.HostKeyRecord{Fingerprint: actual, FirstSeenAt: time.Now().UnixMilli()})
			if err != nil {
				return "", fmt.Errorf("ssh_known_hosts_encode_failed: %w", err)
			}
			records[identifier] = newRecord
			encoded, err := json.Marshal(records)
			if err != nil {
				return "", fmt.Errorf("ssh_known_hosts_encode_failed: %w", err)
			}
			return string(encoded), nil
		})
	}
}

// MatchesHost also recognizes the legacy unbracketed IPv6 ledger key.
// Connection reuse and host verification must agree on all matching records.
func MatchesHost(storedID, host string, port int) bool {
	if port == 0 {
		port = 22
	}
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	return strings.EqualFold(storedID, sshhost.HostID(host, port)) || strings.EqualFold(storedID, host+":"+strconv.Itoa(port))
}

func sshHostIdentity(hostname string, remote net.Addr) (string, int, error) {
	host := strings.TrimSpace(hostname)
	port := 22
	if parsedHost, parsedPort, err := net.SplitHostPort(host); err == nil {
		value, parseErr := strconv.Atoi(parsedPort)
		if parseErr != nil || value < 1 || value > 65535 {
			return "", 0, fmt.Errorf("ssh_host_identity_invalid: %s", hostname)
		}
		host, port = parsedHost, value
	} else if remote != nil {
		if _, remotePort, splitErr := net.SplitHostPort(remote.String()); splitErr == nil {
			value, parseErr := strconv.Atoi(remotePort)
			if parseErr != nil || value < 1 || value > 65535 {
				return "", 0, fmt.Errorf("ssh_remote_address_invalid: %s", remote.String())
			}
			port = value
		}
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	if host == "" || strings.ContainsAny(host, "\r\n\x00") {
		return "", 0, fmt.Errorf("ssh_host_identity_invalid: %s", hostname)
	}
	return host, port, nil
}

// Do not silently repin a host previously trusted by OpenSSH when the AIH
// ledger has no entry yet.
func checkExistingKnownHost(hostHomes []string, host string, port int, remote net.Addr, key ssh.PublicKey) error {
	home := ""
	if len(hostHomes) > 0 {
		home = strings.TrimSpace(hostHomes[0])
	}
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return err
		}
	}
	path := filepath.Join(home, ".ssh", "known_hosts")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	verify, err := knownhosts.New(path)
	if err != nil {
		return err
	}
	if remote == nil {
		return fmt.Errorf("ssh_host_key_remote_address_missing")
	}
	err = verify(net.JoinHostPort(host, strconv.Itoa(port)), remote, key)
	if err == nil {
		return nil
	}
	var unknown *knownhosts.KeyError
	if errors.As(err, &unknown) && len(unknown.Want) == 0 {
		return nil
	}
	return fmt.Errorf("%w: existing known_hosts: %v", sshhost.ErrHostKeyMismatch, err)
}
