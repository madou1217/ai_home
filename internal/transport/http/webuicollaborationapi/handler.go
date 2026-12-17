// Package webuicollaborationapi exposes authenticated management endpoints for
// inspecting local agent collaboration rooms, member topology, mailbox ledger,
// and operator-level message acknowledgement.
package webuicollaborationapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/collaboration"
)

const (
	Path         = "/v1/management/webui/collaboration"
	RoomsPath    = Path + "/rooms"
	TopologyPath = Path + "/rooms/{roomId}/topology"
	MessagesPath = Path + "/rooms/{roomId}/messages"
	AckPath      = Path + "/rooms/{roomId}/ack"

	maxAckBodyBytes = 16 * 1024
)

var ErrInvalidDependencies = errors.New("collaboration handler dependencies are invalid")

type Authorizer interface {
	Authorized(*http.Request) bool
}

type Dependencies struct {
	Authorizer     Authorizer
	RoomDirs       []string
	AIHomeDir      string
	NativeSessions LiveSessionCollector
}

type Handler struct {
	authorizer     Authorizer
	roomDirs       []string
	aiHomeDir      string
	nativeSessions LiveSessionCollector
}

func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil {
		return nil, ErrInvalidDependencies
	}
	dirs := make([]string, 0, len(dependencies.RoomDirs))
	for _, dir := range dependencies.RoomDirs {
		if trimmed := strings.TrimSpace(dir); trimmed != "" {
			dirs = append(dirs, trimmed)
		}
	}
	return &Handler{
		authorizer:     dependencies.Authorizer,
		roomDirs:       dirs,
		aiHomeDir:      dependencies.AIHomeDir,
		nativeSessions: dependencies.NativeSessions,
	}, nil
}

type roomsResponse struct {
	OK    bool                        `json:"ok"`
	Rooms []collaboration.RoomSummary `json:"rooms"`
}

type topologyResponse struct {
	OK       bool                       `json:"ok"`
	Topology collaboration.RoomTopology `json:"topology"`
}

type messagesResponse struct {
	OK        bool                          `json:"ok"`
	RoomID    string                        `json:"roomId"`
	Messages  []collaboration.LedgerMessage `json:"messages"`
	Total     int                           `json:"total"`
	Limit     int                           `json:"limit"`
	Offset    int                           `json:"offset"`
	Truncated bool                          `json:"truncated"`
}

type ackResponse struct {
	OK      bool                        `json:"ok"`
	Message collaboration.LedgerMessage `json:"message"`
}

type errorResponse struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
}

func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if handler == nil || handler.authorizer == nil {
		writeError(response, http.StatusServiceUnavailable, "collaboration_unavailable", "collaboration API is unavailable")
		return
	}
	if !handler.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeError(response, http.StatusUnauthorized, "unauthorized", "需要管理密钥")
		return
	}

	if rest, ok := strings.CutPrefix(request.URL.Path, windowsPrefix); ok {
		key, action, _ := strings.Cut(rest, "/")
		if action != "messages" {
			writeError(response, http.StatusNotFound, "not_found", "collaboration route not found")
			return
		}
		handler.serveWindowMessages(response, request, key)
		return
	}

	path := strings.TrimRight(request.URL.Path, "/")
	if path == RoomsPath {
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 GET")
			return
		}
		handler.serveRooms(response, request)
		return
	}

	prefix := RoomsPath + "/"
	if !strings.HasPrefix(path, prefix) {
		writeError(response, http.StatusNotFound, "not_found", "collaboration route not found")
		return
	}
	rest := strings.TrimPrefix(path, prefix)
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		writeError(response, http.StatusNotFound, "not_found", "collaboration route not found")
		return
	}
	roomID := strings.TrimSpace(parts[0])
	action := strings.TrimSpace(parts[1])
	if !collaboration.ValidRoomID(roomID) {
		writeError(response, http.StatusBadRequest, "invalid_room_id", "invalid collaboration room id")
		return
	}

	switch action {
	case "topology":
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 GET")
			return
		}
		handler.serveTopology(response, request, roomID)
	case "messages":
		if request.Method != http.MethodGet {
			response.Header().Set("Allow", http.MethodGet)
			writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 GET")
			return
		}
		handler.serveMessages(response, request, roomID)
	case "ack":
		if request.Method != http.MethodPost {
			response.Header().Set("Allow", http.MethodPost)
			writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 POST")
			return
		}
		handler.serveAck(response, request, roomID)
	default:
		writeError(response, http.StatusNotFound, "not_found", "collaboration route not found")
	}
}

