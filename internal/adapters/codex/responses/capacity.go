package responses

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/failureprovenance"
)

// The canonical sequence omits progress and metadata. Only a contiguous wire
// prefix with a single response identity can prove there was no earlier output.
type capacityPrelude struct {
	next int
	id   string
}

func (p *capacityPrelude) observe(kind string, data []byte) bool {
	if len(data) > 64<<10 {
		return false
	}
	switch kind {
	case "response.created", "response.in_progress":
		var frame struct {
			Type     string          `json:"type"`
			Sequence *int            `json:"sequence_number"`
			Response json.RawMessage `json:"response"`
		}
		if !decodeCapacityFrame(data, &frame) || frame.Sequence == nil || *frame.Sequence != p.next || frame.Type != kind || (kind == "response.created") != (p.next == 0) {
			return false
		}
		var snapshot struct {
			ID     string            `json:"id"`
			Status string            `json:"status"`
			Output []json.RawMessage `json:"output"`
			Usage  *json.RawMessage  `json:"usage"`
			Error  *json.RawMessage  `json:"error"`
		}
		if json.Unmarshal(frame.Response, &snapshot) != nil || snapshot.ID == "" || p.next > 0 && snapshot.ID != p.id ||
			snapshot.Status != "in_progress" || snapshot.Output == nil || len(snapshot.Output) != 0 || snapshot.Usage != nil || snapshot.Error != nil {
			return false
		}
		p.id = snapshot.ID
	case "response.metadata":
		// A moderation notice is not a generated item. Unknown metadata is not
		// sufficient evidence to treat a subsequent error as a refusal.
		var frame struct {
			Type       string `json:"type"`
			Sequence   *int   `json:"sequence_number"`
			ResponseID string `json:"response_id"`
			Metadata   struct {
				Moderation json.RawMessage `json:"openai_chatgpt_moderation_metadata"`
			} `json:"metadata"`
		}
		if p.id == "" || !decodeCapacityFrame(data, &frame) || frame.Sequence == nil || *frame.Sequence != p.next || frame.Type != kind ||
			frame.ResponseID != p.id || frame.Metadata.Moderation == nil {
			return false
		}
	default:
		return false
	}
	p.next++
	return true
}

// The normal decoder already validated exactly one JSON value. Reject any
// extra work, usage or status fields here, including inside the error object.
func decodeCapacityFrame(data []byte, frame any) bool {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(frame) == nil
}

func (p *capacityPrelude) refused(result inferencegateway.AttemptResult, data []byte, header http.Header) bool {
	failure := result.Failure()
	source := failure.Provenance()
	if p.id == "" || len(data) > 64<<10 || source.Source() != failureprovenance.SourceBuiltinContract ||
		source.ErrorCode() != "server_is_overloaded" || source.ErrorType() != "service_unavailable_error" {
		return false
	}
	var frame struct {
		Type     string `json:"type"`
		Sequence *int   `json:"sequence_number"`
		Error    struct {
			Code    string            `json:"code"`
			Type    string            `json:"type"`
			Message string            `json:"message"`
			Param   *json.RawMessage  `json:"param"`
			Headers map[string]string `json:"headers"`
		} `json:"error"`
	}
	if !decodeCapacityFrame(data, &frame) || frame.Type != "error" || frame.Sequence == nil || *frame.Sequence != p.next ||
		frame.Error.Code != source.ErrorCode() || frame.Error.Type != source.ErrorType() || frame.Error.Param != nil {
		return false
	}
	// Do not guess around competing wait instructions. Codex can send both
	// units in the same frame; each must agree exactly with the classified wait.
	if len(frame.Error.Headers) == 0 || len(header.Values("Retry-After"))+len(header.Values("Retry-After-Ms")) != 0 {
		return false
	}
	for key, value := range frame.Error.Headers {
		var unit time.Duration
		switch strings.ToLower(key) {
		case "retry-after":
			unit = time.Second
		case "retry-after-ms":
			unit = time.Millisecond
		default:
			return false
		}
		delay := failure.RetryAfter()
		if delay <= 0 || delay%unit != 0 || value != strconv.FormatInt(int64(delay/unit), 10) {
			return false
		}
	}
	return true
}
