package aihserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
	rd "github.com/madou1217/ai_home/internal/runtime/remotedesktop"
)

const (
	certManagerAPIPath        = "/v1/management/webui/cert-manager"
	certManagerContributionID = "aih.cert-manager.command"
	certManagerPluginID       = "aih.cert-manager"
)

type certManagerRuntime struct {
	home     string
	plugins  *pluginhost.Service
	profiles clipboardServerProfiles
}

func newCertManagerRoutes(deps webuiRouteDependencies) []webuiRoute {
	rt := &certManagerRuntime{
		home:     deps.AIHomeDir,
		plugins:  deps.PluginHostService,
		profiles: clipboardServerProfiles{home: deps.AIHomeDir},
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if deps.Authorizer != nil && !deps.Authorizer.Authorized(r) {
			writeRDJSON(w, http.StatusUnauthorized, map[string]any{
				"error": map[string]any{"code": "unauthorized", "message": "需要管理密钥"},
			})
			return
		}
		sub := strings.TrimPrefix(r.URL.Path, certManagerAPIPath)
		sub = strings.TrimPrefix(sub, "/v0/webui/cert-manager")
		switch sub {
		case "/status":
			rt.handleStatus(w, r)
		case "/ca/init":
			rt.handleCAInit(w, r)
		case "/ca/trust":
			rt.handleCATrust(w, r)
		case "/ca/download":
			rt.handleCADownload(w, r)
		case "/certs/issue":
			rt.handleIssue(w, r)
		case "/certs/import":
			rt.handleImport(w, r)
		case "/certs/export":
			rt.handleExport(w, r)
		case "/certs/delete":
			rt.handleDelete(w, r)
		case "/certs/deploy-remote-desktop":
			rt.handleDeployRemoteDesktop(w, r)
		default:
			writeRDJSON(w, http.StatusNotFound, map[string]any{
				"error": map[string]any{"code": "route_not_found", "message": "请求的资源不存在"},
			})
		}
	})

	return []webuiRoute{
		{Pattern: certManagerAPIPath + "/status", Handler: handler},
		{Pattern: certManagerAPIPath + "/ca/init", Handler: handler},
		{Pattern: certManagerAPIPath + "/ca/trust", Handler: handler},
		{Pattern: certManagerAPIPath + "/ca/download", Handler: handler},
		{Pattern: certManagerAPIPath + "/certs/issue", Handler: handler},
		{Pattern: certManagerAPIPath + "/certs/import", Handler: handler},
		{Pattern: certManagerAPIPath + "/certs/export", Handler: handler},
		{Pattern: certManagerAPIPath + "/certs/delete", Handler: handler},
		{Pattern: certManagerAPIPath + "/certs/deploy-remote-desktop", Handler: handler},
	}
}

func (c *certManagerRuntime) invoke(ctx context.Context, payload map[string]any, timeout time.Duration) (map[string]any, error) {
	if c.plugins == nil {
		return nil, fmt.Errorf("plugin_runtime_unavailable")
	}
	res, err := c.plugins.InvokeContribution(ctx, certManagerContributionID, payload, timeout)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if len(res.Value) > 0 {
		if unmarshalErr := json.Unmarshal(res.Value, &out); unmarshalErr != nil {
			return nil, unmarshalErr
		}
	}
	if out == nil {
		out = map[string]any{}
	}
	if okVal, hasOK := out["ok"].(bool); hasOK && !okVal {
		if msg, _ := out["error"].(string); msg != "" {
			return out, fmt.Errorf("%s", msg)
		}
		if msg, _ := out["message"].(string); msg != "" {
			return out, fmt.Errorf("%s", msg)
		}
	}
	return out, nil
}

func (c *certManagerRuntime) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	servers, _ := c.profiles.List(r.Context())
	out, err := c.invoke(r.Context(), map[string]any{"action": "status"}, 12*time.Second)
	if err != nil {
		writeRDJSON(w, http.StatusOK, map[string]any{
			"pluginAvailable": false,
			"pluginId":        certManagerPluginID,
			"error":           err.Error(),
			"servers":         servers,
			"certs":           []any{},
		})
		return
	}
	out["pluginAvailable"] = true
	out["pluginId"] = certManagerPluginID
	out["servers"] = servers
	writeRDJSON(w, http.StatusOK, out)
}

func (c *certManagerRuntime) handleCAInit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body struct {
		CommonName string `json:"commonName"`
		Force      bool   `json:"force"`
	}
	_ = decodeRDJSON(r, &body)
	out, err := c.invoke(r.Context(), map[string]any{
		"action":     "init_ca",
		"commonName": body.CommonName,
		"force":      body.Force,
	}, 20*time.Second)
	if err != nil {
		writeRDJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"code": "ca_init_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, out)
}

