// Package webuiworkspacefsapi 统一承接 WebUI 的本机与远程工作区文件接口。
//
//	GET  /v1/management/webui/workspace/fs/access
//	GET  /v1/management/webui/workspace/fs/read
//	GET  /v1/management/webui/workspace/fs/tree
//	GET  /v1/management/webui/workspace/fs/media
//	POST /v1/management/webui/workspace/fs/trust
//
// 本机路径复用 internal/webuifile 与既有的 access/read/media/trust 传输处理器，并注入
// 实时的项目路径清单、Chat 图片根目录及 Provider 投影改写；当 projectPath 为远程工作区
// 影子目录时直接经 webuiremoteworkspace 在远端执行，无 Node 回落。
package webuiworkspacefsapi

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	codebuddyfamilystorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/codebuddyfamily"
	"github.com/madou1217/ai_home/internal/runtime/gitsummary"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/transport/http/webuifsaccessapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuifsmediaapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuifsreadapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuifstrustapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiprojectsapi"
	"github.com/madou1217/ai_home/internal/transport/http/workspaceop"
	"github.com/madou1217/ai_home/internal/webuifile"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

const (
	// BasePath 是聚合文件系统契约根路径。
	BasePath   = "/v1/management/webui/workspace/fs"
	AccessPath = BasePath + "/access"
	ReadPath   = BasePath + "/read"
	TreePath   = BasePath + "/tree"
	MediaPath  = BasePath + "/media"
	TrustPath  = BasePath + "/trust"

	defaultTreeDepth = 1
	maxTreeDepth     = 4
	maxTreeNodes     = 2000
)

// ErrInvalidDependencies 表示 Handler 缺少必需依赖。
var ErrInvalidDependencies = errors.New("工作区文件服务依赖无效")

// Authorizer 校验管理密钥。
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Dependencies 汇总工作区文件接口依赖。
type Dependencies struct {
	Operations       *workspaceop.Operations
	Authorizer       Authorizer
	HostHomeDir      string
	AiHomeDir        string
	ChatImageRootDir string
	FS               webuifile.FS
	ProjectPaths     func(ctx context.Context) []string
	TrustSource      *webuifstrustapi.Source
	Remote           *webuiremoteworkspace.Service
}

// Handler 统一处理本机与远程工作区的文件接口。
type Handler struct {
	operations       *workspaceop.Operations
	authorizer       Authorizer
	hostHomeDir      string
	aiHomeDir        string
	chatImageRootDir string
	fs               webuifile.FS
	remote           *webuiremoteworkspace.Service

	localAccess http.Handler
	localRead   http.Handler
	localMedia  http.Handler
	localTrust  http.Handler

	projects    webuifile.ProjectLookup
	trustSource *webuifstrustapi.Source
}

