package aihserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appinstall"
	rd "github.com/madou1217/ai_home/internal/runtime/remotedesktop"
)

const remoteDesktopAPIPath = "/v1/management/webui/remote-desktop"

type remoteDesktopRuntime struct {
	apps       appinstall.Source
	home       string
	profiles   clipboardServerProfiles
	host       *rd.HostManager
	bridge     *rd.ClientBridge
	credsMu    sync.Mutex
	credsCache map[string]rd.HostCredentials
}

func (r *remoteDesktopRuntime) Close() error {
	if r == nil {
		return nil
	}
	if r.bridge != nil {
		r.bridge.Disconnect()
	}
	if r.host != nil {
		r.host.Close()
	}
	return nil
}

func newRemoteDesktopRuntime(deps webuiRouteDependencies) (*remoteDesktopRuntime, []webuiRoute) {
	rt := &remoteDesktopRuntime{
		apps:       deps.PluginHostService,
		home:       deps.AIHomeDir,
		profiles:   clipboardServerProfiles{home: deps.AIHomeDir},
		host:       rd.NewHostManager(deps.AIHomeDir),
		bridge:     rd.NewClientBridge(deps.AIHomeDir),
		credsCache: make(map[string]rd.HostCredentials),
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if deps.Authorizer != nil && !deps.Authorizer.Authorized(r) {
			writeRDJSON(w, http.StatusUnauthorized, map[string]any{
				"error": map[string]any{"code": "unauthorized", "message": "需要管理密钥"},
			})
			return
		}
		sub := strings.TrimPrefix(r.URL.Path, remoteDesktopAPIPath)
		sub = strings.TrimPrefix(sub, "/v0/webui/remote-desktop")
		switch sub {
		case "/status":
			rt.handleStatus(w, r)
		case "/connect":
			rt.handleConnect(w, r)
		case "/disconnect":
			rt.handleDisconnect(w, r)
		case "/launch":
			rt.handleLaunch(w, r)
		case "/stop-client":
			rt.handleStopClient(w, r)
		case "/multipath":
			rt.handleMultipath(w, r)
		case "/multipath/probe":
			rt.handleMultipathProbe(w, r)
		case "/pair-pin":
			rt.handlePairPin(w, r)
		case "/preset":
			rt.handleRemotePreset(w, r)
		case "/credentials":
			rt.handleCredentials(w, r)
		case "/host/info":
			rt.handleHostInfo(w, r)
		case "/host/session/prepare":
			rt.handleHostPrepare(w, r)
		case "/host/session/add-lane":
			rt.handleHostAddLane(w, r)
		case "/host/session/mux":
			rt.host.HandleDirectMuxWS(w, r)
		case "/host/pin":
			rt.handleHostPin(w, r)
		case "/host/preset":
			rt.handleHostPreset(w, r)
		case "/host/credentials":
			rt.handleHostCredentials(w, r)
		case "/host/tls-cert":
			rt.handleHostTLSCert(w, r)
		default:
			writeRDJSON(w, http.StatusNotFound, map[string]any{
				"error": map[string]any{"code": "route_not_found", "message": "请求的资源不存在"},
			})
		}
	})

	routes := []webuiRoute{
		{Pattern: remoteDesktopAPIPath + "/status", Handler: handler},
		{Pattern: remoteDesktopAPIPath + "/connect", Handler: handler},
		{Pattern: remoteDesktopAPIPath + "/disconnect", Handler: handler},
		{Pattern: remoteDesktopAPIPath + "/launch", Handler: handler},
		{Pattern: remoteDesktopAPIPath + "/stop-client", Handler: handler},
		{Pattern: remoteDesktopAPIPath + "/multipath", Handler: handler},
		{Pattern: remoteDesktopAPIPath + "/multipath/probe", Handler: handler},
		{Pattern: remoteDesktopAPIPath + "/pair-pin", Handler: handler},
		{Pattern: remoteDesktopAPIPath + "/preset", Handler: handler},
		{Pattern: remoteDesktopAPIPath + "/credentials", Handler: handler},
		{Pattern: remoteDesktopAPIPath + "/host/", Handler: handler, SkipPublicAlias: true},
	}
	return rt, routes
}

