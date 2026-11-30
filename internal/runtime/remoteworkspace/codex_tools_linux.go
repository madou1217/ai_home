//go:build linux

package remoteworkspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const codexFileLimit = 256 * 1024

// authorityToolHost owns the real mount and the shared command broker.
// A trusted adapter serializes calls and closes the root after dispatch
// has quiesced. There is no provider-specific filesystem copy.
type authorityToolHost struct {
	root  string
	files *os.Root
	host  *AuthorityTerminalHost
}

func codexDynamicTools() []map[string]any {
	str := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	def := func(name, description string, properties map[string]any, required ...string) map[string]any {
		return map[string]any{"type": "function", "name": name, "description": description, "deferLoading": false, "inputSchema": map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}}
	}
	return []map[string]any{
		def("read_file", "Read a UTF-8 file on the real authority mount (up to 256 KiB), returning text and SHA-256.", map[string]any{"path": str("Workspace-relative file path")}, "path"),
		def("list_directory", "List up to 256 entries of a directory on the real authority mount.", map[string]any{"path": str("Workspace-relative directory; . is the root")}, "path"),
		def("create_file", "Exclusively create a UTF-8 file on the authority mount; fails if the name already exists.", map[string]any{"path": str("Workspace-relative file path"), "content": str("Complete UTF-8 content, up to 256 KiB")}, "path", "content"),
		def("replace_file", "Replace a small UTF-8 file through a pinned write descriptor only if its current SHA-256 matches read_file. Not an atomic whole-file exchange.", map[string]any{"path": str("Workspace-relative file path"), "expectedSha256": str("Exact previous read_file SHA-256"), "content": str("Complete replacement UTF-8 content, up to 256 KiB")}, "path", "expectedSha256", "content"),
		def("run_command", "Run Bash on the actual workspace authority. Each launch requires exact human approval. Never runs a local shell.", map[string]any{"command": str("Bash command using workspace-relative paths"), "cwd": str("Relative authority cwd; defaults to ."), "timeoutMs": map[string]any{"type": "integer", "minimum": 1, "maximum": 1800000}}, "command"),
	}
}
func codexToolAllowed(name string) bool {
	switch name {
	case "read_file", "list_directory", "create_file", "replace_file", "run_command":
		return true
	}
	return false
}

type codexToolResult struct {
	Success bool
	Text    string
	Fatal   error
}

