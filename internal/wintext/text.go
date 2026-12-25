// Package wintext 统一 Windows 文本编码边界：子进程输出、PowerShell 捕获与
// 控制台代码页。Windows 上同一段中文可能以 UTF-8、UTF-16LE（PowerShell CLIXML）
// 或 GBK/GB18030（cmd 与旧版控制台程序）出现；调用方不应各自猜测。
package wintext

import (
	"bytes"
	"encoding/binary"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

// PowerShellUTF8Preamble 让 PowerShell 及其子进程把 stdout/stderr 写成 UTF-8。
//
// Windows PowerShell 5.1 默认按控制台代码页（常见 936/GBK）编码输出；Go/Node
// 按 UTF-8 解码时中文、emoji 都会变成乱码。别名/计划任务上下文没有控制台时
// 默认值同样不可靠，因此每个要捕获输出的脚本都必须显式设置。
const PowerShellUTF8Preamble = "[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false); $OutputEncoding=[Text.UTF8Encoding]::new($false); "

// PowerShell 在脚本前补 UTF-8 输出设置；已包含时原样返回，可安全重复调用。
func PowerShell(script string) string {
	if strings.HasPrefix(strings.TrimSpace(script), "[Console]::OutputEncoding") {
		return script
	}
	return PowerShellUTF8Preamble + script
}

// Decode 把 Windows 子进程原始输出还原成 UTF-8 字符串。
//
// 顺序：UTF-8 BOM → UTF-16LE BOM → 合法 UTF-8（容忍截断的末尾字符）→
// GB18030（GBK/CP936 的超集）。全部失败才用 U+FFFD 替换，绝不返回非法 UTF-8。
func Decode(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		raw = raw[3:]
	}
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		return decodeUTF16LE(raw[2:])
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	// 输出被 max-output 截断时，末尾可能只剩半个 UTF-8 字符；按 UTF-8 处理并丢弃残缺尾部，
	// 不要误判成 GBK 把整段解坏。
	if cut := trailingIncompleteUTF8(raw); cut > 0 && utf8.Valid(raw[:len(raw)-cut]) {
		return string(raw[:len(raw)-cut])
	}
	if decoded, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), raw); err == nil {
		return string(decoded)
	}
	return strings.ToValidUTF8(string(raw), "\uFFFD")
}

// Normalize 修复已经是 string 的非法 UTF-8（例如逐块拼接的子进程输出）。
func Normalize(text string) string {
	if utf8.ValidString(text) {
		return text
	}
	return Decode([]byte(text))
}

func decodeUTF16LE(raw []byte) string {
	if len(raw)%2 != 0 {
		raw = raw[:len(raw)-1]
	}
	units := make([]uint16, 0, len(raw)/2)
	for index := 0; index+1 < len(raw); index += 2 {
		units = append(units, binary.LittleEndian.Uint16(raw[index:index+2]))
	}
	return string(utf16.Decode(units))
}

// trailingIncompleteUTF8 返回末尾不完整 UTF-8 字符的字节数；没有则返回 0。
func trailingIncompleteUTF8(raw []byte) int {
	for lookback := 1; lookback <= 3 && lookback <= len(raw); lookback++ {
		start := len(raw) - lookback
		if !utf8.RuneStart(raw[start]) {
			continue
		}
		if !utf8.FullRune(raw[start:]) {
			return lookback
		}
		return 0
	}
	return 0
}
