package autostart

import (
	"errors"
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

// RoleDescriptor bundles cross-platform service descriptors (launchd plist,
// systemd user unit, and Windows SCM configuration) for one resident role.
type RoleDescriptor struct {
	Role         ServiceRole          `json:"role"`
	Label        string               `json:"label"`
	Description  string               `json:"description"`
	LaunchdPlist string               `json:"launchdPlist"`
	SystemdUnit  string               `json:"systemdUnit"`
	WindowsSCM   WindowsSCMDescriptor `json:"windowsScm"`
}

// BuildRoleOptions specializes base Options for server, workspace-connector, or
// clipboard-e2ee resident roles without mutating caller slices.
func BuildRoleOptions(role ServiceRole, base Options, roleArgs []string) (Options, error) {
	opts := base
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
		opts.RequireNode = false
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
		opts.RequireNode = false
		if len(opts.Args) == 0 {
			if len(roleArgs) == 0 {
				return Options{}, errors.New("clipboard role requires explicit resident role arguments (for example: resident-run sync-watch-path ...)")
			}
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
	normalized, err := normalizeBase(options)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(normalized.ServerBinary) == "" {
		return nil, errors.New("autostart_server_binary_required")
	}
	return buildPlist(normalized), nil
}

// BuildSystemdUnit renders the systemd --user unit file for the provided options.
func BuildSystemdUnit(options Options) ([]byte, error) {
	normalized, err := normalizeBase(options)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(normalized.ServerBinary) == "" {
		return nil, errors.New("autostart_server_binary_required")
	}
	return buildUnit(normalized), nil
}

// BuildWindowsSCMConfig builds a Windows SCM service descriptor for the provided options.
func BuildWindowsSCMConfig(options Options) (WindowsSCMDescriptor, error) {
	normalized, err := normalizeBase(options)
	if err != nil {
		return WindowsSCMDescriptor{}, err
	}
	if strings.TrimSpace(normalized.ServerBinary) == "" {
		return WindowsSCMDescriptor{}, errors.New("autostart_server_binary_required")
	}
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
	}, nil
}

// BuildRoleDescriptor renders launchd, systemd, and Windows SCM descriptors for a role.
func BuildRoleDescriptor(role ServiceRole, base Options, roleArgs []string) (RoleDescriptor, error) {
	opts, err := BuildRoleOptions(role, base, roleArgs)
	if err != nil {
		return RoleDescriptor{}, err
	}
	plist, err := BuildLaunchdPlist(opts)
	if err != nil {
		return RoleDescriptor{}, err
	}
	unit, err := BuildSystemdUnit(opts)
	if err != nil {
		return RoleDescriptor{}, err
	}
	scmDesc, err := BuildWindowsSCMConfig(opts)
	if err != nil {
		return RoleDescriptor{}, err
	}
	return RoleDescriptor{
		Role:         role,
		Label:        opts.Label,
		Description:  opts.Description,
		LaunchdPlist: string(plist),
		SystemdUnit:  string(unit),
		WindowsSCM:   scmDesc,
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
