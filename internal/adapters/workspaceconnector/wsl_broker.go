package workspaceconnector

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type wslMountBroker struct {
	connector *Connector
	listener  net.Listener
	server    *http.Server
	token     string
	pin       string
	sem       chan struct{}
	closeOnce sync.Once
	closeErr  error
}
type wslMountRPCRequest struct {
	WorkspaceID string          `json:"workspaceId"`
	Operation   string          `json:"operation"`
	Payload     json.RawMessage `json:"payload"`
}
type wslMountRPCResponse struct {
	OK           bool            `json:"ok"`
	Operation    string          `json:"operation,omitempty"`
	Result       json.RawMessage `json:"result,omitempty"`
	ErrorCode    string          `json:"errorCode,omitempty"`
	ErrorMessage string          `json:"errorMessage,omitempty"`
}

const wslNetworkingModeEnv = "AIH_WSL_NETWORKING_MODE"

func wslMirroredNetworkingConfigured() bool {
	if raw := strings.ToLower(strings.TrimSpace(os.Getenv(wslNetworkingModeEnv))); raw != "" {
		return raw == "mirrored"
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(home, ".wslconfig"))
	if err != nil || len(raw) > 64*1024 {
		return false
	}
	return parseWSLMirroredConfig(string(raw))
}

func parseWSLMirroredConfig(content string) bool {
	inWSL2 := false
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section := strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			inWSL2 = section == "wsl2"
			continue
		}
		if !inWSL2 {
			continue
		}
		if idx := strings.IndexAny(line, "#;"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(parts[0]), "networkingMode") {
			return strings.EqualFold(strings.TrimSpace(parts[1]), "mirrored")
		}
	}
	return false
}

func resolveWSLMountBrokerGateway(gateway string, mirrored bool) (net.IP, error) {
	gateway = strings.TrimSpace(gateway)
	if gateway == "" && mirrored {
		gateway = "127.0.0.1"
	}
	ip := net.ParseIP(gateway)
	if ip == nil || ip.To4() == nil || ip.IsUnspecified() {
		return nil, errors.New("WSL gateway must be a concrete IPv4 address")
	}
	if ip.IsLoopback() {
		if mirrored && ip.Equal(net.IPv4(127, 0, 0, 1)) {
			return ip.To4(), nil
		}
		return nil, errors.New("WSL loopback gateway requires networkingMode=mirrored")
	}
	if !ip.IsPrivate() {
		return nil, errors.New("WSL gateway must be a concrete private IPv4 address")
	}
	return ip.To4(), nil
}

