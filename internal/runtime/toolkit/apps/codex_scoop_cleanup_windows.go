package apps

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"unsafe"

	"github.com/madou1217/ai_home/internal/runtime/installpath"
	"golang.org/x/sys/windows"
)

// Scoop leaves previous payloads below its app directory. Its stock cleanup
// recursively deletes every sibling, including files with no package receipt.
// Work only on verified older releases of the selected current junction.
func retireScoopCodexVersions(selected string, opts Options) string {
	s := appInstallScan{opts: opts, home: ResolveHostHome(opts), env: resolveEnvMap(opts)}
	for _, root := range s.scoopRoots() {
		if !filepath.IsAbs(root) {
			continue
		}
		app := filepath.Join(root, "apps", "codex")
		current := filepath.Join(app, "current")
		active, err := installpath.Resolve(current)
		parent, parentErr := installpath.Resolve(app)
		if err != nil || parentErr != nil || !strings.EqualFold(filepath.Dir(active), parent) {
			continue
		}
		activeSpec, err := scoopReleaseReceipt(active, filepath.Base(active), opts)
		if err != nil || !sameInstallationPath(selected, filepath.Join(current, activeSpec.entry(opts))) {
			continue
		}
		entries, err := os.ReadDir(parent)
		if err != nil {
			return "Scoop 已更新，读取旧版本失败：" + err.Error()
		}
		var held []string
		for _, e := range entries {
			name := e.Name()
			version := strings.TrimPrefix(name, scoopRetiring)
			if !e.IsDir() || strings.EqualFold(name, filepath.Base(active)) || exactSourceVersion(version) == "" {
				continue
			}
			dir := filepath.Join(parent, name)
			// Numeric user directories are not installed versions without an install receipt.
			var installed struct{ Bucket string }
			if !readScoopReceipt(dir, "install", &installed) || !strings.EqualFold(installed.Bucket, "main") {
				continue
			}
			if err := retireScoopCodex(dir, version, current, active, opts); err != nil {
				held = append(held, version+"（"+err.Error()+"）")
			}
		}
		if len(held) > 0 {
			return "Scoop 当前版本已激活。已保留旧版本 " + strings.Join(held, "、") + "，可在占用解除或安装文件核实后再次更新。"
		}
		return ""
	}
	return "Scoop 当前版本已激活，无法核实选定的安装目录，已保留旧版本。"
}

const scoopRetiring = ".aih-retiring-codex-"

func scoopReleaseReceipt(dir, version string, opts Options) (scoopCodexManifest, error) {
	var install struct{ Bucket, Architecture string }
	var spec scoopCodexManifest
	arch := map[string]string{"arm64": "arm64", "x64": "64bit"}[resolveArch(opts)]
	if !readScoopReceipt(dir, "install", &install) || !strings.EqualFold(install.Bucket, "main") || install.Architecture != arch ||
		!readScoopReceipt(dir, "manifest", &spec) || spec.Version != version || spec.entry(opts) == "" {
		return spec, errors.New("无法核实该版本的 Scoop 安装收据")
	}
	return spec, nil
}

