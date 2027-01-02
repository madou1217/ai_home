package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
)

// of_image_proto.go：终端原生高清图形协议层（Kitty Graphics Protocol APC G + iTerm2 OSC 1337 + tmux DCS 透传）。
// 支持 Warp / Ghostty / Kitty / WezTerm / Konsole（Kitty 协议）与 iTerm2 / Hyper / Tabby（OSC 1337），
// 以真实 Retina 像素分辨率渲染高清 PNG，文字细节纤毫毕现，彻底告别马赛克；
// 并在切项、切 Tab、滚动与退出时原子清理图形层，保证零残影。

type ofImageProto int

const (
	ofImgProtoNone ofImageProto = iota
	ofImgProtoKitty
	ofImgProtoITerm2
)

func (p ofImageProto) label() string {
	switch p {
	case ofImgProtoKitty:
		return "Kitty 原生高清"
	case ofImgProtoITerm2:
		return "iTerm2 原生高清"
	default:
		return "精细像素"
	}
}

type ofImagePlacement struct {
	Key        string // 唯一缓存签名（itemID + 尺寸 + 协议）
	KittyID    uint32 // 固定正整数 ID，便于原子替换与精准销毁
	Proto      ofImageProto
	TmuxWrap   bool
	Row        int // 1-based 屏幕起始行
	Col        int // 1-based 屏幕起始列
	Cols       int // 占用的字符列数
	Rows       int // 占用的字符行数
	PNGBytes   []byte
	PixelW     int
	PixelH     int
}

func (p *ofImagePlacement) sameGeometry(other *ofImagePlacement) bool {
	if p == nil || other == nil {
		return p == other
	}
	return p.Key == other.Key &&
		p.Proto == other.Proto &&
		p.TmuxWrap == other.TmuxWrap &&
		p.Row == other.Row &&
		p.Col == other.Col &&
		p.Cols == other.Cols &&
		p.Rows == other.Rows
}

var (
	ofProtoOnce     sync.Once
	ofProtoDetected ofImageProto
	ofProtoTmuxWrap bool
	ofProtoTmuxOff  bool
)

// ofDetectImageProtocol 探测当前终端是否支持原生 Retina 高清图形协议（进程内缓存一次）。
func ofDetectImageProtocol() (proto ofImageProto, tmuxWrap bool, tmuxBlocked bool) {
	ofProtoOnce.Do(func() {
		// 支持通过环境变量显式指定协议
		if forced := strings.ToLower(strings.TrimSpace(os.Getenv("AIH_IMAGE_PROTOCOL"))); forced != "" {
			switch forced {
			case "kitty":
				ofProtoDetected = ofImgProtoKitty
			case "iterm2", "iterm":
				ofProtoDetected = ofImgProtoITerm2
			case "none", "quadrant", "halfblock", "braille", "off":
				ofProtoDetected = ofImgProtoNone
				return
			}
		}

		if ofProtoDetected == ofImgProtoNone {
			termProg := strings.ToLower(strings.TrimSpace(os.Getenv("TERM_PROGRAM")))
			termName := strings.ToLower(strings.TrimSpace(os.Getenv("TERM")))
			bundleID := strings.ToLower(strings.TrimSpace(os.Getenv("__CFBundleIdentifier")))

			switch {
			case os.Getenv("KITTY_WINDOW_ID") != "" || strings.Contains(termName, "kitty"):
				ofProtoDetected = ofImgProtoKitty
			case termProg == "ghostty" || os.Getenv("GHOSTTY_RESOURCES_DIR") != "" || strings.Contains(bundleID, "ghostty"):
				ofProtoDetected = ofImgProtoKitty
			case termProg == "warpterminal" || os.Getenv("WARP_IS_LOCAL_SHELL_SESSION") == "1" || os.Getenv("WARP_CLIENT_VERSION") != "" || strings.Contains(bundleID, "warp"):
				ofProtoDetected = ofImgProtoKitty
			case termProg == "wezterm" || os.Getenv("WEZTERM_EXECUTABLE") != "" || strings.Contains(bundleID, "wezterm"):
				ofProtoDetected = ofImgProtoKitty
			case os.Getenv("KONSOLE_VERSION") != "":
				ofProtoDetected = ofImgProtoKitty
			case termProg == "iterm.app" || os.Getenv("ITERM_SESSION_ID") != "" || strings.Contains(bundleID, "iterm"):
				ofProtoDetected = ofImgProtoITerm2
			case termProg == "hyper" || termProg == "tabby" || termProg == "rio":
				ofProtoDetected = ofImgProtoITerm2
			}
		}

		// 若在 tmux 内，仅当 allow-passthrough 开启时才启用 DCS 透传；否则降级为 2×2 精细四分像素避免打印乱码。
		if ofProtoDetected != ofImgProtoNone && os.Getenv("TMUX") != "" {
			if ofTmuxAllowsPassthrough() {
				ofProtoTmuxWrap = true
			} else {
				ofProtoDetected = ofImgProtoNone
				ofProtoTmuxOff = true
			}
		}
	})
	return ofProtoDetected, ofProtoTmuxWrap, ofProtoTmuxOff
}

