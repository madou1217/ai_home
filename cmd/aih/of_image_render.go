package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// of_image_render.go：终端高清图片三引擎渲染层：
//   1. ✦ 原生超清（ofImgModeNative）：Kitty Graphics Protocol / iTerm2 OSC 1337 真实 Retina PNG，
//      彻底告别马赛克，截图中的小字清晰可读（自动支持 Warp / Ghostty / Kitty / WezTerm / iTerm2）。
//   2. ▚ 精细像素（ofImgModeQuadrant）：2×2 四分块最优 2 色 MSE 聚类（16 种 Unicode 方块形态），
//      横向清晰度较普通半块翻倍，兼容所有终端、SSH 与未开透传的 tmux。
//   3. ⣿ 盲文微雕（ofImgModeBraille）：2×4 = 8 点/格超高锐度真彩盲文点阵。
// 同时提取 5 色主色板（带 HEX 色值，可一键复制）并内置 LRU 解码与渲染缓存。

type ofImageRenderMode int

const (
	ofImgModeNative ofImageRenderMode = iota
	ofImgModeQuadrant
	ofImgModeBraille
)

func (m ofImageRenderMode) label() string {
	switch m {
	case ofImgModeNative:
		proto, _, _ := ofDetectImageProtocol()
		if proto != ofImgProtoNone {
			return "✦ " + proto.label()
		}
		return "▚ 精细像素"
	case ofImgModeBraille:
		return "⣿ 盲文微雕"
	default:
		return "▚ 精细像素"
	}
}

func ofDefaultImageMode() ofImageRenderMode {
	if proto, _, _ := ofDetectImageProtocol(); proto != ofImgProtoNone {
		return ofImgModeNative
	}
	return ofImgModeQuadrant
}

func ofNextImageMode(cur ofImageRenderMode) ofImageRenderMode {
	proto, _, _ := ofDetectImageProtocol()
	if proto != ofImgProtoNone {
		switch cur {
		case ofImgModeNative:
			return ofImgModeQuadrant
		case ofImgModeQuadrant:
			return ofImgModeBraille
		default:
			return ofImgModeNative
		}
	}
	if cur == ofImgModeQuadrant {
		return ofImgModeBraille
	}
	return ofImgModeQuadrant
}

type ofDecodedImage struct {
	img     image.Image // 保留高达 1440px 的高清工作副本供 Retina 原生协议输出
	format  string
	srcW    int
	srcH    int
	palette [][3]int
	errText string
}

type ofImageFrameKey struct {
	id      string
	maxCols int
	maxRows int
	mode    ofImageRenderMode
	lightBG bool
	depth   pickerDepth
}

type ofImageRendered struct {
	canvasLines []string
	pixelW      int
	pixelH      int
	cols        int
	rows        int
	pngBytes    []byte       // 仅 ofImgModeNative 非空
	proto       ofImageProto // 仅 ofImgModeNative 非空
	tmuxWrap    bool
}

type ofImageCache struct {
	mu      sync.Mutex
	decoded map[string]*ofDecodedImage
	decOrd  []string
	frames  map[ofImageFrameKey]*ofImageRendered
	frmOrd  []ofImageFrameKey
}

func newOFImageCache() *ofImageCache {
	return &ofImageCache{
		decoded: make(map[string]*ofDecodedImage),
		frames:  make(map[ofImageFrameKey]*ofImageRendered),
	}
}

func (c *ofImageCache) getDecoded(id string) (*ofDecodedImage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.decoded[id]
	return v, ok
}

func (c *ofImageCache) putDecoded(id string, d *ofDecodedImage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.decoded[id]; !exists {
		c.decOrd = append(c.decOrd, id)
		for len(c.decOrd) > 12 {
			evict := c.decOrd[0]
			c.decOrd = c.decOrd[1:]
			delete(c.decoded, evict)
		}
	}
	c.decoded[id] = d
}

func (c *ofImageCache) getFrame(key ofImageFrameKey) (*ofImageRendered, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.frames[key]
	return v, ok
}

func (c *ofImageCache) putFrame(key ofImageFrameKey, r *ofImageRendered) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.frames[key]; !exists {
		c.frmOrd = append(c.frmOrd, key)
		for len(c.frmOrd) > 24 {
			evict := c.frmOrd[0]
			c.frmOrd = c.frmOrd[1:]
			delete(c.frames, evict)
		}
	}
	c.frames[key] = r
}

