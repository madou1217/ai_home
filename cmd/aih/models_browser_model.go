package main

import (
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/harnessrun"
)

type modelsBrowserTab struct {
	key, label string
	count      int
}
type modelsBrowserItem struct {
	model harnessrun.ListedModel
	text  string
}

type modelsBrowserModel struct {
	result                                                   harnessrun.ModelsList
	origin                                                   *serverReadOrigin
	items                                                    []modelsBrowserItem
	visible                                                  []int
	tabs                                                     []modelsBrowserTab
	tab, selected, top, paintOffset                          int
	query, overlay, notice                                   string
	editing, copying, back                                   bool
	width, height, room, detailOffset, detailTotal, pageSize int
	navHits                                                  []ofNavDockHit
	finder                                                   *ofFinderModel
	hits                                                     []terminalActionHit
	rowHits                                                  map[int]int
	motion                                                   terminalScrollMotion
	lastClick                                                string
	lastClickAt                                              time.Time
}

func newModelsBrowser(result harnessrun.ModelsList, origin *serverReadOrigin, back bool) *modelsBrowserModel {
	m := &modelsBrowserModel{result: result, origin: origin, back: back, pageSize: 1}
	for _, model := range result.Data {
		facts := []string{model.ID, model.OwnedBy, strings.Join(model.Providers, " "), strings.Join(model.AccountRefs, " "), strings.Join(model.ReasoningEfforts, " ")}
		if model.Modalities != nil {
			facts = append(facts, strings.Join(model.Modalities.Input, " "), strings.Join(model.Modalities.Output, " "))
		}
		m.items = append(m.items, modelsBrowserItem{model: model, text: strings.ToLower(strings.Join(facts, " "))})
	}
	for _, tab := range []modelsBrowserTab{{key: "", label: "全部"}, {key: "image-in", label: "图片输入"}, {key: "image-out", label: "图片输出"}, {key: "reasoning", label: "推理档位"}} {
		for _, item := range m.items {
			if modelsBrowserMatchesTab(item.model, tab.key) {
				tab.count++
			}
		}
		// Missing upstream capability facts never become disabled/empty tabs.
		if tab.key == "" || tab.count > 0 {
			m.tabs = append(m.tabs, tab)
		}
	}
	m.refilter("")
	return m
}

func modelsBrowserMatchesTab(model harnessrun.ListedModel, key string) bool {
	has := func(values []string, wanted string) bool {
		for _, value := range values {
			if strings.EqualFold(value, wanted) {
				return true
			}
		}
		return false
	}
	switch key {
	case "image-in":
		return model.Modalities != nil && has(model.Modalities.Input, "image")
	case "image-out":
		return model.Modalities != nil && has(model.Modalities.Output, "image")
	case "reasoning":
		return len(model.ReasoningEfforts) > 0
	default:
		return true
	}
}

func (m *modelsBrowserModel) selection() *harnessrun.ListedModel {
	if m.selected < 0 || m.selected >= len(m.visible) {
		return nil
	}
	return &m.items[m.visible[m.selected]].model
}

func (m *modelsBrowserModel) refilter(keepID string) {
	m.visible = nil
	query := strings.ToLower(strings.TrimSpace(m.query))
	for index, item := range m.items {
		if modelsBrowserMatchesTab(item.model, m.tabs[m.tab].key) && (query == "" || strings.Contains(item.text, query)) {
			m.visible = append(m.visible, index)
		}
	}
	m.selected, m.top, m.detailOffset = 0, 0, 0
	for i, index := range m.visible {
		if m.items[index].model.ID == keepID {
			m.selected = i
			break
		}
	}
	m.motion.snap(0)
}

func (m *modelsBrowserModel) search(query string) {
	keep := ""
	if model := m.selection(); model != nil {
		keep = model.ID
	}
	m.query = terminalAppendQuery("", query)
	m.notice = ""
	m.refilter(keep)
}

func (m *modelsBrowserModel) changeTab(delta int) {
	if len(m.tabs) < 2 {
		return
	}
	keep := ""
	if model := m.selection(); model != nil {
		keep = model.ID
	}
	m.tab = (m.tab + delta + len(m.tabs)) % len(m.tabs)
	m.overlay, m.notice = "", ""
	m.refilter(keep)
}

func (m *modelsBrowserModel) move(delta int, cycle bool) {
	if len(m.visible) == 0 {
		return
	}
	next := m.selected + delta
	if cycle {
		next = (next%len(m.visible) + len(m.visible)) % len(m.visible)
	}
	m.selected = maxInt(0, minInt(next, len(m.visible)-1))
	m.detailOffset, m.notice = 0, ""
}

func (m *modelsBrowserModel) moveDetail(delta int) {
	m.detailOffset = maxInt(0, minInt(m.detailOffset+delta, m.detailTotal-m.room))
}
