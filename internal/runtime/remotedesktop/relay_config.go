package remotedesktop

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// MultipathMode controls how the bonding scheduler distributes traffic across active lanes.
type MultipathMode string

const (
	// MultipathModeAuto stripes video across low-latency direct lanes, duplicates
	// critical small control/input packets across distinct families when jitter rises,
	// and fails over instantaneously to BGP cloud relays if direct paths degrade.
	MultipathModeAuto MultipathMode = "auto"

	// MultipathModeAggregate stripes traffic across ALL healthy lanes (direct QUIC P2P,
	// direct TCP-MUX, and cloud BGP relays) weighted by inverse RTT to maximize aggregate bandwidth.
	MultipathModeAggregate MultipathMode = "aggregate"

	// MultipathModeRedundant duplicates latency-critical UDP frames across the top two
	// independent transport families with receiver-side sequence deduplication for zero jitter.
	MultipathModeRedundant MultipathMode = "redundant"
)

// NormalizeMultipathMode sanitizes user-provided scheduling modes.
func NormalizeMultipathMode(raw string) MultipathMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(MultipathModeAggregate):
		return MultipathModeAggregate
	case string(MultipathModeRedundant):
		return MultipathModeRedundant
	default:
		return MultipathModeAuto
	}
}

// RelayNodeConfig defines one managed AI Home Multi-Path Relay server (e.g. Aliyun BGP).
type RelayNodeConfig struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	URL                string `json:"url"`
	FallbackURL        string `json:"fallbackUrl,omitempty"`
	Secret             string `json:"secret,omitempty"`
	Enabled            bool   `json:"enabled"`
	Lanes              int    `json:"lanes"`
	InsecureSkipVerify bool   `json:"insecureSkipVerify,omitempty"`
}

// RelayNodeView is the API-safe view returned to WebUI (hiding raw secret bytes).
type RelayNodeView struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	URL                string `json:"url"`
	FallbackURL        string `json:"fallbackUrl,omitempty"`
	SecretSet          bool   `json:"secretSet"`
	Enabled            bool   `json:"enabled"`
	Lanes              int    `json:"lanes"`
	InsecureSkipVerify bool   `json:"insecureSkipVerify,omitempty"`
	Online             bool   `json:"online,omitempty"`
	RTTMs              int64  `json:"rttMs,omitempty"`
	ActivePairs        int64  `json:"activePairs,omitempty"`
	Error              string `json:"error,omitempty"`
}

// MultipathConfig stores persisted multi-path aggregation & relay settings.
type MultipathConfig struct {
	Mode               MultipathMode     `json:"mode"`
	QUICP2PLanes       int               `json:"quicP2PLanes"`
	EnableDirectTCPMux bool              `json:"enableDirectTCPMux"`
	Relays             []RelayNodeConfig `json:"relays"`
}

// RelayJoinSpec carries authenticated relay join metadata from client to host during prepare.
type RelayJoinSpec struct {
	RelayID            string `json:"relayId"`
	RelayName          string `json:"relayName"`
	LaneID             string `json:"laneId"`
	WSURL              string `json:"wsUrl"`
	FallbackWSURL      string `json:"fallbackWsUrl,omitempty"`
	InsecureSkipVerify bool   `json:"insecureSkipVerify,omitempty"`
}

func defaultMultipathConfig() MultipathConfig {
	return MultipathConfig{
		Mode:               MultipathModeAuto,
		QUICP2PLanes:       3,
		EnableDirectTCPMux: true,
		Relays:             []RelayNodeConfig{},
	}
}

func multipathConfigPath(homeDir string) string {
	return filepath.Join(homeDir, "run", "remote-desktop", "relay-nodes.json")
}

