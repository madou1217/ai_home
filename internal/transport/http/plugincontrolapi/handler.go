// Package plugincontrolapi 暴露插件制品与控制状态的管理 HTTP 边界。
//
//	POST /v1/management/plugins/install              {file, requireSigned}
//	POST /v1/management/plugins/uninstall            {pluginId, version?, expectedRevision?}
//	POST /v1/management/plugins/state/commit         {operation, expectedRevision, candidate}
//	POST /v1/management/plugins/instances/{id}/enable|disable
//
// 安装、启停、卸载与状态 CAS 都在 Go：安装走 pluginartifact，启停由
// application/plugincontrol 编排（读 revision → 宿主 prepare → CAS → activate），
// 审计由 Go pluginhost.Service.Audit 落盘。响应字段与历史 control.* 契约保持一致。
package plugincontrolapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/application/plugincontrol"
	plugincontract "github.com/madou1217/ai_home/contracts/plugins"
	"github.com/madou1217/ai_home/internal/adapters/pluginartifact"
	"github.com/madou1217/ai_home/internal/pluginerr"
	"github.com/madou1217/ai_home/internal/transport/http/asyncop"
)

const (
	// InstallPath 接受并安装一个 .aih-plugin。
	InstallPath = "/v1/management/plugins/install"
	// UninstallPath 卸载一个已安装版本。
	UninstallPath = "/v1/management/plugins/uninstall"
	// StatePath 以候选原文提交一次控制状态变更（enable/disable 使用）。
	StatePath = "/v1/management/plugins/state/commit"
	// InstancesPath 是实例启停前缀：POST /instances/{instanceId}/enable|disable。
	InstancesPath = "/v1/management/plugins/instances"
	// maxStateBodyBytes 覆盖候选文档上限（4MB）与 JSON 包装。
	maxStateBodyBytes = 5 << 20
	// maxBodyBytes 与插件管理路由的 MAX_BODY_BYTES（256KB）一致。
	maxBodyBytes = 256 * 1024
	// HostVersionHeader / RuntimeVersionHeader 是安装请求给出的宿主事实。
	// 插件语言不限；JavaScript 插件按 JS 运行时版本判断 engines。
	HostVersionHeader    = "X-Aih-Host-Version"
	RuntimeVersionHeader = "X-Aih-JS-Runtime-Version"
)

// Authorizer 校验管理密钥。
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Installer 是安装/卸载用例端口。
type Installer interface {
	Install(ctx context.Context, file string, options plugincontrol.AcceptOptions) (plugincontrol.InstallResult, error)
	Uninstall(ctx context.Context, input plugincontrol.UninstallInput) (plugincontrol.UninstallResult, error)
}

// StateCommitter 接收 Node 计算好的候选状态并做 CAS 写入。
type StateCommitter interface {
	Commit(ctx context.Context, operation plugincontrol.Operation, expectedRevision int64, candidate []byte) (int64, error)
}

// InstanceOperator 是实例启停用例（读 revision → Node prepare → CAS → activate）。
type InstanceOperator interface {
	Apply(ctx context.Context, operation plugincontrol.Operation, instanceID string, input json.RawMessage, expectedRevision *int64) (plugincontrol.InstanceResult, error)
}

// Dependencies 汇总管理接口依赖。
type Dependencies struct {
	Authorizer Authorizer
	Installer  Installer
	// AIHomeDir 是服务端插件数据根；安装时登记发布公钥需要它。
	AIHomeDir string
	// RuntimeVersion resolves the server-owned Node version for browser installs.
	RuntimeVersion func() string
	// Committer 为空时只关闭 state/commit 路由；install/uninstall 不受影响。
	Committer StateCommitter
	// Operator 为空时只关闭实例启停路由；Node 代理会得到 404（不回落到本地写）。
	Operator InstanceOperator
	// OnAudit 在 install / uninstall 成功落盘后追加审计记录（可选）。
	OnAudit func(operation string, details map[string]any)
}

// Handler 处理安装、卸载与状态提交。
type Handler struct {
	instances      asyncop.Group[plugincontrol.InstanceResult]
	authorizer     Authorizer
	installer      Installer
	committer      StateCommitter
	operator       InstanceOperator
	onAudit        func(operation string, details map[string]any)
	aiHomeDir      string
	runtimeVersion func() string
}