// NewHandler 创建工作区文件统一 Handler。
func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil {
		return nil, ErrInvalidDependencies
	}
	hostHome := strings.TrimSpace(dependencies.HostHomeDir)
	aiHome := strings.TrimSpace(dependencies.AiHomeDir)
	if aiHome == "" && hostHome != "" {
		aiHome = filepath.Join(hostHome, ".ai_home")
	}
	if aiHome == "" {
		return nil, ErrInvalidDependencies
	}
	chatImgRoot := strings.TrimSpace(dependencies.ChatImageRootDir)
	if chatImgRoot == "" {
		chatImgRoot = filepath.Join(os.TempDir(), "aih-web-chat-images")
	}
	fs := dependencies.FS
	if fs == nil {
		fs = webuifile.OSFS{}
	}
	projects := webuiprojectsapi.WorkspaceProjectLookup(hostHome, aiHome, dependencies.ProjectPaths)
	readProjects := wrapProjectLookupForWorktree(projects)
	trustSource := dependencies.TrustSource
	if trustSource == nil {
		opened, err := webuifstrustapi.OpenSource(aiHome)
		if err != nil {
			return nil, err
		}
		trustSource = opened
	}
	remoteSvc := dependencies.Remote
	if remoteSvc == nil {
		remoteSvc = webuiremoteworkspace.NewService(aiHome, hostHome, nil)
	}

	canonicalize := makeCanonicalizer(aiHome, hostHome)
	env := webuifile.Env{
		AIHomeDir:                aiHome,
		HostHomeDir:              hostHome,
		ChatImageRootDir:         chatImgRoot,
		CanonicalizeProviderPath: canonicalize,
	}
	getTrusted := func() []webuifile.TrustedRoot {
		roots, _ := trustSource.ReadTrustedRoots(context.Background())
		return roots
	}

	localAccess, err := webuifsaccessapi.NewHandler(webuifsaccessapi.Dependencies{
		Authorizer: dependencies.Authorizer, Env: env, FS: fs,
		ProjectRegistered: readProjects, TrustedRoots: getTrusted,
	})
	if err != nil {
		return nil, err
	}
	localRead, err := webuifsreadapi.NewHandler(webuifsreadapi.Dependencies{
		Authorizer: dependencies.Authorizer, Env: env, FS: fs,
		ProjectRegistered: readProjects, TrustedRoots: getTrusted,
	})
	if err != nil {
		return nil, err
	}
	localMedia, err := webuifsmediaapi.NewHandler(webuifsmediaapi.Dependencies{
		Authorizer: dependencies.Authorizer, Env: env, FS: fs,
		ProjectRegistered: readProjects, TrustedRoots: getTrusted,
	})
	if err != nil {
		return nil, err
	}
	localTrust, err := webuifstrustapi.NewHandler(webuifstrustapi.Dependencies{
		Authorizer: dependencies.Authorizer, Store: trustSource,
		AIHomeDir: aiHome, HostHomeDir: hostHome, FS: fs,
		CanonicalizeProviderPath: canonicalize,
	})
	if err != nil {
		return nil, err
	}

	if dependencies.Operations == nil {
		dependencies.Operations = &workspaceop.Operations{}
	}
	return &Handler{
		operations:       dependencies.Operations,
		authorizer:       dependencies.Authorizer,
		hostHomeDir:      hostHome,
		aiHomeDir:        aiHome,
		chatImageRootDir: filepath.Clean(chatImgRoot),
		fs:               fs,
		remote:           remoteSvc,
		localAccess: localAccess,
		localRead:   localRead,
		localMedia:  localMedia,
		localTrust:  localTrust,
		projects:    projects,
		trustSource: trustSource,
	}, nil
}

