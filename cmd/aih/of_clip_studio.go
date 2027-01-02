package main

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	rowW := ofHUDCardInnerWidth(h.width)
	idxW, pinW, kindW, sizeW, clockW := 4, 2, 5, 8, 16
	if rowW < 78 {
		clockW = 11
	}
	prevW := maxInt(14, rowW-idxW-pinW-kindW-sizeW-clockW-7)

	type dayBucket struct {
		label string
		rows  []struct {
			idx  int
			item clipboard.Item
		}
	}
	var buckets []*dayBucket
	bucketMap := map[string]*dayBucket{}
	for i, it := range items {
		dayLbl := ofDayGroupHeaderCN(it.LastSeenAtMs, now)
		b, exists := bucketMap[dayLbl]
		if !exists {
			b = &dayBucket{label: dayLbl}
			bucketMap[dayLbl] = b
			buckets = append(buckets, b)
		}
		b.rows = append(b.rows, struct {
			idx  int
			item clipboard.Item
		}{idx: i + 1, item: it})
	}

	for bi, b := range buckets {
		metaHint := fmt.Sprintf("%d 条", len(b.rows))
		if bi == 0 {
			metaHint = fmt.Sprintf("%d 条 · 直接运行 aih clip 进入交互工作台", len(b.rows))
		}
		h.Section(b.label, ofWhisperText(p, metaHint))
		h.Row(ofPad(ofDimText(p, "序号"), idxW) + " " +
			ofPad("", pinW) +
			ofPad(ofDimText(p, "类型"), kindW) + " " +
			ofPad(ofDimText(p, "内容摘要"), prevW) + "  " +
			ofLeft(ofDimText(p, "大小"), sizeW) + "  " +
			ofLeft(ofDimText(p, "时间"), clockW))
		h.Row(ofRuleLine(p, rowW))

		for ri, entry := range b.rows {
			item := entry.item
			shortID := item.ID
			if len(shortID) > 7 {
				shortID = shortID[:7]
			}
			ref := "#" + strconv.Itoa(entry.idx)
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
			clockStr := ofExactChineseTime(item.LastSeenAtMs, now)
			if clockW <= 12 {
				clockStr = ofCompactChineseTime(item.LastSeenAtMs, now)
			}
			h.Row(ofPad(ofInk(p, ref, ofPink), idxW) + " " +
				pin +
				ofPad(badge, kindW) + " " +
				ofPad(ofInk(p, ofCut(preview, prevW), ofText), prevW) + "  " +
				ofLeft(ofDimText(p, formatClipBytes(item.ByteSize)), sizeW) + "  " +
				ofLeft(ofDimText(p, ofCut(clockStr, clockW)), clockW))

			relAge := ofRelativeAgeCN(item.LastSeenAtMs, now)
			subParts := []string{}
			if relAge != "" {
				subParts = append(subParts, relAge)
			}
			if item.SeenCount > 1 {
				subParts = append(subParts, fmt.Sprintf("复用 %d 次", item.SeenCount))
			}
			if item.SourceApp != "" {
				subParts = append(subParts, item.SourceApp)
			}
			if len(subParts) > 0 {
				h.Row(strings.Repeat(" ", idxW+pinW+kindW+2) + ofWhisperText(p, ofCut(strings.Join(subParts, " · "), maxInt(14, rowW-idxW-pinW-kindW-2))))
			}
			if ri < len(b.rows)-1 {
				h.Row("")
			}
		}
	}

	h.KeycapFooter([][2]string{
		{"aih clip", "交互工作台"},
		{"aih clip show #1", "交互详情"},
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

	var staticInlineImg string
	if item.Kind == clipboard.KindImage && len(content.Data) > 0 {
		dec := ofDecodeImageBytes(content.Data)
		if dec != nil && dec.img != nil {
			maxCols := maxInt(16, minInt(h.inner-4, 84))
			maxRows := 20
			if seq, pw, ph, proto := ofBuildStaticInlineImage(runtime.stdout, dec, p, maxCols, maxRows); seq != "" {
				staticInlineImg = seq
				h.Section("终端高清图片预览", ofDimText(p, fmt.Sprintf("%d×%d px · 渲染 %d×%dpx · ✦ %s", dec.srcW, dec.srcH, pw, ph, proto.label())))
				if len(dec.palette) > 0 {
					h.KV("主色板", ofDimText(p, ofFormatPaletteHex(dec.palette)), 12)
				}
				h.Row(ofWhisperText(p, "高清原图直接渲染于下方（如需交互式全屏赏析请执行 aih clip show #1）"))
			} else {
				cellW, cellH := ofTerminalCellPixelAspect(runtime.stdout)
				if rendered := ofRenderImageCanvas(p, dec, maxCols, maxRows, ofImgModeQuadrant, cellW, cellH); rendered != nil {
					h.Section("终端图片预览", ofDimText(p, fmt.Sprintf("%d×%d px · ▚ 精细像素", dec.srcW, dec.srcH)))
					lines, _, _ := ofRenderFramedImageBlock(p, dec, rendered, h.inner, ofImgModeQuadrant, true)
					for _, il := range lines {
						h.Row(il)
					}
				}
			}
		}
	}

	if item.Kind == clipboard.KindText || item.Kind == clipboard.KindLink {
		text := strings.ReplaceAll(string(content.Data), "\r\n", "\n")
		rawLines := strings.Split(strings.TrimRight(text, "\n"), "\n")
		h.Section("内容预览", ofDimText(p, fmt.Sprintf("%d 行 · %d 字符", len(rawLines), utf8.RuneCountInString(text))))

		const maxLines = 42
		rowW := maxInt(40, h.inner)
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
	if staticInlineImg != "" {
		_, _ = fmt.Fprintln(runtime.stdout, "\n  "+staticInlineImg)
	}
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

type clipStudioOptions struct {
	InitialKind     clipboard.Kind
	InitialSelectID string
	StartFullscreen bool
	InitialLimit    int
}

type clipStudioModel struct {
	ctx            context.Context
	output         io.Writer
	service        *clipboard.Service
	sysIO          clipboardio.Writer
	items          []clipboard.Item
	contentMap     map[string]string
	blobPathMap    map[string]string
	imgCache       *ofImageCache
	imgMode        ofImageRenderMode
	pendingGraphic *ofImagePlacement
	tab            int // 0=全部 1=文本 2=链接 3=图片 4=文件 5=置顶
	timeFilter int // 0=全部时间 1=今天 2=近24h 3=近7天 4=近30天
	limit      int
	query      string
	searching  bool
	fullscreen bool // v 切换全屏正文预览
	previewOff int
	selectedID string
	scroll     int
	pageSize   int
	splitX     int
	animFrame  int
	revealAt   time.Time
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

var clipTimeFilterLabels = []string{"全部时间", "今天", "近 24h", "近 7 天", "近 30 天"}

func runClipStudio(ctx context.Context, runtime commandRuntime, service *clipboard.Service, sysIO clipboardio.Writer, initialKind clipboard.Kind) error {
	return runClipStudioWithOptions(ctx, runtime, service, sysIO, clipStudioOptions{
		InitialKind:  initialKind,
		InitialLimit: 200,
	})
}

func runClipStudioWithOptions(ctx context.Context, runtime commandRuntime, service *clipboard.Service, sysIO clipboardio.Writer, opts clipStudioOptions) error {
	var jumpReq *ofNavRequest
	err := func() error {
		terminal, err := openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
		if err != nil || terminal == nil {
			return err
		}
		defer func() {
			if jumpReq != nil {
				ofPrepareNavTransition(runtime.stdout, *jumpReq)
			}
			terminal.close()
		}()

		if providerTerminalTitleEnabled(runtime) {
			terminaltitle.Write(runtime.stdout, "aih · 剪贴板工作台")
		}

		initTab := 0
		switch opts.InitialKind {
		case clipboard.KindText:
			initTab = 1
		case clipboard.KindLink:
			initTab = 2
		case clipboard.KindImage:
			initTab = 3
		case clipboard.KindFile:
			initTab = 4
		}
		lim := opts.InitialLimit
		if lim < 120 {
			lim = 200
		}

		items, _ := service.List(ctx, clipboard.ListFilter{Limit: lim})
		model := &clipStudioModel{
			ctx:         ctx,
			output:      runtime.stdout,
			service:     service,
			sysIO:       sysIO,
			items:       items,
			contentMap:  map[string]string{},
			blobPathMap: map[string]string{},
			imgCache:    newOFImageCache(),
			imgMode:     ofDefaultImageMode(),
			tab:         initTab,
			limit:       lim,
			fullscreen:  opts.StartFullscreen,
			selectedID:  opts.InitialSelectID,
			revealAt:    time.Now(),
			rowHits:     map[int]string{},
		}
		model.ensureSelection()
		model.ensureCurrentContent()

		width, height := terminalSize(runtime.stdout)
		draw := func() error {
			lines := model.frame(width, height)
			return terminal.screen.DrawWithGraphic(lines, width, height, model.pendingGraphic)
		}
		if err := draw(); err != nil {
			return err
		}

		frameTicker := time.NewTicker(45 * time.Millisecond)
		defer frameTicker.Stop()
		pulseTicker := time.NewTicker(140 * time.Millisecond)
		defer pulseTicker.Stop()
		livePollTicker := time.NewTicker(1800 * time.Millisecond)
		defer livePollTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-terminal.signals:
				return errTerminalInputClosed
			case <-frameTicker.C:
				nw, nh := terminalSize(runtime.stdout)
				need := false
				if nw != width || nh != height {
					width, height = nw, nh
					need = true
				}
				if _, animating := ofRevealProgress(model.revealAt, time.Now(), 240*time.Millisecond); animating {
					need = true
				}
				if model.toast != "" && !time.Now().Before(model.toastUntil) {
					model.toast = ""
					need = true
				}
				if need {
					if err := draw(); err != nil {
						return err
					}
				}
			case <-pulseTicker.C:
				if terminalMotionEnabled() {
					model.animFrame++
					if (model.toast != "" && time.Now().Before(model.toastUntil)) || model.animFrame%3 == 0 {
						if err := draw(); err != nil {
							return err
						}
					}
				}
			case <-livePollTicker.C:
				prevTopID := ""
				prevTopTs := int64(0)
				if len(model.items) > 0 {
					prevTopID = model.items[0].ID
					prevTopTs = model.items[0].LastSeenAtMs
				}
				prevCount := len(model.items)
				if fresh, rErr := service.List(ctx, clipboard.ListFilter{Limit: model.limit}); rErr == nil {
					changed := len(fresh) != prevCount
					newCaptured := false
					if len(fresh) > 0 && (fresh[0].ID != prevTopID || fresh[0].LastSeenAtMs != prevTopTs) {
						changed = true
						newCaptured = prevTopID != ""
					}
					if changed {
						model.items = fresh
						if newCaptured && model.scroll == 0 && !model.fullscreen {
							model.selectedID = fresh[0].ID
							model.previewOff = 0
							model.revealAt = time.Now()
							model.flash("捕获最新剪贴板记录 · "+ofExactChineseTime(fresh[0].LastSeenAtMs, time.Now()), ofTonePink)
						}
						model.ensureSelection()
						model.ensureCurrentContent()
						if err := draw(); err != nil {
							return err
						}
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

// runClipStatusWorkbench 独立执行 `aih clip status` 时的交互式宋瓷状态工作台。
func runClipStatusWorkbench(ctx context.Context, runtime commandRuntime, service *clipboard.Service, sysIO clipboardio.Writer) error {
	buildSpec := func(c context.Context) (*ofWorkbenchSpec, error) {
		status, err := service.Status(c)
		if err != nil {
			return nil, err
		}
		capLbl, capRGB := "已暂停", ofWarn
		if !status.Capture.Supported {
			capLbl, capRGB = "不支持", ofBad
		} else if status.Capture.Running {
			capLbl, capRGB = "监听中", ofGood
		} else if status.Capture.Enabled {
			capLbl, capRGB = "已启用", ofPink
		}
		syncLbl, syncRGB := "仅本机", ofDim
		if status.Sync.Enabled {
			syncLbl, syncRGB = "加密同步中", ofGood
		}
		items := []ofWorkbenchItem{
			{
				ID:       "history-entry",
				Icon:     "◆",
				IconRGB:  ofPink,
				Title:    fmt.Sprintf("打开剪贴板历史工作台（%d 条记录 · ★ %d 置顶）", status.ItemCount, status.PinnedCount),
				Subtitle: "按 Enter 立即进入实时预览、按时间筛选与一键复制工作台",
				Badge:    "进入工作台",
				BadgeRGB: ofPink,
				Category: "overview",
				CopyText: "aih clip",
				Tone:     ofTonePink,
				Detail: func(p pickerPalette, w int) []string {
					return []string{
						ofBold(p, "剪贴板历史工作台"),
						"",
						ofEnds(ofDimText(p, "历史总量"), ofBold(p, fmt.Sprintf("%d 条", status.ItemCount)), w),
						ofEnds(ofDimText(p, "置顶条目"), ofInk(p, fmt.Sprintf("★ %d 条", status.PinnedCount), ofWarn), w),
						ofEnds(ofDimText(p, "运行平台"), status.Platform, w),
						ofEnds(ofDimText(p, "设备名称"), nonEmptyOr(status.DeviceName, "本机"), w),
						"",
						ofDimText(p, "按 Enter 直接切入交互式剪贴板历史工作台。"),
					}
				},
			},
			{
				ID:       "capture",
				Icon:     "●",
				IconRGB:  capRGB,
				Title:    "剪贴板采集引擎",
				Subtitle: fmt.Sprintf("开关：%v · 系统能力：%v · 监听：%v", status.Capture.Enabled, status.Capture.Supported, status.Capture.Running),
				Badge:    capLbl,
				BadgeRGB: capRGB,
				Category: "overview",
				CopyText: "aih clip enable",
				Tone:     ofToneGood,
				Detail: func(p pickerPalette, w int) []string {
					reason := nonEmptyOr(status.Capture.Reason, "正常就绪")
					return []string{
						ofBold(p, "本地剪贴板采集状态"),
						"",
						ofEnds(ofDimText(p, "采集开关"), ofBoolText(p, status.Capture.Enabled), w),
						ofEnds(ofDimText(p, "系统支持"), ofBoolText(p, status.Capture.Supported), w),
						ofEnds(ofDimText(p, "实时监听"), ofBoolText(p, status.Capture.Running), w),
						ofEnds(ofDimText(p, "说明"), ofDimText(p, ofCut(reason, maxInt(10, w-10))), w),
						"",
						ofDimText(p, "常用控制命令（y 复制）"),
						ofInk(p, "aih clip enable  /  aih clip disable", ofPink),
					}
				},
			},
			{
				ID:       "sync",
				Icon:     "◈",
				IconRGB:  syncRGB,
				Title:    "端到端加密同步",
				Subtitle: "目标：" + nonEmptyOr(status.Sync.TargetProfileName, nonEmptyOr(status.Sync.TargetProfileID, "未绑定")) + " · 指纹：" + nonEmptyOr(status.KeyFingerprint, "—"),
				Badge:    syncLbl,
				BadgeRGB: syncRGB,
				Category: "sync",
				CopyText: "aih clip sync --once",
				Tone:     ofTonePink,
				Detail: func(p pickerPalette, w int) []string {
					return []string{
						ofBold(p, "跨设备加密同步"),
						"",
						ofEnds(ofDimText(p, "同步状态"), ofInk(p, syncLbl, syncRGB), w),
						ofEnds(ofDimText(p, "同步目标"), nonEmptyOr(status.Sync.TargetProfileName, nonEmptyOr(status.Sync.TargetProfileID, "—")), w),
						ofEnds(ofDimText(p, "设备 ID"), ofDimText(p, ofCut(status.DeviceID, maxInt(10, w-10))), w),
						ofEnds(ofDimText(p, "密钥指纹"), ofDimText(p, nonEmptyOr(status.KeyFingerprint, "—")), w),
						"",
						ofDimText(p, "立即同步命令（y 复制）"),
						ofInk(p, "aih clip sync --once", ofPink),
					}
				},
			},
		}
		for _, tr := range status.Transports {
			t := tr
			tIcon, tRGB, tBadge, tTone := "○", ofDim, "未就绪", ofToneDim
			if t.Available {
				tIcon, tRGB, tBadge, tTone = "●", ofGood, "可用", ofToneGood
			}
			lbl := nonEmptyOr(t.Label, t.Name)
			items = append(items, ofWorkbenchItem{
				ID:       "tr:" + t.Name,
				Icon:     tIcon,
				IconRGB:  tRGB,
				Title:    "传输通道 · " + lbl,
				Subtitle: nonEmptyOr(t.Detail, "系统内置传输通道"),
				Badge:    tBadge,
				BadgeRGB: tRGB,
				Category: "transport",
				CopyText: nonEmptyOr(t.Detail, lbl),
				Tone:     tTone,
				Detail: func(p pickerPalette, w int) []string {
					return []string{
						ofBold(p, lbl),
						"",
						ofEnds(ofDimText(p, "可用状态"), ofInk(p, tBadge, tRGB), w),
						ofEnds(ofDimText(p, "通道标识"), t.Name, w),
						ofEnds(ofDimText(p, "通道详情"), ofDimText(p, nonEmptyOr(t.Detail, "内置")), w),
					}
				},
			})
		}

		p := newPickerPalette()
		return &ofWorkbenchSpec{
			PageName:    "剪贴板状态",
			WindowTitle: "aih · 剪贴板状态工作台",
			Heading:     "剪贴板引擎与同步状态 · Clipboard Status",
			Subtitle:    nonEmptyOr(status.DeviceName, "本机") + " · " + status.Platform + " · 按 Enter 打开剪贴板历史",
			TopStats: []ofStat{
				{dot: capRGB, words: capLbl, hot: true},
				{dot: ofPink, words: fmt.Sprintf("%d 条历史", status.ItemCount)},
			},
			Tiles: []ofTileSpec{
				{Title: "历史记录", Value: fmt.Sprint(status.ItemCount), Sub: ofDimText(p, fmt.Sprintf("★ 置顶 %d 条", status.PinnedCount)), ValueRGB: ofPink, HasColor: true},
				{Title: "采集状态", Value: capLbl, Sub: ofDimText(p, status.Platform), ValueRGB: capRGB, HasColor: true},
				{Title: "加密同步", Value: syncLbl, Sub: ofDimText(p, nonEmptyOr(status.Sync.TargetProfileName, "本机库")), ValueRGB: syncRGB, HasColor: true},
				{Title: "传输通道", Value: fmt.Sprint(len(status.Transports)), Sub: ofDimText(p, "Relay / WG / TS"), ValueRGB: ofGood, HasColor: true},
			},
			Tabs: []ofWorkbenchTab{
				{Key: "", Label: "全部"},
				{Key: "overview", Label: "采集与概览"},
				{Key: "sync", Label: "加密同步"},
				{Key: "transport", Label: "传输通道"},
			},
			ListTitle:   "状态节点",
			DetailTitle: "配置与诊断详情",
			EnterHint:   "进入剪贴板",
			Items:       items,
		}, nil
	}

	spec, err := buildSpec(ctx)
	if err != nil {
		return err
	}
	openHistory := false
	spec.OnEnter = func(_ context.Context, item ofWorkbenchItem) (string, bool) {
		if item.ID == "history-entry" {
			openHistory = true
			return "", true
		}
		return "", false
	}
	spec.OnRefresh = buildSpec
	if err := runOFWorkbench(ctx, runtime, spec); err != nil {
		return err
	}
	if openHistory {
		return runClipStudio(ctx, runtime, service, sysIO, "")
	}
	return nil
}

func (m *clipStudioModel) flash(msg string, tone ofTone) {
	m.toast = msg
	m.toastTone = tone
	m.toastUntil = time.Now().Add(3 * time.Second)
}

func (m *clipStudioModel) reload() {
	lim := m.limit
	if lim < 120 {
		lim = 200
	}
	if items, err := m.service.List(m.ctx, clipboard.ListFilter{Limit: lim}); err == nil {
		m.items = items
		m.revealAt = time.Now()
		m.ensureSelection()
		m.ensureCurrentContent()
	}
}

func (m *clipStudioModel) matchesTimeFilter(it clipboard.Item, now time.Time) bool {
	if m.timeFilter == 0 || it.LastSeenAtMs <= 0 {
		return true
	}
	t := time.UnixMilli(it.LastSeenAtMs).In(now.Location())
	switch m.timeFilter {
	case 1:
		y1, m1, d1 := now.Date()
		y2, m2, d2 := t.Date()
		return y1 == y2 && m1 == m2 && d1 == d2
	case 2:
		return now.Sub(t) <= 24*time.Hour
	case 3:
		return now.Sub(t) <= 7*24*time.Hour
	case 4:
		return now.Sub(t) <= 30*24*time.Hour
	default:
		return true
	}
}

func (m *clipStudioModel) visibleItems() []clipboard.Item {
	now := time.Now()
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
		if !m.matchesTimeFilter(it, now) {
			continue
		}
		if q != "" {
			timeText := ofExactChineseTime(it.LastSeenAtMs, now) + " " + ofDayGroupHeaderCN(it.LastSeenAtMs, now)
			hay := strings.ToLower(it.Preview + " " + it.ID + " " + it.SourceApp + " " + it.SourceDevice + " " + string(it.Kind) + " " + strings.Join(it.Files, " ") + " " + timeText)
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
	if cur == nil {
		return
	}
	if cur.Kind == clipboard.KindImage {
		if m.imgCache == nil {
			m.imgCache = newOFImageCache()
		}
		if _, ok := m.imgCache.getDecoded(cur.ID); ok {
			return
		}
		content, err := m.service.ReadContent(m.ctx, *cur)
		if err != nil {
			m.imgCache.putDecoded(cur.ID, &ofDecodedImage{errText: "读取图片失败：" + lsCleanLine(err.Error())})
			return
		}
		if content.AbsoluteBlobPath != "" {
			m.blobPathMap[cur.ID] = content.AbsoluteBlobPath
		}
		m.imgCache.putDecoded(cur.ID, ofDecodeImageBytes(content.Data))
		return
	}
	if cur.Kind != clipboard.KindText && cur.Kind != clipboard.KindLink {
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
	delete(m.blobPathMap, cur.ID)
	if m.imgCache != nil {
		m.imgCache.evict(cur.ID)
	}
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
	case "g", "G":
		m.imgMode = ofNextImageMode(m.imgMode)
		m.flash("图片渲染引擎："+m.imgMode.label(), ofTonePink)
	case "o", "O":
		if cur := m.currentItem(); cur != nil && cur.Kind == clipboard.KindImage {
			content, readErr := m.service.ReadContent(m.ctx, *cur)
			if readErr != nil {
				m.flash("读取原图失败："+lsCleanLine(readErr.Error()), ofToneWarn)
			} else {
				if content.AbsoluteBlobPath != "" {
					m.blobPathMap[cur.ID] = content.AbsoluteBlobPath
				}
				if _, err := ofOpenImageInSystemViewer(content.AbsoluteBlobPath, nonEmptyOr(content.MIME, cur.MIME), cur.SHA256, content.Data); err != nil {
					m.flash("打开原图失败："+lsCleanLine(err.Error()), ofToneWarn)
				} else {
					m.flash("已在系统看图器（预览）打开原图", ofToneGood)
				}
			}
		}
	case "s", "S":
		if cur := m.currentItem(); cur != nil && cur.Kind == clipboard.KindImage {
			m.ensureCurrentContent()
			if m.imgCache != nil {
				if dec, ok := m.imgCache.getDecoded(cur.ID); ok && dec != nil && len(dec.palette) > 0 {
					hexStr := ofFormatPaletteHex(dec.palette)
					if err := copyTerminalText(m.ctx, hexStr); err != nil {
						m.flash("复制色板失败", ofToneWarn)
					} else {
						m.flash("✓ 已复制主色板 "+hexStr, ofToneGood)
					}
				}
			}
		}
	case "tab":
		m.tab = (m.tab + 1) % 6
		m.scroll = 0
		m.revealAt = time.Now()
		m.ensureSelection()
	case "shift-tab":
		m.tab = (m.tab + 5) % 6
		m.scroll = 0
		m.revealAt = time.Now()
		m.ensureSelection()
	case "t", "T":
		m.timeFilter = (m.timeFilter + 1) % len(clipTimeFilterLabels)
		m.scroll = 0
		m.revealAt = time.Now()
		m.ensureSelection()
		m.flash("时间筛选："+clipTimeFilterLabels[m.timeFilter], ofTonePink)
	case "/":
		m.searching = true
	case "r":
		m.reload()
		m.flash("已刷新剪贴板历史", ofToneGood)
	case "h":
		return &ofNavRequest{View: ofViewHome}, false
	}
	return nil, false
}

func (m *clipStudioModel) handleMouse(ev terminalMouseEvent) *ofNavRequest {
	if ev.wheel != 0 {
		if m.fullscreen || (m.splitX > 0 && ev.x >= m.splitX) {
			m.previewOff = maxInt(0, m.previewOff+ev.wheel*3)
		} else {
			m.move(ev.wheel)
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
				m.revealAt = time.Now()
				m.ensureSelection()
			case strings.HasPrefix(ah.action, "time:"):
				idx, _ := strconv.Atoi(strings.TrimPrefix(ah.action, "time:"))
				m.timeFilter = idx
				m.scroll = 0
				m.revealAt = time.Now()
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
	m.pendingGraphic = nil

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

	topStats := []ofStat{
		{dot: ofPink, words: fmt.Sprintf("%d 条", len(m.items))},
	}
	if pinCnt > 0 {
		topStats = append(topStats, ofStat{dot: ofWarn, words: fmt.Sprintf("★ %d 置顶", pinCnt)})
	}
	navLine, ruleLine, navHits := ofRenderNavDockWithRule(p, ofViewCommand, "剪贴板", s.avail, 3, 2)
	m.navHits = navHits
	lines := []string{
		s.row(ofTopBar(p, s.avail, "剪贴板", topStats)),
		s.row(navLine),
		s.row(ruleLine),
	}

	now := time.Now()
	titleRight := ofLivePulseBadge(p, "实时监听", m.animFrame, ofGood)
	if toastStr := ofAnimatedToast(p, m.toast, m.toastTone, now, m.toastUntil, 3*time.Second); toastStr != "" {
		titleRight = toastStr
	}
	titleLine := ofEnds(
		ofHeroInk(p, "剪贴板工作台 Clipboard")+"  "+ofWhisperText(p, fmt.Sprintf("共 %d 条 · ★ 置顶 %d", len(m.items), pinCnt)),
		titleRight,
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

	timeRowY := len(lines) + 1
	var timeParts []string
	tx := 3
	for idx, lbl := range clipTimeFilterLabels {
		var seg string
		if idx == m.timeFilter {
			seg = ofSolidChip(p, lbl, ofDeep)
		} else {
			seg = ofRaw(p, lbl, ofNavIdleRGB(p))
		}
		sw := ofSize(seg)
		if idx > 0 {
			sep := "  "
			timeParts = append(timeParts, sep)
			tx += len(sep)
		}
		m.actionHits = append(m.actionHits, terminalActionHit{
			x:      tx,
			y:      timeRowY,
			width:  sw,
			action: fmt.Sprintf("time:%d", idx),
		})
		timeParts = append(timeParts, seg)
		tx += sw
	}
	timeRail := strings.Join(timeParts, "")
	var rightStatus string
	if m.searching {
		rightStatus = ofInk(p, "⌕ 筛选：", ofPink) + ofHeroInk(p, m.query) + ofInk(p, "▏", ofPink) + "  " + ofWhisperText(p, "Enter 完成")
	} else if m.query != "" {
		rightStatus = ofInk(p, "⌕ "+m.query, ofPink) + "  " + ofWhisperText(p, "Esc 清空")
	} else {
		rightStatus = ofWhisperText(p, "t 切换时段 · 双击/Enter 复制")
	}
	lines = append(lines, s.row(ofEnds(timeRail, rightStatus, s.avail)))
	lines = append(lines, s.row(""))

	if m.finder != nil && m.finder.open {
		for _, fl := range m.finder.render(p, s.avail, maxInt(10, height-len(lines)-2), len(lines)+1) {
			lines = append(lines, s.row(fl))
		}
	} else {
		bodyStartY := len(lines) + 1
		bodyH := maxInt(8, height-len(lines)-2)
		list := m.visibleItems()
		m.splitX = 0

		if m.fullscreen {
			// 全屏卡片左边框在第 3 列，内边距在第 4 列，卡片内容从第 5 列、第 bodyStartY+1 行起。
			previewLines := m.buildPreviewLines(p, maxInt(20, s.avail-4), bodyH-2, 5, bodyStartY+1, now)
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
				leftW = maxInt(46, s.avail*54/100)
				rightW = s.avail - leftW - 2
				m.splitX = 3 + leftW + 2
			}

			innerLeft := maxInt(24, leftW-4)
			// 呼吸感 3 行节律：第 1 行(徽章+内容+右侧精准时间) + 第 2 行(编号/大小/相对时间/来源) + 第 3 行(留白呼吸间隔)
			stride := 3
			if bodyH-2 < 9 {
				stride = 2
			}
			m.pageSize = maxInt(1, (bodyH-2+1)/stride)
			m.ensureSelection()

			leftLines := make([]string, 0, bodyH-2)
			if len(list) == 0 {
				leftLines = append(leftLines,
					"",
					ofDimText(p, "  当前筛选下暂无剪贴板记录"),
					"",
					ofWhisperText(p, "  按 Tab 切换类型，按 t 切换时段，或按 r 刷新历史"),
				)
			} else {
				end := minInt(len(list), m.scroll+m.pageSize)
				for i := m.scroll; i < end; i++ {
					if len(leftLines) >= bodyH-2 {
						break
					}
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
					timeTag := ofExactChineseTime(it.LastSeenAtMs, now)
					if innerLeft < 54 {
						timeTag = ofCompactChineseTime(it.LastSeenAtMs, now)
					}
					timeStyled := ofDimText(p, timeTag)
					if sel {
						timeStyled = ofInk(p, timeTag, ofPink)
					}
					timeW := ofSize(timeStyled)

					lead := ofCursor(p, sel) + badge + " " + pin
					titleBudget := maxInt(10, innerLeft-ofSize(lead)-timeW-3)
					titleRaw := ofCut(preview, titleBudget)
					titleStyled := ofInk(p, titleRaw, ofText)
					if sel {
						titleStyled = ofBold(p, titleRaw)
					}
					line1 := ofEnds(lead+titleStyled, timeStyled, innerLeft)

					relAge := ofRelativeAgeCN(it.LastSeenAtMs, now)
					metaParts := []string{
						fmt.Sprintf("#%d", i+1),
						formatClipBytes(it.ByteSize),
					}
					if relAge != "" {
						metaParts = append(metaParts, relAge)
					}
					if it.SeenCount > 1 {
						metaParts = append(metaParts, fmt.Sprintf("复用 %d 次", it.SeenCount))
					}
					if it.SourceApp != "" {
						metaParts = append(metaParts, it.SourceApp)
					}
					line2 := "       " + ofWhisperText(p, ofCut(strings.Join(metaParts, " · "), maxInt(10, innerLeft-7)))

					if sel {
						bg := ofBG(p, ofRaisedRGB(p))
						if bg != "" {
							line1 = bg + cliKeepBG(ofPad(line1, innerLeft), bg) + "\x1b[49m"
							line2 = bg + cliKeepBG(ofPad(line2, innerLeft), bg) + "\x1b[49m"
						}
					}
					y1 := bodyStartY + 1 + len(leftLines)
					m.rowHits[y1] = it.ID
					leftLines = append(leftLines, line1)
					if len(leftLines) < bodyH-2 {
						m.rowHits[y1+1] = it.ID
						leftLines = append(leftLines, line2)
					}
					if stride >= 3 && len(leftLines) < bodyH-2 {
						leftLines = append(leftLines, "")
					}
				}
			}
			for len(leftLines) < bodyH-2 {
				leftLines = append(leftLines, "")
			}
			listRangeMeta := "Enter 复制 · v 全屏"
			if len(list) > 0 {
				selIdx := 1
				for i, it := range list {
					if it.ID == m.selectedID {
						selIdx = i + 1
						break
					}
				}
				listRangeMeta = fmt.Sprintf("%d/%d · Enter 复制 · v 全屏", selIdx, len(list))
			}
			leftCard := ofCardMeta(p, fmt.Sprintf("历史记录 · %d 条", len(list)), listRangeMeta, leftLines[:bodyH-2], leftW, ofToneDim)

			if !wide {
				for _, ln := range leftCard {
					lines = append(lines, s.row(ln))
				}
			} else {
				// 右侧卡片起始于 m.splitX（左框 │），内边距 +1，内容起点位于 m.splitX+2、第 bodyStartY+1 行。
				rightLines := m.buildPreviewLines(p, maxInt(18, rightW-4), bodyH-2, m.splitX+2, bodyStartY+1, now)
				for len(rightLines) < bodyH-2 {
					rightLines = append(rightLines, "")
				}
				rightCard := ofCardMeta(p, "实时内容预览与时间溯源", "p 置顶 · x 删除", rightLines[:bodyH-2], rightW, ofTonePink)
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

	footKeys := []ofKey{
		{"↑↓", "选择"},
		{"Enter/c", "复制"},
		{"v", "全屏"},
	}
	if cur := m.currentItem(); cur != nil && cur.Kind == clipboard.KindImage {
		footKeys = append(footKeys,
			ofKey{"g", "切换清晰度"},
			ofKey{"s", "色板"},
			ofKey{"o", "原图"},
		)
	}
	footKeys = append(footKeys,
		ofKey{"t", "时段"},
		ofKey{"Tab", "类型"},
		ofKey{"p", "置顶"},
		ofKey{"x", "删除"},
		ofKey{"/", "筛选"},
		ofKey{"q", "退出"},
	)
	foot := ofFoot(p, footKeys, "aih clip", s.avail)
	lines = append(lines, s.row(foot), "")
	return lines
}

func (m *clipStudioModel) buildPreviewLines(p pickerPalette, innerW, maxH, originCol, originRow int, now time.Time) []string {
	cur := m.currentItem()
	if cur == nil {
		return []string{"", "  " + ofDimText(p, "未选中任何剪贴板记录")}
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
	lastExact := ofExactChineseTime(cur.LastSeenAtMs, now)
	lastRel := ofRelativeAgeCN(cur.LastSeenAtMs, now)
	createdExact := ofExactChineseTime(cur.CreatedAtMs, now)

	// 图片全屏赏析模式：把头部压缩为紧凑 2 行，将最大画幅留给终端高清画布。
	if cur.Kind == clipboard.KindImage && m.fullscreen {
		infoRight := ofDimText(p, fmt.Sprintf("%s · %s · 最近 %s", formatClipBytes(cur.ByteSize), cur.MIME, lastExact))
		lines := []string{
			ofEnds(head, infoRight, innerW),
			ofRuleLine(p, innerW),
		}
		return append(lines, m.renderImagePreviewBody(p, cur, innerW, maxInt(4, maxH-len(lines)), originCol, originRow+len(lines), kindRGB)...)
	}

	timeLine := ofInk(p, "最近："+lastExact, ofPink)
	if lastRel != "" {
		timeLine += ofWhisperText(p, "（"+lastRel+"）")
	}
	if cur.CreatedAtMs > 0 && cur.CreatedAtMs != cur.LastSeenAtMs {
		timeLine += ofWhisperText(p, "  ·  首次："+createdExact)
	}
	meta := ofDimText(p, fmt.Sprintf("%s · %s · 出现 %d 次",
		formatClipBytes(cur.ByteSize), cur.MIME, cur.SeenCount))
	lines := []string{head, "", timeLine, meta}
	if cur.SourceApp != "" || cur.SourceDevice != "" {
		lines = append(lines, ofWhisperText(p, "来源："+strings.TrimSpace(nonEmptyOr(cur.SourceApp, "")+" "+nonEmptyOr(cur.SourceDevice, ""))))
	}
	lines = append(lines, ofRuleLine(p, innerW))

	switch cur.Kind {
	case clipboard.KindImage:
		return append(lines, m.renderImagePreviewBody(p, cur, innerW, maxInt(4, maxH-len(lines)), originCol, originRow+len(lines), kindRGB)...)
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

func (m *clipStudioModel) renderImagePreviewBody(p pickerPalette, cur *clipboard.Item, innerW, availH, originCol, originRow int, kindRGB [3]int) []string {
	m.ensureCurrentContent()
	if m.imgCache == nil {
		m.imgCache = newOFImageCache()
	}
	dec, ok := m.imgCache.getDecoded(cur.ID)
	if !ok || dec == nil || dec.img == nil {
		errMsg := "正在解码图片…"
		if dec != nil && dec.errText != "" {
			errMsg = dec.errText
		}
		out := []string{""}
		if cur.Width > 0 && cur.Height > 0 {
			out = append(out, ofInk(p, fmt.Sprintf("图片分辨率：%d × %d px", cur.Width, cur.Height), kindRGB))
		}
		out = append(out, ofDimText(p, errMsg))
		if cur.BlobPath != "" {
			out = append(out, ofWhisperText(p, "Blob："+ofCut(ofTildePath(cur.BlobPath), maxInt(10, innerW-6))))
		}
		return out
	}

	// 留出边框 (2 行) + 元信息行 (1 行) + 主色板 (1 行) + 操作提示 (1~2 行)
	showPalette := availH >= 9 && len(dec.palette) > 0
	reserve := 4
	if showPalette {
		reserve++
	}
	if m.fullscreen {
		reserve++
	}
	maxCols := maxInt(12, innerW-2)
	maxRows := maxInt(3, availH-reserve)

	key := ofImageFrameKey{
		id:      cur.ID,
		maxCols: maxCols,
		maxRows: maxRows,
		mode:    m.imgMode,
		lightBG: p.lightBG,
		depth:   p.depth,
	}
	rendered, cached := m.imgCache.getFrame(key)
	if !cached || rendered == nil {
		cellW, cellH := ofTerminalCellPixelAspect(m.output)
		rendered = ofRenderImageCanvas(p, dec, maxCols, maxRows, m.imgMode, cellW, cellH)
		if rendered != nil {
			m.imgCache.putFrame(key, rendered)
		}
	}
	if rendered == nil {
		return []string{"", ofDimText(p, "窗口空间过小，请放大终端或按 v 进入全屏画布预览")}
	}

	block, innerRelCol, innerRelRow := ofRenderFramedImageBlock(p, dec, rendered, innerW, m.imgMode, showPalette)
	_, _, tmuxBlocked := ofDetectImageProtocol()
	hint := "[g] 切换清晰度  [v] 全屏放大  [s] 复制色板  [o] 原图预览"
	if tmuxBlocked {
		hint = "[g] 切换模式 · tmux 开启 allow-passthrough on 可解锁 Retina 原生超清"
	} else if m.fullscreen {
		hint = "[g] 切换 原生超清 / 精细像素 / 盲文  ·  [s] 复制 5 色色板  ·  [o] 系统原图  ·  [Enter/c] 复制  ·  [v/Esc] 返回"
	}
	block = append(block, ofCenterInWidth(ofWhisperText(p, ofCut(hint, innerW)), innerW))

	topPad := 0
	if m.fullscreen && len(block) < availH-1 {
		topPad = (availH - len(block)) / 2
		if topPad > 3 {
			topPad = 3
		}
	}

	// 若当前为原生高清图形协议，向 terminalScreen 注册精准 1-based 屏幕贴图坐标。
	if rendered.proto != ofImgProtoNone && len(rendered.pngBytes) > 0 && m.finder == nil {
		m.pendingGraphic = &ofImagePlacement{
			Key:      fmt.Sprintf("%s:%dx%d:%d:%v", cur.ID, rendered.cols, rendered.rows, rendered.proto, p.lightBG),
			KittyID:  4242,
			Proto:    rendered.proto,
			TmuxWrap: rendered.tmuxWrap,
			Row:      originRow + topPad + innerRelRow,
			Col:      originCol + innerRelCol,
			Cols:     rendered.cols,
			Rows:     rendered.rows,
			PNGBytes: rendered.pngBytes,
			PixelW:   rendered.pixelW,
			PixelH:   rendered.pixelH,
		}
	}

	if topPad > 0 {
		padded := make([]string, 0, topPad+len(block))
		for i := 0; i < topPad; i++ {
			padded = append(padded, "")
		}
		padded = append(padded, block...)
		return padded
	}
	return block
}
