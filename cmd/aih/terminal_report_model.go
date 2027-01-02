package main

import (
	"strings"
	"time"
)

type terminalReportSection struct {
	line  int
	title string
}

type terminalReportModel struct {
	matchPieces           map[int][]string
	sectionCursor         int
	paintOffset           int
	helpOffset, helpTotal int
	header, query         string
	backLabel             string
	lines, plain          []string
	sections              []terminalReportSection
	matches               []int
	offset, room, match   int
	width, height         int
	editing, help         bool
	motion                terminalScrollMotion
	hits                  []terminalActionHit
	render                func(int) string
}

func (m *terminalReportModel) rebuild(width, height int) {
	anchor := ""
	if m.offset < len(m.plain) {
		anchor = m.plain[m.offset]
	}
	previousSection := m.currentSection()
	sectionFocused := m.sectionCursor >= 0
	m.sectionCursor = -1
	body := reportLines(m.render(width))
	m.header = ""
	if len(body) > 0 {
		m.header, body = body[0], body[1:]
	}
	m.lines, m.plain = body, make([]string, len(body))
	m.sections = nil
	for i, line := range body {
		m.plain[i] = stripANSI(line)
		if containsReportSection(line) {
			title := strings.TrimSpace(strings.Trim(strings.TrimSpace(stripANSI(line)), "╭╮─ "))
			if rule := strings.Index(title, "─"); rule >= 0 {
				title = strings.TrimSpace(title[:rule])
			}
			if title != "" {
				m.sections = append(m.sections, terminalReportSection{i, title})
			}
		}
	}
	m.width, m.height, m.room = width, height, maxInt(1, height-4)
	if anchor != "" {
		found := false
		for i, line := range m.plain {
			if line == anchor {
				m.offset, found = i, true
				break
			}
		}
		if !found && previousSection != "" {
			for _, section := range m.sections {
				if section.title == previousSection {
					m.offset = section.line
					break
				}
			}
		}
	}
	if sectionFocused {
		for i, section := range m.sections {
			if section.title == previousSection {
				m.offset, m.sectionCursor = section.line, i
				break
			}
		}
	}
	m.offset = m.clamp(m.offset)
	m.motion.snap(m.offset)
	m.findMatches(false)
	if len(m.matches) > 0 && m.query != "" {
		m.offset = m.clamp(m.matches[m.match])
		m.motion.snap(m.offset)
	}
}

func (m *terminalReportModel) clamp(offset int) int {
	return maxInt(0, minInt(offset, len(m.lines)-m.room))
}

func (m *terminalReportModel) move(offset int, now time.Time) {
	m.sectionCursor = -1
	m.offset = m.clamp(offset)
	m.motion.move(m.offset, m.room, now)
}

func (m *terminalReportModel) activeSectionIndex() int {
	if m.sectionCursor >= 0 && m.sectionCursor < len(m.sections) {
		return m.sectionCursor
	}
	active := -1
	for i, section := range m.sections {
		if section.line > m.offset {
			break
		}
		active = i
	}
	return active
}

func (m *terminalReportModel) currentSection() string {
	if idx := m.activeSectionIndex(); idx >= 0 && idx < len(m.sections) {
		return m.sections[idx].title
	}
	return "概览"
}

func (m *terminalReportModel) jumpToOverview(now time.Time) {
	m.move(0, now)
	m.sectionCursor = -1
}

func (m *terminalReportModel) jumpToSectionIndex(index int, now time.Time) {
	if index < 0 || index >= len(m.sections) {
		return
	}
	m.move(m.sections[index].line, now)
	m.sectionCursor = index
}

func (m *terminalReportModel) jumpSection(back bool, now time.Time) {
	choose := func(index int) {
		m.move(m.sections[index].line, now)
		m.sectionCursor = index
	}
	if len(m.sections) > 0 && m.sectionCursor >= 0 {
		delta := 1
		if back {
			delta = -1
		}
		choose((m.sectionCursor + delta + len(m.sections)) % len(m.sections))
		return
	}
	if back {
		for i := len(m.sections) - 1; i >= 0; i-- {
			if m.sections[i].line < m.offset {
				choose(i)
				return
			}
		}
		if len(m.sections) > 0 {
			choose(len(m.sections) - 1)
		}
		return
	}
	for index, section := range m.sections {
		if section.line > m.offset {
			choose(index)
			return
		}
	}
	m.move(0, now)
}

func (m *terminalReportModel) findMatches(jump bool) {
	m.matches, m.matchPieces = terminalReportSearch(m.plain, m.query)
	m.match = minInt(maxInt(0, m.match), maxInt(0, len(m.matches)-1))
	if jump && len(m.matches) > 0 {
		m.sectionCursor = -1
		m.match = 0
		m.offset = m.clamp(m.matches[0])
		m.motion.snap(m.offset)
	}
}

func (m *terminalReportModel) nextMatch(delta int, now time.Time) {
	if len(m.matches) == 0 {
		return
	}
	m.match = (m.match + delta + len(m.matches)) % len(m.matches)
	m.move(m.matches[m.match], now)
}

func (m *terminalReportModel) viewOffset() int {
	if m.help {
		return m.helpOffset
	}
	return m.offset
}

func (m *terminalReportModel) viewTotal() int {
	if m.help {
		return m.helpTotal
	}
	return len(m.lines)
}

func (m *terminalReportModel) moveView(offset int, now time.Time) {
	if m.help {
		m.helpOffset = maxInt(0, minInt(offset, m.helpTotal-m.room))
		return
	}
	m.move(offset, now)
}