// ServeHTTP 鉴权并分派本机或远程工作区的文件请求。
func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", webuifile.CacheControlNoStore)
	response.Header().Set("Pragma", webuifile.PragmaNoCache)

	if handler == nil || handler.authorizer == nil {
		writeError(response, http.StatusServiceUnavailable, "fs_unavailable", "工作区文件服务不可用")
		return
	}
	if !handler.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeError(response, http.StatusUnauthorized, "unauthorized", "需要管理密钥")
		return
	}

	if request.URL.Path == TrustPath {
		handler.localTrust.ServeHTTP(response, request)
		return
	}
	if request.Method != http.MethodGet {
		response.Header().Set("Allow", http.MethodGet)
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 GET")
		return
	}

	projectPath := strings.TrimSpace(request.URL.Query().Get("projectPath"))
	workspaceID, reserved := webuiremoteworkspace.ParseShadowProject(handler.aiHomeDir, projectPath)
	if reserved && workspaceID == "" {
		writeError(response, http.StatusBadRequest, "invalid_remote_workspace", "远程工作区路径无效")
		return
	}
	if workspaceID == "" && request.URL.Query().Has("operationId") {
		writeError(response, http.StatusGone, "operation_expired", "工作区回执已失效")
		return
	}

	if workspaceID != "" {
		handler.serveRemote(response, request, projectPath, workspaceID)
		return
	}
	effectiveProject := projectPath
	if worktreePath := strings.TrimSpace(request.URL.Query().Get("worktreePath")); worktreePath != "" && projectPath != "" {
		trusted, _ := handler.trustSource.ReadTrustedRoots(request.Context())
		var registry *webuifile.ProjectRoots
		var regErr error
		if request.URL.Path == TreePath {
			registry, regErr = handler.projects.TreeRegistry(request.Context(), handler.hostHomeDir, projectPath, trusted)
		} else {
			registry, regErr = handler.projects.Registry(request.Context(), handler.hostHomeDir, projectPath)
		}
		if regErr != nil {
			writeError(response, http.StatusServiceUnavailable, webuifile.CodeProjectRegistryUnavailable, "项目登记读取失败")
			return
		}
		authorizedRoot, ok := registry.Authorize(projectPath)
		if !ok {
			writeError(response, http.StatusForbidden, "unknown_project_root", "只允许访问已登记项目的 Git worktree")
			return
		}
		verifiedWT, wtErr := gitsummary.ResolveLocalWorktree(request.Context(), authorizedRoot, worktreePath)
		if wtErr != nil {
			writeError(response, http.StatusForbidden, "invalid_worktree", wtErr.Error())
			return
		}
		effectiveProject = verifiedWT
		cloned := request.Clone(withVerifiedWorktree(request.Context(), verifiedWT))
		q := cloned.URL.Query()
		q.Set("projectPath", verifiedWT)
		cloned.URL.RawQuery = q.Encode()
		request = cloned
	}
	switch request.URL.Path {
	case AccessPath:
		handler.localAccess.ServeHTTP(response, normalizeLocalPathQuery(request, effectiveProject))
	case ReadPath:
		handler.localRead.ServeHTTP(response, normalizeLocalPathQuery(request, effectiveProject))
	case MediaPath:
		handler.localMedia.ServeHTTP(response, handler.normalizeLocalMediaPathQuery(request, effectiveProject))
	case TreePath:
		handler.serveLocalTree(response, request)
	default:
		writeError(response, http.StatusNotFound, "not_found", "未知的文件接口")
	}
}

type verifiedWorktreeKey struct{}

func withVerifiedWorktree(ctx context.Context, verifiedPath string) context.Context {
	return context.WithValue(ctx, verifiedWorktreeKey{}, filepath.Clean(verifiedPath))
}

func wrapProjectLookupForWorktree(base webuifile.ProjectLookup) webuifile.ProjectLookup {
	if base == nil {
		return nil
	}
	return func(ctx context.Context, root string) (bool, error) {
		if verified, ok := ctx.Value(verifiedWorktreeKey{}).(string); ok && verified != "" && filepath.Clean(root) == verified {
			return true, nil
		}
		return base(ctx, root)
	}
}

type treeEntryView struct {
	Name        string          `json:"name"`
	Type        string          `json:"type"`
	Size        *int64          `json:"size,omitempty"`
	MTime       int64           `json:"mtime"`
	HasChildren bool            `json:"hasChildren"`
	Children    []treeEntryView `json:"children,omitempty"`
}

func (handler *Handler) serveLocalTree(response http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	depth := defaultTreeDepth
	if rawDepth := strings.TrimSpace(query.Get("depth")); rawDepth != "" {
		parsed, err := strconv.Atoi(rawDepth)
		if err != nil || parsed < 1 {
			writeError(response, http.StatusBadRequest, "invalid_depth", "depth 必须是正整数")
			return
		}
		if parsed > maxTreeDepth {
			parsed = maxTreeDepth
		}
		depth = parsed
	}
	showHidden := query.Get("showHidden") == "1"

	trusted, _ := handler.trustSource.ReadTrustedRoots(request.Context())
	registry, err := wrapProjectLookupForWorktree(handler.projects).TreeRegistry(request.Context(), handler.hostHomeDir, query.Get("projectPath"), trusted)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, webuifile.CodeProjectRegistryUnavailable, "项目登记读取失败")
		return
	}

	budget := maxTreeNodes
	entries, truncated, failure := expandLocalTree(handler.fs, registry, query.Get("projectPath"), query.Get("path"), depth, showHidden, &budget)
	if failure != nil {
		writeFileError(response, failure)
		return
	}

	projectPath := strings.TrimSpace(query.Get("projectPath"))
	if authorized, ok := registry.Authorize(projectPath); ok {
		projectPath = authorized
	}
	relPath := strings.TrimSpace(query.Get("path"))
	if relPath == "" {
		relPath = "."
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"ok":          true,
		"path":        relPath,
		"projectPath": projectPath,
		"depth":       depth,
		"entries":     entries,
		"truncated":   truncated,
	})
}

