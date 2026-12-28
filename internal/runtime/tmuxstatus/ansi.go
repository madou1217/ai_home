package tmuxstatus

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

type sgrState struct {
	bold      bool
	dim       bool
	underline bool
	fg        string
	bg        string
}

func (s sgrState) tag() string {
	parts := make([]string, 0, 5)
	if s.fg != "" {
		parts = append(parts, "fg="+s.fg)
	}
	if s.bg != "" {
		parts = append(parts, "bg="+s.bg)
	}
	if s.bold {
		parts = append(parts, "bold")
	}
	if s.dim {
		parts = append(parts, "dim")
	}
	if s.underline {
		parts = append(parts, "underscore")
	}
	if len(parts) == 0 {
		return "#[default]"
	}
	return "#[" + strings.Join(parts, ",") + "]"
}

// ToTmux converts ANSI SGR sequences to tmux #[...] styles, strips every other
// control sequence (OSC/CSI cursor movement etc.), and escapes literal '#'
// outside #[...] style tags. Existing #[...] style tags in input are preserved.
func ToTmux(input string) string {
	var out strings.Builder
	var st sgrState
	lastTag := ""
	emitStyle := func() {
		tag := st.tag()
		if tag != lastTag {
			out.WriteString(tag)
			lastTag = tag
		}
	}
	i := 0
	n := len(input)
	for i < n {
		b := input[i]
		if b == 0x1b {
			if i+1 >= n {
				break
			}
			switch input[i+1] {
			case '[':
				j := i + 2
				for j < n {
					c := input[j]
					j++
					if c >= 0x40 && c <= 0x7e {
						break
					}
				}
				if j <= n && j-1 >= i+2 && input[j-1] == 'm' {
					applySGR(&st, input[i+2:j-1])
					emitStyle()
				}
				i = j
				continue
			case ']':
				j := i + 2
				for j < n {
					if input[j] == 0x07 {
						j++
						break
					}
					if input[j] == 0x1b && j+1 < n && input[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
				continue
			case '(', ')', '*', '+', '#':
				i += 3
				continue
			default:
				i += 2
				continue
			}
		}
		if b < 0x20 || b == 0x7f {
			if b == '\n' || b == '\t' {
				out.WriteByte(' ')
			}
			i++
			continue
		}
		out.WriteByte(b)
		i++
	}
	return EscapeFormats(out.String())
}

func applySGR(st *sgrState, raw string) {
	if raw == "" {
		*st = sgrState{}
		return
	}
	fields := strings.Split(raw, ";")
	nums := make([]int, 0, len(fields))
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" {
			nums = append(nums, 0)
			continue
		}
		v, err := strconv.Atoi(f)
		if err != nil {
			nums = append(nums, 0)
			continue
		}
		nums = append(nums, v)
	}
	for idx := 0; idx < len(nums); idx++ {
		v := nums[idx]
		switch {
		case v == 0:
			*st = sgrState{}
		case v == 1:
			st.bold = true
		case v == 2:
			st.dim = true
		case v == 4 || v == 21:
			st.underline = true
		case v == 22:
			st.bold = false
			st.dim = false
		case v == 24:
			st.underline = false
		case v >= 30 && v <= 37:
			st.fg = fmt.Sprintf("colour%d", v-30)
		case v == 39:
			st.fg = ""
		case v >= 40 && v <= 47:
			st.bg = fmt.Sprintf("colour%d", v-40)
		case v == 49:
			st.bg = ""
		case v >= 90 && v <= 97:
			st.fg = fmt.Sprintf("colour%d", v-90+8)
		case v >= 100 && v <= 107:
			st.bg = fmt.Sprintf("colour%d", v-100+8)
		case v == 38 || v == 48:
			isFG := v == 38
			if idx+1 < len(nums) && nums[idx+1] == 5 && idx+2 < len(nums) {
				colour := clampByte(nums[idx+2])
				if isFG {
					st.fg = fmt.Sprintf("colour%d", colour)
				} else {
					st.bg = fmt.Sprintf("colour%d", colour)
				}
				idx += 2
			} else if idx+1 < len(nums) && nums[idx+1] == 2 && idx+4 < len(nums) {
				r := clampByte(nums[idx+2])
				g := clampByte(nums[idx+3])
				b := clampByte(nums[idx+4])
				hex := fmt.Sprintf("#%02x%02x%02x", r, g, b)
				if isFG {
					st.fg = hex
				} else {
					st.bg = hex
				}
				idx += 4
			}
		}
	}
}

func clampByte(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

// EscapeFormats escapes '#' as '##' everywhere except inside #[...] tags, so
// tmux renders literal '#' from data and keeps intended style spans.
func EscapeFormats(value string) string {
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] != '#' {
			out.WriteByte(value[i])
			continue
		}
		if i+1 < len(value) && value[i+1] == '[' {
			end := strings.IndexByte(value[i+2:], ']')
			if end >= 0 {
				stop := i + 2 + end + 1
				out.WriteString(value[i:stop])
				i = stop - 1
				continue
			}
		}
		out.WriteString("##")
	}
	return out.String()
}

// EscapeValue cleans and trims a dynamic fact for direct tmux interpolation.
func EscapeValue(value string) string {
	return escapeTmuxText(strings.TrimSpace(stripControlRunes(value)))
}

func stripControlRunes(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
}

// escapeTmuxText escapes '#' for tmux without trimming deliberate spaces.
func escapeTmuxText(value string) string {
	return strings.ReplaceAll(stripControlRunes(value), "#", "##")
}

// TruncateWidth bounds text by terminal display cells, appending '…' on cut.
func TruncateWidth(value string, maxCells int) string {
	if maxCells <= 0 {
		return ""
	}
	cells := 0
	runes := []rune(value)
	for idx, r := range runes {
		w := RuneWidth(r)
		if cells+w > maxCells {
			if maxCells == 1 {
				return "…"
			}
			return string(runes[:idx]) + "…"
		}
		cells += w
	}
	return value
}

// RuneWidth approximates terminal cell width (2 for CJK/fullwidth, 0 for combining).
func RuneWidth(r rune) int {
	if r == 0 {
		return 0
	}
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return 0
	}
	if r < 32 || (r >= 0x7f && r < 0xa0) {
		return 0
	}
	if r >= 0x1100 && (r <= 0x115f || r == 0x2329 || r == 0x232a ||
		(r >= 0x2e80 && r <= 0xa4cf && r != 0x303f) ||
		(r >= 0xac00 && r <= 0xd7a3) ||
		(r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe10 && r <= 0xfe19) ||
		(r >= 0xfe30 && r <= 0xfe6f) ||
		(r >= 0xff00 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6) ||
		(r >= 0x1f300 && r <= 0x1faff) ||
		(r >= 0x20000 && r <= 0x3fffd)) {
		return 2
	}
	return 1
}
