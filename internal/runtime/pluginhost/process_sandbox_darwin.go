//go:build darwin

package pluginhost

import (
	"debug/macho"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

const processSandboxBackend = "/usr/bin/sandbox-exec"

func checkProcessSandboxBackend() error {
	backend, err := os.Lstat(processSandboxBackend)
	if err != nil || !backend.Mode().IsRegular() || backend.Mode().Perm()&0o111 == 0 || backend.Mode().Perm()&0o022 != 0 {
		return pluginerr.New(codeProcessSandboxUnavailable, "固定 Seatbelt backend 不可用")
	}
	owner, ok := backend.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != 0 {
		return pluginerr.New(codeProcessSandboxUnavailable, "固定 Seatbelt backend 所有权不可信")
	}
	return nil
}

func platformProcessSandboxCheck(policy processSandboxPolicy, command string) error {
	if err := checkProcessSandboxBackend(); err != nil {
		return err
	}
	_, err := processSandboxBootstrap(policy, command)
	return err
}

// This Seatbelt backend is not Apple's signed App Sandbox helper contract.
// Signing, inherited entitlements and actual kernel enforcement remain separate
// production requirements; constructing this command proves none of them.
func platformProcessSandboxCommand(policy processSandboxPolicy, command string, args, env []string) (*exec.Cmd, func() error, error) {
	if err := checkProcessSandboxBackend(); err != nil {
		return nil, nil, err
	}
	plan, err := processSandboxBootstrap(policy, command)
	if err != nil {
		return nil, nil, err
	}
	var profile strings.Builder
	profile.WriteString("(version 1)\n(deny default)\n")
	// Existing stdio pipes are inherited. Reopening stdio may not reach fd3+
	// or grant access to another process's descriptors.
	metadataPaths := append([]string{policy.artifact, plan.executable, "/dev/null", "/dev/zero", "/dev/random", "/dev/urandom", "/dev/stdin", "/dev/stdout", "/dev/stderr", "/dev/fd/0", "/dev/fd/1", "/dev/fd/2"}, plan.reads...)
	metadataPaths = append(metadataPaths, plan.directories...)
	metadataPaths = append(metadataPaths, plan.metadata...)
	metadataPaths = append(metadataPaths, plan.readDataLiterals...)
	if policy.state != "" {
		metadataPaths = append(metadataPaths, policy.state)
	}
	processSandboxMetadata(&profile, metadataPaths)
	for _, path := range []string{"/dev/null", "/dev/zero", "/dev/random", "/dev/urandom", "/dev/stdin", "/dev/fd/0"} {
		processSandboxRule(&profile, "file-read-data", "literal", path)
	}
	for _, path := range plan.readDataLiterals {
		processSandboxRule(&profile, "file-read-data", "literal", path)
	}
	for _, path := range []string{"/dev/null", "/dev/stdout", "/dev/stderr", "/dev/fd/1", "/dev/fd/2"} {
		processSandboxRule(&profile, "file-write-data", "literal", path)
	}
	processSandboxRule(&profile, "process-exec", "literal", plan.executable)
	// This core owns only the original Cmd. Fork remains denied until a
	// canonical process broker can own and retire every permitted descendant.
	profile.WriteString("(allow signal (target self))\n")
	for _, name := range []string{"hw.machine", "hw.model", "hw.ncpu", "hw.pagesize", "hw.memsize", "hw.logicalcpu", "hw.logicalcpu_max", "hw.physicalcpu", "hw.physicalcpu_max", "kern.hostname", "kern.osrelease", "kern.osversion", "kern.ostype", "kern.version"} {
		processSandboxRule(&profile, "sysctl-read", "sysctl-name", name)
	}
	processSandboxRule(&profile, "file-read*", "subpath", policy.artifact)
	for _, path := range plan.reads {
		processSandboxRule(&profile, "file-read*", "literal", path)
		processSandboxRule(&profile, "file-map-executable", "literal", path)
	}
	for _, path := range plan.directories {
		processSandboxRule(&profile, "file-read*", "subpath", path)
		processSandboxRule(&profile, "file-map-executable", "subpath", path)
	}
	if policy.readState {
		processSandboxRule(&profile, "file-read*", "subpath", policy.state)
	}
	if policy.writeState {
		processSandboxRule(&profile, "file-write*", "subpath", policy.state)
	}
	// No network*, Unix-domain socket, loopback or mach-lookup blanket allow.
	// Origin/transport capabilities need a separately consented host broker.
	dir, err := os.MkdirTemp("", "aih-process-sandbox-")
	if err != nil {
		return nil, nil, pluginerr.New(codeProcessSandboxUnavailable, "无法建立私有隔离策略目录")
	}
	profilePath := filepath.Join(dir, "process.sb")
	owned := &processSandboxResources{directory: dir, profile: profilePath}
	file, err := os.OpenFile(profilePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		// Even without a Cmd, the host must collect this original directory.
		return nil, owned.cleanup, errors.Join(pluginerr.New(codeProcessSandboxUnavailable, "无法建立私有隔离策略文件"), err)
	}
	owned.file = file
	_, writeErr := file.WriteString(profile.String())
	syncErr := file.Sync()
	closeErr := owned.closeFile()
	if sealErr := errors.Join(writeErr, syncErr, closeErr); sealErr != nil {
		return nil, owned.cleanup, errors.Join(pluginerr.New(codeProcessSandboxUnavailable, "无法封口隔离策略文件"), sealErr)
	}
	argv := append([]string{"-f", profilePath, plan.executable}, args...)
	cmd := exec.Command(processSandboxBackend, argv...)
	cmd.Dir = policy.artifact
	cmd.Env = processSandboxEnvironment(env, policy)
	return cmd, owned.cleanup, nil
}

func processSandboxMetadata(profile *strings.Builder, paths []string) {
	seen := map[string]bool{}
	for _, path := range paths {
		for path = filepath.Clean(path); !seen[path]; path = filepath.Dir(path) {
			seen[path] = true
			processSandboxRule(profile, "file-read-metadata", "literal", path)
			if path == filepath.Dir(path) {
				break
			}
		}
	}
}

func processSandboxRule(profile *strings.Builder, operation, filter, value string) {
	// All paths were canonicalized and control characters rejected. Quote both
	// slash and quote characters instead of concatenating manifest expressions.
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value)
	fmt.Fprintf(profile, "(allow %s (%s \"%s\"))\n", operation, filter, escaped)
}