// NewHandler 创建管理接口；依赖缺失时拒绝装配。
func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil || dependencies.Installer == nil {
		return nil, errors.New("插件安装接口依赖无效")
	}
	return &Handler{
		authorizer:     dependencies.Authorizer,
		installer:      dependencies.Installer,
		committer:      dependencies.Committer,
		operator:       dependencies.Operator,
		onAudit:        dependencies.OnAudit,
		aiHomeDir:      dependencies.AIHomeDir,
		runtimeVersion: dependencies.RuntimeVersion,
	}, nil
}

// ServeHTTP 按路径分派；实例启停也接受只读回执查询。
func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if handler == nil || handler.authorizer == nil || handler.installer == nil {
		writeDomainError(response, http.StatusServiceUnavailable, "plugin_control_unavailable", "插件安装服务不可用")
		return
	}
	if !handler.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeError(response, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	switch request.URL.Path {
	case InstallPath:
		handler.install(response, request)
	case UploadPath:
		handler.upload(response, request)
	case UninstallPath:
		handler.uninstall(response, request)
	case StatePath:
		handler.stateCommit(response, request)
	default:
		instanceID, operation, matched := parseInstancePath(request.URL.Path)
		if matched {
			handler.instanceOperation(response, request, instanceID, operation)
			return
		}
		writeError(response, http.StatusNotFound, "not_found", "")
	}
}

type installPayload struct {
	File          string `json:"file"`
	URL           string `json:"url"`
	SHA256        string `json:"sha256"`
	RequireSigned bool   `json:"requireSigned"`
	// TrustKeyPEM 是「一步信任」的公钥内容；keyId 取包内签名声明。
	TrustKeyPEM       string `json:"trustKeyPem"`
	ExpectFingerprint string `json:"expectFingerprint"`
	ReplaceKey        bool   `json:"replaceKey"`
}

type uninstallPayload struct {
	PluginID         string          `json:"pluginId"`
	Version          string          `json:"version"`
	ExpectedRevision json.RawMessage `json:"expectedRevision"`
}

func (handler *Handler) install(response http.ResponseWriter, request *http.Request) {
	if !requireMethod(response, request, http.MethodPost) {
		return
	}
	var payload installPayload
	if !decodePayload(response, request, &payload) {
		return
	}
	file, cleanup, resolveErr := handler.resolveInstallArtifact(request.Context(), payload)
	if resolveErr != nil {
		writeControlError(response, resolveErr)
		return
	}
	defer cleanup()
	if strings.TrimSpace(payload.TrustKeyPEM) != "" {
		if strings.TrimSpace(handler.aiHomeDir) == "" {
			writeControlError(response, pluginerr.New("plugin_home_unavailable", "服务端插件数据根不可用"))
			return
		}
		if _, trustErr := pluginartifact.TrustPackageKey(file, payload.TrustKeyPEM, payload.ExpectFingerprint, payload.ReplaceKey, handler.aiHomeDir); trustErr != nil {
			writeControlError(response, trustErr)
			return
		}
	}
	requireSigned := payload.RequireSigned || pluginartifact.GlobalRequireSignedPlugins()
	options := plugincontrol.AcceptOptions{
		HostVersion:    headerOr(request, HostVersionHeader, "1.0.0"),
		NodeVersion:    handler.installNodeVersion(request),
		RequireSigned:  requireSigned,
		AllowUntrusted: !requireSigned,
	}
	result, err := handler.installer.Install(request.Context(), file, options)
	handler.respondInstall(response, result, err)
}

// Use the host runtime fact when the composition root provides it. The header
// remains available to callers of the isolated handler with no runtime resolver.
func (handler *Handler) installNodeVersion(request *http.Request) string {
	if handler.runtimeVersion != nil {
		return strings.TrimSpace(handler.runtimeVersion())
	}
	return firstHeader(request, RuntimeVersionHeader)
}

