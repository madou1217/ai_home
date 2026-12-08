package sshbridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/madou1217/ai_home/contracts/chatattachments"
	"github.com/madou1217/ai_home/internal/runtime/attachmentruntime"
)

// DefaultWatchInterval 是剪贴板监视的轮询间隔。
const DefaultWatchInterval = 1200 * time.Millisecond

// ParsedArgs 是 `aih ssh` 自己的选项与透传参数。
type ParsedArgs struct {
	SSHArgs        []string
	RemoteArgs     []string
	WindowsArgv    bool
	WatchClipboard bool
	ClipFrames     bool
	ClipTmux       bool
	MaxBytes       int
	ChunkSize      int
}

func parsePositiveInt(value string, fallback int) int {
	number, err := strconv.Atoi(value)
	if err != nil || number <= 0 {
		return fallback
	}
	return number
}

// ParseArgs 解析 `aih ssh` 参数；`--` 之后原样组成远端命令。
func ParseArgs(arguments []string) ParsedArgs {
	parsed := ParsedArgs{MaxBytes: DefaultMaxBytes, ChunkSize: DefaultChunkSize}
	afterSeparator := false
	for index := 0; index < len(arguments); index++ {
		token := arguments[index]
		if afterSeparator {
			parsed.RemoteArgs = append(parsed.RemoteArgs, token)
			continue
		}
		switch token {
		case "--":
			afterSeparator = true
		case "--windows-argv":
			parsed.WindowsArgv = true
		case "--clip-frames":
			parsed.ClipFrames = true
		case "--clip-tmux":
			parsed.ClipTmux = true
		case "--watch-clipboard", "--aih-watch-clipboard":
			parsed.WatchClipboard = true
		case "--no-watch-clipboard", "--aih-no-watch-clipboard":
			parsed.WatchClipboard = false
		case "--clip-max-bytes", "--aih-clip-max-bytes":
			if index+1 < len(arguments) {
				parsed.MaxBytes = parsePositiveInt(arguments[index+1], parsed.MaxBytes)
			}
			index++
		case "--clip-chunk-size", "--aih-clip-chunk-size":
			if index+1 < len(arguments) {
				parsed.ChunkSize = parsePositiveInt(arguments[index+1], parsed.ChunkSize)
			}
			index++
		default:
			parsed.SSHArgs = append(parsed.SSHArgs, token)
		}
	}
	return parsed
}

var safeRemoteArgPattern = regexp.MustCompile(`^[A-Za-z0-9_./:=@%+,-]+$`)

