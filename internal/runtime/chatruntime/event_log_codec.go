package chatruntime

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/klauspost/compress/zstd"
)

const (
	eventLogExtHot  = ".jsonl"
	eventLogExtZstd = ".jsonl.zst"
	eventLogExtGzip = ".jsonl.gz"

	zstdEncoderWindowBytes = 1 << 20
	zstdDecoderMaxWindow   = 8 << 20
)

type eventArchiveCodec uint8

const (
	codecPlain eventArchiveCodec = iota
	codecZstd
	codecGzip
)

func detectCodecFromPath(path string) eventArchiveCodec {
	switch {
	case strings.HasSuffix(path, eventLogExtZstd):
		return codecZstd
	case strings.HasSuffix(path, eventLogExtGzip):
		return codecGzip
	default:
		return codecPlain
	}
}

func eventRequiresDurableSync(evType string) bool {
	switch evType {
	case "timeline.item.delta", "runtime.prewarm.started":
		return false
	default:
		return true
	}
}

func decodeEventLine(trimmed []byte) (EventEnvelope, error) {
	var ev EventEnvelope
	if err := json.Unmarshal(trimmed, &ev); err != nil {
		return EventEnvelope{}, err
	}
	if ev.Payload == nil {
		ev.Payload = map[string]any{}
	}
	return NormalizeEventEnvelope(ev)
}

func openDecodedReader(f *os.File, codec eventArchiveCodec) (io.Reader, func(), error) {
	switch codec {
	case codecZstd:
		zr, err := zstd.NewReader(
			f,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxWindow(zstdDecoderMaxWindow),
		)
		if err != nil {
			return nil, nil, err
		}
		return zr, func() { zr.Close() }, nil
	case codecGzip:
		gz, err := gzip.NewReader(f)
		if err != nil {
			return nil, nil, err
		}
		return gz, func() { _ = gz.Close() }, nil
	default:
		return f, func() {}, nil
	}
}

func readJSONLFromPath(path string) ([]EventEnvelope, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []EventEnvelope{}, nil
		}
		return nil, err
	}
	defer f.Close()

	codec := detectCodecFromPath(path)
	r, closeCodec, err := openDecodedReader(f, codec)
	if err != nil {
		return nil, err
	}
	defer closeCodec()

	br := bufio.NewReaderSize(r, 64*1024)
	out := []EventEnvelope{}
	needSort := false
	var lastSeq int64
	for {
		line, readErr := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 && len(trimmed) <= maxEventLineBytes {
			var raw EventEnvelope
			if uErr := json.Unmarshal(trimmed, &raw); uErr != nil {
				// Ignore a corrupt trailing partial line left by a hard crash mid-append on plain JSONL.
				if codec == codecPlain && errors.Is(readErr, io.EOF) {
					break
				}
				return nil, uErr
			}
			if raw.Payload == nil {
				raw.Payload = map[string]any{}
			}
			if norm, nErr := NormalizeEventEnvelope(raw); nErr == nil {
				if norm.Seq < lastSeq {
					needSort = true
				}
				lastSeq = norm.Seq
				out = append(out, norm)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}
	if needSort {
		slices.SortFunc(out, func(a, b EventEnvelope) int {
			if a.Seq < b.Seq {
				return -1
			}
			if a.Seq > b.Seq {
				return 1
			}
			return 0
		})
	}
	return out, nil
}

// scanValidJSONLPrefix returns the exact valid byte prefix whose events satisfy seq <= maxAllowedSeq
// (when maxAllowedSeq >= 0). Used by startup reconciliation and pre-append fence repair.
func scanValidJSONLPrefix(path string, maxAllowedSeq int64) (validBytes int64, lastSeq int64, lineCount int, hadCorruptTail bool, hadGhostTail bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, 0, false, false, err
	}
	defer f.Close()

	br := bufio.NewReaderSize(f, 64*1024)
	var offset int64
	for {
		line, readErr := br.ReadBytes('\n')
		lineLen := int64(len(line))
		if lineLen > 0 {
			hasNL := line[len(line)-1] == '\n'
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				if hasNL {
					offset += lineLen
					validBytes = offset
				} else {
					hadCorruptTail = true
					break
				}
			} else if !hasNL {
				hadCorruptTail = true
				break
			} else if len(trimmed) > maxEventLineBytes {
				hadCorruptTail = true
				break
			} else {
				ev, decErr := decodeEventLine(trimmed)
				if decErr != nil {
					hadCorruptTail = true
					break
				}
				if maxAllowedSeq >= 0 && ev.Seq > maxAllowedSeq {
					hadGhostTail = true
					break
				}
				offset += lineLen
				validBytes = offset
				lastSeq = ev.Seq
				lineCount++
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return validBytes, lastSeq, lineCount, hadCorruptTail, hadGhostTail, readErr
		}
	}
	return validBytes, lastSeq, lineCount, hadCorruptTail, hadGhostTail, nil
}

