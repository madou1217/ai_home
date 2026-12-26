package remotedesktop

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// LocalHostInfo describes the local Apollo/Sunshine host and Moonlight client installation.
type CaptureSessionInfo struct {
	ServerSessionID  uint32 `json:"serverSessionId"`
	ConsoleSessionID uint32 `json:"consoleSessionId"`
	HostSessionID    uint32 `json:"hostSessionId"`
	State            string `json:"state"`
	Detail           string `json:"detail,omitempty"`
}

type LocalHostInfo struct {
	CaptureSession     *CaptureSessionInfo `json:"captureSession,omitempty"`
	Platform           string              `json:"platform"`
	HostApp            string              `json:"hostApp,omitempty"` // "apollo" | "sunshine" | ""
	HostInstalled      bool                `json:"hostInstalled"`
	HostExecutable     string              `json:"hostExecutable,omitempty"`
	HostRunning        bool                `json:"hostRunning"`
	HostOnline         bool                `json:"hostOnline"`
	HostName           string              `json:"hostName,omitempty"`
	HostState          string              `json:"hostState,omitempty"`
	HostCodecMask      string              `json:"hostCodecMask,omitempty"`
	HostWebPort        int                 `json:"hostWebPort"`
	HostControlPort    int                 `json:"hostControlPort"`
	SupportsVirtualVDD bool                `json:"supportsVirtualDisplay"`
	ClientApp          string              `json:"clientApp,omitempty"` // "moonlight" | ""
	ClientInstalled    bool                `json:"clientInstalled"`
	ClientRunning      bool                `json:"clientRunning"`
	ClientExecutable   string              `json:"clientExecutable,omitempty"`
}

type serverInfoXML struct {
	XMLName                xml.Name `xml:"root"`
	StatusCode             string   `xml:"status_code,attr"`
	Hostname               string   `xml:"hostname"`
	AppVersion             string   `xml:"appversion"`
	UniqueID               string   `xml:"uniqueid"`
	HttpsPort              int      `xml:"HttpsPort"`
	ExternalPort           int      `xml:"ExternalPort"`
	ServerCodecModeSupport string   `xml:"ServerCodecModeSupport"`
	PairStatus             string   `xml:"PairStatus"`
	State                  string   `xml:"state"`
}

// InspectLocal probes local Apollo/Sunshine host status and Moonlight client presence.
func InspectLocal(ctx context.Context) LocalHostInfo {
	return InspectLocalWithBridge(ctx, false)
}

// InspectLocalWithBridge probes local Apollo/Sunshine host status while skipping
// the 127.0.0.1:47989 loopback check when a client bridge is actively bound there.
func InspectLocalWithBridge(ctx context.Context, bridgeActive bool) LocalHostInfo {
	info := LocalHostInfo{
		Platform:        runtime.GOOS,
		HostWebPort:     47990,
		HostControlPort: 47989,
	}

	if app, exe := detectLocalHostBinary(); exe != "" {
		info.HostApp = app
		info.HostInstalled = true
		info.HostExecutable = exe
		info.SupportsVirtualVDD = app == "apollo"
	}
	if exe := detectLocalMoonlightBinary(); exe != "" {
		info.ClientApp = "moonlight"
		info.ClientInstalled = true
		info.ClientExecutable = exe
		info.ClientRunning = moonlightRunningForStatus()
	}

	if !bridgeActive {
		if si, ok := ProbeServerInfo(ctx, "http://127.0.0.1:47989/serverinfo"); ok {
			info.HostRunning = true
			info.HostOnline = true
			info.HostName = strings.TrimSpace(si.Hostname)
			info.HostState = strings.TrimSpace(si.State)
			info.HostCodecMask = strings.TrimSpace(si.ServerCodecModeSupport)
			if info.HostApp == "" {
				info.HostApp = "sunshine"
			}
		}
	}
	if info.HostRunning {
		info.CaptureSession = inspectCaptureSession()
	}
	return info
}