func shellQuoteRemoteArg(value string) string {
	if safeRemoteArgPattern.MatchString(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func isRemoteAIH(executable string, windows bool) bool {
	if windows {
		executable = strings.ReplaceAll(executable, "\\", "/")
		executable = strings.TrimSuffix(strings.ToLower(executable), ".exe")
	}
	name := path.Base(executable)
	return name == "aih" || name == "aih-go"
}

// BuildSpawnArgs 把远端命令合并成 ssh 的最后一个参数。
func BuildSpawnArgs(parsed ParsedArgs) []string {
	if len(parsed.RemoteArgs) == 0 {
		return append([]string{}, parsed.SSHArgs...)
	}
	remote := parsed.RemoteArgs
	sshArgs := append([]string{}, parsed.SSHArgs...)
	if parsed.ClipTmux || parsed.ClipFrames {
		sshArgs = append([]string{"-tt"}, sshArgs...)
	}
	if parsed.WindowsArgv {
		return append(sshArgs, windowsNativeCommand(parsed))
	}
	if parsed.ClipTmux {
		remote = append([]string{"env", "AIH_SSH_CLIPBOARD=tmux"}, remote...)
	} else if parsed.ClipFrames {
		// Explicit negotiated mode requires a remote PTY and bypasses only
		// this invocation's unverified tmux receive path.
		remote = append([]string{"env", "AIH_SSH_CLIPBOARD=frames", "AIH_NO_TMUX=1"}, remote...)
	}
	quoted := make([]string, 0, len(remote))
	for _, value := range remote {
		quoted = append(quoted, shellQuoteRemoteArg(value))
	}
	return append(sshArgs, strings.Join(quoted, " "))
}

// HelpText 是 `aih ssh --help` 的输出。
func HelpText() string {
	text := fmt.Sprintf(`
\x1b[36mAI Home SSH\x1b[0m - SSH wrapper with remote image paste bridge

\x1b[33mUsage:\x1b[0m
  aih ssh [ssh args...] -- aih <cli> [args...]
  aih ssh --windows-argv user@host -- git hash-object -- "C:\My Project\notes.txt"
  aih ssh --clip-frames user@host -- aih agy [args...]
  aih ssh --clip-tmux user@host -- aih agy [args...]
  aih ssh --clip-tmux user@host -- aih codex [args...]
  aih ssh --clip-tmux user@host -- aih claude [args...]
  aih ssh --clip-tmux user@host -- aih gemini [args...]
  aih ssh --clip-tmux user@host -- aih opencode [args...]
  aih ssh --clip-tmux user@host -- aih ss <session>
  aih ssh --watch-clipboard user@host -- aih claude

\x1b[33mImage Paste:\x1b[0m
  Press Alt+V or Ctrl+V in the wrapped SSH session. The client reads this machine's
  clipboard image, sends it through the SSH tty, caches it on the remote host,
  and injects the remote image file path into the active aih PTY.

\x1b[33mOptions:\x1b[0m
  --windows-argv          Pass literal arguments to a native Windows executable (requires Windows PowerShell)
  --clip-frames           Negotiated image paste for remote AGY/Codex/Claude/Gemini/OpenCode (direct PTY, no tmux, 10 MiB)
  --clip-tmux             Pane-bound image paste for persistent AGY/Codex/Claude/Gemini/OpenCode sessions (10 MiB)
  --watch-clipboard       Cache changed clipboard images while the SSH session is open
  --no-watch-clipboard    Disable clipboard watch
  --clip-max-bytes N      Max raw image bytes (default: %d)
  --clip-chunk-size N     Base64 chars per tty frame (default: %d)
`, DefaultMaxBytes, DefaultChunkSize)
	return strings.ReplaceAll(text, `\x1b`, "\x1b") + "\n"
}

func writeStatus(stream io.Writer, message string) {
	if stream == nil {
		return
	}
	_, _ = fmt.Fprintf(stream, "\r\n\x1b[33m[aih ssh]\x1b[0m %s\r\n", message)
}

// Run 执行一次包装后的 SSH 会话，返回进程退出码。
func Run(arguments []string, stdin *os.File, stdout, stderr io.Writer) int {
	return RunContext(context.Background(), arguments, stdin, stdout, stderr)
}

// RunContext 执行一次可取消的包装 SSH 会话，并在外层终端挂断或上下文取消时终止 ssh 子进程。
func RunContext(ctx context.Context, arguments []string, stdin *os.File, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	for _, argument := range arguments {
		if argument == "--" {
			break
		}
		if argument == "--help" || argument == "-h" {
			_, _ = fmt.Fprint(stdout, HelpText())
			return 0
		}
	}
	if len(arguments) == 0 {
		_, _ = fmt.Fprint(stdout, HelpText())
		return 0
	}
	parsed := ParseArgs(arguments)
	if parsed.WindowsArgv && (len(parsed.RemoteArgs) == 0 || parsed.RemoteArgs[0] == "") {
		_, _ = fmt.Fprintln(stderr, "[aih ssh] --windows-argv requires -- followed by a Windows executable and its arguments")
		return 1
	}
	if len(parsed.SSHArgs) == 0 {
		_, _ = fmt.Fprintln(stderr, "\x1b[31m[aih ssh]\x1b[0m missing ssh target or arguments.")
		_, _ = fmt.Fprint(stderr, HelpText())
		return 1
	}

	stdinIsTTY := stdin != nil && term.IsTerminal(int(stdin.Fd()))
	interactive := stdinIsTTY && isTerminalWriter(stdout)
	var ready *frameReadyWriter
	if parsed.ClipFrames || parsed.ClipTmux {
		validRemote := len(parsed.RemoteArgs) >= 2 && isRemoteAIH(parsed.RemoteArgs[0], parsed.WindowsArgv)
		validProvider := validRemote && (SupportsNegotiatedProvider(parsed.RemoteArgs[1]) || (parsed.ClipTmux && parsed.RemoteArgs[1] == "ss" && len(parsed.RemoteArgs) >= 3))
		if !interactive || !validProvider || parsed.WatchClipboard || (parsed.ClipFrames && parsed.ClipTmux) {
			_, _ = fmt.Fprintln(stderr, "[aih ssh] negotiated clipboard requires an interactive remote aih agy/codex/claude/gemini/opencode (or --clip-tmux with aih ss <session>) without clipboard watch")
			return 1
		}
		for _, arg := range parsed.SSHArgs {
			if arg == "-T" {
				_, _ = fmt.Fprintln(stderr, "[aih ssh] negotiated clipboard requires a remote PTY")
				return 1
			}
		}
		if parsed.MaxBytes > chatattachments.MaxImageBytes {
			parsed.MaxBytes = chatattachments.MaxImageBytes
		}
		ready = newFrameReadyWriter(stdout)
		ready.onReady = func() { writeStatus(stderr, "remote attachment transport ready") }
	}
	spawnArgs := BuildSpawnArgs(parsed)
	// Windows OpenSSH may invoke the command through cmd.exe, whose
	// expanded command line is limited to 8191 characters. The encoded
	// command is ASCII, so its byte length is also its character count.
	if parsed.WindowsArgv && len(spawnArgs[len(spawnArgs)-1]) > 8191 {
		_, _ = fmt.Fprintln(stderr, "[aih ssh] encoded Windows command exceeds 8191 characters; pass bulk data on stdin or in a file")
		return 1
	}
	child := exec.Command("ssh", spawnArgs...)
	child.Env = os.Environ()
	child.Stdin = nil
	child.Stdout = stdout
	if ready != nil {
		child.Stdout = ready
	}
	child.Stderr = stderr
	childInput, err := child.StdinPipe()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "\x1b[31m[aih ssh]\x1b[0m failed to start ssh: %v\n", err)
		return 1
	}
	if ctx.Err() != nil {
		return 130
	}
	if err := child.Start(); err != nil {
		_, _ = fmt.Fprintf(stderr, "\x1b[31m[aih ssh]\x1b[0m failed to start ssh: %v\n", err)
		return 1
	}

	waitDone := make(chan struct{})
	var terminateOnce sync.Once
	terminateChild := func() {
		terminateOnce.Do(func() {
			_ = childInput.Close()
			if child.Process == nil {
				return
			}
			if err := child.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
				_ = child.Process.Kill()
				return
			}
			select {
			case <-waitDone:
			case <-time.After(1500 * time.Millisecond):
				_ = child.Process.Kill()
			}
		})
	}
	go func() {
		select {
		case <-ctx.Done():
			terminateChild()
		case <-waitDone:
		}
	}()

	var previousState *term.State
	if interactive {
		if state, stateErr := term.MakeRaw(int(stdin.Fd())); stateErr == nil {
			previousState = state
		}
	}
	cleanup := func() {
		if previousState != nil {
			_ = term.Restore(int(stdin.Fd()), previousState)
		}
	}
	defer cleanup()

	var writeMutex sync.Mutex
	writeFrames := func(action string, image Image) (EncodedFrames, error) {
		encoded, err := EncodeClipboardImageFrames(image, action, parsed.MaxBytes, parsed.ChunkSize)
		if err != nil {
			return EncodedFrames{}, err
		}
		writeMutex.Lock()
		defer writeMutex.Unlock()
		for _, frame := range encoded.Frames {
			if _, err := io.WriteString(childInput, frame); err != nil {
				return EncodedFrames{}, err
			}
		}
		return encoded, nil
	}

	stopWatch := make(chan struct{})
	var watchOnce sync.Once
	stopWatching := func() { watchOnce.Do(func() { close(stopWatch) }) }
	defer stopWatching()

	sendClipboard := func(action, skipSHA string) (Image, bool, error) {
		image, found, err := ReadClipboardImage(parsed.MaxBytes)
		if err != nil || !found {
			return Image{}, false, err
		}
		if skipSHA != "" && image.SHA256 == skipSHA {
			return image, false, nil
		}
		if _, err := writeFrames(action, image); err != nil {
			return image, false, err
		}
		return image, true, nil
	}

	if interactive {
		go func() {
			buffer := make([]byte, 32*1024)
			var gestures attachmentruntime.PasteGestureTracker
			for {
				count, readErr := stdin.Read(buffer)
				if count > 0 {
					chunk := buffer[:count]
					paste := IsAltVClipboardTrigger(chunk) || IsCtrlVClipboardTrigger(chunk)
					if ready != nil {
						paste = gestures.Observe(chunk, true) && ready.Ready()
					}
					if paste {
						image, sent, sendErr := sendClipboard("paste", "")
						if sendErr != nil {
							writeStatus(stderr, "image paste failed: "+sendErr.Error())
							continue
						}
						if sent {
							writeStatus(stderr, fmt.Sprintf("sent clipboard image (%d bytes)", image.Bytes))
							continue
						}
						if ready == nil {
							writeStatus(stderr, "clipboard image unavailable on the SSH client")
							continue
						}
						// No image in negotiated mode: preserve the original
						// terminal gesture instead of swallowing native input.
					}
					writeMutex.Lock()
					_, _ = childInput.Write(chunk)
					writeMutex.Unlock()
				}
				if readErr != nil {
					_ = childInput.Close()
					select {
					case <-waitDone:
					case <-time.After(300 * time.Millisecond):
						terminateChild()
					}
					return
				}
			}
		}()
	} else if stdin != nil {
		go func() {
			_, _ = io.Copy(childInput, stdin)
			_ = childInput.Close()
			if stdinIsTTY {
				select {
				case <-waitDone:
				case <-time.After(300 * time.Millisecond):
					terminateChild()
				}
			}
		}()
	}

	if parsed.WatchClipboard && interactive {
		go func() {
			ticker := time.NewTicker(DefaultWatchInterval)
			defer ticker.Stop()
			lastSHA := ""
			for {
				select {
				case <-stopWatch:
					return
				case <-ticker.C:
					image, sent, err := sendClipboard("cache", lastSHA)
					if err == nil && image.SHA256 != "" {
						lastSHA = image.SHA256
					}
					_ = sent
				}
			}
		}()
	}

	waitErr := child.Wait()
	close(waitDone)
	if ready != nil {
		_ = ready.Flush()
	}
	stopWatching()
	if interactive && previousState != nil {
		_ = term.Restore(int(stdin.Fd()), previousState)
		previousState = nil
	}
	if waitErr == nil {
		return 0
	}
	var exitError *exec.ExitError
	if errors.As(waitErr, &exitError) {
		if exitError.ExitCode() >= 0 {
			return exitError.ExitCode()
		}
		return 128
	}
	_, _ = fmt.Fprintf(stderr, "\x1b[31m[aih ssh]\x1b[0m ssh exited: %v\n", waitErr)
	return 1
}

func isTerminalWriter(writer io.Writer) bool {
	file, ok := writer.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}