func retireScoopCodex(dir, version, current, active string, opts Options) error {
	spec, err := scoopReleaseReceipt(dir, version, opts)
	if err != nil {
		return err
	}
	known, err := scoopPayloadFiles(spec, opts)
	if err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	currentInfo, err := os.Stat(current)
	if err != nil {
		return err
	}
	identities := func(path string) error {
		live, e := installpath.Resolve(current)
		seen, statErr := os.Stat(current)
		if e != nil || statErr != nil || !os.SameFile(currentInfo, seen) || !strings.EqualFold(live, active) {
			return errors.New("当前安装已再次切换")
		}
		id, e := os.Lstat(path)
		if e != nil || !os.SameFile(info, id) {
			return errors.New("旧版本目录已更换")
		}
		return nil
	}
	verify := func(path string) error {
		if e := identities(path); e != nil {
			return e
		}
		inUse, e := scoopFilesInUse(path, known)
		if e != nil {
			return fmt.Errorf("无法确认正在运行的会话：%w", e)
		}
		if inUse {
			return errors.New("发行文件仍被进程使用")
		}
		if e := checkScoopFiles(path, known, strings.HasPrefix(filepath.Base(dir), scoopRetiring)); e != nil {
			return e
		}
		return identities(path)
	}
	if err = verify(dir); err != nil {
		return err
	}
	stage := filepath.Join(filepath.Dir(dir), scoopRetiring+version)
	moved := !strings.EqualFold(stage, dir)
	if moved {
		if _, e := os.Lstat(stage); !errors.Is(e, os.ErrNotExist) {
			return errors.New("旧版本的临时回收目录已占用")
		}
		if err = os.Rename(dir, stage); err != nil {
			return fmt.Errorf("旧版本目录仍在使用：%w", err)
		}
	}
	if err = verify(stage); err != nil {
		if moved {
			if newCurrent, e := installpath.Resolve(current); e == nil && strings.EqualFold(newCurrent, stage) {
				return fmt.Errorf("%w；当前入口已指向该目录", err)
			}
			if id, e := os.Lstat(stage); e != nil || !os.SameFile(info, id) {
				return fmt.Errorf("%w；临时目录已更换", err)
			}
			if _, e := os.Lstat(dir); !errors.Is(e, os.ErrNotExist) {
				return fmt.Errorf("%w；原路径已被占用", err)
			}
			if e := os.Rename(stage, dir); e != nil {
				return fmt.Errorf("%w；恢复旧版本路径失败：%v", err, e)
			}
		}
		return err
	}
	return removeScoopMembers(stage, known)
}

var scoopCacheUnsafe = regexp.MustCompile("[^a-zA-Z0-9_.-]+")

func scoopPayloadFiles(spec scoopCodexManifest, opts Options) (map[string]string, error) {
	arch := map[string]string{"x64": "64bit", "arm64": "arm64"}[resolveArch(opts)]
	asset := spec.Architecture[arch]
	url, _, _ := strings.Cut(asset.URL, "#")
	if strings.HasSuffix(url, ".exe") {
		return map[string]string{spec.entry(opts): strings.ToLower(asset.Hash)}, nil
	}
	env := resolveEnvMap(opts)
	userRoot := nonEmpty(envLookup(env, "SCOOP"), filepath.Join(ResolveHostHome(opts), "scoop"))
	cache := nonEmpty(envLookup(env, "SCOOP_CACHE"), filepath.Join(userRoot, "cache"))
	name := "codex#" + spec.Version + "#" + scoopCacheUnsafe.ReplaceAllString(asset.URL, "_")
	p := filepath.Join(cache, name)
	if !filepath.IsAbs(cache) {
		return nil, errors.New("无法核实 Scoop 缓存目录")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, errors.New("缺少可核验本版本文件清单的 Scoop 发行包缓存")
	}
	defer f.Close()
	archiveDigest, err := scoopFileDigest(f)
	if err != nil || !strings.EqualFold(archiveDigest, asset.Hash) {
		return nil, errors.New("发行包缓存摘要与 Scoop 收据不符")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	files := map[string]string{}
	add := func(raw string, r io.Reader) error {
		name := strings.TrimPrefix(raw, "./")
		if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") {
			return errors.New("发行包文件路径无效")
		}
		if _, ok := files[name]; ok {
			return errors.New("发行包含重名文件")
		}
		d, e := scoopFileDigest(r)
		if e == nil {
			files[name] = d
		}
		return e
	}
	if strings.HasSuffix(url, ".tar.gz") {
		z, e := gzip.NewReader(f)
		if e != nil {
			return nil, e
		}
		defer z.Close()
		t := tar.NewReader(z)
		for {
			h, e := t.Next()
			if errors.Is(e, io.EOF) {
				break
			}
			if e != nil {
				return nil, e
			}
			switch h.Typeflag {
			case tar.TypeDir:
				continue
			case tar.TypeReg, tar.TypeRegA:
				if e = add(h.Name, t); e != nil {
					return nil, e
				}
			default:
				return nil, errors.New("发行包包含无法核实的文件类型")
			}
		}
	} else if strings.HasSuffix(url, ".zip") {
		st, e := f.Stat()
		if e != nil {
			return nil, e
		}
		z, e := zip.NewReader(f, st.Size())
		if e != nil {
			return nil, e
		}
		for _, item := range z.File {
			if item.FileInfo().IsDir() {
				continue
			}
			if !item.Mode().IsRegular() {
				return nil, errors.New("发行包包含无法核实的文件类型")
			}
			data, e := item.Open()
			if e != nil {
				return nil, e
			}
			e = add(item.Name, data)
			data.Close()
			if e != nil {
				return nil, e
			}
		}
	} else {
		return nil, errors.New("无法核实发行包格式")
	}
	if files[spec.entry(opts)] == "" {
		return nil, errors.New("发行包缺少 Codex 入口")
	}
	return files, nil
}