func processSandboxEnvironment(env []string, policy processSandboxPolicy) []string {
	out := make([]string, 0, len(env)+5)
	for _, item := range env {
		name, _, ok := strings.Cut(item, "=")
		if !ok || strings.HasPrefix(name, "DYLD_") || strings.HasPrefix(name, "__XPC_DYLD_") || strings.HasPrefix(name, "LD_") {
			continue
		}
		switch name {
		case "HOME", "OPENSSL_CONF", "PYTHONHOME", "PYTHONPATH", "PYTHONSTARTUP", "PYTHONUSERBASE", "PYTHONNOUSERSITE", "PYTHONDONTWRITEBYTECODE", "TMPDIR", "NODE_OPTIONS", "AIH_PLUGIN_STATE_DIR":
			continue
		}
		out = append(out, item)
	}
	tmp := "/nonexistent"
	if policy.writeState {
		tmp = policy.state
	}
	if policy.state != "" {
		out = append(out, "AIH_PLUGIN_STATE_DIR="+policy.state)
	}
	// Scrub HOME to avoid leaking host user paths and keep getpwuid uncalled;
	// point OPENSSL_CONF to /dev/null so OpenSSL 3 does not abort on EPERM.
	return append(out, "HOME=/nonexistent", "OPENSSL_CONF=/dev/null", "PYTHONNOUSERSITE=1", "PYTHONDONTWRITEBYTECODE=1", "TMPDIR="+tmp)
}

type processSandboxBootstrapPlan struct {
	executable       string
	reads            []string
	directories      []string
	metadata         []string
	readDataLiterals []string
}

