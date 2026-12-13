package pluginhost

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/plugincontrol"
	"github.com/madou1217/ai_home/internal/pluginerr"
)

// EnabledNodeDependency checks persisted intent, not the running generation.
// Use the host's version selection and default runtime without loading code,
// creating a maintenance database, probing Node or activating lazy bundles.
func EnabledNodeDependency(ctx context.Context, home string) (string, error) {
	reader, err := plugincontrol.NewReader(home)
	if err != nil {
		return "", err
	}
	doc, err := loadControlDoc(ctx, reader)
	if err != nil {
		return "", err
	}
	// The live host tolerates some malformed legacy fields. A new job must
	// not persist a Node-less environment based on an ambiguous declaration.
	var version int
	if raw, ok := doc.raw["schemaVersion"]; ok && (string(raw) == "null" || json.Unmarshal(raw, &version) != nil) {
		return "", pluginerr.New(CodeStateInvalid, "schemaVersion 无效")
	}
	if doc.schemaVersion != 1 || doc.raw == nil {
		return "", pluginerr.New(CodeStateInvalid, "插件控制状态无效")
	}
	for _, instance := range doc.instances {
		if _, ok := instance["enabled"].(bool); !ok {
			return "", pluginerr.New(CodeStateInvalid, "插件实例缺少有效的 enabled 状态")
		}
	}
	specs, err := buildHostPluginsFromDoc(doc)
	if err != nil {
		return "", err
	}
	for _, spec := range specs {
		process := strings.EqualFold(spec.Runtime, "process")
		if spec.PluginID == "" || spec.Manifest == nil || (process && len(spec.ExecArgv) == 0) {
			return "", pluginerr.New(CodeStateInvalid, "已启用实例的启动规格无效")
		}
		if !process || needsNodeOnPath(spec.ExecArgv) {
			return spec.PluginID, nil
		}
	}
	return "", nil
}

// A process plugin may itself launch `node launcher.js`. A private executable
// (absolute or relative path) does not depend on the service PATH for Node.
func needsNodeOnPath(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	if filepath.Base(argv[0]) != "env" {
		return isNodeCommand(argv[0])
	}
	// Inspect only the command position. Do not mistake Python script args
	// for executables, evaluate shell strings, or require the service PATH
	// when env replaces or discards it.
	args := argv[1:]
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch {
		case arg == "-" || arg == "-i" || arg == "--ignore-environment" || strings.HasPrefix(arg, "PATH=") || arg == "--unset=PATH" || arg == "-uPATH":
			return false
		case arg == "-u" || arg == "--unset" || arg == "-C" || arg == "--chdir":
			if len(args) == 0 || ((arg == "-u" || arg == "--unset") && args[0] == "PATH") {
				return false
			}
			args = args[1:]
		case arg == "-S" || arg == "--split-string":
			if len(args) == 0 {
				return false
			}
			args = append(splitEnvWords(args[0]), args[1:]...)
		case strings.HasPrefix(arg, "--split-string=") || strings.HasPrefix(arg, "-S"):
			fields := splitEnvWords(strings.TrimPrefix(strings.TrimPrefix(arg, "--split-string="), "-S"))
			args = append(fields, args...)
		case arg == "--" || strings.Contains(arg, "="):
			continue
		default:
			return isNodeCommand(arg)
		}
	}
	return false
}

// Only env -S splits an argv element. Keep quoted assignments such as
// NODE_OPTIONS='--no-warnings --enable-source-maps' together; do not expand
// variables from the installer environment or execute the manifest.
func splitEnvWords(s string) []string {
	var words []string
	var word strings.Builder
	var quote byte
	flush := func() {
		if word.Len() > 0 {
			words = append(words, word.String())
			word.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && quote != '\'':
			i++
			if s[i] == '_' && quote == 0 {
				flush()
			} else {
				word.WriteByte(s[i])
			}
		case quote != 0 && c == quote:
			quote = 0
		case quote == 0 && (c == '\'' || c == '"'):
			quote = c
		case quote == 0 && strings.IndexByte(" \t\r\n\v\f", c) >= 0:
			flush()
		default:
			word.WriteByte(c)
		}
	}
	flush()
	return words
}

func isNodeCommand(name string) bool {
	return strings.EqualFold(name, "node") || strings.EqualFold(name, "node.exe")
}
