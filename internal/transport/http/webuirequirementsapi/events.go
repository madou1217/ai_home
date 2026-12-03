package webuirequirementsapi

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/madou1217/ai_home/application/requirements"
)

func (handler *Handler) handleEvents(response http.ResponseWriter, request *http.Request, id string) {
	if request.Method != http.MethodGet {
		methodNotAllowed(response, "GET")
		return
	}
	values, err := url.ParseQuery(request.URL.RawQuery)
	if err != nil {
		writeError(response, http.StatusBadRequest, "requirements_events_query_invalid", "时间线查询无法解析")
		return
	}
	for _, key := range []string{"limit", "view", "scope", "stage", "runId", "before", "after"} {
		if len(values[key]) > 1 {
			writeError(response, http.StatusBadRequest, "requirements_events_query_invalid", "时间线查询字段不能重复")
			return
		}
	}
	for _, key := range []string{"before", "after"} {
		if raw, present := values[key]; present && (len(raw) == 0 || raw[0] == "") {
			writeError(response, http.StatusBadRequest, "requirements_events_query_invalid", "时间线游标不能为空")
			return
		}
	}
	query := requirements.EventQuery{View: values.Get("view"), Scope: values.Get("scope"), Stage: values.Get("stage"), RunID: values.Get("runId"), Before: values.Get("before"), After: values.Get("after")}
	if _, present := values["limit"]; present {
		query.Limit, err = strconv.Atoi(values.Get("limit"))
		if err != nil || query.Limit < 1 || query.Limit > 500 {
			writeError(response, http.StatusBadRequest, "requirements_events_query_invalid", "limit 必须为 1–500")
			return
		}
	}
	page, err := handler.Service.EventsPage(request.Context(), id, query)
	if err != nil {
		switch {
		case errors.Is(err, requirements.ErrEventQuery):
			writeError(response, http.StatusBadRequest, "requirements_events_query_invalid", err.Error())
		case errors.Is(err, requirements.ErrEventCursorStale):
			writeError(response, http.StatusConflict, "requirements_events_cursor_stale", err.Error())
		default:
			writeServiceError(response, err)
		}
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "events": page.Events, "page": page.Page})
}