// ProbeServerInfo queries Moonlight/Apollo/Sunshine /serverinfo XML endpoint.
func ProbeServerInfo(ctx context.Context, rawURL string) (serverInfoXML, bool) {
	var parsed serverInfoXML
	reqCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return parsed, false
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return parsed, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return parsed, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return parsed, false
	}
	if err := xml.Unmarshal(body, &parsed); err != nil {
		return parsed, false
	}
	return parsed, parsed.StatusCode == "200" || parsed.Hostname != ""
}

func detectLocalHostBinary() (app string, exe string) {
	switch runtime.GOOS {
	case "windows":
		pf := os.Getenv("ProgramFiles")
		if pf == "" {
			pf = `C:\Program Files`
		}
		localApp := os.Getenv("LOCALAPPDATA")
		apolloCandidates := []string{
			filepath.Join(pf, "Apollo", "sunshine.exe"),
			filepath.Join(pf, "Apollo", "apollo.exe"),
		}
		if localApp != "" {
			apolloCandidates = append(apolloCandidates, filepath.Join(localApp, "Programs", "Apollo", "sunshine.exe"))
		}
		for _, p := range apolloCandidates {
			if fileExists(p) {
				return "apollo", p
			}
		}
		sunshineCandidates := []string{
			filepath.Join(pf, "Sunshine", "sunshine.exe"),
		}
		if localApp != "" {
			sunshineCandidates = append(sunshineCandidates, filepath.Join(localApp, "Programs", "Sunshine", "sunshine.exe"))
		}
		for _, p := range sunshineCandidates {
			if fileExists(p) {
				return "sunshine", p
			}
		}
	case "darwin":
		home, _ := os.UserHomeDir()
		for _, p := range []string{
			filepath.Join(home, "Applications", "Sunshine.app", "Contents", "MacOS", "sunshine"),
			"/Applications/Sunshine.app/Contents/MacOS/sunshine",
		} {
			if fileExists(p) {
				return "sunshine", p
			}
		}
	}
	return "", ""
}

func detectLocalMoonlightBinary() string {
	switch runtime.GOOS {
	case "darwin":
		home, _ := os.UserHomeDir()
		for _, p := range []string{
			filepath.Join(home, "Applications", "Moonlight.app", "Contents", "MacOS", "Moonlight"),
			"/Applications/Moonlight.app/Contents/MacOS/Moonlight",
		} {
			if fileExists(p) {
				return p
			}
		}
	case "windows":
		localApp := os.Getenv("LOCALAPPDATA")
		pf := os.Getenv("ProgramFiles")
		if pf == "" {
			pf = `C:\Program Files`
		}
		candidates := []string{
			filepath.Join(pf, "Moonlight Game Streaming", "Moonlight.exe"),
		}
		if localApp != "" {
			candidates = append([]string{filepath.Join(localApp, "AIHome", "Apps", "Moonlight", "Moonlight.exe")}, candidates...)
		}
		for _, p := range candidates {
			if fileExists(p) {
				return p
			}
		}
	}
	return ""
}

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// HostCredentials holds the AI Home managed local Apollo/Sunshine WebUI login.
type HostCredentials struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	WebURL     string `json:"webUrl"`
	SourcePath string `json:"sourcePath,omitempty"`
}

type hostCreds struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func hostCredsPath(homeDir string) string {
	return filepath.Join(homeDir, "run", "remote-desktop", "host-creds.json")
}

// GetLocalHostCredentials returns (and lazily initializes if needed) the local
// Apollo/Sunshine WebUI username and password managed by AI Home.
func GetLocalHostCredentials(ctx context.Context, homeDir string) (HostCredentials, error) {
	creds, err := ensureHostCredentials(ctx, homeDir)
	if err != nil {
		return HostCredentials{}, err
	}
	return HostCredentials{
		Username:   creds.Username,
		Password:   creds.Password,
		WebURL:     "https://127.0.0.1:47990",
		SourcePath: hostCredsPath(homeDir),
	}, nil
}

