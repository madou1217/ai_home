//go:build linux

package remoteworkspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const claudeMCPName = "aih_authority"
const claudeShellTool = "mcp__aih_authority__shell"
const claudeMCPOutputLimit = 256 * 1024

type claudeShellInput struct {
	Command   string `json:"command"`
	Cwd       string `json:"cwd,omitempty"`
	TimeoutMS int    `json:"timeoutMs,omitempty"`
}
type claudeShellResult struct {
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	ExitCode   int64  `json:"exitCode"`
	Incomplete bool   `json:"incomplete,omitempty"`
	Error      string `json:"error,omitempty"`
}

func strictClaudeJSON(raw []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}
func claudeAuthorityShell(ctx context.Context, socket, root string, in claudeShellInput) claudeShellResult {
	fail := func(msg string) claudeShellResult {
		return claudeShellResult{ExitCode: 1, Incomplete: true, Error: msg}
	}
	if len(in.Command) > 32*1024 || strings.TrimSpace(in.Command) == "" || strings.ContainsRune(in.Command, 0) || strings.Contains(in.Command, root) {
		return fail("invalid authority command")
	}
	if in.Cwd == "" {
		in.Cwd = "."
	}
	if filepath.IsAbs(in.Cwd) || strings.ContainsRune(in.Cwd, 0) {
		return fail("relative authority cwd required")
	}
	cwd := filepath.Join(root, in.Cwd)
	if _, err := relative(root, cwd); err != nil {
		return fail("cwd outside authority mount")
	}
	if in.TimeoutMS == 0 {
		in.TimeoutMS = 120000
	}
	if in.TimeoutMS < 1 || in.TimeoutMS > int(bridgeStreamLifetime.Milliseconds()) {
		return fail("invalid timeout")
	}
	lifetime, cancel := context.WithTimeout(ctx, bridgeStreamLifetime+15*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(lifetime, "unix", socket)
	if err != nil {
		return fail("authority bridge unavailable")
	}
	defer conn.Close()
	stop := context.AfterFunc(lifetime, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := lifetime.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if err = json.NewEncoder(conn).Encode(bridgeRequest{Action: "shell-stream", Shell: "bash", Command: in.Command, Cwd: cwd, TimeoutMS: in.TimeoutMS}); err != nil {
		return fail("authority dispatch unconfirmed")
	}
	reader := bufio.NewReaderSize(conn, bridgeFrameLimit+1)
	var result claudeShellResult
	var stdout, stderr bytes.Buffer
	total := 0
	for {
		raw, err := reader.ReadSlice('\n')
		if err != nil || len(raw) > bridgeFrameLimit {
			return fail("authority output ended without final proof")
		}
		var frame bridgeStreamFrame
		if strictClaudeJSON(raw, &frame) != nil || len(frame.Stdout) > 128*1024 || len(frame.Stderr) > 128*1024 || (!frame.Done && frame.Error != "") {
			return fail("invalid authority frame")
		}
		total += len(frame.Stdout) + len(frame.Stderr)
		if total > bridgeStreamLimit {
			return fail("authority output exceeds protocol limit")
		}
		// Keep reading through the terminal frame without accumulating unbounded
		// tool results. Never silently claim a complete transcript.
		for _, v := range []struct {
			dst  *bytes.Buffer
			data []byte
		}{{&stdout, frame.Stdout}, {&stderr, frame.Stderr}} {
			remaining := claudeMCPOutputLimit - stdout.Len() - stderr.Len()
			n := min(remaining, len(v.data))
			if n > 0 {
				_, _ = v.dst.Write(v.data[:n])
			}
			if n < len(v.data) {
				result.Incomplete = true
			}
		}
		result.Incomplete = result.Incomplete || frame.Dropped
		if frame.Done {
			if frame.ExitCode < 0 || frame.ExitCode > 255 {
				return fail("invalid authority exit code")
			}
			result.Incomplete = result.Incomplete || !utf8.Valid(stdout.Bytes()) || !utf8.Valid(stderr.Bytes())
			result.Stdout, result.Stderr = stdout.String(), stderr.String()
			result.ExitCode, result.Error = frame.ExitCode, frame.Error
			if result.Incomplete && result.Error == "" {
				result.Error = "authority output incomplete"
			}
			return result
		}
	}
}

// RunClaudeAuthorityMCP exposes exactly one tool through stdio MCP.
// The helper receives only the private bridge socket and mount path, not
// Hub credentials. EOF or process cancellation tears down the active RPC.
func RunClaudeAuthorityMCP(ctx context.Context, socket, root string, input io.Reader, output io.Writer) error {
	if !filepath.IsAbs(socket) || !filepath.IsAbs(root) {
		return errors.New("explicit authority endpoint required")
	}
	lifetime, cancel := context.WithCancel(ctx)
	defer cancel()
	type record struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	messages := make(chan record, 8)
	readErr := make(chan error, 1)
	go func() {
		defer close(messages)
		defer cancel()
		scanner := bufio.NewScanner(input)
		scanner.Buffer(make([]byte, 4096), 256*1024)
		for scanner.Scan() {
			var r record
			if json.Unmarshal(scanner.Bytes(), &r) != nil || r.JSONRPC != "2.0" || r.Method == "" {
				readErr <- errors.New("invalid MCP request")
				return
			}
			select {
			case messages <- r:
			case <-lifetime.Done():
				return
			}
		}
		readErr <- scanner.Err()
	}()
	enc := json.NewEncoder(output)
	reply := func(id json.RawMessage, result any) error {
		return enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	fault := func(id json.RawMessage, code int, message string) error {
		return enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
	}
	type completion struct {
		id     json.RawMessage
		result claudeShellResult
	}
	finished := make(chan completion, 1)
	var activeID json.RawMessage
	var stopCall context.CancelFunc
	defer func() {
		if stopCall != nil {
			stopCall()
		}
	}()
	initialized, ready := false, false
	for {
		select {
		case <-lifetime.Done():
			select {
			case err := <-readErr:
				return err
			default:
				return lifetime.Err()
			}
		case done := <-finished:
			stopCall()
			stopCall = nil
			activeID = nil
			raw, err := json.Marshal(done.result)
			if err != nil {
				return err
			}
			if err = reply(done.id, map[string]any{"content": []any{map[string]any{"type": "text", "text": string(raw)}}, "isError": done.result.Error != "" || done.result.Incomplete || done.result.ExitCode != 0}); err != nil {
				return err
			}
		case r, ok := <-messages:
			if !ok {
				return nil
			}
			if r.Method == "notifications/cancelled" {
				var v struct{ RequestID json.RawMessage }
				if json.Unmarshal(r.Params, &v) == nil && stopCall != nil && bytes.Equal(v.RequestID, activeID) {
					stopCall()
				}
				continue
			}
			if r.Method == "notifications/initialized" {
				if initialized {
					ready = true
				}
				continue
			}
			if len(r.ID) == 0 || bytes.Equal(r.ID, []byte("null")) {
				continue
			}
			if r.ID[0] != '"' && (r.ID[0] < '0' || r.ID[0] > '9') && r.ID[0] != '-' {
				return errors.New("invalid MCP request identity")
			}
			switch r.Method {
			case "initialize":
				if initialized {
					return errors.New("duplicate MCP initialization")
				}
				var v struct{ ProtocolVersion string }
				if json.Unmarshal(r.Params, &v) != nil {
					return errors.New("invalid MCP initialization")
				}
				switch v.ProtocolVersion {
				case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
				default:
					return errors.New("unsupported MCP protocol")
				}
				if err := reply(r.ID, map[string]any{"protocolVersion": v.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": claudeMCPName, "version": "1.0.0"}}); err != nil {
					return err
				}
				initialized = true
			case "ping":
				if err := reply(r.ID, map[string]any{}); err != nil {
					return err
				}
			case "tools/list":
				if !ready {
					return errors.New("MCP not initialized")
				}
				schema := map[string]any{"type": "object", "additionalProperties": false, "required": []string{"command"}, "properties": map[string]any{"command": map[string]any{"type": "string", "maxLength": 32768}, "cwd": map[string]any{"type": "string", "description": "Relative authority workspace directory; defaults to root"}, "timeoutMs": map[string]any{"type": "integer", "minimum": 1, "maximum": 1800000}}}
				if err := reply(r.ID, map[string]any{"tools": []any{map[string]any{"name": "shell", "description": "Execute Bash on the actual workspace authority, with explicit human approval. Never runs locally. Use relative workspace paths.", "inputSchema": schema}}}); err != nil {
					return err
				}
			case "tools/call":
				if !ready {
					return errors.New("MCP not initialized")
				}
				var v struct {
					Name      string
					Arguments claudeShellInput
					Meta      json.RawMessage `json:"_meta,omitempty"`
				}
				if strictClaudeJSON(r.Params, &v) != nil || v.Name != "shell" {
					if err := fault(r.ID, -32602, "invalid authority tool request"); err != nil {
						return err
					}
					continue
				}
				if stopCall != nil {
					if err := fault(r.ID, -32000, "one authority command at a time"); err != nil {
						return err
					}
					continue
				}
				call, stop := context.WithCancel(lifetime)
				stopCall = stop
				activeID = r.ID
				go func(id json.RawMessage, in claudeShellInput) {
					result := claudeAuthorityShell(call, socket, root, in)
					select {
					case finished <- completion{id, result}:
					case <-lifetime.Done():
					}
				}(r.ID, v.Arguments)
			default:
				if err := fault(r.ID, -32601, "method not supported"); err != nil {
					return err
				}
			}
		}
	}
}
