package accountbrowserview

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/browserfingerprint"
)

// BrowserSession is the path-free list view used by the fingerprint browser's
// session window page.
type BrowserSession struct {
	ID                  string `json:"id"`
	Kind                string `json:"kind"`
	Title               string `json:"title"`
	Provider            string `json:"provider,omitempty"`
	AccountRef          string `json:"accountRef,omitempty"`
	AuthJob             string `json:"authJob,omitempty"`
	Browser             string `json:"browser,omitempty"`
	BrowserVersion      string `json:"browserVersion,omitempty"`
	Running             bool   `json:"running"`
	LastURL             string `json:"lastUrl,omitempty"`
	UpdatedAtMs         int64  `json:"updatedAtMs,omitempty"`
	Locale              string `json:"locale,omitempty"`
	Timezone            string `json:"timezone,omitempty"`
	HardwareConcurrency int    `json:"hardwareConcurrency,omitempty"`
	Preview             string `json:"preview,omitempty"`
	ProxyMode           string `json:"proxyMode,omitempty"`
	ProxySelector       string `json:"proxySelector,omitempty"`
	ProxyLabel          string `json:"proxyLabel,omitempty"`
}

// ListSessions reports isolated browser profiles, their wake URL, fingerprint
// summary and whether a live stream currently owns them.
func (s *Service) ListSessions(_ context.Context) []BrowserSession {
	s.mu.Lock()
	active := make(map[string]bool, len(s.active))
	for dir, running := range s.active {
		if running {
			active[dir] = true
		}
	}
	s.mu.Unlock()
	root := filepath.Join(s.home, "run", "account-browser")
	sessions := make([]BrowserSession, 0, 16)

	add := func(dir, id, kind, title, provider, accountRef, authJob string) {
		tombstone, _ := readTombstone(dir)
		fingerprint, _ := browserfingerprint.Read(dir)
		session := BrowserSession{
			ID:                  id,
			Kind:                kind,
			Title:               title,
			Provider:            provider,
			AccountRef:          accountRef,
			AuthJob:             authJob,
			Browser:             tombstone.Browser,
			BrowserVersion:      fingerprint.BrowserVersion,
			Running:             active[dir],
			LastURL:             tombstone.LastURL,
			UpdatedAtMs:         tombstone.UpdatedAtMs,
			Locale:              fingerprint.Locale,
			Timezone:            fingerprint.Timezone,
			HardwareConcurrency: fingerprint.HardwareConcurrency,
			Preview:             s.preview(dir),
			ProxyMode:           fingerprint.ProxyMode,
			ProxySelector:       fingerprint.ProxySelector,
			ProxyLabel:          fingerprint.ProxyLabel,
		}
		if session.Browser == "" {
			session.Browser = fingerprint.BrowserName
		}
		if session.Title == "" {
			session.Title = shortSessionID(id)
		}
		sessions = append(sessions, session)
	}

	defaultDir := filepath.Join(root, "live-host")
	if info, err := os.Stat(defaultDir); err == nil && info.IsDir() {
		add(defaultDir, "", "task", "默认浏览器会话", "", "", "")
	}
	if entries, err := os.ReadDir(filepath.Join(root, "instances")); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			id := entry.Name()
			add(filepath.Join(root, "instances", id), id, "task", "指纹浏览器 "+shortSessionID(id), "", "", "")
		}
	}
	if entries, err := os.ReadDir(filepath.Join(root, "pending")); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			id := entry.Name()
			add(filepath.Join(root, "pending", id), id, "job", "登录任务 "+shortSessionID(id), "", "", id)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(root, "profiles")); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			profileDir := filepath.Join(root, "profiles", entry.Name())
			var metadata struct {
				ID         string `json:"id"`
				Provider   string `json:"provider"`
				AccountRef string `json:"accountRef"`
			}
			if raw, err := os.ReadFile(filepath.Join(profileDir, "profile.json")); err != nil || json.Unmarshal(raw, &metadata) != nil {
				continue
			}
			dataDir := filepath.Join(profileDir, "data")
			if info, err := os.Stat(dataDir); err != nil || !info.IsDir() {
				continue
			}
			id := strings.TrimSpace(metadata.ID)
			if id == "" {
				id = entry.Name()
			}
			title := strings.TrimSpace(metadata.Provider) + " · " + shortSessionID(metadata.AccountRef)
			add(dataDir, id, "account", title, metadata.Provider, metadata.AccountRef, "")
		}
	}
	sort.SliceStable(sessions, func(i, j int) bool {
		if sessions[i].Running != sessions[j].Running {
			return sessions[i].Running
		}
		return sessions[i].UpdatedAtMs > sessions[j].UpdatedAtMs
	})
	if len(sessions) > 100 {
		sessions = sessions[:100]
	}
	return sessions
}

func shortSessionID(id string) string {
	value := strings.TrimSpace(id)
	if len(value) > 8 {
		value = value[len(value)-8:]
	}
	if value == "" {
		return "default"
	}
	return value
}

func (s *Service) setPreview(dir, data string) {
	if data == "" || len(data) > 1_900_000 || !filepath.IsAbs(dir) {
		return
	}
	s.previewMu.Lock()
	s.previews[dir] = data
	s.previewMu.Unlock()
}

func (s *Service) preview(dir string) string {
	s.previewMu.Lock()
	defer s.previewMu.Unlock()
	return s.previews[dir]
}
