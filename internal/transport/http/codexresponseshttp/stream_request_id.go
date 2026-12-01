package codexresponseshttp

import (
	"bufio"
	"bytes"
	"io"
	"strings"

	"github.com/madou1217/ai_home/internal/transport/http/codexwire"
)

// newStreamRequestIDReader 在 SSE 交付路径上为终态错误事件补网关 request id。
//
// 只在完整的 data: 行上做增量改写；非错误事件按原字节返回，不改变交付语义。
func newStreamRequestIDReader(source io.Reader, requestID string) io.Reader {
	if strings.TrimSpace(requestID) == "" {
		return source
	}
	return &streamRequestIDReader{
		source:    bufio.NewReaderSize(source, 64*1024),
		requestID: requestID,
	}
}

type streamRequestIDReader struct {
	source    *bufio.Reader
	requestID string
	pending   []byte
}

func (reader *streamRequestIDReader) Read(destination []byte) (int, error) {
	for len(reader.pending) == 0 {
		line, err := reader.source.ReadBytes('\n')
		if len(line) > 0 {
			reader.pending = injectSSERequestID(line, reader.requestID)
		}
		if err != nil {
			if len(reader.pending) == 0 {
				return 0, err
			}
			break
		}
	}
	// 把已经缓冲的后续行一起交给写侧，保持与原始分块交付接近的 flush 频率。
	for len(reader.pending) < 32*1024 && reader.source.Buffered() > 0 {
		line, err := reader.source.ReadBytes('\n')
		if len(line) > 0 {
			reader.pending = append(reader.pending, injectSSERequestID(line, reader.requestID)...)
		}
		if err != nil {
			break
		}
	}
	count := copy(destination, reader.pending)
	reader.pending = reader.pending[count:]
	return count, nil
}

func injectSSERequestID(line []byte, requestID string) []byte {
	trimmed := strings.TrimRight(string(line), "\r\n")
	if !strings.HasPrefix(trimmed, "data:") {
		return line
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	if payload == "" || payload == "[DONE]" {
		return line
	}
	rewritten := codexwire.InjectStreamRequestID([]byte(payload), requestID)
	if bytes.Equal(rewritten, []byte(payload)) {
		return line
	}
	ending := "\n"
	if strings.HasSuffix(string(line), "\r\n") {
		ending = "\r\n"
	}
	return []byte("data: " + string(rewritten) + ending)
}