func (handler *Handler) serveRooms(response http.ResponseWriter, request *http.Request) {
	rooms, err := collaboration.DiscoverRooms(request.Context(), handler.roomDirs)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "collaboration_rooms_failed", "failed to discover collaboration rooms")
		return
	}
	if rooms == nil {
		rooms = []collaboration.RoomSummary{}
	}
	for i := range rooms {
		rooms[i].Path = ""
	}
	writeJSON(response, http.StatusOK, roomsResponse{OK: true, Rooms: rooms})
}

func (handler *Handler) openRoom(response http.ResponseWriter, request *http.Request, roomID string) (*collaboration.Store, bool) {
	roomPath, err := collaboration.ResolveRoomPath(handler.roomDirs, roomID)
	if err != nil {
		if errors.Is(err, collaboration.ErrInvalidRoomID) {
			writeError(response, http.StatusBadRequest, "invalid_room_id", err.Error())
			return nil, false
		}
		writeError(response, http.StatusNotFound, "room_not_found", "collaboration room not found")
		return nil, false
	}
	store, err := collaboration.Open(request.Context(), roomPath)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "room_open_failed", "failed to open collaboration room")
		return nil, false
	}
	return store, true
}

func (handler *Handler) serveTopology(response http.ResponseWriter, request *http.Request, roomID string) {
	store, ok := handler.openRoom(response, request, roomID)
	if !ok {
		return
	}
	defer store.Close()

	topology, err := store.Topology(request.Context(), roomID)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "topology_read_failed", "failed to read room topology")
		return
	}
	topology.Summary.Path = ""
	writeJSON(response, http.StatusOK, topologyResponse{OK: true, Topology: topology})
}

func (handler *Handler) serveMessages(response http.ResponseWriter, request *http.Request, roomID string) {
	query := request.URL.Query()
	opts := collaboration.LedgerOptions{
		Member: strings.TrimSpace(query.Get("member")),
		Status: strings.TrimSpace(query.Get("status")),
	}
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeError(response, http.StatusBadRequest, "invalid_limit", "limit must be a non-negative integer")
			return
		}
		opts.Limit = parsed
	}
	if raw := strings.TrimSpace(query.Get("offset")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeError(response, http.StatusBadRequest, "invalid_offset", "offset must be a non-negative integer")
			return
		}
		opts.Offset = parsed
	}

	store, ok := handler.openRoom(response, request, roomID)
	if !ok {
		return
	}
	defer store.Close()

	page, err := store.MessagesPage(request.Context(), roomID, opts)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "messages_read_failed", "failed to read room messages")
		return
	}
	writeJSON(response, http.StatusOK, messagesResponse{
		OK:        true,
		RoomID:    page.RoomID,
		Messages:  page.Messages,
		Total:     page.Total,
		Limit:     page.Limit,
		Offset:    page.Offset,
		Truncated: page.Truncated,
	})
}

func (handler *Handler) serveAck(response http.ResponseWriter, request *http.Request, roomID string) {
	raw, err := io.ReadAll(io.LimitReader(request.Body, maxAckBodyBytes+1))
	if err != nil || len(raw) > maxAckBodyBytes {
		writeError(response, http.StatusBadRequest, "invalid_body", "request body is invalid or too large")
		return
	}
	var payload struct {
		MessageID string `json:"messageId"`
		ID        string `json:"id"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_json", "request body must be valid JSON")
		return
	}
	messageID := strings.TrimSpace(payload.MessageID)
	if messageID == "" {
		messageID = strings.TrimSpace(payload.ID)
	}
	if messageID == "" {
		writeError(response, http.StatusBadRequest, "message_id_required", "messageId is required")
		return
	}

	store, ok := handler.openRoom(response, request, roomID)
	if !ok {
		return
	}
	defer store.Close()

	acked, err := store.OperatorAcknowledge(request.Context(), messageID)
	if err != nil {
		if errors.Is(err, collaboration.ErrMessageNotFound) {
			writeError(response, http.StatusNotFound, "message_not_found", "collaboration message not found")
			return
		}
		writeError(response, http.StatusInternalServerError, "ack_failed", "failed to acknowledge collaboration message")
		return
	}
	writeJSON(response, http.StatusOK, ackResponse{OK: true, Message: acked})
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}

func writeError(response http.ResponseWriter, status int, code, message string) {
	writeJSON(response, status, errorResponse{OK: false, Error: code, Message: message})
}