func codexResult(value any, success bool) codexToolResult {
	b, err := json.Marshal(value)
	if err != nil {
		return codexToolResult{Fatal: err}
	}
	return codexToolResult{Success: success, Text: string(b)}
}
func codexToolError(message string) codexToolResult {
	return codexResult(map[string]string{"error": message}, false)
}
func validCodexPath(name string, allowRoot bool) bool {
	return len(name) <= 4096 && fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00") && (allowRoot || name != ".")
}
func codexReadSmall(f *os.File) ([]byte, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > codexFileLimit {
		return nil, errors.New("regular file at most 256 KiB required")
	}
	data, err := io.ReadAll(io.LimitReader(f, codexFileLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > codexFileLimit || !utf8.Valid(data) {
		return nil, errors.New("bounded UTF-8 file required")
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) || int64(len(data)) != after.Size() {
		return nil, errors.New("file changed while reading")
	}
	return data, nil
}
func codexDigest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func (s *authorityToolHost) tool(ctx context.Context, name string, raw json.RawMessage) codexToolResult {
	if ctx.Err() != nil {
		return codexToolResult{Fatal: ctx.Err()}
	}
	if name == "run_command" {
		var in claudeShellInput
		if strictClaudeJSON(raw, &in) != nil {
			return codexToolError("invalid command arguments")
		}
		return s.shell(ctx, in)
	}
	var pathOnly struct{ Path string }
	switch name {
	case "read_file", "list_directory":
		if strictClaudeJSON(raw, &pathOnly) != nil || !validCodexPath(pathOnly.Path, name == "list_directory") {
			return codexToolError("invalid workspace-relative path")
		}
		if name == "list_directory" {
			f, err := s.files.OpenFile(pathOnly.Path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
			if err != nil {
				return codexToolError("directory unavailable")
			}
			defer f.Close()
			entries, err := f.ReadDir(257)
			if err != nil && !errors.Is(err, io.EOF) {
				return codexToolError("directory listing failed")
			}
			type entry struct{ Name, Kind string }
			out := make([]entry, 0, min(len(entries), 256))
			for _, e := range entries[:min(len(entries), 256)] {
				kind := "other"
				if e.IsDir() {
					kind = "directory"
				} else if e.Type().IsRegular() {
					kind = "file"
				} else if e.Type()&os.ModeSymlink != 0 {
					kind = "symlink"
				}
				out = append(out, entry{e.Name(), kind})
			}
			return codexResult(map[string]any{"entries": out, "truncated": len(entries) > 256}, true)
		}
		f, err := s.files.OpenFile(pathOnly.Path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return codexToolError("file unavailable")
		}
		defer f.Close()
		data, err := codexReadSmall(f)
		if err != nil {
			return codexToolError(err.Error())
		}
		return codexResult(map[string]any{"content": string(data), "sha256": codexDigest(data)}, true)
	case "create_file", "replace_file":
		var in struct {
			Path           string
			Content        *string
			ExpectedSHA256 string
		}
		if strictClaudeJSON(raw, &in) != nil || !validCodexPath(in.Path, false) || in.Content == nil || len(*in.Content) > codexFileLimit || !utf8.ValidString(*in.Content) {
			return codexToolError("invalid file arguments")
		}
		if name == "create_file" && in.ExpectedSHA256 != "" {
			return codexToolError("create_file does not accept a prior hash")
		}
		if name == "replace_file" && (len(in.ExpectedSHA256) != 64 || strings.ToLower(in.ExpectedSHA256) != in.ExpectedSHA256) {
			return codexToolError("exact prior SHA-256 required")
		}
		if name == "replace_file" {
			if _, err := hex.DecodeString(in.ExpectedSHA256); err != nil {
				return codexToolError("invalid SHA-256")
			}
		}
		flags := os.O_RDWR | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
		if name == "create_file" {
			flags |= os.O_CREATE | os.O_EXCL
		}
		f, err := s.files.OpenFile(in.Path, flags, 0600)
		if err != nil {
			// FUSE Create may commit the directory entry before opening
			// its writer. Never classify an unknown create error as safe
			// to retry. EEXIST is a rejected exclusive create.
			if name == "create_file" && !errors.Is(err, os.ErrExist) {
				return codexToolResult{Fatal: errors.New("exclusive creation outcome unconfirmed; inspect authority before retry")}
			}
			return codexToolError("file open or exclusive create rejected")
		}
		defer f.Close()
		data := []byte(*in.Content)
		if name == "replace_file" {
			old, err := codexReadSmall(f)
			if err != nil || codexDigest(old) != in.ExpectedSHA256 {
				return codexToolError("file version differs or could not be read")
			}
			if bytes.Equal(old, data) {
				return codexResult(map[string]any{"sha256": codexDigest(data), "unchanged": true}, true)
			}
		}
		// From creation/write onward, any error is potentially a partial
		// mutation. Stop the adapter; never silently retry or delete evidence.
		uncertain := func() codexToolResult {
			return codexToolResult{Fatal: errors.New("file mutation incomplete or unconfirmed; inspect authority before continuing")}
		}
		if ctx.Err() != nil {
			return uncertain()
		}
		n, err := f.WriteAt(data, 0)
		if err != nil || n != len(data) {
			return uncertain()
		}
		info, err := f.Stat()
		if err != nil {
			return uncertain()
		}
		if info.Size() != int64(len(data)) {
			if err = f.Truncate(int64(len(data))); err != nil {
				return uncertain()
			}
		}
		if err = f.Sync(); err != nil {
			return uncertain()
		}
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return uncertain()
		}
		actual, err := codexReadSmall(f)
		if err != nil || !bytes.Equal(actual, data) {
			return uncertain()
		}
		pinned, err := f.Stat()
		if err != nil {
			return uncertain()
		}
		if err = f.Close(); err != nil {
			return uncertain()
		}
		// Recheck the pathname against the pinned descriptor after close;
		// this is detection, not an atomic namespace CAS.
		current, err := s.files.Lstat(in.Path)
		if err != nil || !os.SameFile(pinned, current) || pinned.Size() != current.Size() || !pinned.ModTime().Equal(current.ModTime()) {
			return uncertain()
		}
		return codexResult(map[string]any{"sha256": codexDigest(data), "bytes": len(data)}, true)
	default:
		return codexToolResult{Fatal: errors.New("unadmitted Codex dynamic tool")}
	}
}
func (s *authorityToolHost) shell(ctx context.Context, in claudeShellInput) (result codexToolResult) {
	if len(in.Command) > 32*1024 || strings.TrimSpace(in.Command) == "" || strings.ContainsRune(in.Command, 0) || strings.Contains(in.Command, s.root) {
		return codexToolError("invalid authority command")
	}
	if in.Cwd == "" {
		in.Cwd = "."
	}
	if !validCodexPath(in.Cwd, true) {
		return codexToolError("workspace-relative cwd required")
	}
	if in.TimeoutMS == 0 {
		in.TimeoutMS = 120000
	}
	if in.TimeoutMS < 1 || in.TimeoutMS > 1800000 {
		return codexToolError("invalid timeout")
	}
	id, err := s.host.Start(ctx, ExecSpec{Target: TargetAuthority, Cwd: filepath.Join(s.root, in.Cwd), Executable: "bash", Args: []string{"-c", in.Command}, TimeoutMS: in.TimeoutMS}, nil)
	if err != nil {
		// A failed start can retain an unresolved ownership receipt.
		// Only explicit approval denial is a recoverable tool rejection.
		if p.ErrorCode(err) == p.CodeApprovalDenied {
			s.host.mu.Lock()
			clean := len(s.host.pending) == 0 && !s.host.ownershipFailed
			s.host.mu.Unlock()
			if clean {
				return codexToolError("authority command denied")
			}
		}
		return codexToolResult{Fatal: errors.New("authority launch failed or unconfirmed (" + p.ErrorCode(err) + ")")}
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		if err := s.host.Release(cleanup, id); err != nil {
			result = codexToolResult{Fatal: errors.New("authority command termination or ownership release unconfirmed")}
		}
	}()
	var stdout, stderr bytes.Buffer
	total := 0
	lost := false
	done := false
	var exit int64
	var signal string
	err = s.host.Stream(ctx, id, func(f JobFrame) error {
		total += len(f.Stdout) + len(f.Stderr)
		if total > bridgeStreamLimit {
			return errors.New("authority output exceeds stream limit")
		}
		for _, v := range []struct {
			dst  *bytes.Buffer
			data []byte
		}{{&stdout, f.Stdout}, {&stderr, f.Stderr}} {
			n := min(len(v.data), codexFileLimit-stdout.Len()-stderr.Len())
			if n > 0 {
				_, _ = v.dst.Write(v.data[:n])
			}
			lost = lost || n < len(v.data)
		}
		lost = lost || f.Dropped
		if f.Done {
			done = true
			exit = f.ExitCode
			signal = f.Signal
		}
		return nil
	})
	if err != nil || !done {
		return codexToolResult{Fatal: errors.New("authority command stream ended without final proof")}
	}
	lost = lost || !utf8.Valid(stdout.Bytes()) || !utf8.Valid(stderr.Bytes())
	return codexResult(map[string]any{"stdout": stdout.String(), "stderr": stderr.String(), "exitCode": exit, "signal": signal, "incomplete": lost}, exit == 0 && signal == "" && !lost)
}
