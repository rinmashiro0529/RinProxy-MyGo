// Package paths locates the installed application's private, persistent data.
// Resolving a path never creates it or falls back to the working directory.
package paths

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func DataDir() (string, error) {
	var base string
	var err error
	switch runtime.GOOS {
	case "windows":
		base = os.Getenv("LOCALAPPDATA")
	case "darwin":
		base, err = os.UserConfigDir() // ~/Library/Application Support
	case "linux":
		base = os.Getenv("XDG_DATA_HOME")
		if base == "" {
			var home string
			home, err = os.UserHomeDir()
			if err == nil && filepath.IsAbs(home) && filepath.Clean(home) == home && filepath.Dir(home) != home {
				base = filepath.Join(home, ".local", "share")
			}
		}
	default:
		return "", errors.New("no private application directory for platform")
	}
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(base) || filepath.Clean(base) != base || filepath.Dir(base) == base || strings.HasPrefix(filepath.ToSlash(base), "//") {
		return "", errors.New("invalid private application data base")
	}
	return filepath.Join(base, "CPAQuotaMyGo", "Chat"), nil
}