func ofTmuxAllowsPassthrough() bool {
	if os.Getenv("AIH_TMUX_PASSTHROUGH") == "1" {
		return true
	}
	for _, flag := range []string{"-gv", "-wv"} {
		out, err := exec.Command("tmux", "show", flag, "allow-passthrough").Output()
		if err != nil {
			continue
		}
		v := strings.ToLower(strings.TrimSpace(string(out)))
		if v == "on" || v == "all" {
			return true
		}
	}
	return false
}

func ofWrapTmuxDCS(seq string) string {
	return "\x1bPtmux;" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
}

// ofFitImageToCellBox 按真实终端单元格宽高比计算严格等比的 (cols, rows)，保证零拉伸变形。
func ofFitImageToCellBox(srcW, srcH, maxCols, maxRows int, cellW, cellH float64) (cols, rows int) {
	if srcW <= 0 || srcH <= 0 || maxCols < 4 || maxRows < 2 {
		return maxInt(4, maxCols), maxInt(2, maxRows)
	}
	if cellW <= 0 || cellH <= 0 {
		cellW, cellH = 9.0, 18.0
	}
	boxPxW := float64(maxCols) * cellW
	boxPxH := float64(maxRows) * cellH
	scale := math.Min(boxPxW/float64(srcW), boxPxH/float64(srcH))
	if scale <= 0 {
		scale = 1
	}
	// 小图避免糊化：最多放大至原始尺寸的 2 倍
	if scale > 2.0 {
		scale = 2.0
	}
	cols = maxInt(4, minInt(maxCols, int(math.Round(float64(srcW)*scale/cellW))))
	rows = maxInt(2, minInt(maxRows, int(math.Round(float64(srcH)*scale/cellH))))
	return cols, rows
}