type processSandboxOSResource struct {
	path  string
	roots []string
}

const (
	processSandboxCryptexDyldPath      = "/System/Cryptexes/OS/System/Library/dyld"
	processSandboxPrebootCryptexRoot   = "/System/Volumes/Preboot/Cryptexes"
	processSandboxPrebootCryptexDyld   = "/System/Volumes/Preboot/Cryptexes/OS/System/Library/dyld"
)

func processSandboxBootstrap(policy processSandboxPolicy, command string) (processSandboxBootstrapPlan, error) {
	var plan processSandboxBootstrapPlan
	path, err := exec.LookPath(command)
	if err != nil {
		return plan, pluginerr.New(codeProcessSandboxRuntime, "无法绑定插件解释器或可执行文件")
	}
	executable, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(executable) || !processSandboxSafePath(executable) {
		return plan, pluginerr.New(codeProcessSandboxRuntime, "插件运行时不是可绑定的绝对路径")
	}
	info, err := os.Stat(executable)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 || info.Mode().Perm()&0o022 != 0 {
		return plan, pluginerr.New(codeProcessSandboxRuntime, "插件运行时类型或权限不可绑定")
	}
	base := filepath.Base(path)
	if base == "python3" || strings.HasPrefix(base, "python3.") {
		// macOS Python.framework bin/python3.x is a thin stub that re-execs
		// Resources/Python.app/Contents/MacOS/Python via posix_spawn, which
		// Seatbelt denies under (deny default). Bind the real app binary directly.
		executable = processSandboxPythonExecutable(executable)
	}
	systemRoots, err := processSandboxSystemRoots()
	if err != nil {
		return plan, err
	}
	reads := []string{executable}
	var directories, metadata, readDataLiterals []string
	// Fixed OS resources are canonical and root-controlled before any grant.
	// In particular, /usr/lib itself is NOT granted as a read-data subtree.
	osResources := []processSandboxOSResource{
		{path: "/usr/lib/dyld", roots: []string{"/usr/lib"}},
		{path: "/System/Library/CoreServices/SystemVersion.plist", roots: []string{"/System/Library"}},
		{path: "/System/Library/dyld", roots: []string{"/System/Library"}},
		{path: "/usr/share/locale", roots: []string{"/usr/share"}},
		// On macOS /usr/share/zoneinfo symlinks into /private/var/db/timezone/tz/<ver>/zoneinfo.
		{path: "/usr/share/zoneinfo", roots: []string{"/usr/share", "/private/var/db/timezone"}},
		{path: "/usr/share/icu", roots: []string{"/usr/share"}},
	}
	for _, resource := range osResources {
		bound, err := filepath.EvalSymlinks(resource.path)
		if errors.Is(err, os.ErrNotExist) {
			continue // Optional OS resource: absence grants nothing.
		}
		if err != nil || !processSandboxTrustedOSPath(bound) || !processSandboxWithinAnyRoot(bound, resource.roots) {
			return plan, pluginerr.New(codeProcessSandboxRuntime, "OS bootstrap 资源不能绑定到受信系统边界")
		}
		info, err := os.Stat(bound)
		if err != nil {
			return plan, pluginerr.New(codeProcessSandboxRuntime, "无法确认 OS bootstrap 资源")
		}
		if bound != resource.path {
			metadata = append(metadata, processSandboxSymlinkChain(resource.path)...)
		}
		if info.IsDir() {
			directories = append(directories, bound)
		} else if info.Mode().IsRegular() {
			reads = append(reads, bound)
		} else {
			return plan, pluginerr.New(codeProcessSandboxRuntime, "OS bootstrap 资源类型不受支持")
		}
	}
	// Modern macOS stores the dyld shared cache inside the Cryptex graft point,
	// and libignition opens "/" plus Cryptex ancestors via openat(2) during dyld4
	// bootstrap (matching Apple's dyld-support.sb, narrowed strictly to dyld).
	if cryptexDir, ok, err := processSandboxCryptexDyld(); err != nil {
		return plan, err
	} else if ok {
		directories = append(directories, processSandboxCryptexDyldPath, cryptexDir)
		metadata = append(metadata, processSandboxSymlinkChain(processSandboxCryptexDyldPath)...)
		readDataLiterals = append(readDataLiterals,
			"/",
			"/System",
			"/System/Cryptexes",
			"/System/Cryptexes/OS",
			"/System/Volumes",
			"/System/Volumes/Preboot",
			processSandboxPrebootCryptexRoot,
			"/System/Volumes/Preboot/Cryptexes/OS",
		)
	}
	var pythonLibrary string
	switch {
	case processSandboxWithin(policy.artifact, executable):
		// A verified native artifact may carry its own adjacent libraries.
	case base == "node" || base == "nodejs":
		// Node's bundled code/ICU does not require a whole runtime-prefix grant.
	case base == "python3" || strings.HasPrefix(base, "python3."):
		library, libraryErr := processSandboxPythonLibrary(executable)
		if libraryErr != nil {
			return plan, libraryErr
		}
		pythonLibrary = library
		directories = append(directories, library)
	default:
		return plan, pluginerr.New(codeProcessSandboxRuntime, "该外部运行时尚无精确只读 bootstrap 合同")
	}
	dependencies, frameworks, depMetadata, err := processSandboxMachOLibraries(executable, executable, policy.artifact, systemRoots)
	if err != nil {
		return plan, err
	}
	reads = append(reads, dependencies...)
	directories = append(directories, frameworks...)
	metadata = append(metadata, depMetadata...)
	if pythonLibrary != "" {
		extReads, extFrameworks, extMetadata := processSandboxPythonDynloadLibraries(pythonLibrary, executable, policy.artifact, systemRoots)
		reads = append(reads, extReads...)
		directories = append(directories, extFrameworks...)
		metadata = append(metadata, extMetadata...)
	}
	slices.Sort(reads)
	reads = slices.Compact(reads)
	slices.Sort(directories)
	directories = slices.Compact(directories)
	slices.Sort(metadata)
	metadata = slices.Compact(metadata)
	slices.Sort(readDataLiterals)
	readDataLiterals = slices.Compact(readDataLiterals)
	plan = processSandboxBootstrapPlan{
		executable:       executable,
		reads:            reads,
		directories:      directories,
		metadata:         metadata,
		readDataLiterals: readDataLiterals,
	}
	return plan, nil
}

