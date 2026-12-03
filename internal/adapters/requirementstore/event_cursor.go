package requirementstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/madou1217/ai_home/application/requirements"
)

type eventCursor struct {
	Version  int    `json:"v"`
	Binding  string `json:"b"`
	Sequence int64  `json:"s"`
	EventID  string `json:"e,omitempty"`
}

func eventBinding(id string, q requirements.EventQuery) string {
	data, _ := json.Marshal([]string{id, q.View, q.Scope, q.Stage, q.RunID})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (c eventCursor) encoded() string {
	data, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeEventCursor(raw, binding string) (eventCursor, error) {
	var c eventCursor
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return c, fmt.Errorf("%w: 无法解析时间线游标", requirements.ErrEventQuery)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&c); err != nil {
		return c, fmt.Errorf("%w: 无法解析时间线游标", requirements.ErrEventQuery)
	}
	var trailing any
	if decoder.Decode(&trailing) != io.EOF || c.Version != 1 || c.Binding != binding || c.Sequence < 0 || c.Sequence == 0 && c.EventID != "" || c.Sequence > 0 && c.EventID == "" {
		return c, fmt.Errorf("%w: 游标不属于此需求和筛选，请重新加载", requirements.ErrEventQuery)
	}
	return c, nil
}