// ensureHostCredentials loads or initializes Apollo/Sunshine WebUI credentials
// locally under <AIH_HOME>/run/remote-desktop/host-creds.json (mode 0600) so
// AI Home can submit Moonlight 4-digit PINs without manual WebUI logins.
func ensureHostCredentials(ctx context.Context, homeDir string) (hostCreds, error) {
	p := hostCredsPath(homeDir)
	if raw, err := os.ReadFile(p); err == nil {
		var creds hostCreds
		if json.Unmarshal(raw, &creds) == nil && creds.Username != "" && creds.Password != "" {
			return creds, nil
		}
	}
	_, exe := detectLocalHostBinary()
	if exe == "" {
		return hostCreds{}, errors.New("remote_desktop_host_not_installed")
	}
	creds := hostCreds{
		Username: "aih-admin",
		Password: "Aih" + randomHex(12),
	}
	// Try live first-time password bootstrap on Apollo/Sunshine WebUI (no restart needed).
	bootstrappedLive := false
	bootPayload, _ := json.Marshal(map[string]string{
		"currentUsername":    "",
		"currentPassword":    "",
		"newUsername":        creds.Username,
		"newPassword":        creds.Password,
		"confirmNewPassword": creds.Password,
	})
	if req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, "https://127.0.0.1:47990/api/password", bytes.NewReader(bootPayload)); reqErr == nil {
		req.Header.Set("Content-Type", "application/json")
		if resp, doErr := localApolloHTTPClient().Do(req); doErr == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && strings.Contains(string(body), `"status":true`) {
				bootstrappedLive = true
			}
		}
	}
	if !bootstrappedLive {
		cmdCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cmdCtx, exe, "--creds", creds.Username, creds.Password)
		cmd.Dir = filepath.Dir(exe)
		if out, err := cmd.CombinedOutput(); err != nil {
			return hostCreds{}, fmt.Errorf("init_host_creds_failed: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		if runtime.GOOS == "windows" {
			restartWindowsHostService(ctx)
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return hostCreds{}, err
	}
	encoded, err := json.Marshal(creds)
	if err != nil {
		return hostCreds{}, err
	}
	if err := os.WriteFile(p, encoded, 0o600); err != nil {
		return hostCreds{}, err
	}
	return creds, nil
}

func restartWindowsHostService(ctx context.Context) {
	for _, svc := range []string{"ApolloService", "SunshineService"} {
		stopCtx, cancelStop := context.WithTimeout(ctx, 10*time.Second)
		_ = exec.CommandContext(stopCtx, "net", "stop", svc).Run()
		cancelStop()
		startCtx, cancelStart := context.WithTimeout(ctx, 10*time.Second)
		err := exec.CommandContext(startCtx, "net", "start", svc).Run()
		cancelStart()
		if err == nil {
			// Wait up to 6s for Apollo/Sunshine WebUI to finish binding 47990.
			for i := 0; i < 12; i++ {
				if _, ok := ProbeServerInfo(ctx, "http://127.0.0.1:47989/serverinfo"); ok {
					return
				}
				time.Sleep(500 * time.Millisecond)
			}
			return
		}
	}
}

func localApolloHTTPClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Timeout: 8 * time.Second,
		Jar:     jar,
		Transport: &http.Transport{
			// Localhost Apollo/Sunshine WebUI uses a self-signed certificate on 127.0.0.1:47990.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
}

// pinSubmissionTimeout bounds Sunshine's blocking `POST /api/pin`. The host keeps
// that request open until the Moonlight client finishes the pairing handshake
// (client cert exchange + PIN check), which routinely outlives the 8s budget of
// the ordinary management client.
const pinSubmissionTimeout = 60 * time.Second

// pinSubmissionClient reuses the authenticated management client (cookies/Jar and
// TLS config) but with a pairing-sized timeout.
func pinSubmissionClient(base *http.Client) *http.Client {
	if base == nil {
		return &http.Client{Timeout: pinSubmissionTimeout}
	}
	return &http.Client{
		Timeout:   pinSubmissionTimeout,
		Jar:       base.Jar,
		Transport: base.Transport,
	}
}