func (r *remoteDesktopRuntime) handleStatus(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	servers, _ := r.profiles.List(req.Context())
	bridge := r.bridge.Status()
	bridgeHealthy := false
	bridgeHostName := ""
	if bridge.State == "connected" {
		if si, ok := rd.ProbeServerInfo(req.Context(), "http://127.0.0.1:47989/serverinfo"); ok {
			bridgeHealthy = true
			bridgeHostName = si.Hostname
		}
	}
	mpCfg := rd.LoadMultipathConfig(r.home)
	relayViews := make([]rd.RelayNodeView, 0, len(mpCfg.Relays))
	for _, node := range mpCfg.Relays {
		relayViews = append(relayViews, rd.RelayNodeView{
			ID:                 node.ID,
			Name:               node.Name,
			URL:                node.URL,
			FallbackURL:        node.FallbackURL,
			SecretSet:          strings.TrimSpace(node.Secret) != "",
			Enabled:            node.Enabled,
			Lanes:              node.Lanes,
			InsecureSkipVerify: node.InsecureSkipVerify,
		})
	}
	writeRDJSON(w, http.StatusOK, map[string]any{
		"local":          rd.InspectLocalWithBridge(req.Context(), bridge.State == "connected"),
		"bridge":         bridge,
		"bridgeHealthy":  bridgeHealthy,
		"bridgeHostName": bridgeHostName,
		"hostSessions":   r.host.Summaries(),
		"servers":        servers,
		"multipath": map[string]any{
			"mode":               mpCfg.Mode,
			"quicP2PLanes":       mpCfg.QUICP2PLanes,
			"enableDirectTCPMux": mpCfg.EnableDirectTCPMux,
			"relays":             relayViews,
		},
	})
}

func (r *remoteDesktopRuntime) handleConnect(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body struct {
		ProfileID string `json:"profileId"`
	}
	_ = decodeRDJSON(req, &body)
	profileID := strings.TrimSpace(body.ProfileID)
	if profileID == "" {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{
			"error": map[string]any{"code": "target_server_required", "message": "请选择安装了 Apollo 或 Sunshine 的远端主机"},
		})
		return
	}
	endpoint, key, err := r.profiles.Resolve(req.Context(), profileID)
	if err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{
			"error": map[string]any{"code": "invalid_profile", "message": err.Error()},
		})
		return
	}
	label := r.profiles.ResolveLabel(req.Context(), profileID)
	status, err := r.bridge.Connect(req.Context(), rd.ConnectRequest{
		ProfileID:     profileID,
		ProfileName:   label,
		Endpoint:      endpoint,
		ManagementKey: key,
	})
	if errors.Is(err, rd.ErrConnectCanceled) {
		writeRDJSON(w, http.StatusOK, map[string]any{"ok": true, "canceled": true, "bridge": status})
		return
	}
	if err != nil {
		writeRDJSON(w, http.StatusBadGateway, map[string]any{
			"ok":     false,
			"bridge": status,
			"error":  map[string]any{"code": "remote_desktop_connect_failed", "message": err.Error()},
		})
		return
	}
	si, healthy := rd.ProbeServerInfo(req.Context(), "http://127.0.0.1:47989/serverinfo")
	go r.warmRemoteCredentials(profileID, endpoint, key)
	writeRDJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"bridge":         status,
		"bridgeHealthy":  healthy,
		"bridgeHostName": si.Hostname,
	})
}

func (r *remoteDesktopRuntime) warmRemoteCredentials(profileID, endpoint, key string) {
	if profileID == "" || endpoint == "" || key == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if creds, err := rd.FetchRemoteHostCredentials(ctx, endpoint, key); err == nil && creds.Username != "" {
		r.credsMu.Lock()
		r.credsCache[profileID] = creds
		r.credsMu.Unlock()
	}
}

func (r *remoteDesktopRuntime) handleDisconnect(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	r.bridge.Disconnect()
	writeRDJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"bridge": r.bridge.Status(),
	})
}

