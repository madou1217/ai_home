package codexmodelcatalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/modelmetadata"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

const maxContextCatalogBytes = 4 << 20

var errContextCatalogUnavailable = errors.New("codex_context_catalog_unavailable")

// ContextReader reads the installed CLI's bundled catalog without refreshing,
// credentials or a thread. Cache identity includes the resolved binary version.
type ContextReader struct {
	mu         sync.Mutex
	signature  string
	expires    time.Time
	snapshot   *bundledSnapshot
	failure    error
	refreshing chan struct{}
}

var _ modelmetadata.ContextWindowReader = (*ContextReader)(nil)

func NewContextReader() *ContextReader { return &ContextReader{} }

// A snapshot is immutable once published. Both pieces of metadata must be
// read from the same binary generation, even if a CLI update races a request.
type bundledSnapshot struct {
	windows map[string]modelmetadata.ContextWindow
	tiers   map[string][]modelmetadata.ServiceTier
}

func (reader *ContextReader) ReadContextWindows(ctx context.Context) (map[string]modelmetadata.ContextWindow, error) {
	snapshot, err := reader.readSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return copyContextWindows(snapshot.windows), nil
}

// ReadBundledMetadata returns detached slices: the renderer may append display
// tiers. A nil tier map means this CLI needs the older model/list lookup.
func (reader *ContextReader) ReadBundledMetadata(ctx context.Context) (map[string]modelmetadata.ContextWindow, map[string][]modelmetadata.ServiceTier, error) {
	snapshot, err := reader.readSnapshot(ctx)
	if err != nil {
		return nil, nil, err
	}
	var tiers map[string][]modelmetadata.ServiceTier
	if snapshot.tiers != nil {
		tiers = make(map[string][]modelmetadata.ServiceTier, len(snapshot.tiers))
		for slug, items := range snapshot.tiers {
			tiers[slug] = append([]modelmetadata.ServiceTier(nil), items...)
		}
	}
	return copyContextWindows(snapshot.windows), tiers, nil
}

func (reader *ContextReader) readSnapshot(ctx context.Context) (*bundledSnapshot, error) {
	if reader == nil || ctx == nil {
		return nil, errContextCatalogUnavailable
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		binary, signature, err := contextCatalogBinary()
		if err != nil {
			return nil, errContextCatalogUnavailable
		}
		reader.mu.Lock()
		if reader.signature == signature && time.Now().Before(reader.expires) {
			snapshot, failure := reader.snapshot, reader.failure
			reader.mu.Unlock()
			return snapshot, failure
		}
		if pending := reader.refreshing; pending != nil {
			reader.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-pending:
				continue
			}
		}
		pending := make(chan struct{})
		reader.refreshing = pending
		reader.mu.Unlock()
		loaded, err := readBundledMetadata(ctx, binary)
		if err == nil {
			_, currentSignature, identityErr := contextCatalogBinary()
			if identityErr != nil || currentSignature != signature {
				err = errContextCatalogUnavailable
			}
		}
		reader.mu.Lock()
		if err == nil {
			reader.signature, reader.snapshot, reader.failure = signature, loaded, nil
			reader.expires = time.Now().Add(time.Hour)
		} else if ctx.Err() == nil {
			// Unknown/stale limits must not be silently republished after a failed
			// refresh. The HTTP owner exposes unavailability without guessing.
			reader.snapshot = nil
			reader.signature, reader.failure = signature, errContextCatalogUnavailable
			reader.expires = time.Now().Add(time.Minute)
		}
		reader.refreshing = nil
		close(pending)
		snapshot := reader.snapshot
		reader.mu.Unlock()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, errContextCatalogUnavailable
		}
		return snapshot, nil
	}
}

func contextCatalogBinary() (string, string, error) {
	binary, err := providercli.ResolveBinary("codex", "codex")
	if err != nil {
		return "", "", err
	}
	binary, err = resolveContextNativeBinary(binary)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(binary)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", errContextCatalogUnavailable
	}
	signature := binary + "/" + strconv.FormatInt(info.Size(), 10) + "/" + strconv.FormatInt(info.ModTime().UnixNano(), 10)
	return binary, signature, nil
}

func readBundledMetadata(parent context.Context, binary string) (*bundledSnapshot, error) {
	home, err := os.MkdirTemp("", "aih-codex-context-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(home)
	codexHome := filepath.Join(home, providerroot.ConfigDir("codex"))
	if err := os.Mkdir(codexHome, 0700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, binary, "debug", "models", "--bundled")
	command.Dir = home
	command.Env = privateContextCatalogEnv(home, codexHome)
	command.Stderr = io.Discard
	command.WaitDelay = 500 * time.Millisecond
	output := &contextCatalogOutput{remaining: maxContextCatalogBytes}
	command.Stdout = output
	if err := command.Run(); err != nil {
		return nil, err
	}
	var catalog struct {
		Models []struct {
			Slug        string          `json:"slug"`
			Tiers       json.RawMessage `json:"service_tiers"`
			Context     int64           `json:"context_window"`
			Maximum     int64           `json:"max_context_window"`
			AutoCompact int64           `json:"auto_compact_token_limit"`
		} `json:"models"`
	}
	if err := json.Unmarshal(output.buffer.Bytes(), &catalog); err != nil {
		return nil, err
	}
	windows := make(map[string]modelmetadata.ContextWindow)
	tiers := make(map[string][]modelmetadata.ServiceTier)
	seen := make(map[string]bool)
	for _, model := range catalog.Models {
		id := strings.TrimSpace(model.Slug)
		window := modelmetadata.ContextWindow{Tokens: model.Context, MaximumTokens: model.Maximum, AutoCompactTokens: model.AutoCompact}
		if id == "" || id != model.Slug || seen[id] {
			return nil, errContextCatalogUnavailable
		}
		seen[id] = true
		// Older CLIs may have windows but no tier declarations. Do not treat
		// missing or invalid metadata as proof that a model offers no tiers.
		if tiers != nil {
			var items []modelmetadata.ServiceTier
			if json.Unmarshal(model.Tiers, &items) != nil || items == nil {
				tiers = nil
			} else {
				tiers[id] = validServiceTiers(items)
			}
		}
		if window.IsValid() {
			windows[id] = window
		}
	}
	if len(windows) == 0 {
		return nil, errContextCatalogUnavailable
	}
	return &bundledSnapshot{windows: windows, tiers: tiers}, nil
}

func privateContextCatalogEnv(home, codexHome string) []string {
	env := make([]string, 0, 12)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "PATH", "PATHEXT", "SYSTEMROOT", "WINDIR", "TMPDIR", "TMP", "TEMP", "LANG", "LC_ALL":
			env = append(env, entry)
		}
	}
	return append(env, "HOME="+home, "USERPROFILE="+home, "CODEX_HOME="+codexHome)
}

type contextCatalogOutput struct {
	buffer    bytes.Buffer
	remaining int
}

func (output *contextCatalogOutput) Write(data []byte) (int, error) {
	if len(data) > output.remaining {
		return 0, errContextCatalogUnavailable
	}
	output.remaining -= len(data)
	return output.buffer.Write(data)
}

func copyContextWindows(source map[string]modelmetadata.ContextWindow) map[string]modelmetadata.ContextWindow {
	snapshot := make(map[string]modelmetadata.ContextWindow, len(source))
	for id, window := range source {
		snapshot[id] = window
	}
	return snapshot
}