func expandLocalTree(fs webuifile.FS, registry *webuifile.ProjectRoots, projectPath, relativePath string, depth int, showHidden bool, budget *int) ([]treeEntryView, bool, *webuifile.FileError) {
	tree, failure := webuifile.Tree(fs, registry, projectPath, relativePath, showHidden)
	if failure != nil {
		return nil, false, failure
	}
	entries := make([]treeEntryView, 0, len(tree.Entries))
	truncated := tree.Truncated
	for _, entry := range tree.Entries {
		if *budget <= 0 {
			return entries, true, nil
		}
		*budget--
		view := treeEntryView{
			Name:        entry.Name,
			Type:        entry.Type,
			Size:        entry.Size,
			MTime:       entry.MTime,
			HasChildren: entry.HasChildren,
		}
		if entry.Type == webuifile.TreeEntryDirectory && depth > defaultTreeDepth {
			childPath := entry.Name
			if trimmed := strings.TrimSpace(relativePath); trimmed != "" && trimmed != "." {
				childPath = filepath.Join(trimmed, entry.Name)
			}
			children, childTruncated, childFailure := expandLocalTree(fs, registry, projectPath, childPath, depth-1, showHidden, budget)
			if childFailure != nil {
				truncated = true
			} else {
				view.Children = children
				truncated = truncated || childTruncated
			}
		}
		entries = append(entries, view)
	}
	return entries, truncated, nil
}

func makeCanonicalizer(aiHomeDir, hostHomeDir string) func(string) webuifile.ProviderPath {
	cleanAIHome := filepath.Clean(strings.TrimSpace(aiHomeDir))
	return func(rawPath string) webuifile.ProviderPath {
		resolved := sessionevents.CanonicalizePath(rawPath, aiHomeDir, hostHomeDir, "")
		if resolved != rawPath {
			return webuifile.ProviderPath{Path: resolved, Blocked: false}
		}
		rel, err := filepath.Rel(cleanAIHome, filepath.Clean(strings.TrimSpace(rawPath)))
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			slashed := strings.ToLower(filepath.ToSlash(rel))
			if strings.HasPrefix(slashed, "run/auth-projections/") || strings.HasPrefix(slashed, "profiles/") {
				for _, suffix := range []string{
					"/.claude/.credentials.json",
					"/.codex/auth.json",
					"/.gemini/oauth_creds.json",
					"/electron-user-data",
					"/.codebuddy/diagnostics",
				} {
					if strings.Contains(slashed, suffix) {
						return webuifile.ProviderPath{Path: rawPath, Blocked: true}
					}
				}
			}
		}
		return webuifile.ProviderPath{Path: rawPath, Blocked: false}
	}
}

func writeFileError(response http.ResponseWriter, failure *webuifile.FileError) {
	status := failure.Status
	code := failure.Code
	if status >= http.StatusInternalServerError {
		status = http.StatusInternalServerError
	}
	writeError(response, status, code, failure.Message)
}

func writeRemoteError(response http.ResponseWriter, err error) {
	var remoteErr *webuiremoteworkspace.RemoteError
	if errors.As(err, &remoteErr) && remoteErr != nil {
		status := remoteErr.Status
		if status <= 0 {
			status = http.StatusBadGateway
		}
		code := remoteErr.Code
		if code == "" {
			code = "remote_workspace_failed"
		}
		writeError(response, status, code, remoteErr.Message)
		return
	}
	writeError(response, http.StatusBadGateway, "remote_workspace_failed", err.Error())
}

func writeError(response http.ResponseWriter, status int, code, message string) {
	writeJSON(response, status, map[string]any{
		"ok":      false,
		"error":   code,
		"message": message,
	})
}

func writeJSON(response http.ResponseWriter, status int, body any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(body)
}