func processSandboxWithinAnyRoot(bound string, roots []string) bool {
	for _, root := range roots {
		canonicalRoot, err := processSandboxDirectory(root)
		if err != nil {
			continue
		}
		if bound != canonicalRoot && processSandboxWithin(canonicalRoot, bound) {
			return true
		}
	}
	return false
}

func processSandboxSymlinkChain(path string) []string {
	cur := filepath.Clean(path)
	if !filepath.IsAbs(cur) || !processSandboxSafePath(cur) {
		return nil
	}
	out := []string{cur}
	for hop := 0; hop < 16; hop++ {
		parts := strings.Split(strings.TrimPrefix(cur, "/"), "/")
		prefix := ""
		resolved := false
		for i, part := range parts {
			if part == "" {
				continue
			}
			prefix += "/" + part
			info, err := os.Lstat(prefix)
			if err != nil {
				return out
			}
			if info.Mode()&os.ModeSymlink != 0 {
				out = append(out, prefix)
				target, err := os.Readlink(prefix)
				if err != nil {
					return out
				}
				if !filepath.IsAbs(target) {
					target = filepath.Join(filepath.Dir(prefix), target)
				}
				tail := append([]string{target}, parts[i+1:]...)
				next := filepath.Clean(filepath.Join(tail...))
				if !filepath.IsAbs(next) || !processSandboxSafePath(next) || next == cur {
					return out
				}
				out = append(out, next)
				cur = next
				resolved = true
				break
			}
		}
		if !resolved {
			break
		}
	}
	return out
}