// respondInstall 统一安装成功后的审计与响应，JSON 安装与上传安装共用。
func (handler *Handler) respondInstall(response http.ResponseWriter, result plugincontrol.InstallResult, err error) {
	if err != nil {
		writeControlError(response, err)
		return
	}
	if handler.onAudit != nil {
		sigStatus := strings.TrimSpace(result.Signature.Status)
		if sigStatus == "" {
			sigStatus = "unsigned"
		}
		var permissions any
		if len(result.Permissions) > 0 && string(bytes.TrimSpace(result.Permissions)) != "null" {
			_ = json.Unmarshal(result.Permissions, &permissions)
		}
		handler.onAudit("install", map[string]any{
			"pluginId":       result.PluginID,
			"version":        result.Version,
			"digest":         result.Digest,
			"signature":      sigStatus,
			"keyId":          result.Signature.KeyID,
			"permissions":    permissions,
			"cleanupPending": result.CleanupPending,
		})
	}
	writeJSON(response, http.StatusOK, struct {
		OK bool `json:"ok"`
		plugincontrol.InstallResult
	}{OK: true, InstallResult: result})
}

// resolveInstallArtifact 优先使用服务端可见且摘要一致的本地包；否则按 URL
// 下载。远程 server 看不到客户端临时文件时，CLI 会同时带上 url 和 sha256。
func (handler *Handler) resolveInstallArtifact(ctx context.Context, payload installPayload) (string, func(), error) {
	path := strings.TrimSpace(payload.File)
	remote := strings.TrimSpace(payload.URL)
	expected := strings.ToLower(strings.TrimSpace(payload.SHA256))
	// 没有 URL 时保持旧语义：把路径原样交给安装器，由它给出统一的缺包错误。
	if remote == "" {
		if path == "" {
			return "", nil, pluginerr.New("plugin_package_missing", "缺少插件包路径或下载地址")
		}
		if expected != "" {
			if digest, digestErr := pluginartifact.FileSHA256(path); digestErr == nil && digest != expected {
				return "", nil, pluginerr.New("plugin_package_digest_mismatch", "服务端本地插件包与客户端摘要不一致")
			}
		}
		return path, func() {}, nil
	}
	if path != "" {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			if expected == "" {
				return path, func() {}, nil
			}
			if digest, digestErr := pluginartifact.FileSHA256(path); digestErr == nil && digest == expected {
				return path, func() {}, nil
			}
		}
	}
	downloaded, cleanup, err := pluginartifact.Download(ctx, remote, plugincontract.MaxPackageBytes)
	if err != nil {
		return "", nil, err
	}
	if expected != "" {
		digest, digestErr := pluginartifact.FileSHA256(downloaded)
		if digestErr != nil || digest != expected {
			cleanup()
			return "", nil, pluginerr.New("plugin_package_digest_mismatch", "下载的插件包与客户端摘要不一致")
		}
	}
	return downloaded, cleanup, nil
}

func (handler *Handler) uninstall(response http.ResponseWriter, request *http.Request) {
	if !requireMethod(response, request, http.MethodPost) {
		return
	}
	var payload uninstallPayload
	if !decodePayload(response, request, &payload) {
		return
	}
	expected, revisionErr := parseExpectedRevision(payload.ExpectedRevision)
	if revisionErr != nil {
		// Node 对非数字 expectedRevision 得到 NaN，与整数 revision 比较必然不等，
		// 最终报 plugin_revision_conflict；这里保持同一结论，且必须在写事务之前拒绝。
		writeControlError(response, pluginerr.New(plugincontrol.CodeRevisionConflict, ""))
		return
	}
	result, err := handler.installer.Uninstall(request.Context(), plugincontrol.UninstallInput{
		PluginID:         payload.PluginID,
		Version:          payload.Version,
		ExpectedRevision: expected,
	})
	if err != nil {
		writeControlError(response, err)
		return
	}
	if handler.onAudit != nil {
		handler.onAudit("uninstall", map[string]any{
			"pluginId":       result.PluginID,
			"version":        result.Version,
			"cleanupPending": result.CleanupPending,
		})
	}
	writeJSON(response, http.StatusOK, struct {
		OK bool `json:"ok"`
		plugincontrol.UninstallResult
	}{OK: true, UninstallResult: result})
}

