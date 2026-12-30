//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modIPHlpAPI             = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = modIPHlpAPI.NewProc("GetExtendedTcpTable")
)

const (
	afInet                        = 2
	tcpTableOwnerPIDConnections   = 4
	errInsufficientBuffer         = 122
)

type mibTCPRowOwnerPID struct {
	State      uint32
	LocalAddr  uint32
	LocalPort  uint32
	RemoteAddr uint32
	RemotePort uint32
	OwningPid  uint32
}

// ensurePrivateControlDir creates or verifies a directory protected by a non-inheritable
// single-user DACL bound strictly to the current Windows user SID, rejecting reparse points.
func ensurePrivateControlDir(dir string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	err = windows.CreateDirectory(p, &sa)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return errors.New("mcp_control: unsafe control directory attributes")
	}
	actual, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil || actual.String() != sd.String() {
		return errors.New("mcp_control: control directory DACL mismatch")
	}
	return nil
}

func verifyControlFileSafety(path string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return errors.New("mcp_control: unsafe control file attributes")
	}
	return nil
}

// verifyLocalPeerProcess resolves the kernel-verified owning PID and executable basename
// of an inbound 127.0.0.1 TCP connection and checks that its process token belongs to the current user SID.
func verifyLocalPeerProcess(serverLocalAddr, clientRemoteAddr string) (pid int, exeBase string, verified bool) {
	srvAP, err1 := netip.ParseAddrPort(serverLocalAddr)
	cliAP, err2 := netip.ParseAddrPort(clientRemoteAddr)
	if err1 != nil || err2 != nil || !srvAP.Addr().Is4() || !cliAP.Addr().Is4() {
		return 0, "", false
	}

	wantClientIP := ipv4ToNativeUint32(cliAP.Addr().As4())
	wantClientPort := htonsUint32(cliAP.Port())
	wantServerIP := ipv4ToNativeUint32(srvAP.Addr().As4())
	wantServerPort := htonsUint32(srvAP.Port())

	ownerPID := lookupLoopbackSocketOwnerPID(wantClientIP, wantClientPort, wantServerIP, wantServerPort)
	if ownerPID == 0 {
		return 0, "", false
	}

	exeName, sameUser := inspectWindowsProcessSameUser(ownerPID)
	if !sameUser {
		return 0, "", false
	}
	return int(ownerPID), exeName, true
}

func ipv4ToNativeUint32(b [4]byte) uint32 {
	return binary.LittleEndian.Uint32(b[:])
}

func htonsUint32(port uint16) uint32 {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], port)
	return uint32(binary.LittleEndian.Uint16(b[:]))
}

func lookupLoopbackSocketOwnerPID(clientIP, clientPort, serverIP, serverPort uint32) uint32 {
	var size uint32 = 16 * 1024
	for attempt := 0; attempt < 4; attempt++ {
		buf := make([]byte, size)
		ret, _, _ := procGetExtendedTcpTable.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)),
			0,
			afInet,
			tcpTableOwnerPIDConnections,
			0,
		)
		if ret == errInsufficientBuffer {
			size += 16 * 1024
			continue
		}
		if ret != 0 || len(buf) < 4 {
			return 0
		}
		numEntries := binary.LittleEndian.Uint32(buf[:4])
		rowSize := uint32(unsafe.Sizeof(mibTCPRowOwnerPID{}))
		maxPossible := uint32(len(buf)-4) / rowSize
		if numEntries > maxPossible {
			numEntries = maxPossible
		}
		rows := unsafe.Slice((*mibTCPRowOwnerPID)(unsafe.Pointer(&buf[4])), numEntries)
		for i := range rows {
			r := &rows[i]
			if r.LocalAddr == clientIP && r.LocalPort == clientPort &&
				r.RemoteAddr == serverIP && r.RemotePort == serverPort &&
				r.OwningPid != 0 {
				return r.OwningPid
			}
		}
		return 0
	}
	return 0
}

func inspectWindowsProcessSameUser(pid uint32) (exeBase string, sameUser bool) {
	selfUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)

	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return "", false
	}
	defer tok.Close()

	peerUser, err := tok.GetTokenUser()
	if err != nil || !windows.EqualSid(selfUser.User.Sid, peerUser.User.Sid) {
		return "", false
	}

	var nameBuf [windows.MAX_PATH]uint16
	n := uint32(len(nameBuf))
	if err := windows.QueryFullProcessImageName(h, 0, &nameBuf[0], &n); err == nil && n > 0 {
		full := windows.UTF16ToString(nameBuf[:n])
		exeBase = filepath.Base(full)
	}
	return exeBase, true
}

func isSameUserLivePID(pid int) bool {
	if pid <= 0 {
		return false
	}
	_, ok := inspectWindowsProcessSameUser(uint32(pid))
	return ok
}