func (c *certManagerRuntime) handleCATrust(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	out, err := c.invoke(r.Context(), map[string]any{"action": "trust_ca"}, 35*time.Second)
	if err != nil {
		// Pass through manualCommand if macOS keychain requires user terminal approval.
		if out != nil && out["manualCommand"] != nil {
			writeRDJSON(w, http.StatusOK, out)
			return
		}
		writeRDJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"code": "ca_trust_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, out)
}

func (c *certManagerRuntime) handleCADownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	out, err := c.invoke(r.Context(), map[string]any{"action": "get_ca_pem"}, 10*time.Second)
	if err != nil {
		writeRDJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": "ca_not_found", "message": err.Error()}})
		return
	}
	pemStr, _ := out["certPem"].(string)
	filename, _ := out["filename"].(string)
	if filename == "" {
		filename = "AIHome-Local-Root-CA.crt"
	}
	w.Header().Set("Content-Type", "application/x-x509-ca-cert")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(pemStr))
}

func (c *certManagerRuntime) handleIssue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body map[string]any
	if err := decodeRDJSON(r, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}
	if body == nil {
		body = map[string]any{}
	}
	body["action"] = "issue"
	out, err := c.invoke(r.Context(), body, 25*time.Second)
	if err != nil {
		writeRDJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"code": "cert_issue_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, out)
}

func (c *certManagerRuntime) handleImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body map[string]any
	if err := decodeRDJSON(r, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}
	if body == nil {
		body = map[string]any{}
	}
	body["action"] = "import"
	out, err := c.invoke(r.Context(), body, 15*time.Second)
	if err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "cert_import_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, out)
}

func (c *certManagerRuntime) handleExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body struct {
		ID         string `json:"id"`
		IncludeKey bool   `json:"includeKey"`
	}
	if err := decodeRDJSON(r, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}
	out, err := c.invoke(r.Context(), map[string]any{
		"action":     "export",
		"id":         body.ID,
		"includeKey": body.IncludeKey,
	}, 10*time.Second)
	if err != nil {
		writeRDJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": "cert_export_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, out)
}

func (c *certManagerRuntime) handleDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := decodeRDJSON(r, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}
	out, err := c.invoke(r.Context(), map[string]any{"action": "delete", "id": body.ID}, 10*time.Second)
	if err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "cert_delete_failed", "message": err.Error()}})
		return
	}
	writeRDJSON(w, http.StatusOK, out)
}

func (c *certManagerRuntime) handleDeployRemoteDesktop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "method not allowed"}})
		return
	}
	var body struct {
		CertID    string `json:"certId"`
		ProfileID string `json:"profileId"`
	}
	if err := decodeRDJSON(r, &body); err != nil {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_json", "message": err.Error()}})
		return
	}
	exported, err := c.invoke(r.Context(), map[string]any{
		"action":     "export",
		"id":         body.CertID,
		"includeKey": true,
	}, 10*time.Second)
	if err != nil {
		writeRDJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": "cert_export_failed", "message": err.Error()}})
		return
	}
	certPem, _ := exported["fullchainPem"].(string)
	if strings.TrimSpace(certPem) == "" {
		certPem, _ = exported["certPem"].(string)
	}
	keyPem, _ := exported["keyPem"].(string)
	if strings.TrimSpace(keyPem) == "" {
		writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "missing_private_key", "message": "该证书没有私钥，无法部署到 HTTPS 服务"}})
		return
	}

	profileID := strings.TrimSpace(body.ProfileID)
	var certPath string
	targetLabel := "local"
	if profileID == "" || profileID == "local-default" {
		certPath, err = rd.InstallLocalHostTLSCert(r.Context(), c.home, certPem, keyPem)
	} else {
		endpoint, key, resolveErr := c.profiles.Resolve(r.Context(), profileID)
		if resolveErr != nil {
			writeRDJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": "invalid_profile", "message": resolveErr.Error()}})
			return
		}
		targetLabel = c.profiles.ResolveLabel(r.Context(), profileID)
		if targetLabel == "" {
			targetLabel = profileID
		}
		certPath, err = rd.DeployRemoteHostTLSCert(r.Context(), endpoint, key, certPem, keyPem)
	}
	if err != nil {
		writeRDJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"code": "deploy_tls_cert_failed", "message": err.Error()}})
		return
	}
	_, _ = c.invoke(r.Context(), map[string]any{
		"action": "mark_deployed",
		"id":     body.CertID,
		"target": "Apollo (" + targetLabel + ")",
	}, 6*time.Second)

	writeRDJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"target":   targetLabel,
		"certPath": certPath,
	})
}