func newWSLMountBroker(connector *Connector, gateway string) (*wslMountBroker, error) {
	if connector == nil || connector.mountLeases == nil || connector.mount == nil || connector.writePlane == nil || connector.session.WorkspaceID == "" {
		return nil, errors.New("WSL mount broker requires a complete native authority")
	}
	ip, err := resolveWSLMountBrokerGateway(gateway, wslMirroredNetworkingConfigured())
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort(ip.String(), "0"))
	if err != nil {
		return nil, fmt.Errorf("bind WSL-only mount broker: %w", err)
	}
	var secret [32]byte
	if _, err = rand.Read(secret[:]); err != nil {
		_ = listener.Close()
		return nil, errors.New("cannot create WSL mount broker credential")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		_ = listener.Close()
		return nil, errors.New("cannot create WSL broker TLS identity")
	}
	now := time.Now()
	template := x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: "aih-wsl-broker"}, DNSNames: []string{"aih-wsl-broker"}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	certDER, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		_ = listener.Close()
		return nil, errors.New("cannot create WSL broker TLS certificate")
	}
	certificate := tls.Certificate{Certificate: [][]byte{certDER}, PrivateKey: key}
	pinSum := sha256.Sum256(certDER)
	broker := &wslMountBroker{connector: connector, listener: listener, token: base64.RawURLEncoding.EncodeToString(secret[:]), pin: base64.RawURLEncoding.EncodeToString(pinSum[:]), sem: make(chan struct{}, 32)}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/authority", broker.handleAuthority)
	mux.HandleFunc("/v1/rpc", broker.handleRPC)
	broker.server = &http.Server{Handler: mux, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 16 * 1024, TLSConfig: &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS13}}
	go func() { _ = broker.server.ServeTLS(listener, "", "") }()
	return broker, nil
}
func (b *wslMountBroker) endpoint() string {
	if b == nil || b.listener == nil {
		return ""
	}
	return "https://" + b.listener.Addr().String()
}
func (b *wslMountBroker) credential() string {
	if b == nil {
		return ""
	}
	return b.token
}
func (b *wslMountBroker) certificatePin() string {
	if b == nil {
		return ""
	}
	return b.pin
}
func (b *wslMountBroker) authorize(w http.ResponseWriter, r *http.Request) bool {
	if b == nil || r == nil || r.URL == nil || r.URL.RawQuery != "" || r.URL.Fragment != "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, prefix) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	provided := strings.TrimPrefix(header, prefix)
	if len(provided) != len(b.token) || subtle.ConstantTimeCompare([]byte(provided), []byte(b.token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}
func (b *wslMountBroker) handleAuthority(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !b.authorize(w, r) {
		return
	}
	s := b.connector.session
	if s.WorkspaceID == "" || s.ConnectorID == "" || s.SessionID == "" {
		http.Error(w, "authority unavailable", http.StatusServiceUnavailable)
		return
	}
	writeWSLMountJSON(w, p.AuthorityView{WorkspaceID: s.WorkspaceID, ConnectorID: s.ConnectorID, SessionID: s.SessionID, Platform: s.Platform, Capabilities: s.Capabilities})
}
func (b *wslMountBroker) handleRPC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !b.authorize(w, r) {
		return
	}
	select {
	case b.sem <- struct{}{}:
		defer func() { <-b.sem }()
	case <-r.Context().Done():
		http.Error(w, "request canceled", http.StatusRequestTimeout)
		return
	default:
		http.Error(w, "broker busy", http.StatusTooManyRequests)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request wslMountRPCRequest
	if err := decoder.Decode(&request); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		http.Error(w, "trailing request data", http.StatusBadRequest)
		return
	}
	if request.WorkspaceID != b.connector.session.WorkspaceID || request.Operation == "" || !p.IsMountOperation(request.Operation) || len(request.Payload) == 0 {
		http.Error(w, "mount operation not allowed", http.StatusForbidden)
		return
	}
	if !p.SupportsOperation(b.connector.session.Capabilities, request.Operation) {
		writeWSLMountJSON(w, wslMountRPCResponse{ErrorCode: p.CodeCapabilityNotAllowed, ErrorMessage: "mount operation not granted"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	result, err := b.connector.dispatch(ctx, p.Message{Operation: request.Operation, Payload: request.Payload})
	if err != nil {
		code := p.ErrorCode(err)
		message := ""
		var protocolErr *p.ProtocolError
		if errors.As(err, &protocolErr) {
			message = protocolErr.Message
		}
		writeWSLMountJSON(w, wslMountRPCResponse{ErrorCode: code, ErrorMessage: message})
		return
	}
	raw, err := json.Marshal(result)
	if err != nil || len(raw) > 2<<20 {
		writeWSLMountJSON(w, wslMountRPCResponse{ErrorCode: p.CodeInternal, ErrorMessage: "mount result unavailable"})
		return
	}
	writeWSLMountJSON(w, wslMountRPCResponse{OK: true, Operation: request.Operation, Result: raw})
}
func writeWSLMountJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(value)
}
func (b *wslMountBroker) Close() error {
	if b == nil {
		return nil
	}
	b.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if b.server != nil {
			b.closeErr = b.server.Shutdown(ctx)
		}
		if b.listener != nil {
			b.closeErr = errors.Join(b.closeErr, b.listener.Close())
		}
		b.token = ""
		b.pin = ""
	})
	return b.closeErr
}