func processSandboxCryptexDyld() (string, bool, error) {
	bound, err := filepath.EvalSymlinks(processSandboxCryptexDyldPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, pluginerr.New(codeProcessSandboxRuntime, "Cryptex dyld 资源不能绑定到受信系统边界")
	}
	if bound != processSandboxPrebootCryptexDyld && !processSandboxWithin(processSandboxPrebootCryptexDyld, bound) {
		return "", false, pluginerr.New(codeProcessSandboxRuntime, "Cryptex dyld 资源不能绑定到受信系统边界")
	}
	if !processSandboxTrustedCryptexPath(bound) {
		return "", false, pluginerr.New(codeProcessSandboxRuntime, "Cryptex dyld 资源不能绑定到受信系统边界")
	}
	info, err := os.Stat(bound)
	if err != nil || !info.IsDir() {
		return "", false, pluginerr.New(codeProcessSandboxRuntime, "Cryptex dyld 资源类型不受支持")
	}
	return bound, true, nil
}

func processSandboxTrustedCryptexPath(path string) bool {
	if !filepath.IsAbs(path) || !processSandboxSafePath(path) || filepath.Clean(path) != path {
		return false
	}
	for {
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
		owner, ok := info.Sys().(*syscall.Stat_t)
		if !ok || owner.Uid != 0 {
			return false
		}
		// Apple's SIP-protected Preboot Cryptex graft mount point carries 0777
		// root-owned mode; every other ancestor must remain non-group/world-writable.
		if path == processSandboxPrebootCryptexRoot {
			if !info.IsDir() {
				return false
			}
		} else if info.Mode().Perm()&0o022 != 0 {
			return false
		}
		parent := filepath.Dir(path)
		if parent == path {
			return true
		}
		path = parent
	}
}

func processSandboxPythonFrameworkVersionDir(executable string) (string, string, bool) {
	for _, marker := range []string{"/Python.framework/Versions/", "/Python3.framework/Versions/"} {
		if before, after, ok := strings.Cut(executable, marker); ok {
			version, _, _ := strings.Cut(after, "/")
			if processSandboxPythonVersion(version) {
				return filepath.Join(before+marker, version), version, true
			}
		}
	}
	return "", "", false
}

func processSandboxPythonExecutable(executable string) string {
	// /usr/bin/python3 on macOS is an Apple xcselect shim that re-execs CLT's
	// Python3.framework. Resolve directly to CLT Python3.framework when present.
	if executable == "/usr/bin/python3" {
		if cltReal, err := filepath.EvalSymlinks("/Library/Developer/CommandLineTools/usr/bin/python3"); err == nil && filepath.IsAbs(cltReal) && processSandboxSafePath(cltReal) {
			if info, statErr := os.Stat(cltReal); statErr == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 && info.Mode().Perm()&0o022 == 0 {
				executable = cltReal
			}
		}
	}
	versionDir, _, ok := processSandboxPythonFrameworkVersionDir(executable)
	if !ok {
		return executable
	}
	if filepath.Dir(executable) != filepath.Join(versionDir, "bin") {
		return executable
	}
	canonicalVersionDir, err := filepath.EvalSymlinks(versionDir)
	if err != nil {
		return executable
	}
	candidate := filepath.Join(versionDir, "Resources", "Python.app", "Contents", "MacOS", "Python")
	real, err := filepath.EvalSymlinks(candidate)
	if err != nil || !filepath.IsAbs(real) || !processSandboxSafePath(real) || !processSandboxWithin(canonicalVersionDir, real) {
		return executable
	}
	info, err := os.Stat(real)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 || info.Mode().Perm()&0o022 != 0 {
		return executable
	}
	return real
}

func processSandboxPythonDynloadLibraries(library, executable, artifact string, systemRoots []string) ([]string, []string, []string) {
	dynload := filepath.Join(library, "lib-dynload")
	entries, err := os.ReadDir(dynload)
	if err != nil {
		return nil, nil, nil
	}
	var reads, frameworks, metadata []string
	count := 0
	for _, entry := range entries {
		if count >= 256 || !strings.HasSuffix(entry.Name(), ".so") {
			continue
		}
		full := filepath.Join(dynload, entry.Name())
		info, err := os.Lstat(full)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
			continue
		}
		count++
		deps, fws, meta, err := processSandboxMachOLibraries(full, executable, artifact, systemRoots)
		if err != nil {
			continue // Optional stdlib extension (e.g. Tk) must not block core Python bootstrap.
		}
		reads = append(reads, deps...)
		frameworks = append(frameworks, fws...)
		metadata = append(metadata, meta...)
	}
	return reads, frameworks, metadata
}