func normalizeLocalPathQuery(request *http.Request, projectPath string) *http.Request {
	if projectPath == "" || request == nil || request.URL == nil {
		return request
	}
	query := request.URL.Query()
	rawPath := strings.TrimSpace(query.Get("path"))
	source := strings.TrimSpace(query.Get("source"))
	if rawPath == "" || source == webuifile.SourceCodexMemory || strings.HasPrefix(rawPath, "~") || filepath.IsAbs(rawPath) {
		return request
	}
	cloned := request.Clone(request.Context())
	query.Set("path", filepath.Join(projectPath, filepath.FromSlash(rawPath)))
	cloned.URL.RawQuery = query.Encode()
	return cloned
}

func (handler *Handler) normalizeLocalMediaPathQuery(request *http.Request, projectPath string) *http.Request {
	if request == nil || request.URL == nil {
		return request
	}
	query := request.URL.Query()
	rawPath := strings.TrimSpace(query.Get("path"))
	source := strings.TrimSpace(query.Get("source"))
	if rawPath == "" || source == webuifile.SourceCodexMemory || strings.HasPrefix(rawPath, "~") || filepath.IsAbs(rawPath) {
		return request
	}
	rel, ok := cleanSafeRelativeMediaPath(rawPath)
	if !ok {
		return normalizeLocalPathQuery(request, projectPath)
	}
	isImage := webuifile.ImageContentType(rel) != ""
	resolved := ""
	if projectPath != "" {
		cleanProj := filepath.Clean(projectPath)
		direct := filepath.Join(cleanProj, rel)
		if webuifile.WithinRoot(cleanProj, direct) && isRegularFilePath(direct) {
			resolved = direct
		} else if isImage {
			resolved = autoDeriveWorkspaceMediaPath(cleanProj, rel)
		}
	}
	if resolved == "" && isImage {
		if handler.chatImageRootDir != "" {
			candidate := filepath.Join(handler.chatImageRootDir, rel)
			if webuifile.WithinRoot(handler.chatImageRootDir, candidate) && isRegularFilePath(candidate) {
				resolved = candidate
			}
		}
		if resolved == "" && handler.hostHomeDir != "" && isTwoHexBlobRelative(filepath.ToSlash(rel)) {
			for _, dirName := range codebuddyfamilystorage.ConfigDirs() {
				blobsRoot := filepath.Join(handler.hostHomeDir, dirName, "blobs")
				candidate := filepath.Join(blobsRoot, rel)
				if webuifile.WithinRoot(blobsRoot, candidate) && isRegularFilePath(candidate) {
					resolved = candidate
					break
				}
			}
		}
	}
	if resolved == "" {
		return normalizeLocalPathQuery(request, projectPath)
	}
	cloned := request.Clone(request.Context())
	query.Set("path", resolved)
	cloned.URL.RawQuery = query.Encode()
	return cloned
}

