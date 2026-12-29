package autostart

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/desktopbuild"
)

// ErrUnitContentInvalid 表示提交的服务单元文件未通过平台/归属校验。
var ErrUnitContentInvalid = errors.New("autostart_unit_content_invalid")

// UnitFileView 是服务单元文件（macOS plist / Linux systemd unit / Windows 服务启动脚本）的可读视图。
type UnitFileView struct {
	Platform         string `json:"platform"`
	Backend          string `json:"backend"`
	UnitKind         string `json:"unitKind"`
	Format           string `json:"format"`
	Label            string `json:"label"`
	Path             string `json:"path"`
	Content          string `json:"content"`
	Exists           bool   `json:"exists"`
	Editable         bool   `json:"editable"`
	Running          bool   `json:"running"`
	AutoStartEnabled bool   `json:"autoStartEnabled"`
}

type unitFileSpec struct {
	path     string
	unitKind string
	format   string
}

func unitFileSpecForPlatform(platform string, options Options) unitFileSpec {
	switch platform {
	case "darwin":
		return unitFileSpec{path: plistPath(options), unitKind: "plist", format: "xml-plist"}
	case "linux":
		return unitFileSpec{path: unitPath(options), unitKind: "systemd-unit", format: "ini"}
	case "windows":
		serveScript, _, _, _, _, _ := windowsPaths(options)
		return unitFileSpec{path: serveScript, unitKind: "windows-serve-script", format: "cmd"}
	default:
		return unitFileSpec{}
	}
}

// ReadUnitFile 读取当前服务单元文件内容（只读操作，不触发重载）。
func ReadUnitFile(ctx context.Context, options Options) (UnitFileView, error) {
	options, err := normalizeBase(options)
	if err != nil {
		return UnitFileView{}, err
	}
	spec := unitFileSpecForPlatform(runtime.GOOS, options)
	if spec.path == "" {
		return UnitFileView{}, ErrUnsupportedPlatform
	}
	view := UnitFileView{
		Platform: runtime.GOOS,
		UnitKind: spec.unitKind,
		Format:   spec.format,
		Label:    options.Label,
		Path:     spec.path,
		Editable: true,
	}
	st, err := StatusFor(ctx, options)
	if err == nil {
		view.Backend = st.Backend
		view.Running = managedRunning(ctx, options, st)
		if runtime.GOOS == "windows" && st.Backend != "windows-scm" {
			view.UnitKind = unitKindForPlatform("windows", st)
		}
		view.AutoStartEnabled = autoStartEnabledFor(ctx, options, st)
	}

	raw, readErr := os.ReadFile(spec.path)
	if errors.Is(readErr, os.ErrNotExist) {
		return view, nil
	}
	if readErr != nil {
		return UnitFileView{}, readErr
	}
	view.Exists = true
	view.Content = string(raw)
	return view, nil
}

// BuildDefaultUnitFile 按当前参数与系统类型生成默认单元内容（不写盘），供 WebUI「恢复默认模板」使用。
func BuildDefaultUnitFile(ctx context.Context, options Options) (UnitFileView, error) {
	options, err := normalizeBase(options)
	if err != nil {
		return UnitFileView{}, err
	}
	spec := unitFileSpecForPlatform(runtime.GOOS, options)
	if spec.path == "" {
		return UnitFileView{}, ErrUnsupportedPlatform
	}
	var content []byte
	switch runtime.GOOS {
	case "darwin":
		content = buildPlist(options)
	case "linux":
		content = buildUnit(options)
	case "windows":
		content = buildWindowsServeScript(options)
	default:
		return UnitFileView{}, ErrUnsupportedPlatform
	}
	view := UnitFileView{
		Platform: runtime.GOOS,
		UnitKind: spec.unitKind,
		Format:   spec.format,
		Label:    options.Label,
		Path:     spec.path,
		Content:  string(content),
		Editable: true,
	}
	st, err := StatusFor(ctx, options)
	if err == nil {
		view.Backend = st.Backend
		view.Exists = st.Installed
		view.Running = managedRunning(ctx, options, st)
		if runtime.GOOS == "windows" && st.Backend != "windows-scm" {
			view.UnitKind = unitKindForPlatform("windows", st)
		}
		view.AutoStartEnabled = autoStartEnabledFor(ctx, options, st)
	}
	return view, nil
}

