package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/internal/runtime/clipboardio"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
)

// of_clip_studio.go：旗舰级 OpenFactory × 宋瓷美学「剪贴板工作台」（`aih clip` / `aih clip ls` / `aih clip show` / `aih clip status`）。
// 彻底取代旧版 `AI HOME · LUMEN HISTORY / LUMEN CLIPBOARD` 简陋输出：
//   - 宋瓷 4 列等宽类型印章（TXT / URL / IMG / FILE）+ 置顶星标 ★ + 均衡列宽 + 中式自然时间
//   - 交互式双栏剪贴板 Studio（顶部零退出全局导航栏 + 类型分段标签轨 + 右栏实时内容预览 + 一键复制/置顶/删除/全屏详情）
//   - `aih clip show <id|#N>` 精致建筑感详情卡 + 带行号正文框（严禁大块 Alert / 左侧粗竖条）

func ofClipKindBadge(p pickerPalette, kind clipboard.Kind) (string, [3]int) {
	switch kind {
	case clipboard.KindLink:
		return ofSealBadge(p, "URL", ofPink), ofPink
	case clipboard.KindImage:
		return ofSealBadge(p, "IMG", ofDeep), ofDeep
	case clipboard.KindFile:
		return ofSealBadge(p, "FIL", ofGood), ofGood
	default:
		return ofSealBadge(p, "TXT", [3]int{74, 144, 245}), [3]int{74, 144, 245}
	}
}

func ofClipKindLabel(kind clipboard.Kind) string {
	switch kind {
	case clipboard.KindLink:
		return "链接"
	case clipboard.KindImage:
		return "图片"
	case clipboard.KindFile:
		return "文件"
	default:
		return "文本"
	}
}

func ofClipHumanTime(now time.Time, ms int64) string {
	if ms <= 0 {
		return "—"
	}
	t := time.UnixMilli(ms).Local()
	diff := now.Sub(t)
	if diff < 0 {
		diff = 0
	}
	switch {
	case diff < 45*time.Second:
		return "刚刚"
	case diff < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(diff.Minutes()))
	case diff < 6*time.Hour:
		return fmt.Sprintf("%d 小时前", int(diff.Hours()))
	}
	y1, m1, d1 := now.Date()
	y2, m2, d2 := t.Date()
	today := time.Date(y1, m1, d1, 0, 0, 0, 0, now.Location())
	target := time.Date(y2, m2, d2, 0, 0, 0, 0, now.Location())
	days := int(today.Sub(target).Hours() / 24)
	period := ofChinesePeriod(t.Hour())
	hhmm := t.Format("15:04")
	switch days {
	case 0:
		return "今日" + period + " " + hhmm
	case 1:
		return "昨日" + period + " " + hhmm
	default:
		return t.Format("01-02") + " " + hhmm
	}
}

func ofChinesePeriod(hour int) string {
	switch {
	case hour < 6:
		return "凌晨"
	case hour < 11:
		return "上午"
	case hour < 13:
		return "中午"
	case hour < 18:
		return "下午"
	default:
		return "晚间"
	}
}

