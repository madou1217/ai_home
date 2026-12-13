package autostart

import (
	"fmt"
	"path/filepath"
	"strings"
)

// ServiceRole identifies one of the resident AIH background service roles.
type ServiceRole string

const (
	RoleServer    ServiceRole = "server"
	RoleConnector ServiceRole = "connector"
	RoleClipboard ServiceRole = "clipboard"

	ConnectorLabel = "aih-workspace-connector"
	ClipboardLabel = "aih-clipboard-e2ee"
)

// ParseServiceRole normalizes and validates a resident service role selector.
func ParseServiceRole(raw string) (ServiceRole, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "server", "aih-server":
		return RoleServer, nil
	case "connector", "workspace", "workspace-connector", "aih-workspace-connector":
		return RoleConnector, nil
	case "clipboard", "clipboard-e2ee", "aih-clipboard-e2ee":
		return RoleClipboard, nil
	default:
		return "", fmt.Errorf("unknown autostart service role %q (expected server, connector, or clipboard)", raw)
	}
}

// DefaultLabelForRole returns the canonical service label for a role.
func DefaultLabelForRole(role ServiceRole) string {
	switch role {
	case RoleConnector:
		return ConnectorLabel
	case RoleClipboard:
		return ClipboardLabel
	default:
		return DefaultLabel
	}
}

// WindowsSCMDescriptor describes the Windows SCM registration parameters for a role.
type WindowsSCMDescriptor struct {
	ServiceName string            `json:"serviceName"`
	DisplayName string            `json:"displayName"`
	Description string            `json:"description"`
	BinaryPath  string            `json:"binaryPath"`
	Args        []string          `json:"args"`
	WorkingDir  string            `json:"workingDir"`
	LogFile     string            `json:"logFile"`
	StartType   string            `json:"startType"`
	Env         map[string]string `json:"env"`
}

// WindowsScheduledTaskDescriptor describes the logon task and the role started
// by its hidden launcher. ActionArguments is the string stored by Task Scheduler.
type WindowsScheduledTaskDescriptor struct {
	TaskName                  string   `json:"taskName"`
	Trigger                   string   `json:"trigger"`
	RunAsUser                 string   `json:"runAsUser,omitempty"`
	InteractiveOnly           bool     `json:"interactiveOnly"`
	ActionProgram             string   `json:"actionProgram"`
	ActionArguments           string   `json:"actionArguments"`
	ServeScript               string   `json:"serveScript"`
	BinaryPath                string   `json:"binaryPath"`
	Args                      []string `json:"args"`
	DataDir                   string   `json:"dataDir"`
	LogFile                   string   `json:"logFile"`
	BestEffortSettingsCommand string   `json:"bestEffortSettingsCommand"`
	Preferred                 bool     `json:"preferred"`
}

// RoleDescriptor bundles the platform-specific service definitions for one role.
type RoleDescriptor struct {
	Role                 ServiceRole                    `json:"role"`
	Label                string                         `json:"label"`
	Description          string                         `json:"description"`
	LaunchdPlist         string                         `json:"launchdPlist"`
	SystemdUnit          string                         `json:"systemdUnit"`
	WindowsSCM           WindowsSCMDescriptor           `json:"windowsScm"`
	WindowsScheduledTask WindowsScheduledTaskDescriptor `json:"windowsScheduledTask"`
}

