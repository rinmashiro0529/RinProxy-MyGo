package input

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"cpa-quota-mygo/internal/platform/paths"
)

// Fixed sentinel errors with ZERO filesystem path interpolation so neither IPC
// errors nor logs can ever leak host directory structures or resolved targets.
var (
	ErrAttachmentPathBlocked = errors.New("pathBlocked")
	ErrAttachmentNotRegular  = errors.New("notRegularFile")
	ErrAttachmentOpenFailed  = errors.New("decodeFailed")
)

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"CONIN$": true, "CONOUT$": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// DefaultBlacklistedAttachmentRoots returns the ADR-011 v2 mandatory sensitive
// roots (<DataDir>, <ConfigDir>/CPAQuota.vault, ~/.ssh, ~/.aws, ~/.gnupg, /dev).
func DefaultBlacklistedAttachmentRoots() []string {
	var roots []string
	if dataDir, err := paths.DataDir(); err == nil && dataDir != "" {
		roots = append(roots, dataDir)
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		roots = append(roots, filepath.Join(cfgDir, "CPAQuota.vault"))
	}
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
		roots = append(roots,
			filepath.Join(homeDir, ".ssh"),
			filepath.Join(homeDir, ".aws"),
			filepath.Join(homeDir, ".gnupg"),
		)
	}
	if runtime.GOOS != "windows" {
		roots = append(roots, "/dev", "/proc")
	}
	return roots
}

