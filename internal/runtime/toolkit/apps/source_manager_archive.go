package apps

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

type sourceManagerArtifact struct {
	name, version, entry, integrity string
	native                          bool
}

// These are registry SHA-512 digests for immutable, versioned manager packages.
// The helper's version is independent of the version of the app being installed.
var bunToolIntegrity = map[string]string{
	"darwin-aarch64":     "4MIFXHmctH2EhAxLXm2/qxNtv17dFtLJylvaOCsrgq6KSqHTs6eW5YSrJjRbJxYUJaR901fsN8JfZOa+CsWpWQ==",
	"darwin-x64":         "qkLPMGHZM9NI6CeHTWwVezzmlo6cC4Ta7yUAjYIWXS366qQcOlcp75t2uZyiuVRBMPS0h9qE0tCcvCHGaFqjJg==",
	"windows-aarch64":    "MiPFZnBNDnBXgr1oONc5pizC4fOLjnIOfNkYdFEnWzLmoFTg86naZIG3SvS7d/GglpQSAnCKMAzSjI/TAckiRw==",
	"windows-x64":        "FNvply651vcE/GHgNWz6mZvhmkwBuu8Hw54oNzA+CQog+HW+542rXQmZqNHRkFxazD9L3xi+iTtvO3engAgJfw==",
	"linux-aarch64":      "4BXmsSKnjOrlGWqZV4x/oWa7AVoR+B6lCXddMzOAXBIm3t50eslg9wb66gmtW1AamEQ1l1CDvmmruysEhqOWMg==",
	"linux-x64":          "IWX9BELoGHAUtMonkeSaNaZwXzRk+oDw6Mk+HBFXd3KHYIBNBsIGRupMZPcgNoDbJpLu6gAJjIoIVPZtt1aJ1g==",
	"linux-aarch64-musl": "XCNc+WvvMAdNNb+OWTogpy+N9wm62fkVeEVLb6how0RZhW5LPi6c7BlkeVCuWps7XjEl2saFpHFa20/1E+PAHg==",
	"linux-x64-musl":     "10QoW/YfTgnURaGEaHpJCiXjLI2e5iTtfVDaA5JKcyUzaa1cq6cVUY9/Uq5XkYzvtRjHLRe9Oj/lTDIQcxy8HQ==",
}

func sourceManagerPackage(method string, opts Options) (sourceManagerArtifact, bool) {
	switch method {
	case "yarn":
		return sourceManagerArtifact{"yarn", "1.22.22", "bin/yarn.js", "prL3kGtyG7o9Z9Sv8IPfBNrWTDmXB4Qbes8A9rEzt6wkJV8mUvoirjU0Mp3GGAU06Y0XQyA3/2/RQFVuK7MTfg==", false}, true
	case "npm":
		return sourceManagerArtifact{"npm", "10.9.2", "bin/npm-cli.js", "iriPEPIkoMYUy3F6f3wwSZAU93E0Eg6cHwIR6jzzOXWSy+SD/rOODEs74cVONHKSx2obXtuUoyidVEhISrisgQ==", false}, true
	case "pnpm":
		// Reuse a v11 global package group when recovering its absent manager.
		// pnpm 10 works with Node 18 and maintains its established v5 layout.
		if strings.Contains(filepath.ToSlash(opts.InstallSourcePath), "/v11/") {
			return sourceManagerArtifact{"pnpm", "11.29.0", "bin/pnpm.mjs", "2RP5s3zV/meABS6Al3Ttq7e9z2mm5tm4/Ts4vAUvqKfYkbbCAaOPtQSgf/zi5ejCYu9U+49X22LyLTU6MLyKlg==", false}, true
		}
		return sourceManagerArtifact{"pnpm", "10.32.1", "bin/pnpm.cjs", "pwaTjw6JrBRWtlY+q07fHR+vM2jRGR/FxZeQ6W3JGORFarLmfWE94QQ9LoyB+HMD5rQNT/7KnfFe8a1Wc0jyvg==", false}, true
	case "bun":
		platform, arch := resolvePlatform(opts), resolveArch(opts)
		if platform == platformMacOS {
			platform = "darwin"
		}
		if arch == "arm64" {
			arch = "aarch64"
		}
		target := platform + "-" + arch
		entry := "bin/bun"
		if platform == platformWindows {
			entry += ".exe"
		}
		if platform == platformLinux {
			if loaders, _ := filepath.Glob("/lib/ld-musl-*.so.1"); len(loaders) > 0 {
				target += "-musl"
			}
		}
		if integrity, ok := bunToolIntegrity[target]; ok {
			return sourceManagerArtifact{"@oven/bun-" + target, "1.4.5", entry, integrity, true}, true
		}
	}
	return sourceManagerArtifact{}, false
}