func (c *ofImageCache) evict(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.decoded, id)
	for k := range c.frames {
		if k.id == id {
			delete(c.frames, k)
		}
	}
}

// ofDecodeImageBytes 解码 PNG / JPEG / GIF / WebP，保留高清副本供原生 Retina 协议使用并提取 5 色主色板。
func ofDecodeImageBytes(data []byte) *ofDecodedImage {
	if len(data) == 0 {
		return &ofDecodedImage{errText: "图片内容为空"}
	}
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return &ofDecodedImage{errText: "解码失败：" + lsCleanLine(err.Error())}
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return &ofDecodedImage{errText: "图片尺寸无效"}
	}
	work := img
	const maxWork = 1440
	if w > maxWork || h > maxWork {
		scale := float64(maxWork) / float64(maxInt(w, h))
		ww := maxInt(1, int(math.Round(float64(w)*scale)))
		wh := maxInt(1, int(math.Round(float64(h)*scale)))
		dst := image.NewNRGBA(image.Rect(0, 0, ww, wh))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
		work = dst
	}
	return &ofDecodedImage{
		img:     work,
		format:  strings.ToUpper(strings.TrimSpace(format)),
		srcW:    w,
		srcH:    h,
		palette: ofExtractImagePalette(work, 5),
	}
}

// ofRenderImageCanvas 根据模式生成原生 Retina PNG 占位画布，或 2×2 精细四分像素画 / 2×4 盲文微雕。
func ofRenderImageCanvas(p pickerPalette, dec *ofDecodedImage, maxCols, maxRows int, mode ofImageRenderMode, cellW, cellH float64) *ofImageRendered {
	if dec == nil || dec.img == nil || maxCols < 8 || maxRows < 3 {
		return nil
	}

	// 模式 1：原生 Retina 高清图形协议（Kitty / iTerm2）
	if mode == ofImgModeNative {
		if proto, tmuxWrap, _ := ofDetectImageProtocol(); proto != ofImgProtoNone {
			cols, rows := ofFitImageToCellBox(dec.srcW, dec.srcH, maxCols, maxRows, cellW, cellH)
			pngBytes, pw, ph, err := ofEncodeRetinaPNG(dec, cols, rows, cellW, cellH, p.bgBase())
			if err == nil && len(pngBytes) > 0 {
				blank := make([]string, rows)
				spaces := strings.Repeat(" ", cols)
				for i := range blank {
					blank[i] = spaces
				}
				return &ofImageRendered{
					canvasLines: blank,
					pixelW:      pw,
					pixelH:      ph,
					cols:        cols,
					rows:        rows,
					pngBytes:    pngBytes,
					proto:       proto,
					tmuxWrap:    tmuxWrap,
				}
			}
		}
		// 终端不支持原生协议时自动无缝降级到 2×2 精细四分像素
		mode = ofImgModeQuadrant
	}

	// 模式 2 & 3：字符单元格高精度子像素渲染（2×2 四分块或 2×4 盲文微雕）
	cols, rows := ofFitImageToCellBox(dec.srcW, dec.srcH, maxCols, maxRows, cellW, cellH)
	pxPerCol, pxPerRow := 2, 2
	if mode == ofImgModeBraille {
		pxPerCol, pxPerRow = 2, 4
	}
	pixelW := cols * pxPerCol
	pixelH := rows * pxPerRow

	rgba := image.NewNRGBA(image.Rect(0, 0, pixelW, pixelH))
	xdraw.CatmullRom.Scale(rgba, rgba.Bounds(), dec.img, dec.img.Bounds(), xdraw.Over, nil)

	bg := p.bgBase()
	pixelAt := func(x, y int) [3]int {
		off := rgba.PixOffset(x, y)
		r := int(rgba.Pix[off])
		g := int(rgba.Pix[off+1])
		b := int(rgba.Pix[off+2])
		a := int(rgba.Pix[off+3])
		if a >= 254 {
			return [3]int{r, g, b}
		}
		if a <= 1 {
			return bg
		}
		alpha := float64(a) / 255.0
		return [3]int{
			int(math.Round(float64(r)*alpha + float64(bg[0])*(1-alpha))),
			int(math.Round(float64(g)*alpha + float64(bg[1])*(1-alpha))),
			int(math.Round(float64(b)*alpha + float64(bg[2])*(1-alpha))),
		}
	}

	var lines []string
	if mode == ofImgModeBraille {
		lines = ofRenderBrailleLines(p, cols, rows, pixelAt)
	} else {
		lines = ofRenderQuadrantLines(p, cols, rows, pixelAt)
	}
	return &ofImageRendered{
		canvasLines: lines,
		pixelW:      pixelW,
		pixelH:      pixelH,
		cols:        cols,
		rows:        rows,
	}
}