func stripWindowsExtendedDrivePrefix(p string) (string, bool) {
	if runtime.GOOS != "windows" {
		return p, true
	}
	norm := strings.ReplaceAll(p, "/", `\`)
	upper := strings.ToUpper(norm)
	if strings.HasPrefix(upper, `\\.\`) || strings.HasPrefix(upper, `\\?\GLOBALROOT`) || strings.HasPrefix(upper, `\\?\UNC\`) || strings.HasPrefix(upper, `\\?\VOLUME`) {
		return "", false
	}
	if strings.HasPrefix(norm, `\\?\`) {
		rest := norm[4:]
		if len(rest) >= 3 && isASCIIAlpha(rest[0]) && rest[1] == ':' && rest[2] == '\\' {
			return rest, true
		}
		return "", false
	}
	if strings.HasPrefix(norm, `\\`) {
		// Reject UNC network shares / remote SMB pipes (e.g. \\attacker\share or \\127.0.0.1\pipe).
		return "", false
	}
	return norm, true
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func hasWindowsDeviceSegment(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '\\' || r == '/' }) {
		trimmed := strings.TrimRight(seg, " .")
		if trimmed == "" {
			continue
		}
		base, _, _ := strings.Cut(trimmed, ".")
		base, _, _ = strings.Cut(base, ":")
		if windowsReservedNames[strings.ToUpper(base)] {
			return true
		}
	}
	return false
}

// canonicalizeWithExistingAncestor resolves symlinks/junctions/8.3 names on the
// deepest existing prefix of targetPath so non-existent blacklist roots (like
// ~/.gnupg when absent) still canonicalize parent symlinks/8.3 short paths.
func canonicalizeWithExistingAncestor(targetPath string) string {
	cleaned, ok := stripWindowsExtendedDrivePrefix(strings.TrimSpace(targetPath))
	if !ok || cleaned == "" {
		return ""
	}
	cleaned = filepath.Clean(cleaned)
	if !filepath.IsAbs(cleaned) {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		if norm, ok := stripWindowsExtendedDrivePrefix(resolved); ok {
			return filepath.Clean(norm)
		}
	}

	var tail []string
	cur := cleaned
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			if norm, ok := stripWindowsExtendedDrivePrefix(resolved); ok {
				out := filepath.Clean(norm)
				for i := len(tail) - 1; i >= 0; i-- {
					out = filepath.Join(out, tail[i])
				}
				return filepath.Clean(out)
			}
		}
	}
	return cleaned
}

func isPathWithinRoot(candidate, root string) bool {
	if candidate == "" || root == "" {
		return false
	}
	candClean := filepath.Clean(candidate)
	rootClean := filepath.Clean(root)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		candClean = strings.ToLower(candClean)
		rootClean = strings.ToLower(rootClean)
	}
	if candClean == rootClean {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(rootClean, sep) {
		rootClean += sep
	}
	return strings.HasPrefix(candClean, rootClean)
}

func compileBlacklist(extraRoots []string) []string {
	defaults := DefaultBlacklistedAttachmentRoots()
	all := make([]string, 0, len(defaults)+len(extraRoots))
	seen := make(map[string]bool, len(defaults)+len(extraRoots))
	add := func(raw string) {
		canon := canonicalizeWithExistingAncestor(raw)
		if canon == "" {
			return
		}
		key := canon
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			key = strings.ToLower(key)
		}
		if !seen[key] {
			seen[key] = true
			all = append(all, canon)
		}
	}
	for _, r := range defaults {
		add(r)
	}
	for _, r := range extraRoots {
		add(r)
	}
	return all
}

// ValidateAttachmentSourcePath enforces ADR-011 v2 pre-read path verification:
// 1) Rejects NUL bytes, UNC shares, device namespaces, and Windows reserved device names;
// 2) Evaluates symlinks/junctions across the path and every ancestor directory BEFORE reading bytes;
// 3) Blocks <DataDir>, <ConfigDir>/CPAQuota.vault, ~/.ssh, ~/.aws, ~/.gnupg, and caller-supplied roots;
// 4) Rejects directories, named pipes/FIFOs, sockets, and device nodes;
// 5) NEVER includes raw or resolved filesystem paths in any returned error.
func ValidateAttachmentSourcePath(rawPath string, blacklistedRoots []string) (string, error) {
	if rawPath == "" || strings.ContainsRune(rawPath, 0) {
		return "", ErrAttachmentPathBlocked
	}
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", ErrAttachmentPathBlocked
	}
	stripped, ok := stripWindowsExtendedDrivePrefix(trimmed)
	if !ok || stripped == "" {
		return "", ErrAttachmentPathBlocked
	}
	if hasWindowsDeviceSegment(stripped) {
		return "", ErrAttachmentPathBlocked
	}
	cleaned := filepath.Clean(stripped)
	if !filepath.IsAbs(cleaned) {
		return "", ErrAttachmentPathBlocked
	}
	// On Windows, guard against NTFS Alternate Data Streams (e.g. C:\dir\file.png:secret).
	if runtime.GOOS == "windows" && len(cleaned) > 2 && strings.ContainsRune(cleaned[2:], ':') {
		return "", ErrAttachmentPathBlocked
	}

	roots := compileBlacklist(blacklistedRoots)
	for _, root := range roots {
		if isPathWithinRoot(cleaned, root) {
			return "", ErrAttachmentPathBlocked
		}
	}

	// Verify every ancestor directory along the lexical path so a symlink chain
	// bouncing through a blacklisted directory is caught even before target resolution.
	for cur := cleaned; ; {
		if ancResolved, err := filepath.EvalSymlinks(cur); err == nil {
			ancNorm, ancOK := stripWindowsExtendedDrivePrefix(ancResolved)
			if !ancOK || hasWindowsDeviceSegment(ancNorm) {
				return "", ErrAttachmentPathBlocked
			}
			ancClean := filepath.Clean(ancNorm)
			for _, root := range roots {
				if isPathWithinRoot(ancClean, root) {
					return "", ErrAttachmentPathBlocked
				}
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}

	linfo, lerr := os.Lstat(cleaned)
	if lerr != nil {
		return "", ErrAttachmentOpenFailed
	}
	lmode := linfo.Mode()
	if lmode&(os.ModeDevice|os.ModeCharDevice|os.ModeNamedPipe|os.ModeSocket) != 0 {
		return "", ErrAttachmentPathBlocked
	}

	resolvedRaw, evalErr := filepath.EvalSymlinks(cleaned)
	if evalErr != nil {
		return "", ErrAttachmentOpenFailed
	}
	resolvedStripped, resOK := stripWindowsExtendedDrivePrefix(resolvedRaw)
	if !resOK || resolvedStripped == "" || hasWindowsDeviceSegment(resolvedStripped) {
		return "", ErrAttachmentPathBlocked
	}
	if runtime.GOOS == "windows" && len(resolvedStripped) > 2 && strings.ContainsRune(resolvedStripped[2:], ':') {
		return "", ErrAttachmentPathBlocked
	}
	resolved := filepath.Clean(resolvedStripped)

	for _, root := range roots {
		if isPathWithinRoot(resolved, root) {
			return "", ErrAttachmentPathBlocked
		}
	}

	info, statErr := os.Stat(resolved)
	if statErr != nil {
		return "", ErrAttachmentOpenFailed
	}
	mode := info.Mode()
	if mode&(os.ModeDevice|os.ModeCharDevice|os.ModeNamedPipe|os.ModeSocket) != 0 {
		return "", ErrAttachmentPathBlocked
	}
	if !mode.IsRegular() {
		return "", ErrAttachmentNotRegular
	}

	return resolved, nil
}

// OpenValidatedAttachmentFile validates rawPath via ValidateAttachmentSourcePath,
// opens the resolved target, and verifies post-open f.Stat().Mode().IsRegular()
// and file identity (os.SameFile) BEFORE any caller reads a single content byte.
func OpenValidatedAttachmentFile(rawPath string, blacklistedRoots []string) (*os.File, os.FileInfo, error) {
	resolved, err := ValidateAttachmentSourcePath(rawPath, blacklistedRoots)
	if err != nil {
		return nil, nil, err
	}
	preInfo, err := os.Lstat(resolved)
	if err != nil {
		return nil, nil, ErrAttachmentOpenFailed
	}
	if !preInfo.Mode().IsRegular() {
		if preInfo.Mode()&(os.ModeDevice|os.ModeCharDevice|os.ModeNamedPipe|os.ModeSocket) != 0 {
			return nil, nil, ErrAttachmentPathBlocked
		}
		return nil, nil, ErrAttachmentNotRegular
	}

	f, err := os.Open(resolved)
	if err != nil {
		return nil, nil, ErrAttachmentOpenFailed
	}
	postInfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, ErrAttachmentOpenFailed
	}
	if postInfo.Mode()&(os.ModeDevice|os.ModeCharDevice|os.ModeNamedPipe|os.ModeSocket) != 0 {
		_ = f.Close()
		return nil, nil, ErrAttachmentPathBlocked
	}
	if !postInfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, ErrAttachmentNotRegular
	}
	if !os.SameFile(preInfo, postInfo) {
		_ = f.Close()
		return nil, nil, ErrAttachmentPathBlocked
	}
	return f, postInfo, nil
}