func (r *remoteDesktopRuntime) handleLaunch(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body struct {
		ProfileID   string `json:"profileId"`
		AppName     string `json:"appName"`
		AutoConnect *bool  `json:"autoConnect"`
		BitrateKbps int    `json:"bitrateKbps,omitempty"`
	}
	if err := decodeRDJSON(req, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}

	bridge := r.bridge.Status()
	wantConnect := body.AutoConnect == nil || *body.AutoConnect
	if wantConnect && (bridge.State != "connected" || bridge.ProfileID != strings.TrimSpace(body.ProfileID)) && strings.TrimSpace(body.ProfileID) != "" {
		endpoint, key, err := r.profiles.Resolve(req.Context(), body.ProfileID)
		if err != nil {
			writeRDJSON(w, http.StatusBadRequest, map[string]any{
				"error": map[string]any{"code": "invalid_profile", "message": err.Error()},
			})
			return
		}
		label := r.profiles.ResolveLabel(req.Context(), body.ProfileID)
		next, err := r.bridge.Connect(req.Context(), rd.ConnectRequest{
			ProfileID:     body.ProfileID,
			ProfileName:   label,
			Endpoint:      endpoint,
			ManagementKey: key,
		})
		if errors.Is(err, rd.ErrConnectCanceled) {
			writeRDJSON(w, http.StatusOK, map[string]any{"ok": true, "canceled": true, "bridge": next})
			return
		}
		if err != nil {
			writeRDJSON(w, http.StatusBadGateway, map[string]any{
				"ok":     false,
				"bridge": next,
				"error":  map[string]any{"code": "remote_desktop_connect_failed", "message": err.Error()},
			})
			return
		}
		bridge = next
	}

	if wantConnect && bridge.State != "connected" {
		writeRDJSON(w, http.StatusConflict, map[string]any{"error": map[string]any{"code": "remote_desktop_not_connected", "message": "请先建立远程桌面连接"}})
		return
	}
	if err := r.launchMoonlightPlugin(req.Context(), bridge.LocalEndpoint, body.AppName, body.BitrateKbps); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{
			"ok":     false,
			"bridge": bridge,
			"error":  map[string]any{"code": "launch_moonlight_failed", "message": err.Error()},
		})
		return
	}
	writeRDJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"bridge":         bridge,
		"launcherPlugin": "remote-desktop.apps",
	})
}

// launchMoonlightPlugin keeps lifecycle operations under the enabled app.install provider.
func (r *remoteDesktopRuntime) launchMoonlightPlugin(ctx context.Context, host, appName string, bitrateKbps int) error {
	if r.apps == nil {
		return errors.New("remote-desktop.apps 插件运行时不可用")
	}
	if err := r.apps.Refresh(ctx); err != nil && len(r.apps.Apps()) == 0 {
		return err
	}
	found := false
	for _, app := range r.apps.Apps() {
		if app.AppID == "moonlight" && app.PluginID == "remote-desktop.apps" {
			found = true
			break
		}
	}
	if !found {
		return errors.New("请先启用 remote-desktop.apps 插件")
	}
	result, err := r.apps.Operate(ctx, appinstall.OperateRequest{AppID: "moonlight", Action: "open", OpenTarget: &appinstall.OpenTarget{Host: host, AppName: appName, BitrateKbps: bitrateKbps}})
	if err != nil {
		return err
	}
	if !result.OK {
		if result.Message != "" {
			return errors.New(result.Message)
		}
		return errors.New("Moonlight 插件启动失败")
	}
	return nil
}

func (r *remoteDesktopRuntime) handlePairPin(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body struct {
		ProfileID string `json:"profileId"`
		Pin       string `json:"pin"`
		Name      string `json:"name"`
	}
	if err := decodeRDJSON(req, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}
	profileID := strings.TrimSpace(body.ProfileID)
	if profileID == "" {
		profileID = r.bridge.Status().ProfileID
	}
	endpoint, key, err := r.profiles.Resolve(req.Context(), profileID)
	if err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_profile", "message": err.Error()}})
		return
	}
	if err := rd.SubmitRemotePin(req.Context(), endpoint, key, body.Pin, body.Name); err != nil {
		writeRDJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"code": "pair_pin_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (r *remoteDesktopRuntime) handleStopClient(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	if r.apps == nil {
		writeRDJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": map[string]any{"code": "remote_desktop_plugin_unavailable", "message": "remote-desktop.apps 插件运行时不可用"}})
		return
	}
	result, err := r.apps.Operate(req.Context(), appinstall.OperateRequest{AppID: "moonlight", Action: "close"})
	if err != nil || !result.OK {
		message := result.Message
		if err != nil {
			message = err.Error()
		}
		writeRDJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"error": map[string]any{"code": "stop_moonlight_failed", "message": message},
		})
		return
	}
	bridge := r.bridge.Status()
	writeRDJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"local": rd.InspectLocalWithBridge(req.Context(), bridge.State == "connected"),
	})
}

