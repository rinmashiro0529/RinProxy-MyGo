//go:build windows && (amd64 || arm64)

package preview

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/windows"
)

const (
	loaderHash      = "37996d81f0f3a13e93549f74f722fce25d70b00e93e4a470c34b75d7231bfd1d"
	loaderSizeAMD64 = 195424

	// windows/arm64 stays fail-closed until the 13-vector escape matrix is
	// verified on physical ARM64 Windows hardware alongside a pinned ARM64
	// WebView2Loader.dll digest.
	loaderHashARM64            = ""
	loaderSizeARM64            = 0
	windowsARM64MatrixVerified = false

	mermaidHash = "c0891e4c0413d0710ad193b431d8cbbe9d031636e51c467d11daa4721ba22094"
	mermaidSize = 5756654
)

var errWindowsARM64Unverified = errors.New("windows/arm64 preview helper disabled: awaiting hardware 13-vector matrix verification")

func assetDirectory(development bool) (string, error) {
	return assetDirectoryForArch(runtime.GOARCH, development)
}

func assetDirectoryForArch(goarch string, development bool) (string, error) {
	if override, ok := os.LookupEnv("CPA_PREVIEW_ASSETS_DIR"); development && ok {
		if !filepath.IsAbs(override) {
			return "", errors.New("preview asset override must be absolute")
		}
		return filepath.Clean(override), nil
	}
	exe, e := os.Executable()
	if e != nil {
		return "", e
	}
	dir := filepath.Join(filepath.Dir(exe), "preview")
	if _, e = os.Stat(dir); e == nil || !os.IsNotExist(e) || !development {
		return dir, e
	}
	wd, e := os.Getwd()
	if e != nil {
		return "", e
	}
	for {
		if _, e = os.Stat(filepath.Join(wd, "go.mod")); e == nil {
			return filepath.Join(wd, "resources", "windows-"+goarch, "preview"), nil
		}
		p := filepath.Dir(wd)
		if p == wd {
			return "", os.ErrNotExist
		}
		wd = p
	}
}

func verifyAsset(f *os.File, size int64, digest string) ([]byte, error) {
	b, e := io.ReadAll(io.LimitReader(f, size+1))
	if e != nil {
		return nil, e
	}
	hash := sha256.Sum256(b)
	if int64(len(b)) != size || hex.EncodeToString(hash[:]) != digest {
		return nil, fmt.Errorf("preview asset verification failed: %s", filepath.Base(f.Name()))
	}
	return b, nil
}

// Keep the verified DLL open without write/delete sharing until the helper
// maps it. The main process only verifies the files; it never maps the DLL.
func verifiedFiles(dir string) (*os.File, []byte, error) {
	return verifiedFilesForArch(runtime.GOARCH, dir)
}

func verifiedFilesForArch(goarch, dir string) (*os.File, []byte, error) {
	mf, e := os.Open(filepath.Join(dir, "mermaid.min.js"))
	if e != nil {
		return nil, nil, e
	}
	defer mf.Close()
	mermaid, e := verifyAsset(mf, mermaidSize, mermaidHash)
	if e != nil {
		return nil, nil, e
	}
	path := filepath.Join(dir, "WebView2Loader.dll")
	ptr, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, nil, e
	}
	h, e := windows.CreateFile(ptr, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if e != nil {
		return nil, nil, fmt.Errorf("open preview/WebView2Loader.dll: %w", e)
	}
	f := os.NewFile(uintptr(h), path)
	switch goarch {
	case "amd64":
		if _, e = verifyAsset(f, loaderSizeAMD64, loaderHash); e != nil {
			f.Close()
			return nil, nil, e
		}
		return f, mermaid, nil
	case "arm64":
		if !windowsARM64MatrixVerified || loaderHashARM64 == "" || loaderSizeARM64 <= 0 {
			f.Close()
			return nil, nil, errWindowsARM64Unverified
		}
		if _, e = verifyAsset(f, loaderSizeARM64, loaderHashARM64); e != nil {
			f.Close()
			return nil, nil, e
		}
		return f, mermaid, nil
	default:
		f.Close()
		return nil, nil, fmt.Errorf("unsupported windows preview architecture: %s", goarch)
	}
}

func loadPreviewAssets(development bool) (module windows.Handle, create uintptr, mermaid []byte, err error) {
	dir, e := assetDirectory(development)
	if e != nil {
		return 0, 0, nil, e
	}
	f, mermaid, e := verifiedFiles(dir)
	if e != nil {
		return 0, 0, nil, e
	}
	defer f.Close()
	module, e = windows.LoadLibraryEx(f.Name(), 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if e != nil {
		return 0, 0, nil, e
	}
	create, e = windows.GetProcAddress(module, "CreateCoreWebView2EnvironmentWithOptions")
	if e != nil {
		windows.FreeLibrary(module)
		return 0, 0, nil, e
	}
	return module, create, mermaid, nil
}