// parseExpectedRevision 复刻 Number(input.expectedRevision) 的比较语义。
// 返回非 nil error 表示该值不可能等于任何整数 revision。
func parseExpectedRevision(raw json.RawMessage) (*int64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	text := strings.TrimSpace(string(raw))
	if text == "null" {
		value := int64(0)
		return &value, nil
	}
	var textValue string
	if err := json.Unmarshal(raw, &textValue); err == nil {
		// Number('') === 0；空串与纯空白在 Node 里都是 0，不是 NaN。
		trimmed := strings.TrimSpace(textValue)
		if trimmed == "" {
			value := int64(0)
			return &value, nil
		}
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		// 字符串形式的数字：Number('3') === 3。
		if err := json.Unmarshal(raw, &textValue); err != nil {
			return nil, errors.New("invalid expectedRevision")
		}
		parsed, err := strconv.ParseFloat(strings.TrimSpace(textValue), 64)
		if err != nil {
			return nil, errors.New("invalid expectedRevision")
		}
		return floatRevision(parsed)
	}
	parsed, err := number.Float64()
	if err != nil {
		return nil, errors.New("invalid expectedRevision")
	}
	return floatRevision(parsed)
}

func floatRevision(value float64) (*int64, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) != value || value < 0 || value > math.MaxInt64 {
		return nil, errors.New("invalid expectedRevision")
	}
	converted := int64(value)
	return &converted, nil
}

// parseInstancePath 解析 /instances/{instanceId}/enable|disable。
// 不用 ServeMux 的 PathValue，是为了让 handler 单测可以直接构造请求。
func parseInstancePath(path string) (string, plugincontrol.Operation, bool) {
	prefix := InstancesPath + "/"
	if !strings.HasPrefix(path, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(path, prefix)
	for _, candidate := range []struct {
		suffix    string
		operation plugincontrol.Operation
	}{
		{suffix: "/enable", operation: plugincontrol.OperationEnable},
		{suffix: "/disable", operation: plugincontrol.OperationDisable},
	} {
		if !strings.HasSuffix(rest, candidate.suffix) {
			continue
		}
		instanceID := strings.TrimSuffix(rest, candidate.suffix)
		if instanceID == "" || strings.Contains(instanceID, "/") {
			return "", "", false
		}
		return instanceID, candidate.operation, true
	}
	return "", "", false
}

// instanceOperation 接收公开启停请求：路径里的 instanceId 是权威值，
// body 里的同名字段被覆盖；配置、权限与默认值由 Go ControlPreparer 校验。
func (handler *Handler) instanceOperation(
	response http.ResponseWriter,
	request *http.Request,
	instanceID string,
	operation plugincontrol.Operation,
) {
	response.Header().Set("Cache-Control", "no-store")
	if handler.operator == nil {
		writeDomainError(response, http.StatusServiceUnavailable, plugincontrol.CodeStateUnavailable, "插件状态写入不可用")
		return
	}
	scope := string(operation) + "/" + instanceID
	query := request.URL.Query()
	switch {
	case request.Method == http.MethodGet && query.Has("operationId"):
		if len(query["operationId"]) != 1 || query.Get("operationId") == "" {
			writeDomainError(response, http.StatusBadRequest, "invalid_operation", "缺少操作编号")
			return
		}
		handler.pollInstance(response, request, handler.instances.LookupScoped(scope, query.Get("operationId")), 0)
		return
	case request.Method != http.MethodPost:
		response.Header().Set("Allow", "GET, POST")
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "")
		return
	case query.Has("operationId"):
		writeDomainError(response, http.StatusBadRequest, "invalid_operation", "请使用 GET 查询操作进度")
		return
	}
	input, ok := decodeInstanceInput(response, request)
	if !ok {
		return
	}
	encodedID, err := json.Marshal(instanceID)
	if err != nil {
		writeDomainError(response, http.StatusBadRequest, "plugin_request_invalid", "instanceId 非法")
		return
	}
	input["instanceId"] = encodedID
	expected, revisionErr := parseExpectedRevision(input["expectedRevision"])
	if revisionErr != nil {
		writeDomainError(response, http.StatusBadRequest, plugincontrol.CodeStateInvalid, "expectedRevision 必须是整数")
		return
	}
	payload, err := json.Marshal(input)
	if err != nil {
		writeDomainError(response, http.StatusBadRequest, "plugin_request_invalid", "请求体不是合法 JSON")
		return
	}
	handler.submitInstance(response, request, scope, operation, instanceID, payload, expected)
}

