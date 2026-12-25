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

func claudeReceiptRank(status string) int {
	switch status {
	case ReceiptAccepted:
		return 4
	case ReceiptSteered:
		return 3
	case ReceiptHeld:
		return 2
	case ReceiptUnconfirmed:
		return 1
	default:
		return 0
	}
}

func claudeStatusDetail(status string) string {
	switch status {
	case ReceiptSteered:
		return "目标会话运行中，已吸收插话并进入当前轮次"
	case ReceiptHeld:
		return "目标会话暂忙，已进入 Claude 队列等待执行"
	case ReceiptUnconfirmed:
		return "消息已写入 Claude UDS，暂未观察到会话记录落盘，可刷新继续追踪"
	default:
		return ""
	}
}

func classifyClaudeJSONLLine(line []byte, sessionID, msgID string) string {
	if msgID == "" || !strings.Contains(string(line), msgID) {
		return ""
	}
	var rec struct {
		Type       string `json:"type"`
		Operation  string `json:"operation"`
		Reason     string `json:"reason"`
		Session    string `json:"sessionId"`
		Content    string `json:"content"`
		Attachment struct {
			Type string `json:"type"`
		} `json:"attachment"`
		Origin struct {
			Kind string `json:"kind"`
			Body string `json:"body"`
		} `json:"origin"`
	}
	if json.Unmarshal(line, &rec) != nil {
		return ""
	}
	if rec.Session != "" && sessionID != "" && rec.Session != sessionID {
		return ""
	}
	if rec.Type == "user" {
		if rec.Origin.Kind == "peer" && strings.Contains(rec.Origin.Body, msgID) {
			return ReceiptAccepted
		}
		return ReceiptAccepted
	}
	if (rec.Type == "attachment" && rec.Attachment.Type == "queued_command") ||
		(rec.Type == "queue-operation" && rec.Operation == "remove" && rec.Reason == "absorbed_mid_turn") {
		return ReceiptSteered
	}
	if (rec.Type == "queue-operation" && (rec.Operation == "enqueue" || rec.Operation == "")) ||
		(rec.Type == "system" && strings.HasPrefix(rec.Content, "Held peer message")) {
		return ReceiptHeld
	}
	return ""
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
	best := ""
	for consumed < claudeMaxReceiptBytes {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			break
		}
		consumed += len(line)
		p.offset += int64(len(line))
		if next := classifyClaudeJSONLLine(line, p.sessionID, p.msgID); claudeReceiptRank(next) > claudeReceiptRank(best) {
			best = next
		}
	}
	return best
}

func inspectClaudeDeliveries(ep Endpoint, msgIDs []string) map[string]string {
	if ep.configDir == "" || strings.TrimSpace(ep.TargetID) == "" || len(msgIDs) == 0 {
		return nil
	}
	probe := &claudeReceiptProbe{sessionID: strings.TrimSpace(ep.TargetID)}
	if !probe.discover(ep.configDir) {
		return nil
	}
	f, err := os.Open(probe.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	const tailLimit int64 = 2 << 20
	offset := int64(0)
	if info.Size() > tailLimit {
		offset = info.Size() - tailLimit
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil
	}
	reader := bufio.NewReaderSize(io.LimitReader(f, tailLimit), 64<<10)
	if offset > 0 {
		// Discard partial first line when seeking into the middle of the JSONL.
		if _, err := reader.ReadBytes('\n'); err != nil {
			return nil
		}
	}
	results := make(map[string]string, len(msgIDs))
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			for _, id := range msgIDs {
				if next := classifyClaudeJSONLLine(line, probe.sessionID, id); claudeReceiptRank(next) > claudeReceiptRank(results[id]) {
					results[id] = next
				}
			}
		}
		if err != nil {
			break
		}
	}
	if len(results) == 0 {
		return nil
	}
	return results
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
	detail := claudeStatusDetail(status)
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