// BuildRoleOptions specializes base Options for server, workspace-connector, or
// clipboard-e2ee resident roles without mutating caller slices.
func BuildRoleOptions(role ServiceRole, base Options, roleArgs []string) (Options, error) {
	opts := base
	opts.Role = role
	switch role {
	case RoleServer:
		if strings.TrimSpace(opts.Label) == "" {
			opts.Label = DefaultLabel
		}
		if strings.TrimSpace(opts.Description) == "" {
			opts.Description = "AI Home local server"
		}
		if strings.TrimSpace(opts.LogFile) == "" && strings.TrimSpace(opts.Home) != "" {
			opts.LogFile = filepath.Join(opts.Home, "logs", "services", "background-supervisor.log")
		}
		if len(roleArgs) > 0 && len(opts.Args) == 0 {
			opts.Args = append([]string(nil), roleArgs...)
		}
		return opts, nil

	case RoleConnector:
		if strings.TrimSpace(opts.Label) == "" || opts.Label == DefaultLabel {
			opts.Label = ConnectorLabel
		}
		if strings.TrimSpace(opts.Description) == "" {
			opts.Description = "AI Home Workspace Connector"
		}
		if strings.TrimSpace(opts.LogFile) == "" && strings.TrimSpace(opts.Home) != "" {
			opts.LogFile = filepath.Join(opts.Home, "logs", "services", "workspace-connector.log")
		}
		opts.NodeDependency = nil
		if len(opts.Args) == 0 {
			args := []string{"workspace", "connect"}
			args = append(args, roleArgs...)
			opts.Args = args
		}
		return opts, nil

	case RoleClipboard:
		if strings.TrimSpace(opts.Label) == "" || opts.Label == DefaultLabel {
			opts.Label = ClipboardLabel
		}
		if strings.TrimSpace(opts.Description) == "" {
			opts.Description = "AI Home Clipboard E2EE Resident"
		}
		if strings.TrimSpace(opts.LogFile) == "" && strings.TrimSpace(opts.Home) != "" {
			opts.LogFile = filepath.Join(opts.Home, "logs", "services", "clipboard-e2ee.log")
		}
		opts.NodeDependency = nil
		if len(opts.Args) == 0 && len(roleArgs) > 0 {
			args := []string{"network", "clipboard-e2ee"}
			args = append(args, roleArgs...)
			opts.Args = args
		}
		return opts, nil

	default:
		return Options{}, fmt.Errorf("unsupported service role: %s", role)
	}
}

// BuildLaunchdPlist renders the launchd plist XML for the provided options.
func BuildLaunchdPlist(options Options) ([]byte, error) {
	normalized, err := normalizeCommand(options)
	if err != nil {
		return nil, err
	}
	return buildPlist(normalized), nil
}

// BuildSystemdUnit renders the systemd --user unit file for the provided options.
func BuildSystemdUnit(options Options) ([]byte, error) {
	normalized, err := normalizeCommand(options)
	if err != nil {
		return nil, err
	}
	return buildUnit(normalized), nil
}

// BuildWindowsSCMConfig builds a Windows SCM service descriptor for the provided options.
func BuildWindowsSCMConfig(options Options) (WindowsSCMDescriptor, error) {
	normalized, err := normalizeCommand(options)
	if err != nil {
		return WindowsSCMDescriptor{}, err
	}
	return windowsSCMConfig(normalized), nil
}

func windowsSCMConfig(normalized Options) WindowsSCMDescriptor {
	bin, args := serverCommand(normalized)
	envMap := make(map[string]string)
	for _, item := range serviceEnv(normalized) {
		envMap[item[0]] = item[1]
	}
	return WindowsSCMDescriptor{
		ServiceName: normalized.Label,
		DisplayName: normalized.Description,
		Description: normalized.Description,
		BinaryPath:  bin,
		Args:        args,
		WorkingDir:  normalized.WorkingDir,
		LogFile:     normalized.LogFile,
		StartType:   "automatic",
		Env:         envMap,
	}
}

// BuildRoleDescriptor renders the service definitions available to the installer.
func BuildRoleDescriptor(role ServiceRole, base Options, roleArgs []string) (RoleDescriptor, error) {
	opts, err := BuildRoleOptions(role, base, roleArgs)
	if err != nil {
		return RoleDescriptor{}, err
	}
	opts, err = normalizeCommand(opts)
	if err != nil {
		return RoleDescriptor{}, err
	}
	return RoleDescriptor{
		Role:                 role,
		Label:                opts.Label,
		Description:          opts.Description,
		LaunchdPlist:         string(buildPlist(opts)),
		SystemdUnit:          string(buildUnit(opts)),
		WindowsSCM:           windowsSCMConfig(opts),
		WindowsScheduledTask: windowsScheduledTask(opts),
	}, nil
}

func sanitizeWindowsLabel(label string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(label)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}
