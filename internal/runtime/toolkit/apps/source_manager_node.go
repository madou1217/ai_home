package apps

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const installNodeVersion = "24.23.0"

// SHA-256 values published in nodejs.org/dist/v24.23.0/SHASUMS256.txt.
var installNodeChecksums = map[string]string{
	"darwin-arm64": "fceeebf57c1f4f18aa6aa92114e60e3a55fa8a31210fffac52a2886b24a957c6",
	"darwin-x64":   "fea7684ed898b204119a840a8283e7062eb61c5a185c1965996d2ebfc36ef666",
	"linux-arm64":  "bf65da170e4379961830989f2ae8e56cc537797ff836568da955ea66a267a7fd",
	"linux-x64":    "87245483164e626bcc267117435d5642609c53df37a26cc51d9545cc9956b49a",
	"win-arm64":    "aae1d7736df4a9ba8d29aa4e15690b067f3444d19c1988ffddc9edfa7e9fc348",
	"win-x64":      "7f8cb5585b380e593928948c25f94dedea987f5f5a8d51fbbf3b2a1511cc8772",
}

func installNodeForPlan(plan LifecyclePlan, opts Options) (string, bool) {
	// Apps that require Node at launch cannot lose their runtime after the
	// operation. Codex's verified native platform payload is independently usable.
	for _, arg := range plan.Args {
		if sourcePackageName(arg) == "@openai/codex" {
			platform := resolvePlatform(opts)
			switch platform {
			case platformMacOS:
				platform = "darwin"
			case platformWindows:
				platform = "win"
			case platformLinux:
				if loaders, _ := filepath.Glob("/lib/ld-musl-*.so.1"); len(loaders) > 0 {
					return "", false
				}
			}
			target := platform + "-" + resolveArch(opts)
			_, ok := installNodeChecksums[target]
			return target, ok
		}
	}
	return "", false
}

func prepareInstallNode(ctx context.Context, client *http.Client, target, staging string, opts Options) (string, error) {
	root := "node-v" + installNodeVersion + "-" + target
	name, member, extension := "node", root+"/bin/node", ".tar.gz"
	if strings.HasPrefix(target, "win-") {
		name, member, extension = "node.exe", root+"/node.exe", ".zip"
	}
	spec := sourceManagerArtifact{name: "node-" + target, version: installNodeVersion, integrity: "sha256:" + installNodeChecksums[target]}
	rawURL := "https://nodejs.org/dist/v" + installNodeVersion + "/" + root + extension
	archive, err := openVerifiedToolArchive(ctx, client, spec, staging, sourceManagerCacheFile(spec, opts), rawURL)
	if err != nil {
		return "", err
	}
	defer archive.Close()
	nodePath := filepath.Join(staging, name)
	if extension == ".zip" {
		info, err := archive.Stat()
		if err != nil {
			return "", err
		}
		z, err := zip.NewReader(archive, info.Size())
		if err != nil {
			return "", err
		}
		for _, f := range z.File {
			if f.Name != member || !f.Mode().IsRegular() {
				continue
			}
			in, err := f.Open()
			if err != nil {
				return "", err
			}
			defer in.Close()
			return nodePath, writeInstallNode(nodePath, in, int64(f.UncompressedSize64))
		}
	} else {
		gz, err := gzip.NewReader(archive)
		if err != nil {
			return "", err
		}
		defer gz.Close()
		t := tar.NewReader(gz)
		for {
			h, err := t.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", err
			}
			if h.Name == member && (h.Typeflag == tar.TypeReg || h.Typeflag == tar.TypeRegA) {
				return nodePath, writeInstallNode(nodePath, t, h.Size)
			}
		}
	}
	return "", fmt.Errorf("下载的 Node.js 包缺少 %s", member)
}

func writeInstallNode(dest string, in io.Reader, size int64) error {
	if size <= 0 || size > 200<<20 {
		return fmt.Errorf("无效的 Node.js 二进制大小")
	}
	file, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(file, in, size)
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// npm normally derives its global prefix from process.execPath. A temporary
// Node must never put the persistent application inside the helper directory.
func withInstallNode(opts Options, node, method string) Options {
	opts.NodeExecPath = node
	env := resolveEnvMap(opts)
	overrides := map[string]string{"PATH": filepath.Dir(node) + string(os.PathListSeparator) + envLookup(env, "PATH")}
	home := ResolveHostHome(opts)
	if method == "npm" {
		rc := nonEmpty(envLookup(env, "NPM_CONFIG_USERCONFIG"), filepath.Join(home, ".npmrc"))
		if envLookup(env, "NPM_CONFIG_PREFIX") == "" && managerPathSetting(rc, "prefix", home) == "" {
			prefix := filepath.Join(home, ".local")
			if resolvePlatform(opts) == platformWindows {
				prefix = filepath.Join(nonEmpty(envLookup(env, "APPDATA"), filepath.Join(home, "AppData", "Roaming")), "npm")
			}
			overrides["NPM_CONFIG_PREFIX"] = prefix
		}
	}
	if method == "yarn" {
		rc := filepath.Join(home, ".yarnrc")
		prefix, global := filepath.Join(home, ".yarn"), filepath.Join(nonEmpty(envLookup(env, "XDG_CONFIG_HOME"), filepath.Join(home, ".config")), "yarn", "global")
		if resolvePlatform(opts) == platformWindows {
			local := nonEmpty(envLookup(env, "LOCALAPPDATA"), filepath.Join(home, "AppData", "Local"))
			prefix = filepath.Join(local, "Yarn")
			global = filepath.Join(prefix, "Data", "global")
		}
		if envLookup(env, "YARN_PREFIX") == "" && managerPathSetting(rc, "prefix", home) == "" {
			overrides["YARN_PREFIX"] = prefix
		}
		if envLookup(env, "YARN_GLOBAL_FOLDER") == "" && managerPathSetting(rc, "global-folder", home) == "" {
			overrides["YARN_GLOBAL_FOLDER"] = global
		}
	}
	opts.Env = sourceToolEnv(opts, overrides)
	return opts
}
