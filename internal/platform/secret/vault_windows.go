// Package secret implements the Windows CurrentUser vault for a trusted, private parent directory.
package secret

import (
	"cpa-quota-mygo/internal/core/ports"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ErrNotFound           = ports.ErrNotFound
	ErrDecryptFailed      = ports.ErrDecryptFailed
	ErrStorageUnavailable = ports.ErrStorageUnavailable
)

const maxRecord = 16 << 10

type Vault struct{ dir string }

// Open creates a protected directory atomically. Existing directories must have
// exactly the same protected single-user inheritable ACL; never fix up an unsafe path.
func Open(dir string) (*Vault, error) {
	user, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return nil, ErrStorageUnavailable
	}
	sd, e := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if e != nil {
		return nil, ErrStorageUnavailable
	}
	p, e := windows.UTF16PtrFromString(dir)
	if e != nil {
		return nil, ErrStorageUnavailable
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	e = windows.CreateDirectory(p, &sa)
	if e != nil && e != windows.ERROR_ALREADY_EXISTS {
		return nil, ErrStorageUnavailable
	}
	a, e := windows.GetFileAttributes(p)
	if e != nil || a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || a&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return nil, ErrStorageUnavailable
	}
	actual, e := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if e != nil || actual.String() != sd.String() {
		return nil, ErrStorageUnavailable
	}
	return &Vault{dir}, nil
}
func (v *Vault) record(namespace, id string) (string, []byte, error) {
	switch ports.Namespace(namespace) {
	case ports.Management, ports.Inference, ports.Search, ports.FlightDEK, ports.NodeSecret, ports.SubAuth, ports.MCPAuth:
	default:
		return "", nil, ErrStorageUnavailable
	}
	if id == "" {
		return "", nil, ErrStorageUnavailable
	}
	sum := sha256.Sum256([]byte(namespace + "\x00" + id))
	return filepath.Join(v.dir, hex.EncodeToString(sum[:])+".bin"), sum[:], nil
}
func blob(b []byte) *windows.DataBlob { return &windows.DataBlob{Size: uint32(len(b)), Data: &b[0]} }
func (v *Vault) Put(namespace, id string, plain []byte) error {
	p, binding, e := v.record(namespace, id)
	if e != nil || len(plain) == 0 || len(plain) > maxRecord {
		return ErrStorageUnavailable
	}
	var enc windows.DataBlob
	if e = windows.CryptProtectData(blob(plain), nil, blob(binding), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &enc); e != nil {
		return ErrStorageUnavailable
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(enc.Data)))
	f, e := os.CreateTemp(v.dir, "pending-*")
	if e != nil {
		return ErrStorageUnavailable
	}
	defer os.Remove(f.Name())
	_, e = f.Write(unsafe.Slice(enc.Data, enc.Size))
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil || ce != nil || os.Rename(f.Name(), p) != nil {
		return ErrStorageUnavailable
	}
	return nil
}
func (v *Vault) Get(namespace, id string) ([]byte, error) {
	p, binding, e := v.record(namespace, id)
	if e != nil {
		return nil, e
	}
	f, e := os.Open(p)
	if os.IsNotExist(e) {
		if _, de := os.Stat(v.dir); de != nil {
			return nil, ErrStorageUnavailable
		}
		return nil, ErrNotFound
	}
	if e != nil {
		return nil, ErrStorageUnavailable
	}
	defer f.Close()
	const capCipher = maxRecord + 16<<10
	b, e := io.ReadAll(io.LimitReader(f, capCipher+1))
	if e != nil {
		return nil, ErrStorageUnavailable
	}
	if len(b) == 0 || len(b) > capCipher {
		return nil, ErrDecryptFailed
	}
	var dec windows.DataBlob
	if e = windows.CryptUnprotectData(blob(b), nil, blob(binding), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &dec); e != nil {
		return nil, ErrDecryptFailed
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(dec.Data)))
	buf := unsafe.Slice(dec.Data, dec.Size)
	defer clear(buf)
	if len(buf) == 0 || len(buf) > maxRecord {
		return nil, ErrDecryptFailed
	}
	return append([]byte(nil), buf...), nil
}
func (v *Vault) Delete(namespace, id string) error {
	p, _, e := v.record(namespace, id)
	if e != nil {
		return e
	}
	e = os.Remove(p)
	if os.IsNotExist(e) {
		if _, de := os.Stat(v.dir); de != nil {
			return ErrStorageUnavailable
		}
		return ErrNotFound
	}
	if e != nil {
		return ErrStorageUnavailable
	}
	return nil
}
