//go:build windows

package distributioninstall

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// resolveInstallNodeBinary 返回安装期要固定给服务的 node 绝对路径。
// 优先 AIH_NODE_BIN；其次 PATH 已能解析时返回空（沿用 PATH）；最后探测
// Windows 常见安装位置（nvm 各版本目录、Program Files、Volta、scoop），
// 避免 nvm 符号链接失效时双击安装直接失败。
func resolveInstallNodeBinary() string {
	if explicit := strings.TrimSpace(os.Getenv("AIH_NODE_BIN")); explicit != "" {
		return explicit
	}
	if _, err := exec.LookPath("node"); err == nil {
		return ""
	}
	candidates := make([]string, 0, 8)
	if nvmHome := strings.TrimSpace(os.Getenv("NVM_HOME")); nvmHome != "" {
		candidates = append(candidates, nvmVersionNodes(nvmHome)...)
	}
	localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	appData := strings.TrimSpace(os.Getenv("APPDATA"))
	if localAppData != "" {
		candidates = append(candidates, nvmVersionNodes(filepath.Join(localAppData, "nvm"))...)
		candidates = append(candidates, filepath.Join(localAppData, "Volta", "bin", "node.exe"))
	}
	if appData != "" {
		candidates = append(candidates, nvmVersionNodes(filepath.Join(appData, "nvm"))...)
	}
	programFiles := strings.TrimSpace(os.Getenv("ProgramFiles"))
	if programFiles != "" {
		candidates = append(candidates, filepath.Join(programFiles, "nodejs", "node.exe"))
	}
	if userProfile := strings.TrimSpace(os.Getenv("USERPROFILE")); userProfile != "" {
		candidates = append(candidates, filepath.Join(userProfile, "scoop", "shims", "node.exe"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

// nvmVersionNodes 收集 nvm-windows 版本目录下的 node.exe，按版本号从高到低。
func nvmVersionNodes(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	type versioned struct {
		dir     string
		version []int
	}
	items := make([]versioned, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(strings.ToLower(entry.Name()), "v") {
			continue
		}
		path := filepath.Join(root, entry.Name(), "node.exe")
		if info, err := os.Stat(path); err != nil || info.IsDir() {
			continue
		}
		items = append(items, versioned{dir: path, version: parseNodeVersion(entry.Name())})
	}
	sort.SliceStable(items, func(left, right int) bool {
		return compareNodeVersions(items[left].version, items[right].version) > 0
	})
	result := make([]string, 0, len(items))
	for _, item := range items {
		result = append(result, item.dir)
	}
	return result
}

func parseNodeVersion(value string) []int {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(value, "v"), "V")
	parts := strings.SplitN(trimmed, ".", 3)
	numbers := make([]int, 0, len(parts))
	for _, part := range parts {
		if index := strings.IndexAny(part, "-+"); index >= 0 {
			part = part[:index]
		}
		number, err := strconv.Atoi(part)
		if err != nil {
			return nil
		}
		numbers = append(numbers, number)
	}
	return numbers
}

func compareNodeVersions(left, right []int) int {
	for index := 0; index < len(left) || index < len(right); index++ {
		leftValue, rightValue := 0, 0
		if index < len(left) {
			leftValue = left[index]
		}
		if index < len(right) {
			rightValue = right[index]
		}
		if leftValue != rightValue {
			if leftValue > rightValue {
				return 1
			}
			return -1
		}
	}
	return 0
}