func (r *remoteDesktopRuntime) handleMultipath(w http.ResponseWriter, req *http.Request) {
	switch req.Method {
	case http.MethodGet:
		cfg := rd.LoadMultipathConfig(r.home)
		views := make([]rd.RelayNodeView, 0, len(cfg.Relays))
		for _, node := range cfg.Relays {
			views = append(views, rd.RelayNodeView{
				ID:                 node.ID,
				Name:               node.Name,
				URL:                node.URL,
				FallbackURL:        node.FallbackURL,
				SecretSet:          strings.TrimSpace(node.Secret) != "",
				Enabled:            node.Enabled,
				Lanes:              node.Lanes,
				InsecureSkipVerify: node.InsecureSkipVerify,
			})
		}
		writeRDJSON(w, http.StatusOK, map[string]any{
			"ok":                 true,
			"mode":               cfg.Mode,
			"quicP2PLanes":       cfg.QUICP2PLanes,
			"enableDirectTCPMux": cfg.EnableDirectTCPMux,
			"relays":             views,
		})
	case http.MethodPost:
		var body struct {
			Mode               *string              `json:"mode"`
			QUICP2PLanes       *int                 `json:"quicP2PLanes"`
			EnableDirectTCPMux *bool                `json:"enableDirectTCPMux"`
			Relays             []rd.RelayNodeConfig `json:"relays"`
		}
		if err := decodeRDJSON(req, &body); err != nil {
			writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
			return
		}
		cfg := rd.LoadMultipathConfig(r.home)
		existingSecrets := make(map[string]string, len(cfg.Relays))
		for _, rel := range cfg.Relays {
			existingSecrets[rel.ID] = rel.Secret
		}
		if body.Mode != nil {
			cfg.Mode = r.bridge.SetMultipathMode(req.Context(), rd.NormalizeMultipathMode(*body.Mode))
		}
		if body.QUICP2PLanes != nil {
			cfg.QUICP2PLanes = *body.QUICP2PLanes
		}
		if body.EnableDirectTCPMux != nil {
			cfg.EnableDirectTCPMux = *body.EnableDirectTCPMux
		}
		if body.Relays != nil {
			for i := range body.Relays {
				if strings.TrimSpace(body.Relays[i].Secret) == "" {
					if prev, ok := existingSecrets[body.Relays[i].ID]; ok {
						body.Relays[i].Secret = prev
					}
				}
			}
			cfg.Relays = body.Relays
		}
		if err := rd.SaveMultipathConfig(r.home, cfg); err != nil {
			writeRDJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{"code": "save_multipath_failed", "message": err.Error()}})
			return
		}
		writeRDJSON(w, http.StatusOK, map[string]any{
			"ok":                 true,
			"mode":               cfg.Mode,
			"quicP2PLanes":       cfg.QUICP2PLanes,
			"enableDirectTCPMux": cfg.EnableDirectTCPMux,
			"bridge":             r.bridge.Status(),
		})
	default:
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
	}
}

func (r *remoteDesktopRuntime) handleMultipathProbe(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	cfg := rd.LoadMultipathConfig(r.home)
	results := make([]rd.RelayNodeView, len(cfg.Relays))
	var wg sync.WaitGroup
	for i, node := range cfg.Relays {
		wg.Add(1)
		go func(idx int, n rd.RelayNodeConfig) {
			defer wg.Done()
			results[idx] = rd.ProbeRelayNode(req.Context(), n)
		}(i, node)
	}
	wg.Wait()
	writeRDJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"relays": results,
	})
}

