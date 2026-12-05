package webuitoolkitcoreapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/toolkit/apps"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/installsource"
)

func (h *Handler) handleAppInstallSource(w http.ResponseWriter, r *http.Request) {
	appID := strings.TrimSpace(r.PathValue("appId"))
	var view apps.AppInstallSourceView
	var err error
	switch r.Method {
	case http.MethodGet:
		view, err = apps.GetAppInstallSource(r.Context(), appID, h.appsOpts)
	case http.MethodPut:
		var choice struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		}
		if ok, status, msg := decodeJSONBody(w, r, smallBodyMaxBytes, &choice); !ok {
			writeError(w, status, msg, msg)
			return
		}
		if strings.TrimSpace(choice.Method) == "" {
			writeError(w, http.StatusBadRequest, "install_method_required", "请选择安装方式")
			return
		}
		view, err = apps.SetAppInstallSource(r.Context(), appID, choice.Method, choice.Path, h.appsOpts)
		if err == nil {
			h.appsMgr.InvalidateCache("")
		}
	default:
		writeMethodNotAllowed(w, "GET, PUT")
		return
	}
	if errors.Is(err, installsource.ErrBusy) {
		writeError(w, http.StatusConflict, "app_install_source_busy", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "app_install_source_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK bool `json:"ok"`
		apps.AppInstallSourceView
	}{OK: true, AppInstallSourceView: view})
}