// LoadMultipathConfig loads persisted multi-path aggregation settings from homeDir.
func LoadMultipathConfig(homeDir string) MultipathConfig {
	cfg := defaultMultipathConfig()
	if strings.TrimSpace(homeDir) == "" {
		return cfg
	}
	raw, err := os.ReadFile(multipathConfigPath(homeDir))
	if err != nil {
		return cfg
	}
	var parsed MultipathConfig
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return cfg
	}
	cfg.Mode = NormalizeMultipathMode(string(parsed.Mode))
	if parsed.QUICP2PLanes >= 1 && parsed.QUICP2PLanes <= 4 {
		cfg.QUICP2PLanes = parsed.QUICP2PLanes
	}
	cfg.EnableDirectTCPMux = parsed.EnableDirectTCPMux
	for _, r := range parsed.Relays {
		if strings.TrimSpace(r.URL) == "" {
			continue
		}
		if r.ID == "" {
			r.ID = randomHex(4)
		}
		if r.Name == "" {
			r.Name = r.URL
		}
		if r.Lanes <= 0 {
			r.Lanes = 2
		}
		if r.Lanes > 4 {
			r.Lanes = 4
		}
		cfg.Relays = append(cfg.Relays, r)
	}
	return cfg
}

// SaveMultipathConfig writes multi-path aggregation settings with 0600 permissions.
func SaveMultipathConfig(homeDir string, cfg MultipathConfig) error {
	if strings.TrimSpace(homeDir) == "" {
		return errors.New("empty_home_dir")
	}
	cfg.Mode = NormalizeMultipathMode(string(cfg.Mode))
	if cfg.QUICP2PLanes < 1 {
		cfg.QUICP2PLanes = 1
	}
	if cfg.QUICP2PLanes > 4 {
		cfg.QUICP2PLanes = 4
	}
	for i := range cfg.Relays {
		if cfg.Relays[i].ID == "" {
			cfg.Relays[i].ID = randomHex(4)
		}
		if cfg.Relays[i].Lanes < 1 {
			cfg.Relays[i].Lanes = 1
		}
		if cfg.Relays[i].Lanes > 4 {
			cfg.Relays[i].Lanes = 4
		}
	}
	p := multipathConfigPath(homeDir)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// SignRelayWSURL builds a signed wss:// or ws:// URL for joining a relay (room, lane, role).
func SignRelayWSURL(baseHTTPURL, secret, room, lane, role string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(baseHTTPURL))
	if err != nil {
		return "", err
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
		u.Scheme = "wss"
	case "http", "ws":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("unsupported relay scheme: %s", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/ws"
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	q := u.Query()
	q.Set("room", room)
	q.Set("lane", lane)
	q.Set("role", role)
	q.Set("ts", ts)
	if strings.TrimSpace(secret) != "" {
		mac := hmac.New(sha256.New, []byte(strings.TrimSpace(secret)))
		mac.Write([]byte(room + ":" + lane + ":" + role + ":" + ts))
		q.Set("sig", hex.EncodeToString(mac.Sum(nil)))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// ProbeRelayNode checks /healthz on a configured relay server and reports RTT and pair count.
func ProbeRelayNode(ctx context.Context, node RelayNodeConfig) RelayNodeView {
	view := RelayNodeView{
		ID:                 node.ID,
		Name:               node.Name,
		URL:                node.URL,
		FallbackURL:        node.FallbackURL,
		SecretSet:          strings.TrimSpace(node.Secret) != "",
		Enabled:            node.Enabled,
		Lanes:              node.Lanes,
		InsecureSkipVerify: node.InsecureSkipVerify,
	}
	candidates := []string{node.URL}
	if strings.TrimSpace(node.FallbackURL) != "" {
		candidates = append(candidates, node.FallbackURL)
	}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: node.InsecureSkipVerify}, //nolint:gosec
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 3500 * time.Millisecond}

	var lastErr error
	for _, base := range candidates {
		healthURL := strings.TrimRight(strings.TrimSpace(base), "/") + "/healthz"
		started := time.Now()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		if err != nil {
			lastErr = err
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("http_%d", resp.StatusCode)
			continue
		}
		var payload struct {
			OK          bool  `json:"ok"`
			ActivePairs int64 `json:"activePairs"`
		}
		if err := json.Unmarshal(raw, &payload); err == nil && payload.OK {
			ms := time.Since(started).Milliseconds()
			if ms < 1 {
				ms = 1
			}
			view.Online = true
			view.RTTMs = ms
			view.ActivePairs = payload.ActivePairs
			return view
		}
		lastErr = errors.New("invalid_healthz")
	}
	if lastErr != nil {
		view.Error = lastErr.Error()
	}
	return view
}