func processSandboxPythonLibrary(executable string) (string, error) {
	// Framework builds bind only their actual version's stdlib. Never grant
	// an arbitrary parent directory just because a file is named python3.
	if versionDir, version, ok := processSandboxPythonFrameworkVersionDir(executable); ok {
		library := filepath.Join(versionDir, "lib", "python"+version)
		if bound, err := processSandboxBoundLibrary(versionDir, library); err == nil {
			return bound, nil
		}
	}
	version := strings.TrimPrefix(filepath.Base(executable), "python")
	if filepath.Base(filepath.Dir(executable)) == "bin" && processSandboxPythonVersion(version) {
		library := filepath.Join(filepath.Dir(filepath.Dir(executable)), "lib", "python"+version)
		if bound, err := processSandboxBoundLibrary(filepath.Dir(filepath.Dir(executable)), library); err == nil {
			return bound, nil
		}
	}
	return "", pluginerr.New(codeProcessSandboxRuntime, "Python launcher 或 stdlib 不能精确绑定；不开放整棵运行时目录")
}

func processSandboxBoundLibrary(root, library string) (string, error) {
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	bound, err := processSandboxDirectory(library)
	if err != nil || !processSandboxWithin(canonicalRoot, bound) || bound == canonicalRoot {
		return "", pluginerr.New(codeProcessSandboxRuntime, "运行时 stdlib 不在已绑定的只读 bootstrap 范围")
	}
	return bound, nil
}

func processSandboxPythonVersion(version string) bool {
	major, minor, ok := strings.Cut(version, ".")
	n, err := strconv.Atoi(minor)
	return ok && major == "3" && err == nil && n >= 0 && strconv.Itoa(n) == minor
}

func processSandboxMachOLibraries(root, executable, artifact string, systemRoots []string) ([]string, []string, []string, error) {
	var reads, frameworks, metadata []string
	var execRpaths []string
	if execFile, closeExec, err := processSandboxOpenMachO(executable); err == nil {
		for _, load := range execFile.Loads {
			if rpath, ok := load.(*macho.Rpath); ok {
				execRpaths = append(execRpaths, processSandboxExpandLoader(rpath.Path, executable, executable))
			}
		}
		_ = closeExec()
	}
	pending := []string{root}
	visited := map[string]bool{}
	for len(pending) != 0 {
		path := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if visited[path] {
			continue
		}
		if len(visited) >= 256 || !processSandboxSafePath(path) {
			return nil, nil, nil, pluginerr.New(codeProcessSandboxRuntime, "运行时动态库依赖超出有界 bootstrap 合同")
		}
		visited[path] = true
		file, closeFile, err := processSandboxOpenMachO(path)
		if err != nil {
			return nil, nil, nil, pluginerr.New(codeProcessSandboxRuntime, "运行时不是可解析的原生 Mach-O；不隐式执行 launcher")
		}
		libraries, importErr := file.ImportedLibraries()
		var rpaths []string
		for _, load := range file.Loads {
			if rpath, ok := load.(*macho.Rpath); ok {
				rpaths = append(rpaths, rpath.Path)
			}
		}
		closeErr := closeFile()
		if importErr != nil || closeErr != nil || len(libraries) > 128 || len(rpaths) > 32 || len(pending) > 256 {
			return nil, nil, nil, pluginerr.New(codeProcessSandboxRuntime, "无法完整读取运行时动态库依赖")
		}
		for _, library := range libraries {
			candidates := []string{processSandboxExpandLoader(library, path, executable)}
			if suffix, ok := strings.CutPrefix(library, "@rpath/"); ok {
				candidates = nil
				for _, rpath := range rpaths {
					candidates = append(candidates, filepath.Join(processSandboxExpandLoader(rpath, path, executable), suffix))
				}
				for _, rpath := range execRpaths {
					candidates = append(candidates, filepath.Join(rpath, suffix))
				}
			}
			resolved, framework, rawCandidate := "", "", ""
			system := false
			for _, candidate := range candidates {
				if !filepath.IsAbs(candidate) || !processSandboxSafePath(candidate) {
					continue
				}
				bound, tree, isSystem, err := processSandboxSystemLibrary(candidate, systemRoots)
				if err != nil {
					return nil, nil, nil, err
				}
				if isSystem {
					resolved, framework, system = bound, tree, true
					break
				}
				real, err := filepath.EvalSymlinks(candidate)
				if err != nil || !processSandboxSafePath(real) || !processSandboxLibraryAllowed(real, executable, artifact) {
					continue
				}
				if info, err := os.Stat(real); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o022 == 0 {
					resolved = real
					rawCandidate = candidate
					break
				}
			}
			if resolved == "" {
				return nil, nil, nil, pluginerr.New(codeProcessSandboxRuntime, "动态库无法精确绑定；不回退到宽目录或环境搜索路径")
			}
			reads = append(reads, resolved)
			if rawCandidate != "" && rawCandidate != resolved {
				metadata = append(metadata, processSandboxSymlinkChain(rawCandidate)...)
			}
			if framework != "" {
				frameworks = append(frameworks, framework)
			}
			if !system && !visited[resolved] {
				pending = append(pending, resolved)
			}
		}
	}
	return reads, frameworks, metadata, nil
}