func scoopFileDigest(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func checkScoopFiles(dir string, known map[string]string, resuming bool) error {
	matched := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		ptr, err := windows.UTF16PtrFromString(p)
		if err != nil {
			return err
		}
		attrs, err := windows.GetFileAttributes(ptr)
		if err != nil {
			return err
		}
		if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return errors.New("旧版本内存在重解析点")
		}
		flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT | windows.FILE_FLAG_BACKUP_SEMANTICS)
		h, err := windows.CreateFile(ptr, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, flags, 0)
		if err != nil {
			return fmt.Errorf("文件仍被占用或不可移除：%s", filepath.Base(p))
		}
		windows.CloseHandle(h)
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "." {
				return nil
			}
			for member := range known {
				if strings.HasPrefix(member, rel+"/") {
					return nil
				}
			}
			return fmt.Errorf("存在发行包之外的目录：%s", rel)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("存在未知文件类型：%s", rel)
		}
		switch rel {
		case "scoop-install.json", "scoop-manifest.json":
			return nil
		case "install.json", "manifest.json":
			// Older Scoop versions use these names only when their namespaced
			// successor is absent. Do not claim an unrelated additional file.
			if _, e := os.Lstat(filepath.Join(dir, "scoop-"+rel)); errors.Is(e, os.ErrNotExist) {
				return nil
			}
		}
		want, ok := known[rel]
		if !ok {
			return fmt.Errorf("存在发行包之外的文件：%s", rel)
		}
		f, e := os.Open(p)
		if e != nil {
			return e
		}
		digest, e := scoopFileDigest(f)
		f.Close()
		if e != nil {
			return e
		}
		if digest != want {
			return fmt.Errorf("文件内容与发行包不符：%s", rel)
		}
		matched++
		return nil
	})
	if err == nil && !resuming && matched != len(known) {
		return errors.New("旧版本文件不完整")
	}
	return err
}

// Windows Restart Manager reports processes holding the file itself, even
// when they launched it via a shim or through a junction that has since moved.
// Register only the verified version's files. Never stop a reported process.
var scoopRestartManager = windows.NewLazySystemDLL("rstrtmgr.dll")
var (
	scoopStartSession      = scoopRestartManager.NewProc("RmStartSession")
	scoopEndSession        = scoopRestartManager.NewProc("RmEndSession")
	scoopRegisterResources = scoopRestartManager.NewProc("RmRegisterResources")
	scoopListUsers         = scoopRestartManager.NewProc("RmGetList")
)

func scoopFilesInUse(dir string, known map[string]string) (bool, error) {
	for _, proc := range []*windows.LazyProc{scoopStartSession, scoopEndSession, scoopRegisterResources, scoopListUsers} {
		if err := proc.Find(); err != nil {
			return false, err
		}
	}
	var session uint32
	var key [33]uint16 // CCH_RM_SESSION_KEY + terminator.
	code, _, _ := scoopStartSession.Call(uintptr(unsafe.Pointer(&session)), 0, uintptr(unsafe.Pointer(&key[0])))
	if code != 0 {
		return false, windows.Errno(code)
	}
	defer scoopEndSession.Call(uintptr(session))
	files := make([]*uint16, 0, len(known))
	for name := range known {
		member := filepath.Join(dir, filepath.FromSlash(name))
		if _, err := os.Lstat(member); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return false, err
		}
		p, err := windows.UTF16PtrFromString(member)
		if err != nil {
			return false, err
		}
		files = append(files, p)
	}
	if len(files) == 0 {
		return false, nil
	}
	code, _, _ = scoopRegisterResources.Call(uintptr(session), uintptr(len(files)), uintptr(unsafe.Pointer(&files[0])), 0, 0, 0, 0)
	runtime.KeepAlive(files)
	if code != 0 {
		return false, windows.Errno(code)
	}
	var needed, provided, rebootReasons uint32
	code, _, _ = scoopListUsers.Call(uintptr(session), uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&provided)), 0, uintptr(unsafe.Pointer(&rebootReasons)))
	if code == uintptr(windows.ERROR_MORE_DATA) {
		return true, nil
	}
	if code != 0 {
		return false, windows.Errno(code)
	}
	return needed != 0 || rebootReasons != 0, nil
}

