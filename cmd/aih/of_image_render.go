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
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// of_image_render.go：终端原生内嵌高清图片渲染引擎（Catmull-Rom 24-bit 真彩半块像素画 + 4x 彩墨盲文微雕 + 5 色主色板提取）。
//
// 设计原则：
//   1. 纯 ANSI 字符单元格输出（每个单元格 ▀ 渲染上下 2 颗 1:1 近似正方形 24-bit 真彩像素），
//      完美兼容 iTerm2 / Ghostty / WezTerm / Kitty / Warp / Alacritty / Terminal.app / VSCode / tmux / SSH，
//      且完全融入 terminalScreen.Draw 的同步原子帧（?2026h/?2026l），零残影、零越界、零滚动错位。
//   2. 透明通道平滑合成到当前终端真实底色（浅色宣纸 / 深色玄墨），呈现浮印于宣纸般的视觉观感。
//   3. 支持双渲染引擎实时切换（g 键）：
//      - ▀ 真彩像素（Half-Block 24-bit Catmull-Rom 双三次采样）
//      - ⣿ 盲文微雕（2×4 = 8 点/格超高几何锐度 + 真彩着色，适合代码截图、架构图与线稿）
//   4. 自动提取 5 色主色板（带 HEX 色值，可一键复制）+ LRU 解码/渲染缓存，切换图片毫秒级丝滑响应。

type ofImageRenderMode int

const (
	ofImgModeHalfBlock ofImageRenderMode = iota
	ofImgModeBraille
)

func (m ofImageRenderMode) label() string {
	if m == ofImgModeBraille {
		return "⣿ 盲文微雕"
	}
	return "▀ 真彩像素"
}

type ofDecodedImage struct {
	img     image.Image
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
	depth   pickerColorDepth
}

