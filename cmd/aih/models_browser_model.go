package main

import (
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/harnessrun"
)

type modelsProviderTab struct {
	key   string // "" 表示全部，否则为 provider ID（小写）
	label string
	count int
}

type modelsBrowserItem struct {
	model     harnessrun.ListedModel
	text      string
	hasVision bool
	hasImgOut bool
	hasReason bool
	primaryP  string
}

type modelsCardHit struct {
	x, y, width, height int
	index               int // index into m.visible
}

type modelsBrowserModel struct {
	result            harnessrun.ModelsList
	origin            *serverReadOrigin
	items             []modelsBrowserItem
	visible           []int
	providerTabs      []modelsProviderTab
	providerTab       int
	capVision         bool
	capImageOut       bool
	capReasoning      bool
	sortMode          int // 0=综合(账号覆盖+能力), 1=名称 A-Z, 2=池账号数 ↓
	cardMode          bool
	selected          int
	top               int
	paintOffset       int
	cardPage          int
	cardPages         [][]int
	cardTotalPages    int
	gridCols          int
	query             string
	overlay           string
	notice            string
	noticeUntil       time.Time
	editing           bool
	copying           bool
	back              bool
	width             int
	height            int
	room              int
	detailOffset      int
	detailTotal       int
	pageSize          int
	splitX            int
	growStart         time.Time
	totalVision       int
	totalImageOut     int
	totalReasoning    int
	distinctAccounts  int
	navHits           []ofNavDockHit
	finder            *ofFinderModel
	hits              []terminalActionHit
	rowHits           map[int]int
	cardHits          []modelsCardHit
	motion            terminalScrollMotion
	lastClick         string
	lastClickAt       time.Time
}

func newModelsBrowser(result harnessrun.ModelsList, origin *serverReadOrigin, back bool) *modelsBrowserModel {
	m := &modelsBrowserModel{
		result:    result,
		origin:    origin,
		back:      back,
		pageSize:  1,
		gridCols:  1,
		growStart: time.Now(),
		rowHits:   make(map[int]int),
	}

	provCounts := make(map[string]int)
	acctSet := make(map[string]struct{})
	for _, model := range result.Data {
		vision := modelHasModality(model, true, "image")
		imgOut := modelHasModality(model, false, "image")
		reason := len(model.ReasoningEfforts) > 0
		if vision {
			m.totalVision++
		}
		if imgOut {
			m.totalImageOut++
		}
		if reason {
			m.totalReasoning++
		}
		primaryP := ""
		seenP := make(map[string]struct{})
		for _, p := range model.Providers {
			norm := strings.ToLower(strings.TrimSpace(p))
			if norm == "" {
				continue
			}
			if primaryP == "" {
				primaryP = norm
			}
			if _, ok := seenP[norm]; !ok {
				seenP[norm] = struct{}{}
				provCounts[norm]++
			}
		}
		for _, a := range model.AccountRefs {
			if a = strings.TrimSpace(a); a != "" {
				acctSet[a] = struct{}{}
			}
		}
		facts := []string{
			model.ID,
			model.OwnedBy,
			strings.Join(model.Providers, " "),
			ofBrandOf(primaryP).name,
			strings.Join(model.AccountRefs, " "),
			strings.Join(model.ReasoningEfforts, " "),
		}
		if model.Modalities != nil {
			facts = append(facts, strings.Join(model.Modalities.Input, " "), strings.Join(model.Modalities.Output, " "))
		}
		if vision {
			facts = append(facts, "vision 视觉 图片输入")
		}
		if imgOut {
			facts = append(facts, "image-out 生图 图片输出")
		}
		if reason {
			facts = append(facts, "reasoning 推理 思考")
		}
		m.items = append(m.items, modelsBrowserItem{
			model:     model,
			text:      strings.ToLower(strings.Join(facts, " ")),
			hasVision: vision,
			hasImgOut: imgOut,
			hasReason: reason,
			primaryP:  primaryP,
		})
	}
	m.distinctAccounts = len(acctSet)

	// 构建按模型数降序排列的一等公民 Provider 筛选标签
	m.providerTabs = []modelsProviderTab{{key: "", label: "全部", count: len(m.items)}}
	type kv struct {
		k string
		n int
	}
	plist := make([]kv, 0, len(provCounts))
	for k, n := range provCounts {
		plist = append(plist, kv{k: k, n: n})
	}
	sort.Slice(plist, func(i, j int) bool {
		if plist[i].n != plist[j].n {
			return plist[i].n > plist[j].n
		}
		return plist[i].k < plist[j].k
	})
	for _, entry := range plist {
		m.providerTabs = append(m.providerTabs, modelsProviderTab{
			key:   entry.k,
			label: ofBrandOf(entry.k).name,
			count: entry.n,
		})
	}

	m.refilter("")
	return m
}

