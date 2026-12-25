package sessionprotocol

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/platform"
)

const (
	claudeProbeTimeout    = 250 * time.Millisecond
	claudeDialTimeout     = 5 * time.Second
	claudeFlushWait       = 150 * time.Millisecond
	claudeReceiptWait     = 2000 * time.Millisecond
	claudeReceiptInterval = 40 * time.Millisecond
	claudeMaxReceiptBytes = 2 << 20
)

var (
	claudeTokenPattern = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)
	claudeAttrSanitize = regexp.MustCompile(`["<>]`)
)

type claudeSessionRecord struct {
	PID          int      `json:"pid"`
	SessionID    string   `json:"sessionId"`
	Name         string   `json:"name"`
	CWD          string   `json:"cwd"`
	Tmux         string   `json:"tmux"`
	SocketPath   string   `json:"messagingSocketPath"`
	PeerProtocol int      `json:"peerProtocol"`
	PeerFeatures []string `json:"peerFeatures"`
	Status       string   `json:"status"`
	Version      string   `json:"version"`
	configDir    string
}

func claudeConfigDirs(aiHomeDir, hostHomeDir string) []string {
	var dirs []string
	seen := make(map[string]struct{})
	push := func(dir string) {
		trimmed := strings.TrimSpace(dir)
		if trimmed == "" {
			return
		}
		if _, ok := seen[trimmed]; ok {
			return
		}
		seen[trimmed] = struct{}{}
		dirs = append(dirs, trimmed)
	}
	push(os.Getenv("CLAUDE_CONFIG_DIR"))
	host := strings.TrimSpace(hostHomeDir)
	if host == "" {
		if home, err := os.UserHomeDir(); err == nil {
			host = home
		}
	}
	if host != "" {
		push(filepath.Join(host, providerroot.ConfigDir("claude")))
	}
	aiHome := strings.TrimSpace(aiHomeDir)
	if aiHome != "" {
		for _, rootName := range []string{"auth-projections", "login"} {
			claudeRoot := filepath.Join(aiHome, "run", rootName, "claude")
			entries, err := os.ReadDir(claudeRoot)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				push(filepath.Join(claudeRoot, entry.Name(), providerroot.ConfigDir("claude")))
			}
		}
	}
	return dirs
}

func listClaudeUDSEndpoints(aiHomeDir, hostHomeDir string) []claudeSessionRecord {
	var out []claudeSessionRecord
	for _, dir := range claudeConfigDirs(aiHomeDir, hostHomeDir) {
		sessionsDir := filepath.Join(dir, "sessions")
		entries, err := os.ReadDir(sessionsDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".json") {
				continue
			}
			stem := strings.TrimSuffix(name, ".json")
			if _, err := strconv.Atoi(stem); err != nil {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(sessionsDir, name))
			if err != nil {
				continue
			}
			var rec claudeSessionRecord
			if json.Unmarshal(raw, &rec) != nil {
				continue
			}
			if rec.PID <= 0 || rec.PeerProtocol < 1 || strings.TrimSpace(rec.SocketPath) == "" {
				continue
			}
			if !platform.ProcessAlive(rec.PID) {
				continue
			}
			info, err := os.Stat(rec.SocketPath)
			if err != nil || info.Mode()&os.ModeSocket == 0 {
				continue
			}
			rec.configDir = dir
			out = append(out, rec)
		}
	}
	return out
}

func probeUnixSocket(ctx context.Context, socketPath string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, claudeProbeTimeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(probeCtx, "unix", socketPath)
	if err != nil {
		return strings.Contains(strings.ToLower(err.Error()), "resource temporarily unavailable")
	}
	_ = conn.Close()
	return true
}