// 16 种 Unicode 2×2 四分块（bit0=左上, bit1=右上, bit2=左下, bit3=右下）
var ofQuadrantGlyphs = [16]rune{
	' ', '▘', '▝', '▀',
	'▖', '▌', '▞', '▛',
	'▗', '▚', '▐', '▜',
	'▄', '▙', '▟', '█',
}

// ofRenderQuadrantLines 用最优 2 色 MSE 聚类渲染 2×2 四分块真彩像素画（横向解析度较半块翻倍，边缘明显更细腻）。
func ofRenderQuadrantLines(p pickerPalette, cols, rows int, pixelAt func(x, y int) [3]int) []string {
	lines := make([]string, rows)
	shades := []rune(" ░▒▓█")
	for row := 0; row < rows; row++ {
		var sb strings.Builder
		sb.Grow(cols * 32)
		prevFG := [3]int{-1, -1, -1}
		prevBG := [3]int{-1, -1, -1}
		prevFG256, prevBG256 := -1, -1

		for col := 0; col < cols; col++ {
			px := [4][3]int{
				pixelAt(col*2, row*2),     // bit0: 左上
				pixelAt(col*2+1, row*2),   // bit1: 右上
				pixelAt(col*2, row*2+1),   // bit2: 左下
				pixelAt(col*2+1, row*2+1), // bit3: 右下
			}
			if p.depth == depthNone {
				lum := (ofLuminance(px[0]) + ofLuminance(px[1]) + ofLuminance(px[2]) + ofLuminance(px[3])) * 0.25
				if p.lightBG {
					lum = 1.0 - lum
				}
				idx := maxInt(0, minInt(len(shades)-1, int(math.Round(lum*float64(len(shades)-1)))))
				sb.WriteRune(shades[idx])
				continue
			}

			// 枚举 8 种本质不同的 2×2 二分掩码（mask=0 全底色；mask=1..7 覆盖全部 14 种非平凡分割），
			// 求每个掩码下前景色与背景色均值及总平方误差，选误差最小的完美四分块。
			bestMask := 0
			bestErr := math.MaxInt64
			var bestFG, bestBG [3]int

			for mask := 0; mask <= 7; mask++ {
				var fgSum, bgSum [3]int
				fgCnt, bgCnt := 0, 0
				for i := 0; i < 4; i++ {
					if (mask>>i)&1 == 1 {
						fgSum[0] += px[i][0]
						fgSum[1] += px[i][1]
						fgSum[2] += px[i][2]
						fgCnt++
					} else {
						bgSum[0] += px[i][0]
						bgSum[1] += px[i][1]
						bgSum[2] += px[i][2]
						bgCnt++
					}
				}
				var fg, bg [3]int
				if fgCnt > 0 {
					fg = [3]int{fgSum[0] / fgCnt, fgSum[1] / fgCnt, fgSum[2] / fgCnt}
				}
				if bgCnt > 0 {
					bg = [3]int{bgSum[0] / bgCnt, bgSum[1] / bgCnt, bgSum[2] / bgCnt}
				}
				if fgCnt == 0 {
					fg = bg
				}
				errSum := 0
				for i := 0; i < 4; i++ {
					ref := bg
					if (mask>>i)&1 == 1 {
						ref = fg
					}
					dr := px[i][0] - ref[0]
					dg := px[i][1] - ref[1]
					db := px[i][2] - ref[2]
					errSum += dr*dr + dg*dg + db*db
				}
				if errSum < bestErr {
					bestErr = errSum
					bestMask = mask
					bestFG = fg
					bestBG = bg
				}
			}

			glyph := ofQuadrantGlyphs[bestMask]
			if p.depth == depthTruecolor {
				if bestFG != prevFG || bestBG != prevBG {
					fmt.Fprintf(&sb, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm", bestFG[0], bestFG[1], bestFG[2], bestBG[0], bestBG[1], bestBG[2])
					prevFG, prevBG = bestFG, bestBG
				}
				sb.WriteRune(glyph)
			} else {
				fg256 := ofRGBToANSI256(bestFG)
				bg256 := ofRGBToANSI256(bestBG)
				if fg256 != prevFG256 || bg256 != prevBG256 {
					fmt.Fprintf(&sb, "\x1b[38;5;%d;48;5;%dm", fg256, bg256)
					prevFG256, prevBG256 = fg256, bg256
				}
				sb.WriteRune(glyph)
			}
		}
		if p.depth != depthNone {
			sb.WriteString("\x1b[0m")
		}
		lines[row] = sb.String()
	}
	return lines
}

// ofRenderBrailleLines 渲染 2×4 超高锐度真彩盲文微雕（U+2800..U+28FF）。
func ofRenderBrailleLines(p pickerPalette, cols, rows int, pixelAt func(x, y int) [3]int) []string {
	bitAt := [4][2]rune{
		{0x01, 0x08},
		{0x02, 0x10},
		{0x04, 0x20},
		{0x40, 0x80},
	}
	lumSum := 0.0
	lumCount := 0
	for y := 0; y < rows*4; y += 2 {
		for x := 0; x < cols*2; x += 2 {
			lumSum += ofLuminance(pixelAt(x, y))
			lumCount++
		}
	}
	meanLum := 0.5
	if lumCount > 0 {
		meanLum = lumSum / float64(lumCount)
	}
	bgLum := ofLuminance(p.bgBase())

	lines := make([]string, rows)
	for row := 0; row < rows; row++ {
		var sb strings.Builder
		sb.Grow(cols * 20)
		for col := 0; col < cols; col++ {
			var mask rune
			var sumR, sumG, sumB, activeCnt int
			var allR, allG, allB int
			for dy := 0; dy < 4; dy++ {
				for dx := 0; dx < 2; dx++ {
					rgb := pixelAt(col*2+dx, row*4+dy)
					allR += rgb[0]
					allG += rgb[1]
					allB += rgb[2]
					lum := ofLuminance(rgb)
					lit := false
					if bgLum > 0.5 {
						lit = lum < math.Min(0.86, meanLum+0.04)
					} else {
						lit = lum > math.Max(0.14, meanLum-0.04)
					}
					if lit {
						mask |= bitAt[dy][dx]
						sumR += rgb[0]
						sumG += rgb[1]
						sumB += rgb[2]
						activeCnt++
					}
				}
			}
			ch := rune(0x2800) + mask
			if mask == 0 {
				sb.WriteRune(' ')
				continue
			}
			var rgb [3]int
			if activeCnt > 0 {
				rgb = [3]int{sumR / activeCnt, sumG / activeCnt, sumB / activeCnt}
			} else {
				rgb = [3]int{allR / 8, allG / 8, allB / 8}
			}
			switch p.depth {
			case depthTruecolor:
				fmt.Fprintf(&sb, "\x1b[38;2;%d;%d;%dm%c", rgb[0], rgb[1], rgb[2], ch)
			case depth256:
				fmt.Fprintf(&sb, "\x1b[38;5;%dm%c", ofRGBToANSI256(rgb), ch)
			default:
				sb.WriteRune(ch)
			}
		}
		if p.depth != depthNone {
			sb.WriteString("\x1b[0m")
		}
		lines[row] = sb.String()
	}
	return lines
}

// ofRenderFramedImageBlock 把画布装入宋瓷素框居中展示，返回画布内部相对起点 (relCol, relRow) 以便原生协议精准贴图。
func ofRenderFramedImageBlock(
	p pickerPalette,
	dec *ofDecodedImage,
	rendered *ofImageRendered,
	innerW int,
	mode ofImageRenderMode,
	showPalette bool,
) (lines []string, innerRelCol int, innerRelRow int) {
	if dec == nil || rendered == nil || len(rendered.canvasLines) == 0 {
		return nil, 0, 0
	}
	frameW := rendered.cols + 2
	padL := maxInt(0, (innerW-frameW)/2)
	indent := strings.Repeat(" ", padL)
	edge := ofLineRGB(p)

	lines = make([]string, 0, len(rendered.canvasLines)+6)
	lines = append(lines, indent+ofRaw(p, "┌"+strings.Repeat("─", rendered.cols)+"┐", edge))
	innerRelRow = len(lines) // 相对 lines[0] 的画布首行偏移
	innerRelCol = padL + 1   // 相对卡片内左缘的画布首列偏移（跳过左框 │）
	for _, row := range rendered.canvasLines {
		lines = append(lines, indent+ofRaw(p, "│", edge)+row+ofRaw(p, "│", edge))
	}
	lines = append(lines, indent+ofRaw(p, "└"+strings.Repeat("─", rendered.cols)+"┘", edge))

	fmtLabel := dec.format
	if fmtLabel == "" {
		fmtLabel = "IMAGE"
	}
	engineTag := mode.label()
	if rendered.proto != ofImgProtoNone {
		engineTag = "✦ " + rendered.proto.label()
	}
	caption := fmt.Sprintf("%s · %d×%d px · 渲染 %d×%dpx · %s",
		fmtLabel, dec.srcW, dec.srcH, rendered.pixelW, rendered.pixelH, engineTag)
	lines = append(lines, ofCenterInWidth(ofDimText(p, ofCut(caption, innerW)), innerW))

	if showPalette && len(dec.palette) > 0 {
		swatches := make([]string, 0, len(dec.palette))
		for _, c := range dec.palette {
			hex := fmt.Sprintf("#%02X%02X%02X", c[0], c[1], c[2])
			var dot string
			if p.depth == depthTruecolor {
				dot = fmt.Sprintf("\x1b[38;2;%d;%d;%dm■\x1b[39m", c[0], c[1], c[2])
			} else if p.depth == depth256 {
				dot = fmt.Sprintf("\x1b[38;5;%dm■\x1b[39m", ofRGBToANSI256(c))
			} else {
				dot = "■"
			}
			swatches = append(swatches, dot+" "+ofWhisperText(p, hex))
		}
		bar := strings.Join(swatches, "  ")
		for len(swatches) > 1 && ofSize(bar) > innerW {
			swatches = swatches[:len(swatches)-1]
			bar = strings.Join(swatches, "  ")
		}
		lines = append(lines, ofCenterInWidth(bar, innerW))
	}
	return lines, innerRelCol, innerRelRow
}

func ofFormatPaletteHex(palette [][3]int) string {
	if len(palette) == 0 {
		return ""
	}
	parts := make([]string, 0, len(palette))
	for _, c := range palette {
		parts = append(parts, fmt.Sprintf("#%02X%02X%02X", c[0], c[1], c[2]))
	}
	return strings.Join(parts, " ")
}

// ofExtractImagePalette 用量化色桶提取最具代表性且彼此区分的 N 个主色。
func ofExtractImagePalette(img image.Image, count int) [][3]int {
	if img == nil || count <= 0 {
		return nil
	}
	b := img.Bounds()
	type bucket struct {
		rSum, gSum, bSum int64
		n                int64
	}
	buckets := make(map[uint16]*bucket, 64)
	stepX := maxInt(1, b.Dx()/64)
	stepY := maxInt(1, b.Dy()/64)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			if c.A < 128 {
				continue
			}
			key := (uint16(c.R>>4) << 8) | (uint16(c.G>>4) << 4) | uint16(c.B>>4)
			bk := buckets[key]
			if bk == nil {
				bk = &bucket{}
				buckets[key] = bk
			}
			bk.rSum += int64(c.R)
			bk.gSum += int64(c.G)
			bk.bSum += int64(c.B)
			bk.n++
		}
	}
	type cand struct {
		rgb   [3]int
		score float64
	}
	cands := make([]cand, 0, len(buckets))
	for _, bk := range buckets {
		if bk.n == 0 {
			continue
		}
		rgb := [3]int{int(bk.rSum / bk.n), int(bk.gSum / bk.n), int(bk.bSum / bk.n)}
		mx := maxInt(rgb[0], maxInt(rgb[1], rgb[2]))
		mn := minInt(rgb[0], minInt(rgb[1], rgb[2]))
		satBoost := 1.0 + float64(mx-mn)/180.0
		cands = append(cands, cand{rgb: rgb, score: float64(bk.n) * satBoost})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].score > cands[j].score })

	out := make([][3]int, 0, count)
	for _, c := range cands {
		distinct := true
		for _, prev := range out {
			dr := c.rgb[0] - prev[0]
			dg := c.rgb[1] - prev[1]
			db := c.rgb[2] - prev[2]
			if dr*dr+dg*dg+db*db < 46*46 {
				distinct = false
				break
			}
		}
		if distinct {
			out = append(out, c.rgb)
			if len(out) >= count {
				break
			}
		}
	}
	return out
}