// renderClipListSongPorcelain 渲染宋瓷美学非交互剪贴板历史列表（供 `aih clip ls --plain` 或非全屏场景）。
func renderClipListSongPorcelain(runtime commandRuntime, items []clipboard.Item, kind clipboard.Kind) bool {
	meta := fmt.Sprintf("共 %d 条记录", len(items))
	if kind != "" {
		meta = ofClipKindLabel(kind) + " · " + meta
	}
	h, ok := newCLIHUD(runtime, "剪贴板历史", meta)
	if !ok {
		return false
	}
	p := h.p

	pinnedCnt := 0
	var totalBytes int64
	for _, it := range items {
		if it.Pinned {
			pinnedCnt++
		}
		totalBytes += it.ByteSize
	}
	h.Lead(ofBold(p, fmt.Sprintf("%d 条剪贴板记录", len(items))) + "  " +
		ofInk(p, fmt.Sprintf("★ 置顶 %d", pinnedCnt), ofWarn) + "  " +
		ofDimText(p, "累计 "+formatClipBytes(totalBytes)))

	if len(items) == 0 {
		h.Empty("剪贴板历史为空 · 复制任意内容或运行 `aih clip copy` 写入")
		h.KeycapFooter([][2]string{{"aih clip status", "查看状态"}, {"aih clip", "交互工作台"}})
		h.WriteTo(runtime.stdout)
		return true
	}

	now := time.Now()
	rowW := minInt(h.width, 114) - 8
	if rowW < 48 {
		rowW = 48
	}
	idxW, pinW, kindW, ageW, sizeW := 5, 2, 5, 13, 8
	if rowW < 80 {
		ageW = 10
	}
	prevW := maxInt(16, rowW-idxW-pinW-kindW-ageW-sizeW-8)

	h.Section("最近记录", ofWhisperText(p, "输入 aih clip 进入交互预览工作台"))
	h.Row(ofPad(ofDimText(p, "序号"), idxW) + " " +
		ofPad("", pinW) + " " +
		ofPad(ofDimText(p, "类型"), kindW) + " " +
		ofPad(ofDimText(p, "内容摘要"), prevW) + "  " +
		ofLeft(ofDimText(p, "大小"), sizeW) + "  " +
		ofLeft(ofDimText(p, "最近时间"), ageW))
	h.Row(ofRuleLine(p, rowW))

	for i, item := range items {
		shortID := item.ID
		if len(shortID) > 7 {
			shortID = shortID[:7]
		}
		ref := "#" + strconv.Itoa(i+1)
		if kind != "" {
			ref = shortID
		}
		pin := "  "
		if item.Pinned {
			pin = ofInk(p, "★ ", ofWarn)
		}
		badge, _ := ofClipKindBadge(p, item.Kind)
		preview := lsCleanLine(item.Preview)
		if preview == "" {
			if item.Kind == clipboard.KindImage && item.Width > 0 && item.Height > 0 {
				preview = fmt.Sprintf("图片 %dx%d · %s", item.Width, item.Height, item.MIME)
			} else if len(item.Files) > 0 {
				preview = fmt.Sprintf("%d 个文件 · %s", len(item.Files), ofTildePath(item.Files[0]))
			} else {
				preview = "—"
			}
		}
		ageTxt := ofClipHumanTime(now, item.LastSeenAtMs)
		h.Row(ofPad(ofInk(p, ref, ofPink), idxW) + " " +
			pin + " " +
			ofPad(badge, kindW) + " " +
			ofPad(ofInk(p, ofCut(preview, prevW), ofText), prevW) + "  " +
			ofLeft(ofDimText(p, formatClipBytes(item.ByteSize)), sizeW) + "  " +
			ofLeft(ofWhisperText(p, ofCut(ageTxt, ageW)), ageW))
	}

	h.KeycapFooter([][2]string{
		{"aih clip", "交互预览"},
		{"aih clip show #1", "详情"},
		{"aih clip paste #1", "输出原文"},
		{"aih clip pin #1", "置顶"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderClipShowSongPorcelain 渲染宋瓷美学剪贴板详情（`aih clip show <id|#N>`）。
func renderClipShowSongPorcelain(runtime commandRuntime, item clipboard.Item, content clipboard.Content) bool {
	h, ok := newCLIHUD(runtime, "剪贴板详情", "")
	if !ok {
		return false
	}
	p := h.p
	badge, kindRGB := ofClipKindBadge(p, item.Kind)
	topRight := badge
	if item.Pinned {
		topRight = ofInk(p, "★ 已置顶", ofWarn) + "  " + topRight
	}
	h.lines[0] = ofTopMark("剪贴板详情", topRight)

	shortID := item.ID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}
	now := time.Now()
	h.Lead(ofHeroInk(p, "记录 "+shortID) + "  " +
		ofInk(p, ofClipKindLabel(item.Kind), kindRGB) + " · " +
		ofDimText(p, item.MIME+" · "+formatClipBytes(item.ByteSize)+" · "+ofClipHumanTime(now, item.LastSeenAtMs)))

	// 4 列紧凑指标条
	stats := []string{
		ofDimText(p, "大小 ") + ofBold(p, formatClipBytes(item.ByteSize)),
		ofDimText(p, "出现 ") + ofBold(p, fmt.Sprintf("%d 次", item.SeenCount)),
		ofDimText(p, "来源 ") + ofBold(p, nonEmptyOr(item.SourceApp, nonEmptyOr(item.SourceDevice, "本机"))),
		ofDimText(p, "状态 ") + func() string {
			if item.Pinned {
				return ofInk(p, "★ 已置顶", ofWarn)
			}
			return ofDimText(p, "常规")
		}(),
	}
	h.Row(strings.Join(stats, "   "+ofWhisperText(p, "│")+"   "))

	h.Section("元信息", ofWhisperText(p, "SHA-256 "+ofCut(item.SHA256, 16)))
	h.KV("记录 ID", item.ID, 12)
	h.KV("MIME 类型", item.MIME, 12)
	h.KV("首次采集", ofDimText(p, time.UnixMilli(item.CreatedAtMs).Local().Format("2006-01-02 15:04:05")), 12)
	h.KV("最近复用", ofDimText(p, time.UnixMilli(item.LastSeenAtMs).Local().Format("2006-01-02 15:04:05")), 12)
	if item.SourceDevice != "" {
		h.KV("来源设备", item.SourceDevice, 12)
	}
	if item.SourceApp != "" {
		h.KV("来源应用", item.SourceApp, 12)
	}
	if item.Width > 0 && item.Height > 0 {
		h.KV("图片尺寸", fmt.Sprintf("%d × %d px", item.Width, item.Height), 12)
	}
	if content.AbsoluteBlobPath != "" {
		h.KV("本地文件", ofDimText(p, ofCut(ofTildePath(content.AbsoluteBlobPath), maxInt(10, h.inner-14))), 12)
	}

	if len(item.Files) > 0 {
		h.Section(fmt.Sprintf("文件列表 · %d 项", len(item.Files)), "")
		for i, f := range item.Files {
			h.Row(ofDimText(p, fmt.Sprintf("%2d. ", i+1)) + ofInk(p, ofCut(ofTildePath(f), maxInt(12, h.inner-5)), ofText))
		}
	}

	if item.Kind == clipboard.KindText || item.Kind == clipboard.KindLink {
		text := strings.ReplaceAll(string(content.Data), "\r\n", "\n")
		rawLines := strings.Split(strings.TrimRight(text, "\n"), "\n")
		h.Section("内容预览", ofDimText(p, fmt.Sprintf("%d 行 · %d 字符", len(rawLines), utf8.RuneCountInString(text))))

		const maxLines = 42
		rowW := minInt(h.width, 114) - 8
		if rowW < 40 {
			rowW = 40
		}
		numW := len(strconv.Itoa(minInt(len(rawLines), maxLines))) + 1
		contentW := maxInt(16, rowW-numW-4)
		boxLines := make([]string, 0, minInt(len(rawLines), maxLines)+2)
		shown := 0
		for idx, raw := range rawLines {
			if shown >= maxLines {
				break
			}
			wrapped := ofWrap(raw, contentW)
			if len(wrapped) == 0 {
				wrapped = []string{""}
			}
			for wi, wl := range wrapped {
				if shown >= maxLines {
					break
				}
				lnNo := strings.Repeat(" ", numW)
				if wi == 0 {
					lnNo = ofLeft(ofWhisperText(p, strconv.Itoa(idx+1)), numW)
				}
				color := ofText
				if item.Kind == clipboard.KindLink {
					color = ofPink
				}
				boxLines = append(boxLines, lnNo+ofWhisperText(p, " │ ")+ofInk(p, wl, color))
				shown++
			}
		}
		if len(rawLines) > maxLines {
			boxLines = append(boxLines, "", ofDimText(p, fmt.Sprintf("… 余下 %d 行已折叠（执行 `aih clip paste %s` 获取完整原文）", len(rawLines)-maxLines, shortID)))
		}
		for _, cl := range boxLines {
			h.Row(cl)
		}
	}

	h.KeycapFooter([][2]string{
		{"aih clip", "交互工作台"},
		{"aih clip paste " + shortID, "输出原文"},
		{"aih clip pin " + shortID, "置顶/取消"},
		{"aih clip ls", "历史列表"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderClipStatusSongPorcelain 渲染宋瓷美学剪贴板状态（`aih clip status`）。
func renderClipStatusSongPorcelain(runtime commandRuntime, status clipboard.Status) bool {
	capText := "已暂停"
	capRGB := ofWarn
	if !status.Capture.Supported {
		capText = "不支持"
		capRGB = ofBad
	} else if status.Capture.Running {
		capText = "监听中"
		capRGB = ofGood
	} else if status.Capture.Enabled {
		capText = "已启用"
		capRGB = ofPink
	}
	h, ok := newCLIHUD(runtime, "剪贴板状态", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("剪贴板状态", ofPill(p, capText, capRGB))
	syncTxt := "未开启跨设备同步"
	if status.Sync.Enabled {
		syncTxt = "已开启加密同步"
	}
	h.Lead(ofBold(p, fmt.Sprintf("%d 条历史记录", status.ItemCount)) + "  " +
		ofInk(p, fmt.Sprintf("★ 置顶 %d", status.PinnedCount), ofWarn) + "  " +
		ofDimText(p, status.Platform+" · "+syncTxt))

	h.Section("设备与采集", "")
	h.KV("设备名称", nonEmptyOr(status.DeviceName, "本机")+" "+ofWhisperText(p, "("+status.DeviceID+")"), 12)
	h.KV("采集开关", ofBoolText(p, status.Capture.Enabled), 12)
	h.KV("系统能力", func() string {
		if status.Capture.Supported {
			return ofInk(p, "可用", ofGood)
		}
		return ofInk(p, "不可用 · "+status.Capture.Reason, ofWarn)
	}(), 12)
	h.KV("同步目标", nonEmptyOr(status.Sync.TargetProfileName, nonEmptyOr(status.Sync.TargetProfileID, "—")), 12)
	if status.KeyFingerprint != "" {
		h.KV("密钥指纹", ofDimText(p, status.KeyFingerprint), 12)
	}
	if len(status.Transports) > 0 {
		h.Section("跨设备传输通道", "")
		for _, tr := range status.Transports {
			st := ofDimText(p, "未就绪")
			if tr.Available {
				st = ofInk(p, "● 可用", ofGood)
			}
			label := nonEmptyOr(tr.Label, tr.Name)
			h.KV(label, st+"  "+ofWhisperText(p, tr.Detail), 12)
		}
	}
	h.KeycapFooter([][2]string{
		{"aih clip", "打开交互工作台"},
		{"aih clip ls", "历史列表"},
		{"aih clip show #1", "查看最新"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// ---------------------------------------------------------------------------
// 全屏交互式剪贴板工作台（OpenFactory × 宋瓷美学）
// ---------------------------------------------------------------------------

type clipStudioModel struct {
	ctx        context.Context
	service    *clipboard.Service
	sysIO      clipboardio.Writer
	items      []clipboard.Item
	contentMap map[string]string
	tab        int // 0=全部 1=文本 2=链接 3=图片 4=文件 5=置顶
	query      string
	searching  bool
	fullscreen bool // v 切换全屏正文预览
	previewOff int
	selectedID string
	scroll     int
	pageSize   int
	toast      string
	toastTone  ofTone
	toastUntil time.Time
	lastClick  string
	lastAt     time.Time
	navHits    []ofNavDockHit
	actionHits []terminalActionHit
	rowHits    map[int]string
	finder     *ofFinderModel
}

func runClipStudio(ctx context.Context, runtime commandRuntime, service *clipboard.Service, sysIO clipboardio.Writer, initialKind clipboard.Kind) error {
	var jumpReq *ofNavRequest
	err := func() error {
		terminal, err := openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
		if err != nil || terminal == nil {
			return err
		}
		defer terminal.close()

		if providerTerminalTitleEnabled(runtime) {
			terminaltitle.Write(runtime.stdout, "aih · 剪贴板工作台")
		}

		initTab := 0
		switch initialKind {
		case clipboard.KindText:
			initTab = 1
		case clipboard.KindLink:
			initTab = 2
		case clipboard.KindImage:
			initTab = 3
		case clipboard.KindFile:
			initTab = 4
		}

		items, _ := service.List(ctx, clipboard.ListFilter{Limit: 120})
		model := &clipStudioModel{
			ctx:        ctx,
			service:    service,
			sysIO:      sysIO,
			items:      items,
			contentMap: map[string]string{},
			tab:        initTab,
			rowHits:    map[int]string{},
		}
		model.ensureSelection()
		model.ensureCurrentContent()

		width, height := terminalSize(runtime.stdout)
		draw := func() error {
			return terminal.screen.Draw(model.frame(width, height), width, height)
		}
		if err := draw(); err != nil {
			return err
		}

		resizeTicker := time.NewTicker(80 * time.Millisecond)
		defer resizeTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-terminal.signals:
				return errTerminalInputClosed
			case <-resizeTicker.C:
				nw, nh := terminalSize(runtime.stdout)
				if nw != width || nh != height {
					width, height = nw, nh
					if err := draw(); err != nil {
						return err
					}
				}
			case ev, ok := <-terminal.input:
				if !ok || ev.err != nil {
					return errTerminalInputClosed
				}
				if ev.pasted {
					if model.finder != nil && model.finder.open {
						model.finder.appendPaste(ev.text)
					} else if model.searching {
						model.query += strings.ReplaceAll(ev.text, "\n", " ")
						model.scroll = 0
						model.ensureSelection()
					}
					if err := draw(); err != nil {
						return err
					}
					continue
				}
				if ev.mouse != nil {
					if req := model.handleMouse(*ev.mouse); req != nil {
						jumpReq = req
						return nil
					}
					model.ensureCurrentContent()
					if err := draw(); err != nil {
						return err
					}
					continue
				}
				if ev.key == "" {
					continue
				}
				req, quit := model.handleKey(ev.key)
				if req != nil {
					jumpReq = req
					return nil
				}
				if quit {
					return nil
				}
				model.ensureCurrentContent()
				if err := draw(); err != nil {
					return err
				}
			}
		}
	}()
	if jumpReq != nil {
		return runOFNavLoop(ctx, runtime, *jumpReq)
	}
	if errors.Is(err, errTerminalInputClosed) {
		return nil
	}
	return err
}

func (m *clipStudioModel) flash(msg string, tone ofTone) {
	m.toast = msg
	m.toastTone = tone
	m.toastUntil = time.Now().Add(3 * time.Second)
}

func (m *clipStudioModel) reload() {
	if items, err := m.service.List(m.ctx, clipboard.ListFilter{Limit: 120}); err == nil {
		m.items = items
		m.ensureSelection()
		m.ensureCurrentContent()
	}
}

func (m *clipStudioModel) visibleItems() []clipboard.Item {
	q := strings.ToLower(strings.TrimSpace(m.query))
	out := make([]clipboard.Item, 0, len(m.items))
	for _, it := range m.items {
		switch m.tab {
		case 1:
			if it.Kind != clipboard.KindText {
				continue
			}
		case 2:
			if it.Kind != clipboard.KindLink {
				continue
			}
		case 3:
			if it.Kind != clipboard.KindImage {
				continue
			}
		case 4:
			if it.Kind != clipboard.KindFile {
				continue
			}
		case 5:
			if !it.Pinned {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(it.Preview + " " + it.ID + " " + it.SourceApp + " " + it.SourceDevice + " " + string(it.Kind) + " " + strings.Join(it.Files, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

func (m *clipStudioModel) ensureSelection() {
	list := m.visibleItems()
	if len(list) == 0 {
		m.selectedID = ""
		m.scroll = 0
		return
	}
	idx := -1
	for i, it := range list {
		if it.ID == m.selectedID {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = 0
		m.selectedID = list[0].ID
		m.previewOff = 0
	}
	ps := maxInt(1, m.pageSize)
	if idx < m.scroll {
		m.scroll = idx
	} else if idx >= m.scroll+ps {
		m.scroll = idx - ps + 1
	}
}

func (m *clipStudioModel) currentItem() *clipboard.Item {
	for _, it := range m.visibleItems() {
		if it.ID == m.selectedID {
			cp := it
			return &cp
		}
	}
	return nil
}

func (m *clipStudioModel) ensureCurrentContent() {
	cur := m.currentItem()
	if cur == nil || (cur.Kind != clipboard.KindText && cur.Kind != clipboard.KindLink) {
		return
	}
	if _, ok := m.contentMap[cur.ID]; ok {
		return
	}
	content, err := m.service.ReadContent(m.ctx, *cur)
	if err != nil {
		m.contentMap[cur.ID] = cur.Preview
		return
	}
	m.contentMap[cur.ID] = string(content.Data)
}

func (m *clipStudioModel) move(delta int) {
	list := m.visibleItems()
	if len(list) == 0 {
		return
	}
	idx := 0
	for i, it := range list {
		if it.ID == m.selectedID {
			idx = i
			break
		}
	}
	idx = maxInt(0, minInt(len(list)-1, idx+delta))
	if list[idx].ID != m.selectedID {
		m.selectedID = list[idx].ID
		m.previewOff = 0
	}
	m.ensureSelection()
}

func (m *clipStudioModel) copyCurrent() {
	cur := m.currentItem()
	if cur == nil {
		return
	}
	content, err := m.service.ReadContent(m.ctx, *cur)
	if err != nil {
		m.flash("读取内容失败："+err.Error(), ofToneBad)
		return
	}
	if m.sysIO != nil {
		var writeErr error
		switch cur.Kind {
		case clipboard.KindImage:
			writeErr = m.sysIO.WriteImage(m.ctx, content.Data, content.MIME)
		case clipboard.KindFile:
			writeErr = m.sysIO.WriteFiles(m.ctx, cur.Files)
		default:
			writeErr = m.sysIO.WriteText(m.ctx, string(content.Data))
		}
		if writeErr != nil {
			if cur.Kind == clipboard.KindText || cur.Kind == clipboard.KindLink {
				msg := copyToClipboard(string(content.Data))
				m.flash(msg, ofToneGood)
				return
			}
			m.flash("复制失败："+writeErr.Error(), ofToneBad)
			return
		}
	}
	m.flash("✓ 已复制到系统剪贴板（"+formatClipBytes(cur.ByteSize)+"）", ofToneGood)
}

func (m *clipStudioModel) togglePinCurrent() {
	cur := m.currentItem()
	if cur == nil {
		return
	}
	nextPin := !cur.Pinned
	if _, err := m.service.SetPinned(m.ctx, cur.ID, nextPin); err != nil {
		m.flash("置顶操作失败："+err.Error(), ofToneBad)
		return
	}
	m.reload()
	if nextPin {
		m.flash("★ 已置顶该记录", ofToneWarn)
	} else {
		m.flash("已取消置顶", ofTonePink)
	}
}

func (m *clipStudioModel) deleteCurrent() {
	cur := m.currentItem()
	if cur == nil {
		return
	}
	if err := m.service.Delete(m.ctx, cur.ID); err != nil {
		m.flash("删除失败："+err.Error(), ofToneBad)
		return
	}
	delete(m.contentMap, cur.ID)
	m.reload()
	m.flash("✕ 已删除该剪贴板记录", ofToneWarn)
}

func (m *clipStudioModel) handleKey(key string) (*ofNavRequest, bool) {
	if m.finder != nil {
		if chosen, closed := m.finder.handleKey(key); closed {
			m.finder = nil
			if chosen != nil && !(chosen.Req.View == ofViewCommand && len(chosen.Req.Args) > 0 && chosen.Req.Args[0] == "clip") {
				req := chosen.Req
				return &req, false
			}
		}
		return nil, false
	}

	if m.searching {
		switch key {
		case "esc":
			m.searching = false
		case "enter":
			m.searching = false
		case "backspace":
			if len(m.query) > 0 {
				_, sz := utf8.DecodeLastRuneInString(m.query)
				m.query = m.query[:len(m.query)-sz]
				m.scroll = 0
				m.ensureSelection()
			}
		default:
			if strings.HasPrefix(key, "paste:") {
				m.query += strings.ReplaceAll(strings.TrimPrefix(key, "paste:"), "\n", " ")
			} else if len([]rune(key)) == 1 && key[0] >= 0x20 {
				m.query += key
			}
			m.scroll = 0
			m.ensureSelection()
		}
		return nil, false
	}

	switch key {
	case "ctrl-c", "q":
		return nil, true
	case "esc":
		if m.fullscreen {
			m.fullscreen = false
			m.previewOff = 0
			return nil, false
		}
		if m.query != "" {
			m.query = ""
			m.scroll = 0
			m.ensureSelection()
			return nil, false
		}
		return nil, true
	case "ctrl-k":
		p := newPickerPalette()
		m.finder = newOFFinder(buildDefaultFinderItems(p, ofSidebarSummary{}, nil))
		return nil, false
	case "up", "k":
		if m.fullscreen {
			m.previewOff = maxInt(0, m.previewOff-1)
		} else {
			m.move(-1)
		}
	case "down", "j":
		if m.fullscreen {
			m.previewOff++
		} else {
			m.move(1)
		}
	case "pgup":
		if m.fullscreen {
			m.previewOff = maxInt(0, m.previewOff-10)
		} else {
			m.move(-maxInt(1, m.pageSize/2))
		}
	case "pgdown":
		if m.fullscreen {
			m.previewOff += 10
		} else {
			m.move(maxInt(1, m.pageSize/2))
		}
	case "enter", "c", "y":
		m.copyCurrent()
	case "p":
		m.togglePinCurrent()
	case "x", "d":
		m.deleteCurrent()
	case "v", " ":
		m.fullscreen = !m.fullscreen
		m.previewOff = 0
	case "tab":
		m.tab = (m.tab + 1) % 6
		m.scroll = 0
		m.ensureSelection()
	case "shift-tab":
		m.tab = (m.tab + 5) % 6
		m.scroll = 0
		m.ensureSelection()
	case "/":
		m.searching = true
	case "r":
		m.reload()
		m.flash("✓ 已刷新剪贴板历史", ofToneGood)
	case "h":
		return &ofNavRequest{View: ofViewHome}, false
	}
	return nil, false
}

func (m *clipStudioModel) handleMouse(ev terminalMouseEvent) *ofNavRequest {
	if ev.wheel != 0 {
		if m.fullscreen {
			m.previewOff = maxInt(0, m.previewOff+ev.wheel*3)
		} else {
			m.move(ev.wheel * 2)
		}
		return nil
	}
	if ev.release || ev.button != 0 {
		return nil
	}
	if hit, ok := ofMatchNavDockHit(m.navHits, ev); ok {
		if hit.IsFinder {
			p := newPickerPalette()
			m.finder = newOFFinder(buildDefaultFinderItems(p, ofSidebarSummary{}, nil))
			return nil
		}
		if !(hit.Req.View == ofViewCommand && len(hit.Req.Args) > 0 && hit.Req.Args[0] == "clip") {
			req := hit.Req
			return &req
		}
		return nil
	}
	for _, ah := range m.actionHits {
		if ev.y == ah.y && ev.x >= ah.x && ev.x < ah.x+ah.width {
			switch {
			case strings.HasPrefix(ah.action, "tab:"):
				idx, _ := strconv.Atoi(strings.TrimPrefix(ah.action, "tab:"))
				m.tab = idx
				m.scroll = 0
				m.ensureSelection()
			case ah.action == "copy":
				m.copyCurrent()
			case ah.action == "pin":
				m.togglePinCurrent()
			case ah.action == "full":
				m.fullscreen = !m.fullscreen
				m.previewOff = 0
			}
			return nil
		}
	}
	if id, ok := m.rowHits[ev.y]; ok {
		now := time.Now()
		if id == m.lastClick && now.Sub(m.lastAt) < 420*time.Millisecond {
			m.selectedID = id
			m.copyCurrent()
			m.lastClick = ""
		} else {
			m.selectedID = id
			m.previewOff = 0
			m.lastClick = id
			m.lastAt = now
		}
		m.ensureSelection()
	}
	return nil
}

func (m *clipStudioModel) frame(width, height int) []string {
	p := newPickerPalette()
	s := newOFScreen(p, width)
	m.navHits = nil
	m.actionHits = nil
	m.rowHits = map[int]string{}

	lines := []string{""}
	navLine, ruleLine, navHits := ofRenderNavDockWithRule(p, ofViewCommand, "剪贴板", s.avail, 3, 2)
	m.navHits = navHits
	lines = append(lines, s.row(navLine), s.row(ruleLine))

	var txtCnt, urlCnt, imgCnt, fileCnt, pinCnt int
	for _, it := range m.items {
		if it.Pinned {
			pinCnt++
		}
		switch it.Kind {
		case clipboard.KindLink:
			urlCnt++
		case clipboard.KindImage:
			imgCnt++
		case clipboard.KindFile:
			fileCnt++
		default:
			txtCnt++
		}
	}

	titleLine := ofEnds(
		ofHeroInk(p, "剪贴板工作台 Clipboard")+"  "+ofWhisperText(p, fmt.Sprintf("共 %d 条 · ★ 置顶 %d", len(m.items), pinCnt)),
		ofDimText(p, "双击 / Enter 立即复制"),
		s.avail,
	)
	lines = append(lines, s.row(titleLine))

	railY := len(lines) + 1
	tabs := []ofTabItem{
		{Label: "全部", Count: fmt.Sprint(len(m.items)), HasCount: true, ActiveBG: ofPink, HasBG: true},
		{Label: "文本", Count: fmt.Sprint(txtCnt), HasCount: true, ActiveBG: [3]int{74, 144, 245}, HasBG: true},
		{Label: "链接", Count: fmt.Sprint(urlCnt), HasCount: true, ActiveBG: ofPink, HasBG: true},
		{Label: "图片", Count: fmt.Sprint(imgCnt), HasCount: true, ActiveBG: ofDeep, HasBG: true},
		{Label: "文件", Count: fmt.Sprint(fileCnt), HasCount: true, ActiveBG: ofGood, HasBG: true},
		{Label: "★ 置顶", Count: fmt.Sprint(pinCnt), HasCount: true, ActiveBG: ofWarn, HasBG: true},
	}
	copyBtn := ofSolidChip(p, "复制 Enter", ofGood)
	copyW := ofSize(copyBtn)
	railStr, railHits := ofRenderTabRail(p, tabs, m.tab, maxInt(28, s.avail-copyW-2), 3, railY, "tab")
	m.actionHits = append(m.actionHits, railHits...)
	m.actionHits = append(m.actionHits, terminalActionHit{
		x:      3 + s.avail - copyW,
		y:      railY,
		width:  copyW,
		action: "copy",
	})
	lines = append(lines, s.row(ofEnds(railStr, copyBtn, s.avail)))

	var statusLine string
	if m.searching {
		statusLine = ofInk(p, "⌕ 筛选：", ofPink) + ofHeroInk(p, m.query) + ofInk(p, "_", ofPink) + "  " + ofWhisperText(p, "Enter 完成 · Esc 退出")
	} else if m.toast != "" && time.Now().Before(m.toastUntil) {
		c := ofGood
		if m.toastTone == ofToneWarn {
			c = ofWarn
		} else if m.toastTone == ofToneBad {
			c = ofBad
		} else if m.toastTone == ofTonePink {
			c = ofPink
		}
		statusLine = ofInk(p, m.toast, c)
	} else if m.query != "" {
		statusLine = ofInk(p, "⌕ 筛选："+m.query, ofPink) + "  " + ofWhisperText(p, "Esc 清除")
	}
	lines = append(lines, s.row(statusLine))

	if m.finder != nil && m.finder.open {
		for _, fl := range m.finder.render(p, s.avail, maxInt(10, height-len(lines)-2), len(lines)+1) {
			lines = append(lines, s.row(fl))
		}
	} else {
		bodyStartY := len(lines) + 1
		bodyH := maxInt(8, height-len(lines)-2)
		now := time.Now()
		list := m.visibleItems()

		if m.fullscreen {
			previewLines := m.buildPreviewLines(p, maxInt(20, s.avail-4), bodyH-2, now)
			for len(previewLines) < bodyH-2 {
				previewLines = append(previewLines, "")
			}
			card := ofCardMeta(p, "全屏内容详情", "↑↓/滚轮 滚动 · v/Esc 返回双栏", previewLines[:bodyH-2], s.avail, ofTonePink)
			for _, ln := range card {
				lines = append(lines, s.row(ln))
			}
		} else {
			wide := s.avail >= 92
			leftW := s.avail
			rightW := 0
			if wide {
				leftW = maxInt(44, s.avail*52/100)
				rightW = s.avail - leftW - 2
			}

			innerLeft := maxInt(20, leftW-4)
			m.pageSize = maxInt(2, (bodyH-2)/2)
			m.ensureSelection()

			leftLines := make([]string, 0, bodyH-2)
			if len(list) == 0 {
				leftLines = append(leftLines,
					"",
					ofDimText(p, "  当前筛选下暂无剪贴板记录"),
					ofWhisperText(p, "  按 Tab 切换类型，或按 r 刷新历史"),
				)
			} else {
				end := minInt(len(list), m.scroll+m.pageSize)
				for i := m.scroll; i < end; i++ {
					it := list[i]
					sel := it.ID == m.selectedID
					badge, _ := ofClipKindBadge(p, it.Kind)
					pin := ""
					if it.Pinned {
						pin = ofInk(p, "★ ", ofWarn)
					}
					preview := lsCleanLine(it.Preview)
					if preview == "" {
						if it.Kind == clipboard.KindImage && it.Width > 0 {
							preview = fmt.Sprintf("图片 %dx%d", it.Width, it.Height)
						} else if len(it.Files) > 0 {
							preview = ofTildePath(it.Files[0])
						} else {
							preview = "—"
						}
					}
					lead := ofCursor(p, sel) + badge + " " + pin
					titleStyled := ofInk(p, preview, ofText)
					if sel {
						titleStyled = ofBold(p, preview)
					}
					line1 := lead + ofCut(titleStyled, maxInt(8, innerLeft-ofSize(lead)-1))

					metaParts := []string{
						fmt.Sprintf("#%d", i+1),
						formatClipBytes(it.ByteSize),
						ofClipHumanTime(now, it.LastSeenAtMs),
					}
					if it.SourceApp != "" {
						metaParts = append(metaParts, it.SourceApp)
					}
					line2 := "      " + ofWhisperText(p, ofCut(strings.Join(metaParts, " · "), maxInt(10, innerLeft-6)))

					if sel {
						bg := ofBG(p, ofRaisedRGB(p))
						if bg != "" {
							line1 = bg + cliKeepBG(ofPad(line1, innerLeft), bg) + "\x1b[49m"
							line2 = bg + cliKeepBG(ofPad(line2, innerLeft), bg) + "\x1b[49m"
						}
					}
					y1 := bodyStartY + 1 + len(leftLines)
					m.rowHits[y1] = it.ID
					m.rowHits[y1+1] = it.ID
					leftLines = append(leftLines, line1, line2)
				}
			}
			for len(leftLines) < bodyH-2 {
				leftLines = append(leftLines, "")
			}
			leftCard := ofCardMeta(p, fmt.Sprintf("历史记录 · %d 条", len(list)), "Enter 复制 · v 全屏", leftLines[:bodyH-2], leftW, ofToneDim)

			if !wide {
				for _, ln := range leftCard {
					lines = append(lines, s.row(ln))
				}
			} else {
				rightLines := m.buildPreviewLines(p, maxInt(18, rightW-4), bodyH-2, now)
				for len(rightLines) < bodyH-2 {
					rightLines = append(rightLines, "")
				}
				rightCard := ofCardMeta(p, "实时内容预览与元信息", "p 置顶 · x 删除", rightLines[:bodyH-2], rightW, ofTonePink)
				maxR := maxInt(len(leftCard), len(rightCard))
				for i := 0; i < maxR; i++ {
					l, r := "", ""
					if i < len(leftCard) {
						l = leftCard[i]
					}
					if i < len(rightCard) {
						r = rightCard[i]
					}
					lines = append(lines, s.row(ofPad(l, leftW)+"  "+r))
				}
			}
		}
	}

	for len(lines) < height-2 {
		lines = append(lines, s.row(""))
	}
	if len(lines) > height-2 {
		lines = lines[:height-2]
	}

	foot := ofFoot(p, []ofKey{
		{"↑↓", "选择"},
		{"Enter/c", "复制"},
		{"v", "全屏预览"},
		{"p", "置顶"},
		{"x", "删除"},
		{"/", "筛选"},
		{"Tab", "类型"},
		{"r", "刷新"},
		{"q", "退出"},
	}, "aih clip", s.avail)
	lines = append(lines, s.row(foot), "")
	return lines
}

func (m *clipStudioModel) buildPreviewLines(p pickerPalette, innerW, maxH int, now time.Time) []string {
	cur := m.currentItem()
	if cur == nil {
		return []string{ofDimText(p, "未选中任何剪贴板记录")}
	}
	badge, kindRGB := ofClipKindBadge(p, cur.Kind)
	shortID := cur.ID
	if len(shortID) > 10 {
		shortID = shortID[:10]
	}
	head := badge + "  " + ofHeroInk(p, ofClipKindLabel(cur.Kind)) + "  " + ofWhisperText(p, shortID)
	if cur.Pinned {
		head += "  " + ofInk(p, "★ 已置顶", ofWarn)
	}
	meta := ofDimText(p, fmt.Sprintf("%s · %s · 出现 %d 次 · %s",
		formatClipBytes(cur.ByteSize), cur.MIME, cur.SeenCount, ofClipHumanTime(now, cur.LastSeenAtMs)))
	lines := []string{head, meta}
	if cur.SourceApp != "" || cur.SourceDevice != "" {
		lines = append(lines, ofWhisperText(p, "来源："+strings.TrimSpace(nonEmptyOr(cur.SourceApp, "")+" "+nonEmptyOr(cur.SourceDevice, ""))))
	}
	lines = append(lines, ofRuleLine(p, innerW))

	switch cur.Kind {
	case clipboard.KindImage:
		if cur.Width > 0 && cur.Height > 0 {
			lines = append(lines, ofInk(p, fmt.Sprintf("图片分辨率：%d × %d px", cur.Width, cur.Height), kindRGB))
		}
		if cur.BlobPath != "" {
			lines = append(lines, ofDimText(p, "Blob："+ofCut(ofTildePath(cur.BlobPath), maxInt(10, innerW-6))))
		}
		lines = append(lines, "", ofWhisperText(p, "按 Enter / c 将图片写入系统剪贴板"))
	case clipboard.KindFile:
		lines = append(lines, ofInk(p, fmt.Sprintf("包含 %d 个文件：", len(cur.Files)), ofGood))
		for i, f := range cur.Files {
			if len(lines) >= maxH {
				break
			}
			lines = append(lines, ofDimText(p, fmt.Sprintf("%2d. ", i+1))+ofInk(p, ofCut(ofTildePath(f), maxInt(10, innerW-5)), ofText))
		}
	default:
		raw := m.contentMap[cur.ID]
		if raw == "" {
			raw = cur.Preview
		}
		raw = strings.ReplaceAll(raw, "\r\n", "\n")
		srcLines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
		numW := len(strconv.Itoa(len(srcLines))) + 1
		if numW < 3 {
			numW = 3
		}
		wrapW := maxInt(12, innerW-numW-3)
		var rendered []string
		for idx, rl := range srcLines {
			wrapped := ofWrap(rl, wrapW)
			if len(wrapped) == 0 {
				wrapped = []string{""}
			}
			for wi, wl := range wrapped {
				lnNo := strings.Repeat(" ", numW)
				if wi == 0 {
					lnNo = ofLeft(ofWhisperText(p, strconv.Itoa(idx+1)), numW)
				}
				c := ofText
				if cur.Kind == clipboard.KindLink {
					c = ofPink
				}
				rendered = append(rendered, lnNo+ofWhisperText(p, " │ ")+ofInk(p, wl, c))
			}
		}
		avail := maxInt(2, maxH-len(lines))
		start := minInt(m.previewOff, maxInt(0, len(rendered)-avail))
		m.previewOff = start
		end := minInt(len(rendered), start+avail)
		lines = append(lines, rendered[start:end]...)
	}
	return lines
}
