package commandproxy

import (
	"context"
	"os/exec"
	"strconv"
	"time"
)

func configureCancellation(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		stop := exec.CommandContext(ctx, "taskkill.exe", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
		stop.Env = cmd.Env
		if err := stop.Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
