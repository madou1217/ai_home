//go:build darwin || linux

package codexruntime

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// generationInUse 通过 ps 的命令行判断 generation 是否仍被进程引用。
// 枚举失败时返回错误，调用方必须 fail closed，不能猜测后删除。
func generationInUse(path string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "ps", "-axww", "-o", "command=")
	command.Env = append(command.Environ(), "LC_ALL=C")
	output, err := command.Output()
	if err != nil {
		return false, err
	}
	actual, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false, err
	}
	needle := actual + string(filepath.Separator)
	if strings.Contains(string(output), needle) {
		return true, nil
	}
	return generationReferencedByKernel(actual)
}
