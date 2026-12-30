//go:build windows

package proc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

const ioReparseTagMountPoint uint32 = 0xA0000003

// CreateDirLink creates an unprivileged NTFS directory junction (reparse point
// IO_REPARSE_TAG_MOUNT_POINT) at linkPath pointing to an existing directory
// targetPath without invoking cmd.exe or requiring administrator privileges.
func (s *Supervisor) CreateDirLink(linkPath, targetPath string) error {
	if strings.TrimSpace(linkPath) == "" || strings.TrimSpace(targetPath) == "" {
		return errors.New("proc: linkPath and targetPath must be non-empty")
	}

	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return fmt.Errorf("proc: abs target: %w", err)
	}
	absTarget = filepath.Clean(absTarget)
	targetInfo, err := os.Stat(absTarget)
	if err != nil {
		return fmt.Errorf("proc: stat target directory %q: %w", absTarget, err)
	}
	if !targetInfo.IsDir() {
		return fmt.Errorf("proc: target %q is not a directory", absTarget)
	}

	absLink, err := filepath.Abs(linkPath)
	if err != nil {
		return fmt.Errorf("proc: abs link: %w", err)
	}
	absLink = filepath.Clean(absLink)
	if _, err := os.Lstat(absLink); err == nil {
		return fmt.Errorf("proc: link path %q already exists: %w", absLink, os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(absLink), 0o700); err != nil {
		return fmt.Errorf("proc: mkdir parent: %w", err)
	}
	if err := os.Mkdir(absLink, 0o700); err != nil {
		return fmt.Errorf("proc: mkdir junction stub: %w", err)
	}

	if err := setMountPointReparseData(absLink, absTarget); err != nil {
		_ = os.Remove(absLink)
		return err
	}
	return nil
}

func setMountPointReparseData(absLink, absTarget string) error {
	linkUTF16, err := windows.UTF16PtrFromString(absLink)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(
		linkUTF16,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return fmt.Errorf("proc: CreateFile(%q): %w", absLink, err)
	}
	defer windows.CloseHandle(handle)

	var substituteName string
	if strings.HasPrefix(absTarget, `\\?\`) {
		substituteName = `\??\` + strings.TrimPrefix(absTarget, `\\?\`)
	} else if strings.HasPrefix(absTarget, `\\`) {
		substituteName = `\??\UNC\` + strings.TrimPrefix(absTarget, `\\`)
	} else {
		substituteName = `\??\` + absTarget
	}
	printName := absTarget

	subUTF16 := utf16.Encode([]rune(substituteName))
	printUTF16 := utf16.Encode([]rune(printName))

	subByteLen := len(subUTF16) * 2
	printByteLen := len(printUTF16) * 2
	// MountPointReparseBuffer header is 8 bytes (4 x uint16) followed by
	// subUTF16 + NUL(2 bytes) + printUTF16 + NUL(2 bytes).
	reparseDataLen := 8 + subByteLen + 2 + printByteLen + 2
	if reparseDataLen > 0xFFFF {
		return errors.New("proc: junction target path exceeds reparse buffer limit")
	}

	buf := make([]byte, 8+reparseDataLen)
	binary.LittleEndian.PutUint32(buf[0:4], ioReparseTagMountPoint)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(reparseDataLen))
	binary.LittleEndian.PutUint16(buf[6:8], 0) // Reserved
	binary.LittleEndian.PutUint16(buf[8:10], 0)
	binary.LittleEndian.PutUint16(buf[10:12], uint16(subByteLen))
	binary.LittleEndian.PutUint16(buf[12:14], uint16(subByteLen+2))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(printByteLen))

	offset := 16
	for _, r := range subUTF16 {
		binary.LittleEndian.PutUint16(buf[offset:offset+2], r)
		offset += 2
	}
	offset += 2 // UTF-16 NUL terminator for SubstituteName
	for _, r := range printUTF16 {
		binary.LittleEndian.PutUint16(buf[offset:offset+2], r)
		offset += 2
	}
	// Trailing 2 bytes are already zeroed (UTF-16 NUL terminator for PrintName).

	var bytesReturned uint32
	if err := windows.DeviceIoControl(
		handle,
		windows.FSCTL_SET_REPARSE_POINT,
		&buf[0],
		uint32(len(buf)),
		nil,
		0,
		&bytesReturned,
		nil,
	); err != nil {
		return fmt.Errorf("proc: FSCTL_SET_REPARSE_POINT(%q -> %q): %w", absLink, absTarget, err)
	}
	return nil
}