// These exact OS image identities are the only dyld-cache-only exception.
// The list is independent of LC_LOAD_DYLIB, grants literals only, and still
// requires the existing canonical parent to be inside a root-controlled OS root.
var processSandboxDyldCacheImages = map[string]bool{
	"/usr/lib/libSystem.B.dylib":    true,
	"/usr/lib/libobjc.A.dylib":      true,
	"/usr/lib/libc++.1.dylib":       true,
	"/usr/lib/libc++abi.dylib":      true,
	"/usr/lib/libresolv.9.dylib":    true,
	"/usr/lib/libz.1.dylib":         true,
	"/usr/lib/libbz2.1.0.dylib":     true,
	"/usr/lib/libedit.3.dylib":      true,
	"/usr/lib/libexpat.1.dylib":     true,
	"/usr/lib/libffi.dylib":         true,
	"/usr/lib/libncurses.5.4.dylib": true,
	"/usr/lib/libpanel.5.4.dylib":   true,
	"/usr/lib/libiconv.2.dylib":     true,
	"/usr/lib/libicucore.A.dylib":   true,
	"/System/Library/Frameworks/CoreFoundation.framework/Versions/A/CoreFoundation":           true,
	"/System/Library/Frameworks/Foundation.framework/Versions/C/Foundation":                   true,
	"/System/Library/Frameworks/Security.framework/Versions/A/Security":                       true,
	"/System/Library/Frameworks/SystemConfiguration.framework/Versions/A/SystemConfiguration": true,
}

func processSandboxTrustedOSPath(path string) bool {
	if !filepath.IsAbs(path) || !processSandboxSafePath(path) || filepath.Clean(path) != path {
		return false
	}
	for {
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o022 != 0 {
			return false
		}
		owner, ok := info.Sys().(*syscall.Stat_t)
		if !ok || owner.Uid != 0 {
			return false
		}
		parent := filepath.Dir(path)
		if parent == path {
			return true
		}
		path = parent
	}
}

func processSandboxSystemRoots() ([]string, error) {
	var roots []string
	for _, root := range []string{"/usr/lib", "/System/Library"} {
		bound, err := processSandboxDirectory(root)
		if err != nil || !processSandboxTrustedOSPath(bound) {
			return nil, pluginerr.New(codeProcessSandboxRuntime, "系统动态库根目录不是 canonical OS-controlled 边界")
		}
		roots = append(roots, bound)
	}
	return roots, nil
}