func (r *remoteDesktopRuntime) handleRemotePreset(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body struct {
		ProfileID string         `json:"profileId"`
		Config    map[string]any `json:"config"`
	}
	if err := decodeRDJSON(req, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}
	profileID := strings.TrimSpace(body.ProfileID)
	if profileID == "" {
		profileID = r.bridge.Status().ProfileID
	}
	endpoint, key, err := r.profiles.Resolve(req.Context(), profileID)
	if err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_profile", "message": err.Error()}})
		return
	}
	if err := rd.ApplyRemoteHostPreset(req.Context(), endpoint, key, body.Config); err != nil {
		writeRDJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"code": "preset_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (r *remoteDesktopRuntime) handleCredentials(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	profileID := strings.TrimSpace(req.URL.Query().Get("profileId"))
	forceRefresh := req.URL.Query().Get("refresh") == "1"
	if profileID == "" {
		profileID = r.bridge.Status().ProfileID
	}
	if profileID == "" || profileID == "local-default" {
		creds, err := rd.GetLocalHostCredentials(req.Context(), r.home)
		if err != nil {
			writeRDJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": "credentials_unavailable", "message": err.Error()}})
			return
		}
		writeRDJSON(w, http.StatusOK, creds)
		return
	}
	r.credsMu.Lock()
	cached, hasCached := r.credsCache[profileID]
	r.credsMu.Unlock()
	if hasCached && !forceRefresh {
		writeRDJSON(w, http.StatusOK, cached)
		return
	}
	endpoint, key, err := r.profiles.Resolve(req.Context(), profileID)
	if err != nil {
		if hasCached {
			writeRDJSON(w, http.StatusOK, cached)
			return
		}
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_profile", "message": err.Error()}})
		return
	}
	creds, err := rd.FetchRemoteHostCredentials(req.Context(), endpoint, key)
	if err != nil {
		if hasCached {
			writeRDJSON(w, http.StatusOK, cached)
			return
		}
		writeRDJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"code": "credentials_fetch_failed", "message": err.Error()}})
		return
	}
	r.credsMu.Lock()
	r.credsCache[profileID] = creds
	r.credsMu.Unlock()
	writeRDJSON(w, http.StatusOK, creds)
}

func (r *remoteDesktopRuntime) handleHostCredentials(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	creds, err := rd.GetLocalHostCredentials(req.Context(), r.home)
	if err != nil {
		writeRDJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": "local_credentials_unavailable", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, creds)
}

func (r *remoteDesktopRuntime) handleHostTLSCert(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body struct {
		CertPem string `json:"certPem"`
		KeyPem  string `json:"keyPem"`
	}
	if err := decodeRDJSON(req, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}
	certPath, err := rd.InstallLocalHostTLSCert(req.Context(), r.home, body.CertPem, body.KeyPem)
	if err != nil {
		writeRDJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"code": "host_tls_cert_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, map[string]any{"ok": true, "certPath": certPath})
}

func (r *remoteDesktopRuntime) handleHostInfo(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	writeRDJSON(w, http.StatusOK, map[string]any{
		"local":    rd.InspectLocal(req.Context()),
		"sessions": r.host.Summaries(),
	})
}

func (r *remoteDesktopRuntime) handleHostPrepare(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body rd.PrepareRequest
	if err := decodeRDJSON(req, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}
	resp, err := r.host.PrepareSession(req.Context(), body)
	if err != nil {
		writeRDJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{"code": "host_prepare_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, resp)
}

func (r *remoteDesktopRuntime) handleHostAddLane(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body rd.AddLaneRequest
	if err := decodeRDJSON(req, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}
	resp, err := r.host.AddLane(req.Context(), body)
	if err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "host_add_lane_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, resp)
}

func (r *remoteDesktopRuntime) handleHostPin(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body struct {
		Pin  string `json:"pin"`
		Name string `json:"name"`
	}
	if err := decodeRDJSON(req, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}
	if err := rd.SubmitLocalPin(req.Context(), r.home, body.Pin, body.Name); err != nil {
		writeRDJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"code": "local_pin_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (r *remoteDesktopRuntime) handleHostPreset(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body struct {
		Config map[string]any `json:"config"`
	}
	if err := decodeRDJSON(req, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}
	if err := rd.ApplyLocalHostPreset(req.Context(), r.home, body.Config); err != nil {
		writeRDJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"code": "local_preset_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func decodeRDJSON(req *http.Request, dst any) error {
	if req.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, 64<<10))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func writeRDJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// Keep context import used cleanly across handlers.
var _ = context.Background
