package clilaunch

import (
	"errors"
	"strings"
)

var ErrGatewayModelMissing = errors.New("ZCode Gateway --model 缺少模型值")

// SplitGatewayModel removes ZCode's unsupported interactive --model flag and
// returns the model for the task-scoped personal provider config. ZCode 0.18.x
// selects models from provider_config.json rather than accepting --model.
func SplitGatewayModel(arguments []string) (remaining []string, model string, err error) {
	remaining = make([]string, 0, len(arguments))
	for index := 0; index < len(arguments); index++ {
		argument := arguments[index]
		if argument == "--" {
			remaining = append(remaining, arguments[index:]...)
			break
		}
		switch {
		case argument == "--model" || argument == "-m":
			if index+1 >= len(arguments) || strings.TrimSpace(arguments[index+1]) == "" {
				return nil, "", ErrGatewayModelMissing
			}
			model = strings.TrimSpace(arguments[index+1])
			index++
		case strings.HasPrefix(argument, "--model="):
			model = strings.TrimSpace(strings.TrimPrefix(argument, "--model="))
			if model == "" {
				return nil, "", ErrGatewayModelMissing
			}
		case strings.HasPrefix(argument, "-m="):
			model = strings.TrimSpace(strings.TrimPrefix(argument, "-m="))
			if model == "" {
				return nil, "", ErrGatewayModelMissing
			}
		default:
			remaining = append(remaining, argument)
		}
	}
	return remaining, model, nil
}
