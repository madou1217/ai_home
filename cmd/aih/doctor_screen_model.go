package main

import (
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/doctor"
)

type doctorScreenCheck struct {
	id, name string
	result   *doctor.CheckResult
	started  time.Time
	elapsed  time.Duration
}

type doctorScreenModel struct {
	checks       []doctorScreenCheck
	report       doctor.Report
	total, tab   int
	selected     string
	query        string
	editing      bool
	detail, help bool
	follow       bool
	done         bool
	started      time.Time
	finished     time.Time
	frame        int
	detailOffset int
	detailRoom   int
	detailTotal  int
	listRoom     int
	navHits      []ofNavDockHit
	finder       *ofFinderModel
	hits         []terminalActionHit
	rowHits      map[int]string
}

func (m *doctorScreenModel) progress(progress doctor.Progress, now time.Time) {
	m.total = progress.Total
	index := -1
	for i := range m.checks {
		if m.checks[i].id == progress.ID {
			index = i
			break
		}
	}
	if index < 0 {
		m.checks = append(m.checks, doctorScreenCheck{id: progress.ID, name: progress.Name, started: now})
		index = len(m.checks) - 1
	}
	if progress.Result != nil {
		result := *progress.Result
		m.checks[index].result = &result
		m.checks[index].elapsed = now.Sub(m.checks[index].started)
	}
	if m.follow || m.selected == "" {
		m.selected = progress.ID
	}
}

func (m *doctorScreenModel) finish(report doctor.Report, now time.Time) {
	m.done, m.report, m.finished, m.total = true, report, now, len(report.Checks)
	for _, result := range report.Checks {
		found := false
		for i := range m.checks {
			if m.checks[i].id == result.ID {
				copy := result
				m.checks[i].result, found = &copy, true
				break
			}
		}
		if !found {
			m.progress(doctor.Progress{ID: result.ID, Name: result.Name, Total: len(report.Checks), Result: &result}, now)
		}
	}
}

func (m *doctorScreenModel) visible() []int {
	out := []int{}
	query := strings.ToLower(m.query)
	for i, check := range m.checks {
		if m.tab == 1 && (check.result == nil || check.result.Status == doctor.StatusPass) {
			continue
		}
		if m.tab == 2 && (check.result == nil || check.result.Status != doctor.StatusPass) {
			continue
		}
		text := check.id + " " + check.name + " " + doctorCheckLabel(check)
		if check.result != nil {
			text += " " + check.result.Summary + " " + check.result.Remediation
		}
		if query == "" || strings.Contains(strings.ToLower(text), query) {
			out = append(out, i)
		}
	}
	return out
}

func (m *doctorScreenModel) selection(visible []int) int {
	for i, index := range visible {
		if m.checks[index].id == m.selected {
			return i
		}
	}
	return 0
}

func (m *doctorScreenModel) move(delta int, wrap bool) {
	visible := m.visible()
	if len(visible) == 0 {
		return
	}
	index := m.selection(visible) + delta
	if wrap {
		index = (index%len(visible) + len(visible)) % len(visible)
	} else {
		index = maxInt(0, minInt(index, len(visible)-1))
	}
	m.selected = m.checks[visible[index]].id
	m.follow, m.detailOffset = false, 0
}

func (m *doctorScreenModel) changeTab(delta int) {
	m.tab = (m.tab + delta + 3) % 3
	m.follow, m.detailOffset = false, 0
	m.move(0, false)
}

func (m *doctorScreenModel) counts() (pass, warn, fail, complete int) {
	for _, check := range m.checks {
		if check.result == nil {
			continue
		}
		complete++
		switch check.result.Status {
		case doctor.StatusPass:
			pass++
		case doctor.StatusWarn:
			warn++
		default:
			fail++
		}
	}
	return
}

func doctorCheckLabel(check doctorScreenCheck) string {
	if label := doctorProgressLabel(check.id); label != "" {
		return label
	}
	return check.name
}