// ofEncodeRetinaPNG 生成与目标单元格盒像素比例严格一致的高清 Retina PNG（Catmull-Rom 缩放 + 居中透明合成）。
func ofEncodeRetinaPNG(dec *ofDecodedImage, cols, rows int, cellW, cellH float64, bg [3]int) ([]byte, int, int, error) {
	if dec == nil || dec.img == nil {
		return nil, 0, 0, fmt.Errorf("图片未解码")
	}
	if cellW <= 0 || cellH <= 0 {
		cellW, cellH = 9.0, 18.0
	}
	// 以 2× Retina 密度计算目标画布，封顶 1280px 保证超清同时毫秒级传输。
	targetW := int(math.Round(float64(cols) * cellW * 2.0))
	targetH := int(math.Round(float64(rows) * cellH * 2.0))
	const maxDim = 1280
	if targetW > maxDim || targetH > maxDim {
		shrink := float64(maxDim) / float64(maxInt(targetW, targetH))
		targetW = maxInt(16, int(math.Round(float64(targetW)*shrink)))
		targetH = maxInt(16, int(math.Round(float64(targetH)*shrink)))
	}
	// 不把原本较小的图片无意义放大膨胀字节数
	srcB := dec.img.Bounds()
	srcW, srcH := srcB.Dx(), srcB.Dy()
	if srcW > 0 && srcH > 0 && targetW > srcW*2 && targetH > srcH*2 {
		shrink := math.Min(float64(srcW*2)/float64(targetW), float64(srcH*2)/float64(targetH))
		if shrink > 0 && shrink < 1 {
			targetW = maxInt(16, int(math.Round(float64(targetW)*shrink)))
			targetH = maxInt(16, int(math.Round(float64(targetH)*shrink)))
		}
	}

	// 按精确原图宽高比把图片居中嵌进 targetW×targetH 画布，杜绝 Kitty c=/r= 出现哪怕 1% 拉伸。
	fitScale := math.Min(float64(targetW)/float64(maxInt(1, srcW)), float64(targetH)/float64(maxInt(1, srcH)))
	drawW := maxInt(1, minInt(targetW, int(math.Round(float64(srcW)*fitScale))))
	drawH := maxInt(1, minInt(targetH, int(math.Round(float64(srcH)*fitScale))))
	offX := (targetW - drawW) / 2
	offY := (targetH - drawH) / 2

	canvas := image.NewNRGBA(image.Rect(0, 0, targetW, targetH))
	bgCol := color.NRGBA{R: uint8(bg[0]), G: uint8(bg[1]), B: uint8(bg[2]), A: 255}
	for y := 0; y < targetH; y++ {
		for x := 0; x < targetW; x++ {
			canvas.SetNRGBA(x, y, bgCol)
		}
	}
	dstRect := image.Rect(offX, offY, offX+drawW, offY+drawH)
	xdraw.CatmullRom.Scale(canvas, dstRect, dec.img, srcB, xdraw.Over, nil)

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, canvas); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), drawW, drawH, nil
}

// ofBuildKittyTransmitSeq 构造标准分片 Kitty Graphics Protocol 控制序列（q=2 静音、C=1 不动光标）。
func ofBuildKittyTransmitSeq(p *ofImagePlacement) string {
	if p == nil || len(p.PNGBytes) == 0 {
		return ""
	}
	b64 := base64.StdEncoding.EncodeToString(p.PNGBytes)
	const chunkSize = 4096
	var sb strings.Builder
	sb.Grow(len(b64) + 256)
	fmt.Fprintf(&sb, "\x1b[%d;%dH", p.Row, p.Col)

	id := p.KittyID
	if id == 0 {
		id = 4242
	}
	for offset := 0; offset < len(b64); offset += chunkSize {
		end := minInt(len(b64), offset+chunkSize)
		more := 0
		if end < len(b64) {
			more = 1
		}
		var chunk string
		if offset == 0 {
			chunk = fmt.Sprintf("\x1b_Ga=T,f=100,i=%d,p=1,c=%d,r=%d,C=1,q=2,m=%d;%s\x1b\\",
				id, p.Cols, p.Rows, more, b64[offset:end])
		} else {
			chunk = fmt.Sprintf("\x1b_Gm=%d;%s\x1b\\", more, b64[offset:end])
		}
		if p.TmuxWrap {
			chunk = ofWrapTmuxDCS(chunk)
		}
		sb.WriteString(chunk)
	}
	return sb.String()
}

// ofBuildKittyDeleteSeq 构造原子清理 Kitty 图形的静音指令（d=A 删除全部可见图层并释放显存）。
func ofBuildKittyDeleteSeq(tmuxWrap bool) string {
	seq := "\x1b_Ga=d,d=A,q=2\x1b\\"
	if tmuxWrap {
		return ofWrapTmuxDCS(seq)
	}
	return seq
}