// WriteUnitFile 校验并原子写入服务单元文件；apply=true 时按当前运行状态重载，失败自动回滚原内容。
func WriteUnitFile(ctx context.Context, options Options, content string, apply bool) (UnitFileView, error) {
	options, err := normalizeBase(options)
	if err != nil {
		return UnitFileView{}, err
	}
	if err := rejectProjectedHome(options); err != nil {
		return UnitFileView{}, err
	}
	spec := unitFileSpecForPlatform(runtime.GOOS, options)
	if spec.path == "" {
		return UnitFileView{}, ErrUnsupportedPlatform
	}
	if err := validateUnitContentForPlatform(runtime.GOOS, options.Label, content); err != nil {
		return UnitFileView{}, err
	}
	if runtime.GOOS == "darwin" {
		if err := lintPlistTemp(ctx, content); err != nil {
			return UnitFileView{}, fmt.Errorf("%w: plutil 校验失败: %v", ErrUnitContentInvalid, err)
		}
		if strings.TrimSpace(options.ServerBinary) != "" {
			if _, err := desktopbuild.EnsureMacTCCApp(ctx, options.HostHome, options.ServerBinary); err != nil {
				return UnitFileView{}, err
			}
		}
	}

	stBefore, _ := StatusFor(ctx, options)
	wasRunning := managedRunning(ctx, options, stBefore)
	wasLoaded := stBefore.Loaded
	autoEnabledBefore := autoStartEnabledFor(ctx, options, stBefore)

	oldRaw, readErr := os.ReadFile(spec.path)
	oldExists := readErr == nil
	if err := atomicWrite(spec.path, []byte(content), 0o600); err != nil {
		return UnitFileView{}, err
	}

	if apply {
		if err := applyUnitReload(ctx, options, wasLoaded, wasRunning, autoEnabledBefore); err != nil {
			if oldExists {
				_ = atomicWrite(spec.path, oldRaw, 0o600)
			} else {
				_ = os.Remove(spec.path)
			}
			_ = applyUnitReload(ctx, options, oldExists && wasLoaded, oldExists && wasRunning, autoEnabledBefore)
			return UnitFileView{}, fmt.Errorf("重载服务单元失败（已回滚原配置）: %w", err)
		}
	}
	return ReadUnitFile(ctx, options)
}

func lintPlistTemp(ctx context.Context, content string) error {
	tmp, err := os.CreateTemp("", "aih-plist-lint-*.plist")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	tmp.Close()
	_, err = run(ctx, "plutil", "-lint", name)
	return err
}

func applyUnitReload(ctx context.Context, options Options, wasLoaded, wasRunning, autoEnabled bool) error {
	_ = wasLoaded
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		target := launchdDomain() + "/" + options.Label
		if ServiceJobLoaded(ctx, options.Label) {
			if _, err := run(ctx, launchctlBinary(options), "bootout", target); err != nil {
				return err
			}
			pids := launchdPIDs(ctx, target)
			waitProcessExit(pids, 5*time.Second)
		}
		if !wasRunning {
			// 原本未运行：仅落盘新配置，不擅自把已停止的服务拉起来，自启标记保持原样。
			return nil
		}
		_, _ = run(ctx, launchctlBinary(options), "enable", target)
		if _, err := run(ctx, launchctlBinary(options), "bootstrap", launchdDomain(), plistPath(options)); err != nil {
			return err
		}
		if _, err := run(ctx, launchctlBinary(options), "kickstart", target); err != nil {
			return err
		}
		if !autoEnabled {
			// 在进程已运行后再恢复 disable 标记：launchd disable 不会杀掉运行中的进程。
			if _, err := run(ctx, launchctlBinary(options), "disable", target); err != nil {
				return err
			}
		}
		return nil
	case "linux":
		if _, err := run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
			return err
		}
		if wasRunning {
			_, err := run(ctx, "systemctl", "--user", "restart", options.Label+".service")
			return err
		}
		return nil
	case "windows":
		if wasRunning {
			if err := stopServiceManaged(ctx, options); err != nil {
				return err
			}
			return startServiceManaged(ctx, options)
		}
		return nil
	default:
		return ErrUnsupportedPlatform
	}
}