func processSandboxInSystemRoots(path string, roots []string) bool {
	for _, root := range roots {
		if path != root && processSandboxWithin(root, path) {
			return true
		}
	}
	return false
}

func processSandboxSystemLibrary(path string, roots []string) (string, string, bool, error) {
	unsupported := func() (string, string, bool, error) {
		return "", "", false, pluginerr.New(codeProcessSandboxRuntime, "系统动态库或 framework 无法绑定到 canonical OS 边界或固定 dyld image 清单")
	}
	systemSpelling := strings.HasPrefix(path, "/usr/lib/") || strings.HasPrefix(path, "/System/Library/")
	bound, err := filepath.EvalSymlinks(path)
	if err == nil {
		if !processSandboxInSystemRoots(bound, roots) {
			if systemSpelling {
				return unsupported() // Never reinterpret an escaped system name as artifact/runtime.
			}
			return "", "", false, nil
		}
		info, statErr := os.Stat(bound)
		if statErr != nil || !info.Mode().IsRegular() || !processSandboxTrustedOSPath(bound) {
			return unsupported()
		}
		framework := ""
		if before, _, ok := strings.Cut(bound, ".framework/"); ok {
			framework, err = processSandboxDirectory(before + ".framework")
			if err != nil || !processSandboxInSystemRoots(framework, roots) || !processSandboxWithin(framework, bound) || !processSandboxTrustedOSPath(framework) {
				return unsupported()
			}
		}
		return bound, framework, true, nil
	}
	if !systemSpelling {
		return "", "", false, nil
	}
	// A missing loader spelling alone conveys no authority. In particular a
	// dangling symlink is not a cache image, and never grants a framework tree.
	if !processSandboxDyldCacheImages[path] || filepath.Clean(path) != path {
		return unsupported()
	}
	if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
		return unsupported()
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil || !processSandboxInSystemRoots(filepath.Join(parent, filepath.Base(path)), roots) || !processSandboxTrustedOSPath(parent) {
		return unsupported()
	}
	return filepath.Join(parent, filepath.Base(path)), "", true, nil
}

func processSandboxLibraryAllowed(path, executable, artifact string) bool {
	if processSandboxWithin(artifact, path) {
		return true
	}
	if !strings.HasSuffix(path, ".dylib") && !strings.Contains(path, ".framework/") {
		return false
	}
	roots := []string{"/opt/homebrew/Cellar", "/usr/local/Cellar", filepath.Join(filepath.Dir(filepath.Dir(executable)), "lib")}
	if versionDir, _, ok := processSandboxPythonFrameworkVersionDir(executable); ok {
		roots = append(roots, versionDir)
	}
	for _, root := range roots {
		if processSandboxWithin(root, path) {
			return true
		}
	}
	return false
}

func processSandboxExpandLoader(value, loader, executable string) string {
	if suffix, ok := strings.CutPrefix(value, "@loader_path/"); ok {
		return filepath.Join(filepath.Dir(loader), suffix)
	}
	if value == "@loader_path" {
		return filepath.Dir(loader)
	}
	if suffix, ok := strings.CutPrefix(value, "@executable_path/"); ok {
		return filepath.Join(filepath.Dir(executable), suffix)
	}
	if value == "@executable_path" {
		return filepath.Dir(executable)
	}
	return value
}

func processSandboxOpenMachO(path string) (*macho.File, func() error, error) {
	if file, err := macho.Open(path); err == nil {
		return file, file.Close, nil
	}
	fat, err := macho.OpenFat(path)
	if err != nil {
		return nil, nil, err
	}
	cpu := macho.CpuArm64
	if runtime.GOARCH == "amd64" {
		cpu = macho.CpuAmd64
	}
	for _, arch := range fat.Arches {
		if arch.Cpu == cpu {
			return arch.File, fat.Close, nil
		}
	}
	_ = fat.Close()
	return nil, nil, errors.New("运行时 Mach-O 不包含宿主架构")
}
