package tuningress

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// Check supplies the configuration to `sing-box check -c stdin` without a
// config or log file. It never starts a TUN interface and
// does not require administrator/root privileges.
//
// The binary comes from Options.SingBoxPath when set; otherwise the standard
// discovery order is used. A missing binary returns ErrBinaryNotFound. A
// rejected configuration returns *CheckError (wrapping ErrCheckFailed) with
// bounded, credential-redacted output.
func Check(ctx context.Context, options Options) error {
	normalized, err := options.settings()
	if err != nil {
		return err
	}
	normalized.logFile = "" // Do not let the checker open the runtime log.
	config, err := render(normalized)
	if err != nil {
		return err
	}
	binary, err := resolveCheckBinary(normalized.binaryPath)
	if err != nil {
		return err
	}
	return runCheck(ctx, binary, config, normalized)
}

func runCheck(ctx context.Context, binary string, data []byte, config *settings) error {
	ctx, cancel := contextWithDefaultTimeout(ctx, DefaultCheckTimeout)
	defer cancel()

	command := exec.CommandContext(ctx, binary, "check", "-c", "stdin")
	command.Stdin = bytes.NewReader(data)
	output := &boundedBuffer{limit: maxCheckOutputBytes}
	command.Stdout = output
	command.Stderr = output

	if err := command.Run(); err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return fmt.Errorf("%w: %w", ErrCheckFailed, contextErr)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			sanitized := truncateText(redactSecrets(output.String(), config), maxReportedOutputBytes)
			return &CheckError{ExitCode: exitErr.ExitCode(), Output: sanitized}
		}
		return fmt.Errorf("%w: %v", ErrCheckFailed, err)
	}
	return nil
}

func contextWithDefaultTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}