// authenticatedApolloClient logs in via Apollo's cookie endpoint (/api/login)
// and also attaches Basic Auth fallback for upstream Sunshine compatibility.
func authenticatedApolloClient(ctx context.Context, creds hostCreds) (*http.Client, bool) {
	client := localApolloHTTPClient()
	loginBody, _ := json.Marshal(creds)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://127.0.0.1:47990/api/login", bytes.NewReader(loginBody))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		if resp, doErr := client.Do(req); doErr == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return client, true
			}
		}
	}
	return client, false
}

// SubmitLocalPin forwards a Moonlight 4-digit pairing PIN to local Apollo/Sunshine
// WebUI (`POST https://127.0.0.1:47990/api/pin`).
//
// Apollo accepts `{pin,name}`; upstream Sunshine requires `{pairing_id,pin,name}`
// where pairing_id comes from `GET /api/pin`. Sunshine authenticates with Basic
// Auth and exempts non-browser clients (no Origin/Referer) from CSRF, so we read
// the pending pairing with Basic Auth and submit the Sunshine shape; if no
// Sunshine pairing endpoint is present we fall back to the Apollo payload.
func SubmitLocalPin(ctx context.Context, homeDir, pin, clientName string) error {
	cleanPin := strings.TrimSpace(pin)
	if len(cleanPin) != 4 {
		return errors.New("pin_must_be_4_digits")
	}
	for _, r := range cleanPin {
		if r < '0' || r > '9' {
			return errors.New("pin_must_be_4_digits")
		}
	}
	creds, err := ensureHostCredentials(ctx, homeDir)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(clientName)
	if name == "" {
		name = "AI Home Client"
	}
	client, loggedIn := authenticatedApolloClient(ctx, creds)

	pairing, sunflowerSupported, found := findSunshinePendingPairing(ctx, client, creds, loggedIn, name)
	if sunflowerSupported && !found {
		return errors.New("sunshine_no_pending_pairing")
	}
	// Sunshine holds POST /api/pin open until Moonlight completes the handshake,
	// which can outlive the controller's HTTP request (the panel/relay may give up
	// earlier). Detach cancellation so an impatient caller never aborts a pairing
	// that is already in flight; the PIN itself still only lives for this call.
	pinCtx, cancelPin := context.WithTimeout(context.WithoutCancel(ctx), pinSubmissionTimeout)
	defer cancelPin()
	if sunflowerSupported {
		pinName := strings.TrimSpace(pairing.Name)
		if pinName == "" {
			pinName = name
		}
		return postLocalPin(pinCtx, client, creds, loggedIn, map[string]string{
			"pairing_id": pairing.ID,
			"pin":        cleanPin,
			"name":       pinName,
		})
	}
	return postLocalPin(pinCtx, client, creds, loggedIn, map[string]string{
		"pin":  cleanPin,
		"name": name,
	})
}

type sunshinePendingPairing struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

// findSunshinePendingPairing reads Sunshine's pending pairings (`GET /api/pin`).
//
// Returns supported=true when the endpoint answered with a `pairings` document
// (upstream Sunshine). Empty list is retried briefly because Moonlight registers
// the pairing just before it shows the PIN.
func findSunshinePendingPairing(
	ctx context.Context,
	client *http.Client,
	creds hostCreds,
	loggedIn bool,
	clientName string,
) (sunshinePendingPairing, bool, bool) {
	const attempts = 8
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return sunshinePendingPairing{}, true, false
			case <-time.After(300 * time.Millisecond):
			}
		}
		reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://127.0.0.1:47990/api/pin", nil)
		if err != nil {
			cancel()
			return sunshinePendingPairing{}, false, false
		}
		if !loggedIn {
			req.SetBasicAuth(creds.Username, creds.Password)
		}
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			return sunshinePendingPairing{}, false, false
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusOK {
			return sunshinePendingPairing{}, false, false
		}
		var document struct {
			Pairings []sunshinePendingPairing `json:"pairings"`
		}
		if json.Unmarshal(body, &document) != nil {
			return sunshinePendingPairing{}, false, false
		}
		if len(document.Pairings) == 0 {
			continue
		}
		chosen := document.Pairings[len(document.Pairings)-1]
		for _, pairing := range document.Pairings {
			if strings.EqualFold(strings.TrimSpace(pairing.Name), clientName) {
				chosen = pairing
				break
			}
		}
		return chosen, true, true
	}
	return sunshinePendingPairing{}, true, false
}