func cleanSafeRelativeMediaPath(rawPath string) (string, bool) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", false
	}
	slashed := strings.ReplaceAll(trimmed, `\`, "/")
	if strings.HasPrefix(slashed, "/") || filepath.IsAbs(trimmed) {
		return "", false
	}
	cleaned := filepath.Clean(filepath.FromSlash(slashed))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) || filepath.IsAbs(cleaned) {
		return "", false
	}
	for _, seg := range strings.Split(filepath.ToSlash(cleaned), "/") {
		if seg == ".." {
			return "", false
		}
	}
	return cleaned, true
}

func isRegularFilePath(target string) bool {
	info, err := os.Stat(target)
	return err == nil && info.Mode().IsRegular()
}

func isTwoHexBlobRelative(slashedRel string) bool {
	parts := strings.Split(slashedRel, "/")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) < 16 {
		return false
	}
	for _, ch := range parts[0] {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

var commonMediaSubdirs = []string{
	".test-artifacts",
	filepath.Join(".aih", "chat-images"),
	"screenshots",
	"images",
	"assets",
	"public",
	"docs",
	filepath.Join("web", "public"),
	filepath.Join("web", "src", "assets"),
}

var skipMediaScanDirs = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	"dist":         {},
	"bin":          {},
	".venv":        {},
	"vendor":       {},
}

func autoDeriveWorkspaceMediaPath(projectRoot, rel string) string {
	realRoot, err := filepath.EvalSymlinks(projectRoot)
	if err != nil {
		realRoot = projectRoot
	}
	realRoot = filepath.Clean(realRoot)
	validInside := func(candidate string) bool {
		if !webuifile.WithinRoot(projectRoot, candidate) {
			return false
		}
		realCand, evalErr := filepath.EvalSymlinks(candidate)
		if evalErr != nil || !webuifile.WithinRoot(realRoot, filepath.Clean(realCand)) {
			return false
		}
		info, statErr := os.Stat(realCand)
		return statErr == nil && info.Mode().IsRegular()
	}

	for _, subdir := range commonMediaSubdirs {
		baseDir := filepath.Join(projectRoot, subdir)
		candidate := filepath.Join(baseDir, rel)
		if validInside(candidate) {
			return candidate
		}
		// 会话产物通常按任务建子目录（如 .test-artifacts/<topic>/<file>.png），
		// 先直接探测一层子目录，避免受无关兄弟目录数量拖累而错过目标。
		if subdir == ".test-artifacts" || subdir == filepath.Join(".aih", "chat-images") {
			if entries, readErr := os.ReadDir(baseDir); readErr == nil {
				bestSub := ""
				bestSubMtime := int64(-1)
				for _, entry := range entries {
					if !entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
						continue
					}
					nested := filepath.Join(baseDir, entry.Name(), rel)
					if validInside(nested) {
						mtime := int64(0)
						if info, statErr := os.Stat(nested); statErr == nil {
							mtime = info.ModTime().UnixMilli()
						}
						if mtime > bestSubMtime {
							bestSub = nested
							bestSubMtime = mtime
						}
					}
				}
				if bestSub != "" {
					return bestSub
				}
			}
		}
	}

	slashRel := filepath.ToSlash(rel)
	baseName := filepath.Base(rel)
	type bfsNode struct {
		dir   string
		depth int
	}
	queue := []bfsNode{{dir: projectRoot, depth: 0}}
	visited := 0
	const maxEntries = 600
	const maxDepth = 4
	bestBase := ""
	bestPriority := -1
	bestMtime := int64(-1)
	priorityOf := func(path string) int {
		slashed := filepath.ToSlash(path)
		switch {
		case strings.Contains(slashed, "/.test-artifacts/"):
			return 3
		case strings.Contains(slashed, "/.aih/chat-images/"):
			return 2
		default:
			return 1
		}
	}
	for len(queue) > 0 && visited < maxEntries {
		curr := queue[0]
		queue = queue[1:]
		entries, readErr := os.ReadDir(curr.dir)
		if readErr != nil {
			continue
		}
		for _, entry := range entries {
			if visited >= maxEntries {
				break
			}
			visited++
			name := entry.Name()
			if entry.Type()&fs.ModeSymlink != 0 {
				continue
			}
			full := filepath.Join(curr.dir, name)
			if entry.IsDir() {
				if _, skip := skipMediaScanDirs[name]; skip || curr.depth >= maxDepth {
					continue
				}
				queue = append(queue, bfsNode{dir: full, depth: curr.depth + 1})
				continue
			}
			relFromRoot, relErr := filepath.Rel(projectRoot, full)
			if relErr != nil {
				continue
			}
			slashedFull := filepath.ToSlash(relFromRoot)
			if slashedFull == slashRel || strings.HasSuffix(slashedFull, "/"+slashRel) {
				if validInside(full) {
					return full
				}
			}
			if name == baseName && validInside(full) {
				prio := priorityOf(full)
				mtime := int64(0)
				if info, infoErr := entry.Info(); infoErr == nil {
					mtime = info.ModTime().UnixMilli()
				}
				if prio > bestPriority || (prio == bestPriority && mtime > bestMtime) {
					bestBase = full
					bestPriority = prio
					bestMtime = mtime
				}
			}
		}
	}
	return bestBase
}