// Reset the stall timeout only when the network supplies new bytes. The
// request still inherits cancellation and the total plan preparation budget.
type managerDownloadReader struct {
	body  io.Reader
	timer *time.Timer
}

const managerDownloadIdleTimeout = 2 * time.Minute

func (r managerDownloadReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 {
		r.timer.Reset(managerDownloadIdleTimeout)
	}
	return n, err
}

func downloadSourceManager(ctx context.Context, client *http.Client, spec sourceManagerArtifact, packed *os.File, url string) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	timer := time.AfterFunc(managerDownloadIdleTimeout, func() {
		cancel(fmt.Errorf("%s 下载连续 %s 未收到数据", spec.name, managerDownloadIdleTimeout))
	})
	defer timer.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("registry returned HTTP %d", res.StatusCode)
	}
	err = copyVerifiedManager(packed, managerDownloadReader{body: res.Body, timer: timer}, spec)
	if err != nil && context.Cause(ctx) != nil {
		return context.Cause(ctx)
	}
	return err
}

func openVerifiedToolArchive(ctx context.Context, client *http.Client, spec sourceManagerArtifact, dir, cache, url string) (*os.File, error) {
	packed, err := os.CreateTemp(dir, "verified-archive-*")
	if err != nil {
		return nil, err
	}
	if !readCachedManager(cache, packed, spec) {
		if err := downloadSourceManager(ctx, client, spec, packed, url); err != nil {
			packed.Close()
			return nil, err
		}
		cacheVerifiedManager(cache, packed)
	}
	return packed, nil
}

func unpackSourceManager(ctx context.Context, client *http.Client, spec sourceManagerArtifact, dir, cache string) (string, error) {
	url := "https://registry.npmjs.org/" + spec.name + "/-/" + path.Base(spec.name) + "-" + spec.version + ".tgz"
	packed, err := openVerifiedToolArchive(ctx, client, spec, dir, cache, url)
	if err != nil {
		return "", err
	}
	defer packed.Close()
	decoded, err := gzip.NewReader(packed)
	if err != nil {
		return "", err
	}
	defer decoded.Close()
	if err := unpackToolFiles(decoded, dir); err != nil {
		return "", err
	}
	var manifest struct{ Name, Version string }
	if !readInstallJSON(filepath.Join(dir, "package", "package.json"), &manifest) || manifest.Name != spec.name || manifest.Version != spec.version {
		return "", fmt.Errorf("安装器包清单与所选来源不一致")
	}
	entry := filepath.Join(dir, "package", filepath.FromSlash(spec.entry))
	if !fileExists(entry) {
		return "", fmt.Errorf("%s 缺少运行入口 %s", spec.name, spec.entry)
	}
	return entry, nil
}

func unpackToolFiles(source io.Reader, dir string) error {
	reader := tar.NewReader(source)
	var total int64
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		relative := filepath.FromSlash(header.Name)
		if !strings.HasPrefix(header.Name, "package/") || !filepath.IsLocal(relative) || strings.Contains(header.Name, "\\") {
			return fmt.Errorf("无效的安装器归档路径")
		}
		target := filepath.Join(dir, relative)
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0700); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			total += header.Size
			if total > 240<<20 {
				return fmt.Errorf("安装器归档超过大小限制")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			mode := os.FileMode(0600)
			if header.Mode&0111 != 0 {
				mode = 0700
			}
			out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.CopyN(out, reader, header.Size)
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return fmt.Errorf("无效的安装器归档条目类型 %d", header.Typeflag)
		}
	}
}