func ofLuminance(rgb [3]int) float64 {
	return (0.2126*float64(rgb[0]) + 0.7152*float64(rgb[1]) + 0.0722*float64(rgb[2])) / 255.0
}

func ofRGBToANSI256(rgb [3]int) int {
	if rgb[0] == rgb[1] && rgb[1] == rgb[2] {
		if rgb[0] < 8 {
			return 16
		}
		if rgb[0] > 248 {
			return 231
		}
		return 232 + int(math.Round(float64(rgb[0]-8)/247.0*24.0))
	}
	r := int(math.Round(float64(rgb[0]) / 255.0 * 5.0))
	g := int(math.Round(float64(rgb[1]) / 255.0 * 5.0))
	b := int(math.Round(float64(rgb[2]) / 255.0 * 5.0))
	return 16 + 36*r + 6*g + b
}

// ofImageExtFromMIMEOrData 根据 MIME 与魔数推断真实图片扩展名，杜绝无后缀 blob 被系统当文本打开。
func ofImageExtFromMIMEOrData(mime string, data []byte) string {
	m := strings.ToLower(strings.TrimSpace(mime))
	switch {
	case strings.Contains(m, "png"):
		return ".png"
	case strings.Contains(m, "jpeg") || strings.Contains(m, "jpg"):
		return ".jpg"
	case strings.Contains(m, "gif"):
		return ".gif"
	case strings.Contains(m, "webp"):
		return ".webp"
	case strings.Contains(m, "tiff") || strings.Contains(m, "tif"):
		return ".tiff"
	case strings.Contains(m, "bmp"):
		return ".bmp"
	}
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return ".png"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return ".jpg"
	}
	if len(data) >= 4 && string(data[:4]) == "GIF8" {
		return ".gif"
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return ".webp"
	}
	return ".png"
}