type ofImageRendered struct {
	canvasLines []string
	pixelW      int
	pixelH      int
	cols        int
	rows        int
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
		for len(c.decOrd) > 16 {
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
		for len(c.frmOrd) > 32 {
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

// ofDecodeImageBytes 解码 PNG / JPEG / GIF / WebP 并提取 5 色主色板。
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
	// 先把超大图缩成一份工作副本（最大 320px 宽/高），后续任意缩放与色板提取均在亚毫秒级完成。
	work := img
	const maxWork = 320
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

// ofRenderImageCanvas 把已解码图片按等比例缩放到 (maxCols × maxRows) 单元格内并生成 ANSI 像素画。
func ofRenderImageCanvas(p pickerPalette, dec *ofDecodedImage, maxCols, maxRows int, mode ofImageRenderMode) *ofImageRendered {
	if dec == nil || dec.img == nil || maxCols < 8 || maxRows < 3 {
		return nil
	}
	// 终端单个字符单元格宽高比约为 1 : 2，因此：
	// - Half-Block 模式每格 1×2 像素 → 像素天然接近 1:1 正方形！
	// - Braille 模式每格 2×4 点阵 → 同样保持 1:1 几何比例，且细节解析力提升 4 倍！
	var pxPerCol, pxPerRow int
	if mode == ofImgModeBraille {
		pxPerCol, pxPerRow = 2, 4
	} else {
		pxPerCol, pxPerRow = 1, 2
	}

	availPxW := float64(maxCols * pxPerCol)
	availPxH := float64(maxRows * pxPerRow)
	scale := math.Min(availPxW/float64(dec.srcW), availPxH/float64(dec.srcH))
	if scale <= 0 {
		scale = 1
	}
	// 避免小图标过度放大糊化（最多放大 2 倍）
	if scale > 2.0 {
		scale = 2.0
	}

	cols := maxInt(4, minInt(maxCols, int(math.Round(float64(dec.srcW)*scale/float64(pxPerCol)))))
	rows := maxInt(2, minInt(maxRows, int(math.Round(float64(dec.srcH)*scale/float64(pxPerRow)))))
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
		lines = ofRenderHalfBlockLines(p, cols, rows, pixelAt)
	}
	return &ofImageRendered{
		canvasLines: lines,
		pixelW:      pixelW,
		pixelH:      pixelH,
		cols:        cols,
		rows:        rows,
	}
}

// ofRenderHalfBlockLines 渲染 24-bit Truecolor 半块像素画（▀：前景色=上像素、背景色=下像素）。
func ofRenderHalfBlockLines(p pickerPalette, cols, rows int, pixelAt func(x, y int) [3]int) []string {
	lines := make([]string, rows)
	shades := []rune(" ░▒▓█")
	for row := 0; row < rows; row++ {
		var sb strings.Builder
		sb.Grow(cols * 28)
		prevFG := [3]int{-1, -1, -1}
		prevBG := [3]int{-1, -1, -1}
		prevFG256, prevBG256 := -1, -1
		for col := 0; col < cols; col++ {
			top := pixelAt(col, row*2)
			bot := pixelAt(col, row*2+1)
			switch p.depth {
			case depthTruecolor:
				if top != prevFG || bot != prevBG {
					fmt.Fprintf(&sb, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm", top[0], top[1], top[2], bot[0], bot[1], bot[2])
					prevFG, prevBG = top, bot
				}
				sb.WriteRune('▀')
			case depth256:
				fg256 := ofRGBToANSI256(top)
				bg256 := ofRGBToANSI256(bot)
				if fg256 != prevFG256 || bg256 != prevBG256 {
					fmt.Fprintf(&sb, "\x1b[38;5;%d;48;5;%dm", fg256, bg256)
					prevFG256, prevBG256 = fg256, bg256
				}
				sb.WriteRune('▀')
			default:
				lum := (ofLuminance(top) + ofLuminance(bot)) * 0.5
				if p.lightBG {
					lum = 1.0 - lum
				}
				idx := int(math.Round(lum * float64(len(shades)-1)))
				idx = maxInt(0, minInt(len(shades)-1, idx))
				sb.WriteRune(shades[idx])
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
	// Braille bit layout:
	// (0,0)=0x01  (1,0)=0x08
	// (0,1)=0x02  (1,1)=0x10
	// (0,2)=0x04  (1,2)=0x20
	// (0,3)=0x40  (1,3)=0x80
	bitAt := [4][2]rune{
		{0x01, 0x08},
		{0x02, 0x10},
		{0x04, 0x20},
		{0x40, 0x80},
	}
	// 先算全局平均亮度做自适应阈值，兼顾亮底截图与暗底截图。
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
					// 按底色对比方向决定点亮：浅底上暗部成墨点，深底上亮部成光点。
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

// ofRenderFramedImageBlock 把像素画装入宋瓷素框居中展示，附清晰画布指标与主色板条。
func ofRenderFramedImageBlock(
	p pickerPalette,
	dec *ofDecodedImage,
	rendered *ofImageRendered,
	innerW int,
	mode ofImageRenderMode,
	showPalette bool,
) []string {
	if dec == nil || rendered == nil || len(rendered.canvasLines) == 0 {
		return nil
	}
	frameW := rendered.cols + 2
	padL := maxInt(0, (innerW-frameW)/2)
	indent := strings.Repeat(" ", padL)
	edge := ofLineRGB(p)

	lines := make([]string, 0, len(rendered.canvasLines)+6)
	lines = append(lines, indent+ofRaw(p, "┌"+strings.Repeat("─", rendered.cols)+"┐", edge))
	for _, row := range rendered.canvasLines {
		lines = append(lines, indent+ofRaw(p, "│", edge)+row+ofRaw(p, "│", edge))
	}
	lines = append(lines, indent+ofRaw(p, "└"+strings.Repeat("─", rendered.cols)+"┘", edge))

	// 画布元信息条
	fmtLabel := dec.format
	if fmtLabel == "" {
		fmtLabel = "IMAGE"
	}
	caption := fmt.Sprintf("%s · %d×%d px · 终端画布 %d×%dpx · %s",
		fmtLabel, dec.srcW, dec.srcH, rendered.pixelW, rendered.pixelH, mode.label())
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
	return lines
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
			// 4-bit 每通道量化（4096 色桶）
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
		// 适度加权饱和度，避免全被纯白/纯黑背景霸占，同时保留主要背景与主视觉色。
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

// ofOpenFileInSystemViewer 在后台拉起系统原图查看器（macOS Preview / Linux xdg-open / Windows start）。
func ofOpenFileInSystemViewer(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("未找到本地图片路径")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	return cmd.Start()
}
