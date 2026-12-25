package deletionprojection

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

type projectionEntryKind uint8

const (
	projectionEntryUnknown projectionEntryKind = iota
	projectionEntryPrivate
	projectionEntryContainer
	projectionEntryResource
)

type projectionEntry struct {
	kind projectionEntryKind
	// hostRoot 是目标目录相对宿主 HOME 的前缀（如 .codex）。
	hostRoot []string
	// destination 是目标目录相对 hostRoot 的剩余路径。
	destination []string
}

type privateProjectionPath struct {
	segments []string
	subtree  bool
	backups  bool
}

func (preparer *Preparer) reconcileResources(
	ctx context.Context,
	account accountcore.Account,
	root projectionRoot,
) error {
	if err := assertPlainDirectory(root.path); err != nil {
		return err
	}
	entries, err := os.ReadDir(root.path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := preparer.reconcileProjectionEntry(
			ctx,
			account,
			root,
			[]string{entry.Name()},
		); err != nil {
			return err
		}
	}
	return nil
}

func (preparer *Preparer) reconcileProjectionEntry(
	ctx context.Context,
	account accountcore.Account,
	root projectionRoot,
	relative []string,
) error {
	classification := classifyProjectionEntry(account.ProviderID(), root.kind, relative)
	sourcePath := filepath.Join(append([]string{root.path}, relative...)...)
	info, err := os.Lstat(sourcePath)
	if err != nil {
		return err
	}

	switch classification.kind {
	case projectionEntryPrivate:
		return nil
	case projectionEntryContainer:
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("投影容器形态不受信任")
		}
		entries, err := os.ReadDir(sourcePath)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			next := append(append([]string(nil), relative...), entry.Name())
			if err := preparer.reconcileProjectionEntry(
				ctx,
				account,
				root,
				next,
			); err != nil {
				return err
			}
		}
		return nil
	case projectionEntryResource:
		destinationRoot := filepath.Join(
			append([]string{preparer.hostHomeDir}, classification.hostRoot...)...,
		)
		if err := ensureSafeDirectory(preparer.hostHomeDir, classification.hostRoot); err != nil {
			return err
		}
		destinationPath := filepath.Join(
			append([]string{destinationRoot}, classification.destination...)...,
		)
		return migrateResource(ctx, destinationRoot, sourcePath, destinationPath)
	default:
		return fmt.Errorf("投影包含未注册的 Provider 资源")
	}
}

func classifyProjectionEntry(
	providerID string,
	kind projectionKind,
	relative []string,
) projectionEntry {
	spec, found := projectionSpecFor(providerID)
	if !found {
		return projectionEntry{kind: projectionEntryUnknown}
	}
	rootSpec, found := spec.roots[kind]
	if !found {
		return projectionEntry{kind: projectionEntryUnknown}
	}
	// 伪 HOME 镜像投影整根都是账号私有：共享项是指回宿主的链接，删链接即可；
	// 其余条目只属于这份一次性投影，没有可迁回宿主的资源。
	if rootSpec.privateRoot {
		return projectionEntry{kind: projectionEntryPrivate}
	}
	if privateKind := classifyPrivatePath(relative, rootSpec.privateArtifacts); privateKind != projectionEntryUnknown {
		return projectionEntry{kind: privateKind}
	}
	for _, mapping := range rootSpec.resourceMappings {
		if !hasSegmentPrefix(relative, mapping.from) {
			continue
		}
		remainder := relative[len(mapping.from):]
		if len(remainder) == 0 {
			return projectionEntry{kind: projectionEntryContainer}
		}
		return projectionEntry{
			kind:        projectionEntryResource,
			hostRoot:    append([]string(nil), mapping.to...),
			destination: append([]string(nil), remainder...),
		}
	}
	return projectionEntry{kind: projectionEntryUnknown}
}

func classifyPrivatePath(
	candidate []string,
	paths []privateProjectionPath,
) projectionEntryKind {
	for _, privatePath := range paths {
		if privatePath.subtree && hasSegmentPrefix(candidate, privatePath.segments) {
			return projectionEntryPrivate
		}
		if len(candidate) == len(privatePath.segments) &&
			segmentsEqual(candidate[:len(candidate)-1], privatePath.segments[:len(privatePath.segments)-1]) {
			actualName := candidate[len(candidate)-1]
			expectedName := privatePath.segments[len(privatePath.segments)-1]
			if actualName == expectedName ||
				(privatePath.backups && strings.HasPrefix(actualName, expectedName+".")) {
				return projectionEntryPrivate
			}
		}
		if len(candidate) < len(privatePath.segments) && hasSegmentPrefix(privatePath.segments, candidate) {
			return projectionEntryContainer
		}
	}
	return projectionEntryUnknown
}

func codexAccountPrivatePaths() []privateProjectionPath {
	return []privateProjectionPath{
		{segments: providerroot.ConfigPath("codex", "auth.json"), backups: true},
		{segments: providerroot.ConfigPath("codex", "config.toml"), backups: true},
		{segments: append(providerroot.ConfigRoot("codex"), "tmp"), subtree: true},
		{segments: []string{"Library", "Keychains"}, subtree: true},
		// Codex Desktop 在投影里的 Electron profile（Cookies/WebStorage、Cache）：
		// providers 事实同样把它声明为 home 私有资产，属于账号自身，不向宿主迁移。
		// 漏掉这一条会让整个投影以「未注册的 Provider 资源」fail-closed，账号删不掉。
		{segments: []string{"electron-user-data"}, subtree: true},
	}
}