// decodeInstanceInput 读取启停 body；空 body 视为 {}（disable 只靠路径参数）。
func decodeInstanceInput(response http.ResponseWriter, request *http.Request) (map[string]json.RawMessage, bool) {
	if request.Body == nil {
		return map[string]json.RawMessage{}, true
	}
	request.Body = http.MaxBytesReader(response, request.Body, maxBodyBytes)
	document, err := io.ReadAll(request.Body)
	if err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			writeDomainError(response, http.StatusBadRequest, "plugin_request_too_large", "请求体过大")
		} else {
			writeDomainError(response, http.StatusBadRequest, "plugin_request_invalid", "请求体不是合法 JSON")
		}
		return nil, false
	}
	if len(bytes.TrimSpace(document)) == 0 {
		return map[string]json.RawMessage{}, true
	}
	var input map[string]json.RawMessage
	if err := json.Unmarshal(document, &input); err != nil || input == nil {
		writeDomainError(response, http.StatusBadRequest, "plugin_request_invalid", "请求体必须是 JSON 对象")
		return nil, false
	}
	return input, true
}

func requireMethod(response http.ResponseWriter, request *http.Request, method string) bool {
	if request.Method == method {
		return true
	}
	response.Header().Set("Allow", method)
	writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "")
	return false
}

func decodePayload(response http.ResponseWriter, request *http.Request, target any) bool {
	if request.Body == nil {
		writeDomainError(response, http.StatusBadRequest, "plugin_request_invalid", "请求体不是合法 JSON")
		return false
	}
	request.Body = http.MaxBytesReader(response, request.Body, maxBodyBytes)
	document, err := io.ReadAll(request.Body)
	if err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			writeDomainError(response, http.StatusBadRequest, "plugin_request_too_large", "请求体过大")
		} else {
			writeDomainError(response, http.StatusBadRequest, "plugin_request_invalid", "请求体不是合法 JSON")
		}
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(document))
	if err := decoder.Decode(target); err != nil {
		writeDomainError(response, http.StatusBadRequest, "plugin_request_invalid", "请求体不是合法 JSON")
		return false
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		writeDomainError(response, http.StatusBadRequest, "plugin_request_invalid", "请求体不是合法 JSON")
		return false
	}
	return true
}

func headerOr(request *http.Request, name string, fallback string) string {
	value := strings.TrimSpace(request.Header.Get(name))
	if value == "" {
		return fallback
	}
	return value
}

// writeControlError 復刻 Node writeError 的状态码分类：
// not_installed → 404；version_conflict / in_use / revision_conflict → 409；
// 维护或状态不可用 → 503；其余输入/校验错误 → 400。
type stateCommitPayload struct {
	Operation        string          `json:"operation"`
	ExpectedRevision json.RawMessage `json:"expectedRevision"`
	Candidate        json.RawMessage `json:"candidate"`
}