func writeEventsJSONLFile(path string, events []EventEnvelope) (int64, []eventIdxEntry, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, nil, err
	}
	bw := bufio.NewWriterSize(f, 64*1024)
	entries := make([]eventIdxEntry, 0, len(events))
	var offset int64
	for _, ev := range events {
		line, err := json.Marshal(ev)
		if err != nil {
			_ = f.Close()
			return 0, nil, err
		}
		if _, err := bw.Write(line); err != nil {
			_ = f.Close()
			return 0, nil, err
		}
		if err := bw.WriteByte('\n'); err != nil {
			_ = f.Close()
			return 0, nil, err
		}
		lineLen := int64(len(line) + 1)
		entries = append(entries, buildIdxEntry(ev, offset, uint32(lineLen)))
		offset += lineLen
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		return 0, nil, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return 0, nil, err
	}
	if err := f.Close(); err != nil {
		return 0, nil, err
	}
	return offset, entries, nil
}

func writeEventsZstdFile(path string, events []EventEnvelope) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	zw, err := zstd.NewWriter(
		f,
		zstd.WithEncoderLevel(zstd.SpeedDefault),
		zstd.WithWindowSize(zstdEncoderWindowBytes),
		zstd.WithEncoderCRC(true),
		zstd.WithEncoderConcurrency(1),
	)
	if err != nil {
		_ = f.Close()
		return err
	}
	for _, ev := range events {
		line, err := json.Marshal(ev)
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
		if _, err := zw.Write(line); err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
		if _, err := zw.Write([]byte{'\n'}); err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func decompressArchiveToFile(coldPath, hotPath string) (int64, []eventIdxEntry, error) {
	in, err := os.Open(coldPath)
	if err != nil {
		return 0, nil, err
	}
	defer in.Close()

	r, closeCodec, err := openDecodedReader(in, detectCodecFromPath(coldPath))
	if err != nil {
		return 0, nil, err
	}
	defer closeCodec()

	tmp := hotPath + ".expand.tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, nil, err
	}
	bw := bufio.NewWriterSize(out, 64*1024)
	br := bufio.NewReaderSize(r, 64*1024)
	entries := make([]eventIdxEntry, 0, 128)
	var offset int64
	for {
		line, readErr := br.ReadBytes('\n')
		if len(line) > 0 {
			if _, wErr := bw.Write(line); wErr != nil {
				_ = out.Close()
				_ = os.Remove(tmp)
				return 0, nil, wErr
			}
			lineLen := len(line)
			if line[lineLen-1] != '\n' {
				if wErr := bw.WriteByte('\n'); wErr != nil {
					_ = out.Close()
					_ = os.Remove(tmp)
					return 0, nil, wErr
				}
				lineLen++
			}
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 && len(trimmed) <= maxEventLineBytes {
				if ev, dErr := decodeEventLine(trimmed); dErr == nil {
					entries = append(entries, buildIdxEntry(ev, offset, uint32(lineLen)))
				}
			}
			offset += int64(lineLen)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			_ = out.Close()
			_ = os.Remove(tmp)
			return 0, nil, readErr
		}
	}
	if err := bw.Flush(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return 0, nil, err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return 0, nil, err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return 0, nil, err
	}
	if err := os.Rename(tmp, hotPath); err != nil {
		_ = os.Remove(tmp)
		return 0, nil, err
	}
	_ = syncDir(filepath.Dir(hotPath))
	return offset, entries, nil
}

func stripSupersededDeltasAndCompact(events []EventEnvelope) []EventEnvelope {
	completedSeq := make(map[string]int64)
	for _, ev := range events {
		if ev.Type == "timeline.item.completed" && ev.ItemID != "" {
			if ev.Seq > completedSeq[ev.ItemID] {
				completedSeq[ev.ItemID] = ev.Seq
			}
		}
	}
	out := make([]EventEnvelope, 0, len(events))
	for _, ev := range events {
		if ev.Type == "timeline.item.delta" && ev.ItemID != "" {
			if doneSeq, ok := completedSeq[ev.ItemID]; ok && ev.Seq < doneSeq {
				continue
			}
		}
		if ev.Type == "timeline.item.completed" && ev.Payload != nil {
			if rawItem, ok := ev.Payload["item"].(map[string]any); ok && rawItem != nil {
				compacted := CompactTimelineItem(rawItem)
				if !CanonicalJSONEquals(compacted, rawItem) {
					nextPayload := CloneMap(ev.Payload)
					nextPayload["item"] = compacted
					ev.Payload = nextPayload
				}
			}
		}
		out = append(out, ev)
	}
	return out
}

func stripEventLogSuffix(name string) (string, bool) {
	switch {
	case strings.HasSuffix(name, eventLogExtHot):
		return strings.TrimSuffix(name, eventLogExtHot), true
	case strings.HasSuffix(name, eventLogExtZstd):
		return strings.TrimSuffix(name, eventLogExtZstd), true
	case strings.HasSuffix(name, eventLogExtGzip):
		return strings.TrimSuffix(name, eventLogExtGzip), true
	default:
		return "", false
	}
}