func codexDesktopPrivatePaths() []privateProjectionPath {
	return []privateProjectionPath{
		{segments: []string{"auth.json"}, backups: true},
		{segments: []string{"config.toml"}, backups: true},
		{segments: []string{"tmp"}, subtree: true},
	}
}

func claudeAccountPrivatePaths() []privateProjectionPath {
	return []privateProjectionPath{
		{segments: providerroot.ConfigPath("claude", ".credentials.json"), backups: true},
		{segments: []string{"Library", "Keychains"}, subtree: true},
	}
}

func hasSegmentPrefix(value []string, prefix []string) bool {
	return len(prefix) <= len(value) && segmentsEqual(value[:len(prefix)], prefix)
}

func segmentsEqual(left []string, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func migrateResource(
	ctx context.Context,
	destinationRoot string,
	sourcePath string,
	destinationPath string,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sourceInfo, err := os.Lstat(sourcePath)
	if err != nil {
		return err
	}
	if sourceInfo.Mode()&os.ModeSymlink != 0 {
		return assertManagedResourceLink(destinationRoot, sourcePath, destinationPath)
	}
	if sourceInfo.IsDir() {
		return migrateResourceDirectory(
			ctx,
			destinationRoot,
			sourcePath,
			destinationPath,
		)
	}
	if !sourceInfo.Mode().IsRegular() {
		// Windows 的目录 junction 在 Go 里既不是 symlink 也不是目录（ModeIrregular），
		// 但它对迁移而言就是指向原生路径的链接。Readlink 能解析就按链接合同校验：
		// 目标必须正好是原生路径，否则仍然拒绝（fail-closed）。此前只认 ModeSymlink，
		// 导致带 junction 投影的账号删除永久停在「Provider 资源不是普通文件或目录」。
		if _, linkErr := os.Readlink(sourcePath); linkErr == nil {
			return assertManagedResourceLink(destinationRoot, sourcePath, destinationPath)
		}
		return fmt.Errorf("Provider 资源不是普通文件或目录")
	}
	return migrateResourceFile(destinationRoot, sourcePath, destinationPath)
}

func migrateResourceDirectory(
	ctx context.Context,
	destinationRoot string,
	sourcePath string,
	destinationPath string,
) error {
	destinationInfo, err := os.Lstat(destinationPath)
	if err == nil && (!destinationInfo.IsDir() || destinationInfo.Mode()&os.ModeSymlink != 0) {
		return fmt.Errorf("Provider 资源目录与原生路径类型冲突")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := ensureSafeAbsoluteDirectory(destinationRoot, destinationPath); err != nil {
		return err
	}
	entries, err := os.ReadDir(sourcePath)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := migrateResource(
			ctx,
			destinationRoot,
			filepath.Join(sourcePath, entry.Name()),
			filepath.Join(destinationPath, entry.Name()),
		); err != nil {
			return err
		}
	}
	remaining, err := os.ReadDir(sourcePath)
	if err != nil {
		return err
	}
	if len(remaining) == 0 {
		return os.Remove(sourcePath)
	}
	return nil
}

func migrateResourceFile(
	destinationRoot string,
	sourcePath string,
	destinationPath string,
) error {
	if err := ensureSafeAbsoluteDirectory(destinationRoot, filepath.Dir(destinationPath)); err != nil {
		return err
	}
	destinationInfo, err := os.Lstat(destinationPath)
	if errors.Is(err, os.ErrNotExist) {
		return os.Rename(sourcePath, destinationPath)
	}
	if err != nil {
		return err
	}
	if destinationInfo.Mode()&os.ModeSymlink != 0 || !destinationInfo.Mode().IsRegular() {
		return fmt.Errorf("Provider 资源文件与原生路径类型冲突")
	}
	// 原生路径已是权威文件，投影副本是无法合并的残留，就地丢弃。
	return os.Remove(sourcePath)
}

func assertManagedResourceLink(
	destinationRoot string,
	sourcePath string,
	destinationPath string,
) error {
	if err := ensureSafeAbsoluteDirectory(destinationRoot, filepath.Dir(destinationPath)); err != nil {
		return err
	}
	target, err := os.Readlink(sourcePath)
	if err != nil {
		return err
	}
	resolved := target
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(filepath.Dir(sourcePath), resolved)
	}
	if filepath.Clean(resolved) != filepath.Clean(destinationPath) {
		return fmt.Errorf("Provider 资源 symlink 不指向原生路径")
	}
	return nil
}

func ensureSafeAbsoluteDirectory(root string, target string) error {
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == ".." ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) ||
		filepath.IsAbs(relative) {
		return fmt.Errorf("Provider 资源目标越出原生目录")
	}
	if relative == "." {
		return ensureSafeDirectory(root, nil)
	}
	return ensureSafeDirectory(root, strings.Split(relative, string(filepath.Separator)))
}

func ensureSafeDirectory(root string, segments []string) error {
	if err := assertPlainDirectory(root); err != nil {
		return err
	}
	current := root
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." || filepath.Base(segment) != segment {
			return fmt.Errorf("Provider 资源目录片段无效")
		}
		current = filepath.Join(current, segment)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(current, 0o700); err != nil {
				return err
			}
			info, err = os.Lstat(current)
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("Provider 原生目录包含不受信任路径")
		}
	}
	return nil
}