// stateCommit 接收 Node 计算好的候选并做权威 CAS 写入。
//
// 不在这里重算 configSchema/权限指纹：候选语义属于 Node；Go 只验证结构与操作边界，
// 并按原始字节落盘。
func (handler *Handler) stateCommit(response http.ResponseWriter, request *http.Request) {
	if !requireMethod(response, request, http.MethodPost) {
		return
	}
	if handler.committer == nil {
		writeDomainError(response, http.StatusServiceUnavailable, "plugin_state_unavailable", "插件状态写入不可用")
		return
	}
	if request.Body == nil {
		writeDomainError(response, http.StatusBadRequest, "plugin_state_invalid", "请求体不是合法 JSON")
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, maxStateBodyBytes)
	document, err := io.ReadAll(request.Body)
	if err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			writeDomainError(response, http.StatusBadRequest, "plugin_state_invalid", "控制状态文档过大")
		} else {
			writeDomainError(response, http.StatusBadRequest, "plugin_state_invalid", "请求体读取失败")
		}
		return
	}
	var payload stateCommitPayload
	if err := json.Unmarshal(document, &payload); err != nil {
		writeDomainError(response, http.StatusBadRequest, "plugin_state_invalid", "请求体不是合法 JSON")
		return
	}
	operation, ok := plugincontrol.ParseOperation(strings.TrimSpace(payload.Operation))
	if !ok {
		writeDomainError(response, http.StatusBadRequest, "plugin_state_invalid", "未知 operation")
		return
	}
	expected, revisionErr := parseExpectedRevision(payload.ExpectedRevision)
	if revisionErr != nil || expected == nil {
		writeDomainError(response, http.StatusBadRequest, "plugin_state_invalid", "expectedRevision 必须是整数")
		return
	}
	if len(payload.Candidate) == 0 || !json.Valid(payload.Candidate) {
		writeDomainError(response, http.StatusBadRequest, "plugin_state_invalid", "candidate 必须是 JSON 对象")
		return
	}
	revision, commitErr := handler.committer.Commit(request.Context(), operation, *expected, payload.Candidate)
	if commitErr != nil {
		var conflict *plugincontrol.RevisionConflictError
		if errors.As(commitErr, &conflict) {
			writeJSON(response, http.StatusConflict, struct {
				OK       bool   `json:"ok"`
				Error    string `json:"error"`
				Revision int64  `json:"revision"`
			}{OK: false, Error: plugincontrol.CodeRevisionConflict, Revision: conflict.Current})
			return
		}
		writeControlError(response, commitErr)
		return
	}
	writeJSON(response, http.StatusOK, struct {
		OK       bool  `json:"ok"`
		Revision int64 `json:"revision"`
	}{OK: true, Revision: revision})
}

func writeControlError(response http.ResponseWriter, err error) {
	// RevisionConflictError 不是 pluginerr.Error（它带 Current revision 供调用方重读）；
	// 实例端点仍然返回与 Node 一致的 409 + plugin_revision_conflict。
	var conflict *plugincontrol.RevisionConflictError
	if errors.As(err, &conflict) {
		diagnostics := []any{}
		writeJSON(response, http.StatusConflict, errorView{
			OK:          false,
			Error:       plugincontrol.CodeRevisionConflict,
			Message:     plugincontrol.CodeRevisionConflict,
			Diagnostics: &diagnostics,
		})
		return
	}
	coded, ok := pluginerr.From(err)
	if !ok {
		writeDomainError(response, http.StatusBadRequest, "plugin_error", err.Error())
		return
	}
	status := http.StatusBadRequest
	switch coded.Code {
	case plugincontrol.CodeNotInstalled, plugincontrol.CodeInstanceUnknown:
		status = http.StatusNotFound
	case plugincontrol.CodeVersionConflict, plugincontrol.CodeInUse, plugincontrol.CodeRevisionConflict,
		plugincontrol.CodePublishBusy, plugincontrol.CodeTicketUnknown, plugincontrol.CodeTicketExpired:
		status = http.StatusConflict
	case "account_maintenance_busy",
		plugincontrol.CodeStateUnavailable, plugincontrol.CodeRuntimeUnavailable,
		"plugin_runtime_inactive":
		status = http.StatusServiceUnavailable
	}
	// 候选被拒时把宿主诊断带回调用方；其它错误保持空数组，形状与 Node writeError 一致。
	diagnostics := coded.Diagnostics
	if diagnostics == nil {
		diagnostics = []any{}
	}
	writeJSON(response, status, errorView{
		OK:          false,
		Error:       coded.Code,
		Message:     coded.Error(),
		Diagnostics: &diagnostics,
	})
}

type errorView struct {
	OK          bool   `json:"ok"`
	Error       string `json:"error"`
	Message     string `json:"message,omitempty"`
	Diagnostics *[]any `json:"diagnostics,omitempty"`
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}

func writeError(response http.ResponseWriter, status int, code string, message string) {
	writeJSON(response, status, errorView{OK: false, Error: code, Message: message})
}

func writeDomainError(response http.ResponseWriter, status int, code string, message string) {
	if message == "" {
		message = code
	}
	diagnostics := []any{}
	writeJSON(response, status, errorView{OK: false, Error: code, Message: message, Diagnostics: &diagnostics})
}

func firstHeader(request *http.Request, names ...string) string {
	if request == nil {
		return ""
	}
	for _, name := range names {
		if value := strings.TrimSpace(request.Header.Get(name)); value != "" {
			return value
		}
	}
	return ""
}