func matchClaudeRow(ctx context.Context, row persistent.SessionRow, records []claudeSessionRecord, descendants map[int]bool) (*Endpoint, bool) {
	if len(records) == 0 || !strings.EqualFold(strings.TrimSpace(row.Provider), "claude") {
		return nil, false
	}
	targetKey := persistent.NativeSessionKey(row)
	if targetKey == "" {
		return nil, false
	}
	var matched *claudeSessionRecord
	for i := range records {
		rec := &records[i]
		tmuxMatch := row.Name != "" && strings.HasPrefix(rec.Tmux, row.Name+":")
		nativeMatch := row.NativeID != "" && rec.SessionID != "" && rec.SessionID == row.NativeID
		if !tmuxMatch && !nativeMatch {
			continue
		}
		if row.PanePID > 0 && len(descendants) > 0 && !descendants[rec.PID] {
			continue
		}
		matched = rec
		if tmuxMatch {
			break
		}
	}
	if matched == nil || !probeUnixSocket(ctx, matched.SocketPath) {
		return nil, false
	}
	state := strings.ToLower(strings.TrimSpace(matched.Status))
	switch state {
	case "busy", "running":
		state = "working"
	case "":
		state = "idle"
	}
	return &Endpoint{
		CapabilityView: CapabilityView{
			Protocol:      ProtocolClaudeUDS,
			Label:         "Claude UDS",
			TargetKey:     targetKey,
			TargetID:      strings.TrimSpace(matched.SessionID),
			State:         state,
			SupportsSteer: true,
			Features:      append([]string(nil), matched.PeerFeatures...),
		},
		pid:        matched.PID,
		socketPath: matched.SocketPath,
		configDir:  matched.configDir,
	}, true
}