// ofMaterializeImagePreviewPath 为无扩展名的内容寻址 blob 生成带真实图片后缀的临时预览副本，
// 保证系统预览器按真实图片类型打开（绝不被 LaunchServices 误判成纯文本交给编辑器）。
func ofMaterializeImagePreviewPath(blobPath, mime, sha256Hex string, data []byte) (string, error) {
	blobPath = strings.TrimSpace(blobPath)
	if len(data) == 0 && blobPath != "" {
		var err error
		data, err = os.ReadFile(blobPath)
		if err != nil {
			return "", err
		}
	}
	if len(data) == 0 {
		return "", fmt.Errorf("未找到本地图片数据")
	}
	ext := ofImageExtFromMIMEOrData(mime, data)
	tag := strings.TrimSpace(sha256Hex)
	if len(tag) > 16 {
		tag = tag[:16]
	}
	if tag == "" {
		tag = "preview"
	}
	dir := filepath.Join(os.TempDir(), "aih-clip-preview")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, "aih-clip-"+tag+ext)
	if info, err := os.Stat(dst); err == nil && info.Size() == int64(len(data)) {
		return dst, nil
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return "", err
	}
	return dst, nil
}

// ofOpenImageInSystemViewer 使用带真实图片后缀的临时路径在系统原生看图器打开原图（macOS 显式走 Preview.app）。
func ofOpenImageInSystemViewer(blobPath, mime, sha256Hex string, data []byte) (string, error) {
	previewPath, err := ofMaterializeImagePreviewPath(blobPath, mime, sha256Hex, data)
	if err != nil {
		return "", err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		// 显式指定 Preview.app，即便用户自定义过默认图片关联也不会误用代码/文本编辑器打开。
		cmd = exec.Command("open", "-a", "Preview", previewPath)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", previewPath)
	default:
		cmd = exec.Command("xdg-open", previewPath)
	}
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		if runtime.GOOS == "darwin" {
			fallback := exec.Command("open", previewPath)
			fallback.Stdin, fallback.Stdout, fallback.Stderr = nil, nil, nil
			if fbErr := fallback.Start(); fbErr == nil {
				return previewPath, nil
			}
		}
		return "", err
	}
	return previewPath, nil
}