func modelHasModality(model harnessrun.ListedModel, input bool, wanted string) bool {
	if model.Modalities == nil {
		return false
	}
	values := model.Modalities.Output
	if input {
		values = model.Modalities.Input
	}
	for _, value := range values {
		if strings.EqualFold(value, wanted) {
			return true
		}
	}
	return false
}

func (m *modelsBrowserModel) itemMatchesProvider(it modelsBrowserItem, provKey string) bool {
	if provKey == "" {
		return true
	}
	for _, p := range it.model.Providers {
		if strings.EqualFold(strings.TrimSpace(p), provKey) {
			return true
		}
	}
	return false
}

func (m *modelsBrowserModel) activeProviderKey() string {
	if m.providerTab >= 0 && m.providerTab < len(m.providerTabs) {
		return m.providerTabs[m.providerTab].key
	}
	return ""
}

func (m *modelsBrowserModel) activeCapCounts() (vision, imgOut, reasoning int) {
	provKey := m.activeProviderKey()
	for _, it := range m.items {
		if !m.itemMatchesProvider(it, provKey) {
			continue
		}
		if it.hasVision {
			vision++
		}
		if it.hasImgOut {
			imgOut++
		}
		if it.hasReason {
			reasoning++
		}
	}
	return
}

func (m *modelsBrowserModel) sortLabel() string {
	switch m.sortMode {
	case 0:
		return "智能排序"
	case 1:
		return "名称 A-Z"
	default:
		return "池账号 ↓"
	}
}

func (m *modelsBrowserModel) selection() *harnessrun.ListedModel {
	if m.selected < 0 || m.selected >= len(m.visible) {
		return nil
	}
	return &m.items[m.visible[m.selected]].model
}

func (m *modelsBrowserModel) selectedItem() *modelsBrowserItem {
	if m.selected < 0 || m.selected >= len(m.visible) {
		return nil
	}
	return &m.items[m.visible[m.selected]]
}

