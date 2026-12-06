//go:build linux

package remoteworkspace

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Keep the most recent environment reconciliation identifiable after a
// subsequent turn advances the ordinary history checkpoint.
type codexResumeSettingsReceipt struct {
	Turn, BeforeDigest, AfterDigest string
	BeforeBytes, AfterBytes         int64
}

func (s *codexSessionStore) ownsResumedThread(t codexThreadState) bool {
	r := s.record
	return s.matchesIdentity(t) && t.ID == r.Thread && t.Path == r.Rollout && t.CLIVersion == r.CLIVersion && t.Status.Type == "idle"
}

// thread/resume has no environments argument. Codex 0.174 selects its local
// environment on reconnect. Clear only the exact default for this mount and
// require the loaded thread to confirm the change before admitting a turn.
func (s *codexNativeSession) clearResumedEnvironment(ctx context.Context, t codexThreadState) (codexThreadState, error) {
	store := s.persistence
	var envs []struct {
		EnvironmentID, Cwd    string
		RuntimeWorkspaceRoots []string
	}
	if !store.ownsResumedThread(t) || strictClaudeJSON(t.Environments, &envs) != nil || len(envs) != 1 {
		return t, errors.New("unexpected environment on resumed Codex thread")
	}
	env := envs[0]
	if env.EnvironmentID != "local" || env.Cwd != s.root || len(env.RuntimeWorkspaceRoots) != 1 || env.RuntimeWorkspaceRoots[0] != s.root {
		return t, errors.New("resumed Codex environment differs from mounted workspace")
	}
	if err := store.verify(); err != nil {
		return t, err
	}
	var ack struct{}
	if err := s.request(ctx, "thread/settings/update", map[string]any{"threadId": t.ID, "environments": []any{}}, &ack); err != nil {
		return t, err
	}
	var result struct{ Thread codexThreadState }
	if err := s.request(ctx, "thread/read", map[string]any{"threadId": t.ID, "includeTurns": false}, &result); err != nil {
		return t, err
	}
	if !store.ownsResumedThread(result.Thread) || string(result.Thread.Environments) != "[]" {
		return t, errors.New("resumed Codex thread did not confirm empty environments")
	}
	return result.Thread, store.confirmSettingsReceipt(ctx)
}

func codexSettingsRecordBody(line []byte, thread string) []byte {
	if !bytes.Contains(line, []byte(`"thread_settings_applied"`)) {
		return nil
	}
	var event struct {
		Type, Timestamp string
		Payload         json.RawMessage
	}
	var data struct {
		Type           string
		ThreadID       string          `json:"thread_id"`
		ThreadSettings json.RawMessage `json:"thread_settings"`
	}
	if strictClaudeJSON(line, &event) != nil || event.Type != "event_msg" || strictClaudeJSON(event.Payload, &data) != nil || data.Type != "thread_settings_applied" || data.ThreadID != thread || len(data.ThreadSettings) == 0 || data.ThreadSettings[0] != '{' {
		return nil
	}
	if _, err := time.Parse(time.RFC3339Nano, event.Timestamp); err != nil {
		return nil
	}
	// The native JSONL envelope starts with its timestamp. Keep every other
	// byte so an added or duplicate top-level field cannot be mistaken for
	// the committed setting.
	body, ok := bytes.CutPrefix(line, []byte(`{"timestamp":"`+event.Timestamp+`"`))
	if !ok {
		return nil
	}
	return bytes.Clone(body)
}

func codexReceiptLines(in io.Reader) *bufio.Scanner {
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 64*1024), 8*1024*1024)
	lines.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if end := bytes.IndexByte(data, '\n'); end >= 0 {
			return end + 1, data[:end+1], nil
		}
		if atEOF && len(data) > 0 {
			return 0, nil, errors.New("unterminated Codex settings record")
		}
		return 0, nil, nil
	})
	return lines
}

// After clearing environments the native runtime appends one settings
// notification. Only its timestamp may differ from the last committed receipt.
// The committed prefix is hashed verbatim, including all original line endings.
func (s *codexSessionStore) confirmSettingsReceipt(ctx context.Context) error {
	r := s.record
	rel, err := s.relativeRollout(r.Rollout, r.Thread)
	if err != nil {
		return err
	}
	f, err := s.profile.OpenFile(rel, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	// The settings response can precede the rollout writer. Wait on the
	// already-open descriptor within the existing boot deadline.
	if err == nil && info.Mode().IsRegular() && info.Size() == r.Bytes {
		poll := time.NewTicker(100 * time.Millisecond)
		defer poll.Stop()
		for err == nil && info.Size() == r.Bytes {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-poll.C:
				info, err = f.Stat()
			}
		}
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() <= r.Bytes || info.Size() > codexHistoryLimit {
		return errors.New("missing or invalid Codex rollout settings receipt")
	}
	hash := sha256.New()
	prior := codexReceiptLines(io.TeeReader(io.LimitReader(f, r.Bytes), hash))
	var latest []byte
	for prior.Scan() {
		if body := codexSettingsRecordBody(prior.Bytes(), r.Thread); body != nil {
			latest = body
		}
	}
	if prior.Err() != nil || latest == nil || hex.EncodeToString(hash.Sum(nil)) != r.HistoryDigest {
		return errors.New("committed Codex history or settings receipt differs")
	}
	tail := codexReceiptLines(io.TeeReader(io.LimitReader(f, codexHistoryLimit-r.Bytes+1), hash))
	if !tail.Scan() || !bytes.Equal(codexSettingsRecordBody(tail.Bytes(), r.Thread), latest) || tail.Scan() || tail.Err() != nil {
		return errors.New("unexpected Codex history after clearing environments")
	}
	digest, size, err := s.snapshot(r)
	if err != nil {
		return err
	}
	if size != info.Size() || digest != hex.EncodeToString(hash.Sum(nil)) {
		return errors.New("Codex history changed while confirming settings")
	}
	r.ResumeSettings = &codexResumeSettingsReceipt{
		Turn: r.LastTurn, BeforeDigest: r.HistoryDigest, AfterDigest: digest,
		BeforeBytes: r.Bytes, AfterBytes: size,
	}
	r.Bytes, r.HistoryDigest = size, digest
	return s.save(r, false)
}
