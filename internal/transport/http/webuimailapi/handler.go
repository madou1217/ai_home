// Package webuimailapi exposes the built-in mail plugin on the management plane only.
package webuimailapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/mailplugin"
	"github.com/madou1217/ai_home/internal/transport/http/httpjson"
)

const Path = "/v1/management/webui/plugins/mail"

type Handler struct {
	Authorizer interface{ Authorized(*http.Request) bool }
	Plugin     *mailplugin.Service
}

func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	reply := func(status int, v any) { w.WriteHeader(status); _ = json.NewEncoder(w).Encode(v) }
	if h.Authorizer == nil || !h.Authorizer.Authorized(r) {
		reply(401, map[string]any{"ok": false, "message": "需要管理密钥"})
		return
	}
	var data any
	var err error
	status := http.StatusOK
	switch {
	case r.Method == "GET" && r.URL.Path == Path:
		data, err = h.Plugin.Snapshot()
	case r.Method == "POST" && r.URL.Path == Path+"/config":
		var u struct {
			Revision  *int64                `json:"revision"`
			Enabled   *bool                 `json:"enabled"`
			Accounts  []mailplugin.Account  `json:"accounts"`
			Templates []mailplugin.Template `json:"templates"`
			Hook      *mailplugin.Hook      `json:"hook"`
			Passwords map[string]string     `json:"passwords"`
		}
		if httpjson.DecodeRequest(w, r, &u, 256<<10) != nil || u.Revision == nil || u.Enabled == nil || u.Accounts == nil || u.Templates == nil || u.Hook == nil {
			err = errors.New("请提交完整的邮箱配置")
			break
		}
		ctx, cancel := context.WithTimeout(r.Context(), 200*time.Millisecond)
		defer cancel()
		data, err = h.Plugin.Save(ctx, mailplugin.Update{Config: mailplugin.Config{Revision: *u.Revision, Enabled: *u.Enabled, Accounts: u.Accounts, Templates: u.Templates, Hook: *u.Hook}, Passwords: u.Passwords})
	case r.Method == "POST" && r.URL.Path == Path+"/send":
		var m mailplugin.Message
		if httpjson.DecodeRequest(w, r, &m, 128<<10) != nil {
			err = errors.New("发件请求格式无效")
			break
		}
		data, err = h.Plugin.Send(m)
		status = http.StatusAccepted
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		status = 400
		switch err {
		case mailplugin.ErrConflict:
			status = 409
		case mailplugin.ErrUnavailable:
			status = 503
		case mailplugin.ErrBusy:
			status = 429
		}
		reply(status, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	reply(status, map[string]any{"ok": true, "data": data})
}