func postLocalPin(
	ctx context.Context,
	client *http.Client,
	creds hostCreds,
	loggedIn bool,
	payload map[string]string,
) error {
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://127.0.0.1:47990/api/pin", bytes.NewReader(body))
	if err != nil {
		return err
	}
	if !loggedIn {
		req.SetBasicAuth(creds.Username, creds.Password)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := pinSubmissionClient(client).Do(req)
	if err != nil {
		return fmt.Errorf("apollo_pin_request_failed: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("apollo_pin_rejected (%d): %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var parsed struct {
		Status bool   `json:"status"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(respBody, &parsed) == nil && !parsed.Status {
		if parsed.Error != "" {
			return errors.New(parsed.Error)
		}
		return errors.New("apollo_pin_not_accepted")
	}
	return nil
}

// ApplyLocalHostPreset merges safe Apollo/Sunshine config keys into the host's
// existing /api/config document (so updating encoder/virtual-display presets never
// wipes TLS cert/pkey or other user settings).
func ApplyLocalHostPreset(ctx context.Context, homeDir string, updates map[string]any) error {
	if len(updates) == 0 {
		return nil
	}
	creds, err := ensureHostCredentials(ctx, homeDir)
	if err != nil {
		return err
	}
	client, loggedIn := authenticatedApolloClient(ctx, creds)
	merged := make(map[string]any, len(updates)+8)
	if getReq, getErr := http.NewRequestWithContext(ctx, http.MethodGet, "https://127.0.0.1:47990/api/config", nil); getErr == nil {
		if !loggedIn {
			getReq.SetBasicAuth(creds.Username, creds.Password)
		}
		if getResp, doErr := client.Do(getReq); doErr == nil {
			raw, _ := io.ReadAll(io.LimitReader(getResp.Body, 256<<10))
			_ = getResp.Body.Close()
			if getResp.StatusCode == http.StatusOK {
				var existing map[string]any
				if json.Unmarshal(raw, &existing) == nil {
					for k, v := range existing {
						switch k {
						case "status", "version", "platform", "vdisplayStatus", "status_code":
							continue
						}
						merged[k] = v
					}
				}
			}
		}
	}
	for k, v := range updates {
		merged[k] = v
	}
	payload, err := json.Marshal(merged)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://127.0.0.1:47990/api/config", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	if !loggedIn {
		req.SetBasicAuth(creds.Username, creds.Password)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("apollo_config_request_failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("apollo_config_rejected (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// InstallLocalHostTLSCert writes a managed PEM certificate + private key for
// Apollo/Sunshine under <AIH_HOME>/run/remote-desktop/tls (writable without
// admin and readable by LocalSystem ApolloService), updates `cert` and `pkey`,
// and triggers an Apollo live reload via POST /api/restart.
func InstallLocalHostTLSCert(ctx context.Context, homeDir, certPem, keyPem string) (string, error) {
	cleanCert := strings.TrimSpace(certPem)
	cleanKey := strings.TrimSpace(keyPem)
	if !strings.Contains(cleanCert, "BEGIN CERTIFICATE") || !strings.Contains(cleanKey, "PRIVATE KEY") {
		return "", errors.New("invalid_tls_cert_or_key_pem")
	}
	targetDir := filepath.Join(homeDir, "run", "remote-desktop", "tls")
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return "", err
	}
	certPath := filepath.Join(targetDir, "aih-managed.crt")
	keyPath := filepath.Join(targetDir, "aih-managed.key")
	if err := os.WriteFile(certPath, []byte(cleanCert+"\n"), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(keyPath, []byte(cleanKey+"\n"), 0o600); err != nil {
		return "", err
	}
	if err := ApplyLocalHostPreset(ctx, homeDir, map[string]any{
		"cert": certPath,
		"pkey": keyPath,
	}); err != nil {
		return "", err
	}
	// Ask running Apollo/Sunshine instance to reload TLS cert via its own API (no UAC needed).
	if creds, err := ensureHostCredentials(ctx, homeDir); err == nil {
		client, loggedIn := authenticatedApolloClient(ctx, creds)
		if req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, "https://127.0.0.1:47990/api/restart", nil); reqErr == nil {
			if !loggedIn {
				req.SetBasicAuth(creds.Username, creds.Password)
			}
			if resp, doErr := client.Do(req); doErr == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}
	}
	// Wait briefly for Apollo/Sunshine to come back up with the new certificate.
	time.Sleep(1500 * time.Millisecond)
	for i := 0; i < 12; i++ {
		if _, ok := ProbeServerInfo(ctx, "http://127.0.0.1:47989/serverinfo"); ok {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	return certPath, nil
}

// LaunchLocalMoonlight starts the local Moonlight app, optionally streaming an app directly.
func LaunchLocalMoonlight(hostAddr, appName string) error {
	exe := detectLocalMoonlightBinary()
	if exe == "" {
		return errors.New("moonlight_not_installed")
	}
	if runtime.GOOS == "darwin" {
		if strings.TrimSpace(hostAddr) != "" && strings.TrimSpace(appName) != "" {
			cmd := exec.Command(exe, "stream", strings.TrimSpace(hostAddr), strings.TrimSpace(appName))
			return cmd.Start()
		}
		appBundle := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
		cmd := exec.Command("/usr/bin/open", "-a", appBundle)
		return cmd.Start()
	}
	var args []string
	if strings.TrimSpace(hostAddr) != "" && strings.TrimSpace(appName) != "" {
		args = []string{"stream", strings.TrimSpace(hostAddr), strings.TrimSpace(appName)}
	}
	cmd := exec.Command(exe, args...)
	return cmd.Start()
}

func isLocalMoonlightRunning() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		return exec.CommandContext(ctx, "/usr/bin/pgrep", "-x", "Moonlight").Run() == nil
	case "windows":
		out, err := exec.CommandContext(ctx, "tasklist", "/FI", "IMAGENAME eq Moonlight.exe", "/NH").Output()
		return err == nil && strings.Contains(strings.ToLower(string(out)), "moonlight.exe")
	default:
		if exec.CommandContext(ctx, "pgrep", "-x", "moonlight").Run() == nil {
			return true
		}
		return exec.CommandContext(ctx, "pgrep", "-x", "moonlight-qt").Run() == nil
	}
}

// StopLocalMoonlight cleanly closes any running local Moonlight client instance.
func StopLocalMoonlight(ctx context.Context) error {
	if !isLocalMoonlightRunning() {
		return nil
	}
	stopCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		_ = exec.CommandContext(stopCtx, "/usr/bin/osascript", "-e", `tell application "Moonlight" to quit`).Run()
		for i := 0; i < 10; i++ {
			if !isLocalMoonlightRunning() {
				return nil
			}
			time.Sleep(120 * time.Millisecond)
		}
		_ = exec.CommandContext(stopCtx, "/usr/bin/pkill", "-x", "Moonlight").Run()
		time.Sleep(150 * time.Millisecond)
		if isLocalMoonlightRunning() {
			_ = exec.CommandContext(stopCtx, "/usr/bin/pkill", "-9", "-x", "Moonlight").Run()
		}
		return nil
	case "windows":
		_ = exec.CommandContext(stopCtx, "taskkill", "/IM", "Moonlight.exe", "/T", "/F").Run()
		return nil
	default:
		_ = exec.CommandContext(stopCtx, "pkill", "-x", "moonlight").Run()
		_ = exec.CommandContext(stopCtx, "pkill", "-x", "moonlight-qt").Run()
		return nil
	}
}