func readScoopRemovalReceipt(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, (1<<20)+1))
}

// Delete only individually verified publisher members. A file inserted after
// the verification walk must remain, even if we already retired other files.
func removeScoopMembers(stage string, known map[string]string) error {
	var receipts = map[string][]byte{}
	for _, base := range []string{"manifest.json", "install.json"} {
		name := "scoop-" + base
		data, err := readScoopRemovalReceipt(filepath.Join(stage, name))
		if errors.Is(err, os.ErrNotExist) {
			name = base
			data, err = readScoopRemovalReceipt(filepath.Join(stage, name))
		}
		if err != nil || len(data) > 1<<20 {
			return errors.New("无法核实临时目录的安装收据")
		}
		receipts[name] = data
	}
	dirs := map[string]bool{}
	for rel, want := range known {
		path := filepath.Join(stage, filepath.FromSlash(rel))
		if err := deleteScoopMember(path, want); err != nil {
			return err
		}
		for d := filepath.Dir(path); d != stage; d = filepath.Dir(d) {
			dirs[d] = true
		}
	}
	ordered := make([]string, 0, len(dirs))
	for d := range dirs {
		ordered = append(ordered, d)
	}
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	for _, d := range ordered {
		if err := deleteScoopMember(d, ""); err != nil {
			return fmt.Errorf("旧版本目录含新增内容或被占用：%s：%w", filepath.Base(d), err)
		}
	}
	entries, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if _, ok := receipts[entry.Name()]; !ok {
			return fmt.Errorf("旧版本目录存在新增文件：%s", entry.Name())
		}
	}
	identity, err := os.Lstat(stage)
	if err != nil {
		return err
	}
	// Keep the receipt available for a later retry if another writer creates
	// a top-level file after the final enumeration. Never replace writer data.
	restore := func() {
		now, e := os.Lstat(stage)
		if e != nil || !os.SameFile(identity, now) {
			return
		}
		for name, data := range receipts {
			f, e := os.OpenFile(filepath.Join(stage, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if e == nil {
				_, _ = f.Write(data)
				_ = f.Close()
			}
		}
	}
	for name, data := range receipts {
		d := sha256.Sum256(data)
		if e := deleteScoopMember(filepath.Join(stage, name), hex.EncodeToString(d[:])); e != nil {
			restore()
			return e
		}
	}
	if e := deleteScoopMember(stage, ""); e != nil {
		restore()
		return e
	}
	return nil
}

// SHA-256 and delete disposition refer to the same Windows handle. New writes,
// renames and substitutions cannot replace a verified file inside this call.
// FileDispositionInfo refuses a nonempty directory and never recurses.
func deleteScoopMember(path, want string) error {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	access := uint32(windows.DELETE | windows.FILE_READ_ATTRIBUTES)
	if want != "" {
		access |= windows.GENERIC_READ
	}
	h, err := windows.CreateFile(ptr, access, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != (want == "") {
		return fmt.Errorf("旧版本文件已更换：%s", filepath.Base(path))
	}
	if want != "" {
		got, e := scoopFileDigest(f)
		if e != nil {
			return e
		}
		if got != want {
			return fmt.Errorf("旧版本文件已被修改：%s", filepath.Base(path))
		}
	}
	disposition := byte(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &disposition, 1)
}
