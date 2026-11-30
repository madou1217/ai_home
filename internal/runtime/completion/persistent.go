package completion

import (
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/sessionactivity"
)

var (
	claudeSessionFilePattern  = regexp.MustCompile(`^\d+\.json$`)
	safeEntryKeyPattern       = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	registryAccountRefPattern = regexp.MustCompile(`^acct_[a-f0-9]{20}$`)
)

func basenameOf(value string) string {
	text := strings.TrimSpace(value)
	text = strings.TrimRight(text, "/\\")
	if text == "" {
		return ""
	}
	return filepath.Base(text)
}

func trimTrailingSlashes(value string) string {
	return strings.TrimRight(value, "/")
}

// listPersistentSessionNames 读取持久会话注册表与标题缓存（不探测 tmux）。
func listPersistentSessionNames(environment Environment, aiHome, hostHome, cwd string) []persistentChoice {
	if strings.TrimSpace(aiHome) == "" {
		return nil
	}
	entries := sessionactivity.ListPersistentRegistryEntries(aiHome)
	titlesByProvider := make(map[string]map[string]string)
	titleOf := func(provider, sessionID string) string {
		if provider == "" || sessionID == "" {
			return ""
		}
		titles, exists := titlesByProvider[provider]
		if !exists {
			titles = make(map[string]string)
			for _, session := range listProviderSessions(environment, aiHome, hostHome, provider, "", "", 50) {
				titles[session.ID] = session.Title
			}
			titlesByProvider[provider] = titles
		}
		return strings.TrimSpace(titles[sessionID])
	}
	cachedByName := make(map[string]persistent.SessionCacheEntry)
	for _, row := range persistent.ReadSessionCache(aiHome, environment.now()) {
		if row.Name != "" {
			cachedByName[row.Name] = row
		}
	}
	normalizedCwd := trimTrailingSlashes(strings.TrimSpace(cwd))
	rows := make([]persistentChoice, 0, len(entries))
	for _, entry := range entries {
		if entry.Session == "" || entry.Unrecoverable != "" {
			continue
		}
		// 与 Node isUsableEntry 对齐：注册表条目必须能定位到文件名与账号作用域。
		if entry.Provider == "" || !safeEntryKeyPattern.MatchString(entry.Socket) || !safeEntryKeyPattern.MatchString(entry.Session) {
			continue
		}
		if entry.Gateway {
			if entry.RuntimeScope != "gateway" || entry.AccountRef != "" {
				continue
			}
		} else if !registryAccountRefPattern.MatchString(entry.AccountRef) || entry.RuntimeScope != entry.AccountRef {
			continue
		}
		provider := strings.TrimSpace(entry.Provider)
		projectPath := strings.TrimSpace(entry.Cwd)
		nativeID := strings.TrimSpace(entry.NativeSessionID)
		nativeTitle := titleOf(provider, nativeID)
		fallback := strings.TrimSpace(entry.Label)
		if fallback == "" {
			fallback = basenameOf(projectPath)
		}
		if fallback == "" {
			fallback = provider
		}
		createdAt := entry.CreatedAtMS
		updatedAt := entry.UpdatedAtMS
		if updatedAt == 0 {
			updatedAt = createdAt
		}
		name := strings.TrimSpace(entry.Session)
		cached, hasCached := cachedByName[name]
		cachedTitle := ""
		if hasCached {
			cachedTitle = strings.TrimSpace(cached.Title)
		}
		title := nativeTitle
		if title == "" {
			title = cachedTitle
		}
		if title == "" {
			title = fallback
		}
		if hasCached && cached.UpdatedAt != 0 {
			updatedAt = cached.UpdatedAt
		}
		if createdAt == 0 && hasCached {
			createdAt = cached.CreatedAt
		}
		if hasCached && provider == "" {
			provider = strings.TrimSpace(cached.Provider)
		}
		rows = append(rows, persistentChoice{
			Name:      name,
			Title:     clipText(title, 60),
			Provider:  provider,
			CreatedAt: createdAt,
			UpdatedAt: updatedAt,
			Here:      normalizedCwd != "" && trimTrailingSlashes(projectPath) == normalizedCwd,
			Live:      hasCached && cached.Live,
			MatchText: strings.TrimSpace(title),
		})
	}
	known := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		known[row.Name] = struct{}{}
	}
	for _, cached := range cachedByName {
		name := strings.TrimSpace(cached.Name)
		if name == "" {
			continue
		}
		if _, exists := known[name]; exists {
			continue
		}
		projectPath := strings.TrimSpace(cached.ProjectPath)
		title := cached.Title
		if strings.TrimSpace(title) == "" {
			title = basenameOf(projectPath)
		}
		if strings.TrimSpace(title) == "" {
			title = strings.TrimSpace(cached.Provider)
		}
		updatedAt := cached.UpdatedAt
		if updatedAt == 0 {
			updatedAt = cached.CreatedAt
		}
		rows = append(rows, persistentChoice{
			Name:      name,
			Title:     clipText(title, 60),
			Provider:  strings.TrimSpace(cached.Provider),
			CreatedAt: cached.CreatedAt,
			UpdatedAt: updatedAt,
			Here:      normalizedCwd != "" && trimTrailingSlashes(projectPath) == normalizedCwd,
			Live:      cached.Live,
			MatchText: strings.TrimSpace(title),
		})
	}
	projectCounts := make(map[string]int)
	addProject := func(path string) {
		project := trimTrailingSlashes(strings.TrimSpace(path))
		if project != "" {
			projectCounts[project]++
		}
	}
	for _, entry := range entries {
		if entry.Session != "" {
			addProject(entry.Cwd)
		}
	}
	for _, cached := range cachedByName {
		addProject(cached.ProjectPath)
	}
	for project, count := range projectCounts {
		rows = append(rows, persistentChoice{
			Name:      project,
			Title:     "项目 · " + strconv.Itoa(count) + " 个会话",
			UpdatedAt: 1<<62 - 1,
			Here:      normalizedCwd != "" && trimTrailingSlashes(project) == normalizedCwd,
			MatchText: project,
		})
	}
	sort.SliceStable(rows, func(left, right int) bool {
		if rows[left].Here != rows[right].Here {
			return rows[left].Here
		}
		return rows[left].UpdatedAt > rows[right].UpdatedAt
	})
	return rows
}