func (m *modelsBrowserModel) refilter(keepID string) {
	m.visible = nil
	provKey := m.activeProviderKey()
	words := strings.Fields(strings.ToLower(strings.TrimSpace(m.query)))
	for index, item := range m.items {
		if !m.itemMatchesProvider(item, provKey) {
			continue
		}
		if m.capVision && !item.hasVision {
			continue
		}
		if m.capImageOut && !item.hasImgOut {
			continue
		}
		if m.capReasoning && !item.hasReason {
			continue
		}
		matched := true
		for _, w := range words {
			if !strings.Contains(item.text, w) {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		m.visible = append(m.visible, index)
	}

	switch m.sortMode {
	case 0:
		// 智能排序：多能力旗舰（视觉+推理）与高池账号覆盖度优先，开屏即见主力模型。
		sort.SliceStable(m.visible, func(i, j int) bool {
			a, b := m.items[m.visible[i]], m.items[m.visible[j]]
			aScore := boolInt(a.hasVision)*3 + boolInt(a.hasReason)*3 + boolInt(a.hasImgOut)*2 + minInt(len(a.model.AccountRefs), 10)
			bScore := boolInt(b.hasVision)*3 + boolInt(b.hasReason)*3 + boolInt(b.hasImgOut)*2 + minInt(len(b.model.AccountRefs), 10)
			if aScore != bScore {
				return aScore > bScore
			}
			if len(a.model.AccountRefs) != len(b.model.AccountRefs) {
				return len(a.model.AccountRefs) > len(b.model.AccountRefs)
			}
			return strings.ToLower(a.model.ID) < strings.ToLower(b.model.ID)
		})
	case 1:
		sort.SliceStable(m.visible, func(i, j int) bool {
			return strings.ToLower(m.items[m.visible[i]].model.ID) < strings.ToLower(m.items[m.visible[j]].model.ID)
		})
	case 2:
		sort.SliceStable(m.visible, func(i, j int) bool {
			a, b := m.items[m.visible[i]], m.items[m.visible[j]]
			if len(a.model.AccountRefs) != len(b.model.AccountRefs) {
				return len(a.model.AccountRefs) > len(b.model.AccountRefs)
			}
			aCap := boolInt(a.hasVision) + boolInt(a.hasReason) + boolInt(a.hasImgOut)
			bCap := boolInt(b.hasVision) + boolInt(b.hasReason) + boolInt(b.hasImgOut)
			if aCap != bCap {
				return aCap > bCap
			}
			return strings.ToLower(a.model.ID) < strings.ToLower(b.model.ID)
		})
	}

	m.selected, m.top, m.detailOffset, m.cardPage = 0, 0, 0, 0
	for i, index := range m.visible {
		if m.items[index].model.ID == keepID {
			m.selected = i
			break
		}
	}
	m.motion.snap(0)
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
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

func (m *modelsBrowserModel) setProviderTab(idx int) {
	if len(m.providerTabs) == 0 {
		return
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= len(m.providerTabs) {
		idx = len(m.providerTabs) - 1
	}
	if idx == m.providerTab {
		return
	}
	keep := ""
	if model := m.selection(); model != nil {
		keep = model.ID
	}
	m.providerTab = idx
	m.overlay, m.notice = "", ""
	m.growStart = time.Now()
	m.refilter(keep)
}

func (m *modelsBrowserModel) changeProviderTab(delta int) {
	if len(m.providerTabs) < 2 {
		return
	}
	next := (m.providerTab + delta + len(m.providerTabs)) % len(m.providerTabs)
	m.setProviderTab(next)
}

func (m *modelsBrowserModel) toggleVision() {
	keep := ""
	if model := m.selection(); model != nil {
		keep = model.ID
	}
	m.capVision = !m.capVision
	m.overlay = ""
	m.refilter(keep)
}

func (m *modelsBrowserModel) toggleReasoning() {
	keep := ""
	if model := m.selection(); model != nil {
		keep = model.ID
	}
	m.capReasoning = !m.capReasoning
	m.overlay = ""
	m.refilter(keep)
}

func (m *modelsBrowserModel) toggleImageOut() {
	keep := ""
	if model := m.selection(); model != nil {
		keep = model.ID
	}
	m.capImageOut = !m.capImageOut
	m.overlay = ""
	m.refilter(keep)
}

func (m *modelsBrowserModel) cycleSort() {
	keep := ""
	if model := m.selection(); model != nil {
		keep = model.ID
	}
	m.sortMode = (m.sortMode + 1) % 3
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

func (m *modelsBrowserModel) stepCardPage(delta int) {
	if len(m.cardPages) == 0 {
		return
	}
	next := maxInt(0, minInt(len(m.cardPages)-1, m.cardPage+delta))
	if next == m.cardPage {
		return
	}
	m.cardPage = next
	if len(m.cardPages[next]) > 0 {
		m.selected = m.cardPages[next][0]
	}
	m.detailOffset = 0
	m.growStart = time.Now()
}

func (m *modelsBrowserModel) moveDetail(delta int) {
	m.detailOffset = maxInt(0, minInt(m.detailOffset+delta, maxInt(0, m.detailTotal-m.room)))
}

func (m *modelsBrowserModel) hasAnyFilter() bool {
	return m.query != "" || m.providerTab != 0 || m.capVision || m.capImageOut || m.capReasoning
}

func (m *modelsBrowserModel) resetFilters() {
	m.query = ""
	m.providerTab = 0
	m.capVision = false
	m.capImageOut = false
	m.capReasoning = false
	m.refilter("")
}
