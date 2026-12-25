package nativeterminal

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	ticketPrefix = "launch-"
	ticketMaxAge = 10 * time.Minute
)

// LaunchOptions carries narrow, one-shot launch environment overrides that would
// otherwise be dropped across macOS osascript or bloat the visible shell command.
type LaunchOptions struct {
	Env          []string `json:"env,omitempty"`
	UnsetEnv     []string `json:"unsetEnv,omitempty"`
	FallbackPath string   `json:"fallbackPath,omitempty"`
}

type launchTicket struct {
	Spec         Spec     `json:"spec"`
	Env          []string `json:"env,omitempty"`
	UnsetEnv     []string `json:"unsetEnv,omitempty"`
	FallbackPath string   `json:"fallbackPath,omitempty"`
	CreatedAt    int64    `json:"createdAt"`
}

// PrepareLaunch validates spec and persists a private one-shot launch ticket
// under <home>/run/native-terminal-launches/launch-<id>.json.
func PrepareLaunch(home string, spec Spec, opts LaunchOptions) (string, error) {
	home = strings.TrimSpace(home)
	if home == "" {
		return "", ErrInvalid
	}
	absHome, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	if spec.IdentityProvider == "" {
		spec.IdentityProvider = spec.Provider
	}
	if err = validateSpec(spec); err != nil {
		return "", err
	}
	dir := filepath.Join(absHome, "run", "native-terminal-launches")
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	pruneExpiredTickets(dir, time.Now())
	id, err := token()
	if err != nil {
		return "", err
	}
	ticket := launchTicket{
		Spec:         spec,
		Env:          append([]string(nil), opts.Env...),
		UnsetEnv:     append([]string(nil), opts.UnsetEnv...),
		FallbackPath: opts.FallbackPath,
		CreatedAt:    time.Now().UnixMilli(),
	}
	raw, err := json.Marshal(ticket)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, ticketPrefix+id+".json")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = file.Write(raw)
	err = errors.Join(err, file.Close())
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return id, nil
}

// OpenArguments returns the compact outer CLI argv for a prepared launch ticket.
// It omits --home when targeting the standard <hostHome>/.ai_home directory.
func OpenArguments(home, hostHome, ticketID string) []string {
	if hostHome != "" && filepath.Clean(home) == filepath.Clean(filepath.Join(hostHome, ".ai_home")) {
		return []string{Command, "open", ticketID}
	}
	return []string{Command, "open", "--home", home, ticketID}
}

func pruneExpiredTickets(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, ticketPrefix) || !strings.HasSuffix(name, ".json") {
			continue
		}
		full := filepath.Join(dir, name)
		info, statErr := os.Lstat(full)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		if now.Sub(info.ModTime()) > ticketMaxAge {
			_ = os.Remove(full)
		}
	}
}

func consumeTicket(home, id string) (launchTicket, error) {
	var ticket launchTicket
	if len(id) != 24 || !safePart.MatchString(id) {
		return ticket, ErrInvalid
	}
	path := filepath.Join(home, "run", "native-terminal-launches", ticketPrefix+id+".json")
	info, err := os.Lstat(path)
	if err != nil {
		return ticket, err
	}
	if !info.Mode().IsRegular() || info.Size() > 2<<20 {
		return ticket, ErrInvalid
	}
	raw, readErr := os.ReadFile(path)
	removeErr := os.Remove(path)
	if readErr != nil {
		return ticket, readErr
	}
	if removeErr != nil {
		return ticket, removeErr
	}
	if err = json.Unmarshal(raw, &ticket); err != nil {
		return ticket, err
	}
	if ticket.CreatedAt > 0 && time.Since(time.UnixMilli(ticket.CreatedAt)) > ticketMaxAge {
		return ticket, errors.New("native_terminal_ticket_expired")
	}
	if ticket.Spec.IdentityProvider == "" {
		ticket.Spec.IdentityProvider = ticket.Spec.Provider
	}
	if err = validateSpec(ticket.Spec); err != nil {
		return ticket, err
	}
	return ticket, nil
}

func mergeTicketEnv(base []string, ticket launchTicket) []string {
	out := append([]string(nil), base...)
	if len(ticket.UnsetEnv) > 0 {
		out = withoutEnv(out, ticket.UnsetEnv...)
	}
	for _, item := range ticket.Env {
		key, val, ok := strings.Cut(item, "=")
		if !ok || key == "" {
			continue
		}
		if runtime.GOOS == "windows" {
			out = setEnv(out, key, val)
		} else {
			out = setEnvExact(out, key, val)
		}
	}
	if strings.TrimSpace(ticket.FallbackPath) != "" {
		out = mergeFallbackPath(out, ticket.FallbackPath)
	}
	return out
}

func setEnvExact(env []string, name, value string) []string {
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, item := range env {
		key, _, ok := strings.Cut(item, "=")
		if ok && key == name {
			if !replaced {
				out = append(out, name+"="+value)
				replaced = true
			}
			continue
		}
		out = append(out, item)
	}
	if !replaced {
		out = append(out, name+"="+value)
	}
	return out
}

func mergeFallbackPath(env []string, fallbackPath string) []string {
	pathKey := "PATH"
	current := ""
	for _, item := range env {
		key, val, ok := strings.Cut(item, "=")
		if !ok {
			continue
		}
		if runtime.GOOS == "windows" {
			if strings.EqualFold(key, "PATH") {
				pathKey = key
				current = val
				break
			}
		} else if key == "PATH" {
			current = val
			break
		}
	}
	sep := string(os.PathListSeparator)
	seen := make(map[string]struct{})
	var merged []string
	addEntry := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		norm := trimmed
		if runtime.GOOS == "windows" {
			norm = strings.ToLower(trimmed)
		}
		if _, exists := seen[norm]; exists {
			return
		}
		seen[norm] = struct{}{}
		merged = append(merged, trimmed)
	}
	for _, part := range strings.Split(current, sep) {
		addEntry(part)
	}
	for _, part := range strings.Split(fallbackPath, sep) {
		addEntry(part)
	}
	joined := strings.Join(merged, sep)
	if runtime.GOOS == "windows" {
		return setEnv(env, pathKey, joined)
	}
	return setEnvExact(env, pathKey, joined)
}

func isTTYWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}
	info, err := f.Stat()
	return err == nil && (info.Mode()&os.ModeCharDevice) != 0
}