func readClaudePeerToken(ep Endpoint) (string, error) {
	sum := sha256.Sum256([]byte(ep.socketPath))
	keyFile := fmt.Sprintf("%d.%s.key", ep.pid, hex.EncodeToString(sum[:]))
	raw, err := os.ReadFile(filepath.Join(ep.configDir, "sessions", keyFile))
	if err != nil {
		return "", fmt.Errorf("%w: missing claude peer token", ErrProtocolFailed)
	}
	var parsed struct {
		PeerToken string `json:"peerToken"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("%w: invalid claude peer token", ErrProtocolFailed)
	}
	token := strings.TrimSpace(parsed.PeerToken)
	if !claudeTokenPattern.MatchString(token) {
		return "", fmt.Errorf("%w: malformed claude peer token", ErrProtocolFailed)
	}
	return token, nil
}

type claudeReceiptProbe struct {
	path      string
	offset    int64
	sessionID string
	msgID     string
}

func newClaudeReceiptProbe(ep Endpoint, msgID string) *claudeReceiptProbe {
	probe := &claudeReceiptProbe{
		sessionID: strings.TrimSpace(ep.TargetID),
		msgID:     msgID,
	}
	if ep.configDir == "" || probe.sessionID == "" {
		return probe
	}
	if probe.discover(ep.configDir) {
		if info, err := os.Stat(probe.path); err == nil {
			probe.offset = info.Size()
		}
	}
	return probe
}

func (p *claudeReceiptProbe) discover(configDir string) bool {
	matches, _ := filepath.Glob(filepath.Join(configDir, "projects", "*", p.sessionID+".jsonl"))
	if len(matches) != 1 {
		return false
	}
	info, err := os.Lstat(matches[0])
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	p.path = matches[0]
	return true
}

func (p *claudeReceiptProbe) pollOnce(configDir string) string {
	if p.path == "" && !p.discover(configDir) {
		return ""
	}
	f, err := os.Open(p.path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if _, err := f.Seek(p.offset, io.SeekStart); err != nil {
		return ""
	}
	reader := bufio.NewReaderSize(io.LimitReader(f, claudeMaxReceiptBytes), 64<<10)
	consumed := 0
	for consumed < claudeMaxReceiptBytes {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			break
		}
		consumed += len(line)
		p.offset += int64(len(line))
		rawLine := string(line)
		if !strings.Contains(rawLine, p.msgID) {
			continue
		}
		var rec struct {
			Type    string `json:"type"`
			Session string `json:"sessionId"`
			Content string `json:"content"`
			Origin  struct {
				Kind string `json:"kind"`
				Body string `json:"body"`
			} `json:"origin"`
		}
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		if rec.Session != "" && p.sessionID != "" && rec.Session != p.sessionID {
			continue
		}
		if rec.Type == "user" {
			if rec.Origin.Kind == "peer" && strings.Contains(rec.Origin.Body, p.msgID) {
				return ReceiptAccepted
			}
			return ReceiptAccepted
		}
		if rec.Type == "system" && strings.HasPrefix(rec.Content, "Held peer message") {
			return ReceiptHeld
		}
	}
	return ""
}

func (p *claudeReceiptProbe) wait(ctx context.Context, configDir string) string {
	if configDir == "" || p.sessionID == "" {
		return ReceiptUnconfirmed
	}
	obsCtx, cancel := context.WithTimeout(ctx, claudeReceiptWait)
	defer cancel()
	for {
		if status := p.pollOnce(configDir); status != "" {
			return status
		}
		timer := time.NewTimer(claudeReceiptInterval)
		select {
		case <-obsCtx.Done():
			timer.Stop()
			return ReceiptUnconfirmed
		case <-timer.C:
		}
	}
}

func sendClaudeUDS(ctx context.Context, ep Endpoint, req SendRequest) (SendReceipt, error) {
	if !platform.ProcessAlive(ep.pid) {
		return SendReceipt{}, fmt.Errorf("%w: claude process exited", ErrSessionNotFound)
	}
	token, err := readClaudePeerToken(ep)
	if err != nil {
		return SendReceipt{}, err
	}
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return SendReceipt{}, fmt.Errorf("%w: %v", ErrProtocolFailed, err)
	}
	msgID := "aih-cc-" + hex.EncodeToString(rnd[:])
	from := strings.TrimSpace(req.From)
	if from == "" {
		from = "webui"
	}
	safeFrom := claudeAttrSanitize.ReplaceAllString(from, "")
	envelope := fmt.Sprintf("<cross-session-message from=\"%s\" msg-id=\"%s\">\n%s\n</cross-session-message>", safeFrom, msgID, req.Body)

	authFrame, err := json.Marshal(map[string]string{
		"type":  "auth",
		"token": token,
	})
	if err != nil {
		return SendReceipt{}, err
	}
	controlFrame, err := json.Marshal(map[string]any{
		"msgV":   1,
		"msg_id": msgID,
		"type":   "user",
		"message": map[string]string{
			"role":    "user",
			"content": envelope,
		},
		"priority": "next",
		"from":     safeFrom,
	})
	if err != nil {
		return SendReceipt{}, err
	}

	probe := newClaudeReceiptProbe(ep, msgID)

	dialCtx, cancel := context.WithTimeout(ctx, claudeDialTimeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(dialCtx, "unix", ep.socketPath)
	if err != nil {
		return SendReceipt{}, fmt.Errorf("%w: dial claude uds: %v", ErrProtocolFailed, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(claudeDialTimeout))

	wire := make([]byte, 0, len(authFrame)+len(controlFrame)+2)
	wire = append(wire, authFrame...)
	wire = append(wire, '\n')
	wire = append(wire, controlFrame...)
	wire = append(wire, '\n')
	if _, err := conn.Write(wire); err != nil {
		return SendReceipt{}, fmt.Errorf("%w: write claude uds: %v", ErrProtocolFailed, err)
	}

	flushTimer := time.NewTimer(claudeFlushWait)
	select {
	case <-ctx.Done():
		flushTimer.Stop()
		return SendReceipt{}, ctx.Err()
	case <-flushTimer.C:
	}
	_ = conn.Close()

	status := probe.wait(ctx, ep.configDir)
	detail := ""
	if status == ReceiptUnconfirmed {
		detail = "协议帧已写入 Claude UDS，但暂未观察到会话记录落盘，请核对目标窗口"
	} else if status == ReceiptHeld {
		detail = "目标会话暂忙，Claude 已将消息放入 held 队列等待本轮结束"
	}
	return SendReceipt{
		OK:                true,
		Protocol:          ProtocolClaudeUDS,
		ReceiptStatus:     status,
		ProtocolMessageID: msgID,
		TargetSessionID:   ep.TargetID,
		SentAt:            time.Now().UTC().Format(time.RFC3339Nano),
		Detail:            detail,
	}, nil
}