// ofBuildITerm2TransmitSeq 构造 iTerm2 OSC 1337 原生内联图片序列。
func ofBuildITerm2TransmitSeq(p *ofImagePlacement) string {
	if p == nil || len(p.PNGBytes) == 0 {
		return ""
	}
	b64 := base64.StdEncoding.EncodeToString(p.PNGBytes)
	var sb strings.Builder
	fmt.Fprintf(&sb, "\x1b[%d;%dH", p.Row, p.Col)
	osc := fmt.Sprintf("\x1b]1337;File=inline=1;size=%d;width=%d;height=%d;preserveAspectRatio=1:%s\x07",
		len(p.PNGBytes), p.Cols, p.Rows, b64)
	if p.TmuxWrap {
		osc = ofWrapTmuxDCS(osc)
	}
	sb.WriteString(osc)
	return sb.String()
}

// ofBuildStaticInlineImage 供静态 `aih clip show --plain` 在支持原生协议的终端直接内联输出高清原图。
func ofBuildStaticInlineImage(output io.Writer, dec *ofDecodedImage, p pickerPalette, maxCols, maxRows int) (string, int, int, ofImageProto) {
	proto, tmuxWrap, _ := ofDetectImageProtocol()
	if proto == ofImgProtoNone || dec == nil || dec.img == nil {
		return "", 0, 0, ofImgProtoNone
	}
	cellW, cellH := ofTerminalCellPixelAspect(output)
	cols, rows := ofFitImageToCellBox(dec.srcW, dec.srcH, maxCols, maxRows, cellW, cellH)
	pngBytes, pw, ph, err := ofEncodeRetinaPNG(dec, cols, rows, cellW, cellH, p.bgBase())
	if err != nil || len(pngBytes) == 0 {
		return "", 0, 0, ofImgProtoNone
	}
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	if proto == ofImgProtoKitty {
		const chunkSize = 4096
		var sb strings.Builder
		for offset := 0; offset < len(b64); offset += chunkSize {
			end := minInt(len(b64), offset+chunkSize)
			more := 0
			if end < len(b64) {
				more = 1
			}
			var chunk string
			if offset == 0 {
				chunk = fmt.Sprintf("\x1b_Ga=T,f=100,c=%d,r=%d,q=2,m=%d;%s\x1b\\", cols, rows, more, b64[offset:end])
			} else {
				chunk = fmt.Sprintf("\x1b_Gm=%d;%s\x1b\\", more, b64[offset:end])
			}
			if tmuxWrap {
				chunk = ofWrapTmuxDCS(chunk)
			}
			sb.WriteString(chunk)
		}
		return sb.String(), pw, ph, proto
	}
	osc := fmt.Sprintf("\x1b]1337;File=inline=1;size=%d;width=%d;height=%d;preserveAspectRatio=1:%s\x07",
		len(pngBytes), cols, rows, b64)
	if tmuxWrap {
		osc = ofWrapTmuxDCS(osc)
	}
	return osc, pw, ph, proto
}

// ofActiveGraphicProto 记录进程是否发射过原生图形，以便切 Tab / 退屏时一键清零，杜绝残影。
var (
	ofGraphicStateMu sync.Mutex
	ofGraphicDirty   bool
	ofGraphicProto   ofImageProto
	ofGraphicTmux    bool
)

func ofMarkGraphicRendered(proto ofImageProto, tmuxWrap bool) {
	ofGraphicStateMu.Lock()
	ofGraphicDirty = true
	ofGraphicProto = proto
	ofGraphicTmux = tmuxWrap
	ofGraphicStateMu.Unlock()
}

func ofClearActiveGraphics(output io.Writer) {
	ofGraphicStateMu.Lock()
	dirty := ofGraphicDirty
	proto := ofGraphicProto
	tmuxWrap := ofGraphicTmux
	ofGraphicDirty = false
	ofGraphicStateMu.Unlock()
	if !dirty || output == nil {
		return
	}
	if proto == ofImgProtoKitty {
		_ = ofTermWrite(output, ofBuildKittyDeleteSeq(tmuxWrap))
	}
}
