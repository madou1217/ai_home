package webuiworkspacefsapi

import (
	"context"
	"net/http"
	"path/filepath"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/internal/transport/http/workspaceop"
	"github.com/madou1217/ai_home/internal/webuifile"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

func (handler *Handler) serveRemote(w http.ResponseWriter, r *http.Request, projectPath, workspaceID string) {
	query := r.URL.Query()
	kind := r.URL.Path
	showHidden := query.Get("showHidden") == "1"
	var rel string
	var err error
	switch kind {
	case TreePath:
		rel, err = webuiremoteworkspace.NormalizeRelativePath(query.Get("path"))
	case ReadPath, AccessPath, MediaPath:
		rel, err = webuiremoteworkspace.RelativePathFromShadow(projectPath, query.Get("path"))
	default:
		writeError(w, http.StatusNotFound, "not_found", "未知的文件接口")
		return
	}
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	if kind != TreePath && rel == "" {
		writeError(w, http.StatusBadRequest, "missing_path", "缺少文件路径")
		return
	}
	if kind == MediaPath && webuifile.ImageContentType(rel) == "" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "暂不支持预览该媒体文件类型")
		return
	}
	handler.operations.Read(w, r, func(ctx context.Context) (workspaceop.Result, error) {
		session, err := handler.remote.OpenSession(ctx, workspaceID)
		if err != nil {
			return workspaceop.Result{}, err
		}
		defer session.Close()
		target := filepath.Join(projectPath, filepath.FromSlash(rel))
		switch kind {
		case TreePath:
			entries, err := session.ListDir(ctx, rel)
			if err != nil {
				return workspaceop.Result{}, err
			}
			return workspaceop.Result{Data: remoteTree(projectPath, rel, showHidden, entries)}, nil
		case MediaPath:
			raw, _, _, err := session.ReadFile(ctx, rel, webuifile.MediaFileSizeLimit)
			return workspaceop.Result{MediaType: webuifile.ImageContentType(rel), Media: raw}, err
		case AccessPath:
			info, err := session.Stat(ctx, rel)
			if err != nil {
				return workspaceop.Result{}, err
			}
			if info.Type == "d" {
				return workspaceop.Result{}, &webuiremoteworkspace.RemoteError{Status: 400, Code: "not_a_file", Message: "目标不是文件"}
			}
			return workspaceop.Result{Data: map[string]any{"ok": true, "path": target, "size": info.Size, "mtime": info.Mtime * 1000}}, nil
		default:
			raw, size, mtime, err := session.ReadFile(ctx, rel, webuifile.TextFileSizeLimit)
			if err != nil {
				return workspaceop.Result{}, err
			}
			return workspaceop.Result{Data: map[string]any{"ok": true, "path": target, "size": size, "mtime": mtime * 1000, "content": string(raw)}}, nil
		}
	}, writeRemoteError)
}

func remoteTree(projectPath, rel string, showHidden bool, rawEntries []webuiremoteworkspace.Entry) map[string]any {
	visible := make([]webuiremoteworkspace.Entry, 0, len(rawEntries))
	for _, entry := range rawEntries {
		if !showHidden {
			if _, hidden := webuifile.HiddenTreeNames[entry.Name]; hidden || strings.HasPrefix(entry.Name, ".") {
				continue
			}
		}
		visible = append(visible, entry)
	}
	sort.Slice(visible, func(left, right int) bool {
		lDir := visible[left].Type == "d"
		rDir := visible[right].Type == "d"
		if lDir != rDir {
			return lDir
		}
		lName := strings.ToLower(visible[left].Name)
		rName := strings.ToLower(visible[right].Name)
		if lName != rName {
			return lName < rName
		}
		return visible[left].Name < visible[right].Name
	})

	truncated := len(visible) > webuifile.MaxTreeEntries
	if truncated {
		visible = visible[:webuifile.MaxTreeEntries]
	}
	entries := make([]treeEntryView, 0, len(visible))
	for _, item := range visible {
		isDir := item.Type == "d"
		entryType := webuifile.TreeEntryFile
		var sizePtr *int64
		if isDir {
			entryType = webuifile.TreeEntryDirectory
		} else {
			sizeCopy := item.Size
			sizePtr = &sizeCopy
		}
		entries = append(entries, treeEntryView{
			Name:        item.Name,
			Type:        entryType,
			Size:        sizePtr,
			MTime:       item.Mtime * 1000,
			HasChildren: isDir,
		})
	}
	displayPath := rel
	if displayPath == "" {
		displayPath = "."
	}
	return map[string]any{
		"ok":          true,
		"path":        displayPath,
		"projectPath": projectPath,
		"entries":     entries,
		"truncated":   truncated,
		"remote":      true,
	}
}