// validateUnitContentForPlatform 纯函数按目标平台校验单元内容与 Label 归属（可在任意 OS 跑全矩阵测试）。
func validateUnitContentForPlatform(platform, label, content string) error {
	if strings.TrimSpace(label) == "" {
		return fmt.Errorf("%w: 缺少服务 Label", ErrUnitContentInvalid)
	}
	if len(content) == 0 || len(content) > 256*1024 {
		return fmt.Errorf("%w: 内容为空或超过 256KB 上限", ErrUnitContentInvalid)
	}
	if strings.ContainsRune(content, '\x00') {
		return fmt.Errorf("%w: 内容包含 NUL 字节", ErrUnitContentInvalid)
	}
	switch platform {
	case "darwin":
		gotLabel, hasArgs, err := parsePlistLabelAndArgs(content)
		if err != nil {
			return fmt.Errorf("%w: 不是合法 XML plist: %v", ErrUnitContentInvalid, err)
		}
		if gotLabel != label {
			return fmt.Errorf("%w: plist Label 为 %q，与服务 %q 不一致（拒绝覆盖其它服务）", ErrUnitContentInvalid, gotLabel, label)
		}
		if !hasArgs {
			return fmt.Errorf("%w: plist 缺少非空 ProgramArguments", ErrUnitContentInvalid)
		}
		if items, ok := readPlistProgramArguments([]byte(content)); ok && len(items) > 0 {
			first := strings.TrimRight(items[0], "/")
			if first == "aih-launch" || strings.HasSuffix(first, "/aih-launch") {
				return fmt.Errorf("%w: macOS 服务禁止以 aih-launch 作为入口（统一由 AI Home.app --service 托管）", ErrUnitContentInvalid)
			}
		}
		return nil
	case "linux":
		if !hasServiceSectionAndExecStart(content) {
			return fmt.Errorf("%w: systemd unit 必须包含 [Service] 段与非空 ExecStart=", ErrUnitContentInvalid)
		}
		return nil
	case "windows":
		if !strings.Contains(strings.ToLower(content), "proxy") {
			return fmt.Errorf("%w: Windows 启动脚本不能为空且需保留 proxy serve 调用", ErrUnitContentInvalid)
		}
		return nil
	default:
		return ErrUnsupportedPlatform
	}
}

func parsePlistLabelAndArgs(content string) (label string, hasArgs bool, err error) {
	decoder := xml.NewDecoder(strings.NewReader(content))
	pendingKey := ""
	for {
		tok, derr := decoder.Token()
		if derr == io.EOF {
			break
		}
		if derr != nil {
			return "", false, derr
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if se.Name.Local == "key" {
			var k string
			if err := decoder.DecodeElement(&k, &se); err != nil {
				return "", false, err
			}
			pendingKey = strings.TrimSpace(k)
			continue
		}
		if pendingKey == "" {
			continue
		}
		switch pendingKey {
		case "Label":
			if se.Name.Local == "string" {
				var val string
				if err := decoder.DecodeElement(&val, &se); err != nil {
					return "", false, err
				}
				label = strings.TrimSpace(val)
			} else {
				if err := decoder.Skip(); err != nil {
					return "", false, err
				}
			}
			pendingKey = ""
		case "ProgramArguments":
			if se.Name.Local == "array" {
				var items []string
			parseArray:
				for {
					inner, ierr := decoder.Token()
					if ierr != nil {
						return "", false, ierr
					}
					switch t := inner.(type) {
					case xml.StartElement:
						if t.Name.Local == "string" {
							var s string
							if err := decoder.DecodeElement(&s, &t); err != nil {
								return "", false, err
							}
							items = append(items, s)
						} else if err := decoder.Skip(); err != nil {
							return "", false, err
						}
					case xml.EndElement:
						if t.Name.Local == "array" {
							hasArgs = len(items) > 0
							break parseArray
						}
					}
				}
			} else {
				if err := decoder.Skip(); err != nil {
					return "", false, err
				}
			}
			pendingKey = ""
		default:
			// 其它键的值元素整体跳过，不进入内部子键。
			if err := decoder.Skip(); err != nil {
				return "", false, err
			}
			pendingKey = ""
		}
	}
	return label, hasArgs, nil
}

func hasServiceSectionAndExecStart(content string) bool {
	inService := false
	execFound := false
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "[") {
			inService = strings.EqualFold(line, "[Service]")
			continue
		}
		if inService && strings.HasPrefix(strings.ToLower(line), "execstart=") {
			if strings.TrimSpace(line[len("execstart="):]) != "" {
				execFound = true
			}
		}
	}
	return execFound
}
