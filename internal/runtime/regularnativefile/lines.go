package regularnativefile

import (
	"bufio"
	"bytes"
	"context"
	"io"
)

// ScanMetadataLines reads a bounded prefix of JSONL for discovery only. Never
// retain a giant line or interpret its suffix as a new record. A line ending
// exactly at the observed EOF need not have a trailing newline. The visitor
// can stop at the first title and must not retain the borrowed bytes.
func ScanMetadataLines(ctx context.Context, path string, limit int64, visit func([]byte) bool) {
	file, err := OpenReader(path)
	if err != nil {
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || limit <= 0 {
		return
	}
	const maxLine = 2 << 20
	reader := bufio.NewReaderSize(io.LimitReader(file, min(info.Size(), limit)), 64<<10)
	var line []byte
	for ctx.Err() == nil {
		part, readErr := reader.ReadSlice('\n')
		if len(line) <= maxLine {
			line = append(line, part...)
		}
		if readErr == bufio.ErrBufferFull {
			continue
		}
		if readErr != nil && (readErr != io.EOF || info.Size() > limit) {
			return
		}
		if len(line) <= maxLine {
			if trimmed := bytes.TrimSpace(line); len(trimmed) != 0 && !visit(trimmed) {
				return
			}
		}
		if readErr == io.EOF {
			return
		}
		line = line[:0]
	}
}
