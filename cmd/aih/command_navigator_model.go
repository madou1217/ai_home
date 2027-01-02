package main

import (
	"sort"
	"strings"
	"time"
)

type navigatorLocation struct {
	path, query, selected string
	group                 int
	offset                int
}

type commandNavigatorModel struct {
	catalog      *navigatorCatalog
	location     navigatorLocation
	back         []navigatorLocation
	detail, help bool
	detailOffset int
	detailRoom   int
	detailTotal  int
	listRoom     int
	paintOffset  int
	notice       string
	copying      bool
	lastClick    string
	lastClickAt  time.Time
	motion       terminalScrollMotion
	hits         []terminalActionHit
	rowHits      map[int]string
}

func (m *commandNavigatorModel) visible() []*navigatorEntry {
	query := strings.ToLower(strings.TrimSpace(m.location.query))
	if strings.HasPrefix(query, "aih ") {
		query = strings.TrimSpace(strings.TrimPrefix(query, "aih "))
	}
	// Full alias paths resolve like the CLI rather than forcing users to
	// remember the canonical spelling in the command browser.
	if words := strings.Fields(query); len(words) > 1 {
		for _, root := range m.catalog.roots {
			for _, alias := range root.rootAliases {
				if strings.EqualFold(alias, words[0]) {
					words[0] = root.key
					query = strings.Join(words, " ")
					break
				}
			}
		}
	}
	if query != "" {
		type hit struct {
			entry *navigatorEntry
			score int
		}
		hits := []hit{}
		for _, entry := range m.catalog.ordered {
			text := strings.ToLower(entry.key + " " + entry.doc.Description + " " + entry.doc.Usage + " " + strings.Join(entry.doc.Alias, " ") + " " + strings.Join(entry.rootAliases, " ") + " " + strings.Join(entry.doc.Flags, " "))
			matched, score := true, 0
			for _, word := range strings.Fields(query) {
				if !strings.Contains(text, word) {
					matched = false
					break
				}
				if strings.Contains(entry.key, word) {
					score += 4
				}
			}
			if !matched {
				continue
			}
			if entry.key == query {
				score += 100
			} else if strings.HasPrefix(entry.key, query) {
				score += 20
			}
			hits = append(hits, hit{entry, score})
		}
		sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
		entries := make([]*navigatorEntry, len(hits))
		for i, hit := range hits {
			entries[i] = hit.entry
		}
		return entries
	}
	if m.location.path != "" {
		return m.catalog.children[m.location.path]
	}
	switch m.location.group {
	case 1:
		entries := []*navigatorEntry{}
		for _, key := range navigatorCommonPaths {
			if entry := m.catalog.entries[key]; entry != nil {
				entries = append(entries, entry)
			}
		}
		return entries
	case 2:
		entries := []*navigatorEntry{}
		for _, entry := range m.catalog.roots {
			if entry.provider {
				entries = append(entries, entry)
			}
		}
		return entries
	default:
		return m.catalog.roots
	}
}

func (m *commandNavigatorModel) selection(entries []*navigatorEntry) int {
	for i, entry := range entries {
		if entry.key == m.location.selected {
			return i
		}
	}
	return 0
}

func (m *commandNavigatorModel) selected() *navigatorEntry {
	entries := m.visible()
	if len(entries) == 0 {
		return nil
	}
	return entries[m.selection(entries)]
}

func (m *commandNavigatorModel) move(delta int, wrap bool, now time.Time) {
	entries := m.visible()
	if len(entries) == 0 {
		return
	}
	index := m.selection(entries) + delta
	if wrap {
		index = (index%len(entries) + len(entries)) % len(entries)
	} else {
		index = maxInt(0, minInt(index, len(entries)-1))
	}
	m.location.selected, m.detailOffset = entries[index].key, 0
	m.ensureSelection(entries, index, now, false)
}

func (m *commandNavigatorModel) ensureSelection(entries []*navigatorEntry, index int, now time.Time, snap bool) {
	room := maxInt(1, m.listRoom)
	offset := maxInt(0, minInt(m.location.offset, len(entries)-room))
	if index < offset {
		offset = index
	} else if index >= offset+room {
		offset = index - room + 1
	}
	m.location.offset = offset
	if snap {
		m.motion.snap(offset)
	} else {
		m.motion.move(offset, room, now)
	}
}

func (m *commandNavigatorModel) search(query string) {
	m.lastClick = ""
	m.location.query, m.location.selected, m.location.offset = query, "", 0
	m.detailOffset, m.detail, m.help, m.notice = 0, false, false, ""
	m.motion.snap(0)
}

func (m *commandNavigatorModel) enter(entry *navigatorEntry) bool {
	if entry == nil || len(m.catalog.children[entry.key]) == 0 {
		return false
	}
	m.lastClick = ""
	m.back = append(m.back, m.location)
	m.location = navigatorLocation{path: entry.key}
	m.detail, m.help, m.detailOffset, m.notice = false, false, 0, ""
	m.motion.snap(0)
	return true
}

func (m *commandNavigatorModel) goBack() bool {
	m.lastClick = ""
	if m.detail || m.help {
		m.detail, m.help, m.detailOffset = false, false, 0
		return true
	}
	if m.location.query != "" {
		m.search("")
		return true
	}
	if len(m.back) == 0 {
		if m.location.path != "" {
			previous := m.location.path
			tokens := strings.Fields(previous)
			m.location = navigatorLocation{path: strings.Join(tokens[:len(tokens)-1], " "), selected: previous}
			m.motion.snap(0)
			return true
		}
		return false
	}
	m.location = m.back[len(m.back)-1]
	m.back = m.back[:len(m.back)-1]
	m.motion.snap(m.location.offset)
	m.notice = ""
	return true
}

func (m *commandNavigatorModel) changeGroup(delta int) {
	m.lastClick = ""
	group := (m.location.group + delta + 3) % 3
	m.location = navigatorLocation{group: group}
	m.back = nil
	m.detail, m.help, m.detailOffset, m.notice = false, false, 0, ""
	m.motion.snap(0)
}
