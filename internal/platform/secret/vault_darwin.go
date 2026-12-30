//go:build darwin

package secret

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"cpa-quota-mygo/internal/core/ports"

	"github.com/ebitengine/purego"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/sys/unix"
)

var (
	ErrNotFound           = ports.ErrNotFound
	ErrDecryptFailed      = ports.ErrDecryptFailed
	ErrStorageUnavailable = ports.ErrStorageUnavailable
)

const (
	maxRecord      = 16 << 10
	recordMagic    = "CPV1"
	recordMagicLen = 4
	maxCipherBytes = recordMagicLen + chacha20poly1305.NonceSizeX + maxRecord + chacha20poly1305.Overhead

	kekSaltFileName = "kek.salt"
	kekSaltBytes    = 16
	argonTime       = uint32(3)
	argonMemoryKiB  = uint32(64 * 1024)
	argonThreads    = uint8(4)
	argonKeyLen     = uint32(chacha20poly1305.KeySize)

	darwinKeychainService = "com.cpaquota.vault.kek"

	errSecSuccess            = int32(0)
	errSecItemNotFound       = int32(-25300)
	errSecDuplicateItem      = int32(-25299)
	errSecMissingEntitlement = int32(-34018)

	cfStringEncodingUTF8 = uint32(0x08000100)
)

var currentUID = os.Getuid

var (
	vaultDirLocksMu sync.Mutex
	vaultDirLocks   = make(map[string]*sync.Mutex)
)

func lockVaultDir(cleanDir string) func() {
	vaultDirLocksMu.Lock()
	mu, ok := vaultDirLocks[cleanDir]
	if !ok {
		mu = &sync.Mutex{}
		vaultDirLocks[cleanDir] = mu
	}
	vaultDirLocksMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// Store implements ports.SecretStore on macOS using Security.framework
// DataProtectionKeychain (purego, CGO_ENABLED=0) to protect a 32-byte master KEK
// (mlocked in RAM and cleared on release) and XChaCha20-Poly1305 per-record
// AEAD envelopes with AAD(ns, id). Unsigned dev binaries hitting -34018
// (errSecMissingEntitlement) fall back strictly to explicit Argon2id passphrase
// derivation; if unavailable, Store fails closed with ErrStorageUnavailable.
type Store struct {
	Dir                string
	PassphraseProvider func() ([]byte, error)
	nativeKEKHook      func(dir string) ([]byte, int32, error)
}

var _ ports.SecretStore = Store{}

type lockedKEK struct {
	buf    []byte
	locked bool
}

func newLockedKEK(src []byte) (*lockedKEK, error) {
	if len(src) < chacha20poly1305.KeySize {
		return nil, ErrStorageUnavailable
	}
	buf := make([]byte, chacha20poly1305.KeySize)
	copy(buf, src[:chacha20poly1305.KeySize])
	locked := unix.Mlock(buf) == nil
	return &lockedKEK{buf: buf, locked: locked}, nil
}

func (k *lockedKEK) Release() {
	if k == nil || len(k.buf) == 0 {
		return
	}
	clear(k.buf)
	if k.locked {
		_ = unix.Munlock(k.buf)
		k.locked = false
	}
}

func validNamespace(ns ports.Namespace) bool {
	switch ns {
	case ports.Management, ports.Inference, ports.Search, ports.FlightDEK, ports.NodeSecret, ports.SubAuth, ports.MCPAuth:
		return true
	default:
		return false
	}
}

func recordAAD(ns ports.Namespace, id string) []byte {
	const tag = "cpa-vault-record-v1"
	out := make([]byte, 0, len(tag)+4+len(ns)+4+len(id))
	out = append(out, tag...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(ns)))
	out = append(out, ns...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(id)))
	out = append(out, id...)
	return out
}

func recordLocation(cleanDir string, ns ports.Namespace, id string) (string, []byte, error) {
	if !validNamespace(ns) || id == "" {
		return "", nil, ErrStorageUnavailable
	}
	sum := sha256.Sum256([]byte(string(ns) + "\x00" + id))
	return filepath.Join(cleanDir, hex.EncodeToString(sum[:])+".bin"), recordAAD(ns, id), nil
}

func checkExistingVaultDir(cleanDir string) error {
	var st unix.Stat_t
	err := unix.Lstat(cleanDir, &st)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return ErrStorageUnavailable
	}
	mode := uint32(st.Mode)
	if (mode & uint32(unix.S_IFMT)) != uint32(unix.S_IFDIR) {
		return ErrStorageUnavailable
	}
	if (mode&0o077) != 0 || (mode&0o700) != 0o700 {
		return ErrStorageUnavailable
	}
	if int(st.Uid) != currentUID() {
		return ErrStorageUnavailable
	}
	return nil
}

func ensureVaultDir(cleanDir string) error {
	if err := checkExistingVaultDir(cleanDir); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(cleanDir, &st); err == nil {
		return nil
	} else if !errors.Is(err, unix.ENOENT) {
		return ErrStorageUnavailable
	}

	parent := filepath.Dir(cleanDir)
	if parent != "" && parent != cleanDir {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return ErrStorageUnavailable
		}
	}
	if err := os.Mkdir(cleanDir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return ErrStorageUnavailable
	}
	return checkExistingVaultDir(cleanDir)
}

func syncDirBestEffort(dir string) {
	if fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0); err == nil {
		_ = unix.Fsync(fd)
		_ = unix.Close(fd)
	}
}

func readRegularPrivateFile(path string, maxBytes int) ([]byte, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, os.ErrNotExist
		}
		return nil, ErrStorageUnavailable
	}
	mode := uint32(st.Mode)
	if (mode & uint32(unix.S_IFMT)) != uint32(unix.S_IFREG) {
		return nil, ErrStorageUnavailable
	}
	perm := mode & 0o777
	if perm&^0o600 != 0 || perm&0o400 == 0 {
		return nil, ErrStorageUnavailable
	}
	if int(st.Uid) != currentUID() {
		return nil, ErrStorageUnavailable
	}

	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, ErrStorageUnavailable
	}
	var fst unix.Stat_t
	if err := unix.Fstat(fd, &fst); err != nil {
		_ = unix.Close(fd)
		return nil, ErrStorageUnavailable
	}
	fmode := uint32(fst.Mode)
	fperm := fmode & 0o777
	if (fmode&uint32(unix.S_IFMT)) != uint32(unix.S_IFREG) ||
		fperm&^0o600 != 0 || fperm&0o400 == 0 ||
		int(fst.Uid) != currentUID() ||
		fst.Dev != st.Dev || fst.Ino != st.Ino {
		_ = unix.Close(fd)
		return nil, ErrStorageUnavailable
	}
	if fst.Size > int64(maxBytes) {
		_ = unix.Close(fd)
		return nil, ErrDecryptFailed
	}

	f := os.NewFile(uintptr(fd), path)
	defer f.Close()

	buf := make([]byte, int(fst.Size)+1)
	var total int
	for total < len(buf) {
		n, rerr := f.Read(buf[total:])
		total += n
		if rerr != nil {
			if total <= maxBytes && errors.Is(rerr, os.ErrClosed) {
				return nil, ErrStorageUnavailable
			}
			break
		}
	}
	if total > maxBytes {
		clear(buf)
		return nil, ErrDecryptFailed
	}
	out := append([]byte(nil), buf[:total]...)
	clear(buf)
	return out, nil
}

func writeRegularPrivateFileAtomic(cleanDir, targetPath string, data []byte) error {
	var st unix.Stat_t
	if err := unix.Lstat(targetPath, &st); err == nil {
		if (uint32(st.Mode) & uint32(unix.S_IFMT)) != uint32(unix.S_IFREG) {
			return ErrStorageUnavailable
		}
	} else if !errors.Is(err, unix.ENOENT) {
		return ErrStorageUnavailable
	}

	f, err := os.CreateTemp(cleanDir, ".pending-*")
	if err != nil {
		return ErrStorageUnavailable
	}
	tmpName := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return ErrStorageUnavailable
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return ErrStorageUnavailable
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return ErrStorageUnavailable
	}
	if err := f.Close(); err != nil {
		return ErrStorageUnavailable
	}

	if err := unix.Lstat(targetPath, &st); err == nil {
		if (uint32(st.Mode) & uint32(unix.S_IFMT)) != uint32(unix.S_IFREG) {
			return ErrStorageUnavailable
		}
	} else if !errors.Is(err, unix.ENOENT) {
		return ErrStorageUnavailable
	}

	if err := os.Rename(tmpName, targetPath); err != nil {
		return ErrStorageUnavailable
	}
	cleanup = false
	syncDirBestEffort(cleanDir)
	return nil
}

func loadOrCreateArgonSalt(cleanDir string) ([]byte, error) {
	unlock := lockVaultDir(cleanDir)
	defer unlock()

	saltPath := filepath.Join(cleanDir, kekSaltFileName)
	existing, err := readRegularPrivateFile(saltPath, 64)
	if err == nil {
		if len(existing) != kekSaltBytes {
			clear(existing)
			return nil, ErrStorageUnavailable
		}
		return existing, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, ErrStorageUnavailable
	}

	salt := make([]byte, kekSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		clear(salt)
		return nil, ErrStorageUnavailable
	}

	f, err := os.CreateTemp(cleanDir, ".salt-*")
	if err != nil {
		clear(salt)
		return nil, ErrStorageUnavailable
	}
	tmpName := f.Name()
	defer os.Remove(tmpName)

	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		clear(salt)
		return nil, ErrStorageUnavailable
	}
	_, werr := f.Write(salt)
	if werr == nil {
		werr = f.Sync()
	}
	cerr := f.Close()
	if werr != nil || cerr != nil {
		clear(salt)
		return nil, ErrStorageUnavailable
	}

	if lerr := os.Link(tmpName, saltPath); lerr != nil {
		clear(salt)
		if errors.Is(lerr, os.ErrExist) {
			won, rerr := readRegularPrivateFile(saltPath, 64)
			if rerr != nil || len(won) != kekSaltBytes {
				clear(won)
				return nil, ErrStorageUnavailable
			}
			return won, nil
		}
		return nil, ErrStorageUnavailable
	}
	syncDirBestEffort(cleanDir)
	return salt, nil
}

func (s Store) resolvePassphrase() ([]byte, bool, error) {
	if s.PassphraseProvider != nil {
		p, err := s.PassphraseProvider()
		if err != nil || len(p) == 0 {
			return nil, true, ErrStorageUnavailable
		}
		return append([]byte(nil), p...), true, nil
	}
	if envPass := os.Getenv("CPA_VAULT_PASSPHRASE"); len(envPass) > 0 {
		return []byte(envPass), true, nil
	}
	return nil, false, nil
}

func (s Store) openKEK() (string, *lockedKEK, error) {
	trimmedDir := strings.TrimSpace(s.Dir)
	if trimmedDir == "" {
		return "", nil, ErrStorageUnavailable
	}
	cleanDir := filepath.Clean(trimmedDir)
	if err := checkExistingVaultDir(cleanDir); err != nil {
		return "", nil, err
	}

	lookupFn := darwinKeychainGetOrCreateKEK
	if s.nativeKEKHook != nil {
		lookupFn = s.nativeKEKHook
	}

	rawKey, status, err := lookupFn(cleanDir)
	if err == nil && status == errSecSuccess {
		defer clear(rawKey)
		if err := ensureVaultDir(cleanDir); err != nil {
			return "", nil, err
		}
		kek, lerr := newLockedKEK(rawKey)
		if lerr != nil {
			return "", nil, ErrStorageUnavailable
		}
		return cleanDir, kek, nil
	}
	clear(rawKey)

	// Explicitly fall back ONLY on errSecMissingEntitlement (-34018) when an
	// explicit master passphrase source is configured.
	if status != errSecMissingEntitlement {
		return "", nil, ErrStorageUnavailable
	}

	pass, hasPass, passErr := s.resolvePassphrase()
	defer clear(pass)
	if passErr != nil || !hasPass || len(pass) == 0 {
		return "", nil, ErrStorageUnavailable
	}

	if err := ensureVaultDir(cleanDir); err != nil {
		return "", nil, err
	}
	salt, serr := loadOrCreateArgonSalt(cleanDir)
	if serr != nil {
		return "", nil, ErrStorageUnavailable
	}
	defer clear(salt)

	derived := argon2.IDKey(pass, salt, argonTime, argonMemoryKiB, argonThreads, argonKeyLen)
	defer clear(derived)

	kek, lerr := newLockedKEK(derived)
	if lerr != nil {
		return "", nil, ErrStorageUnavailable
	}
	return cleanDir, kek, nil
}

func sealVaultRecord(kekBytes, aad, plain []byte) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(kekBytes)
	if err != nil {
		return nil, ErrStorageUnavailable
	}
	out := make([]byte, recordMagicLen+chacha20poly1305.NonceSizeX, recordMagicLen+chacha20poly1305.NonceSizeX+len(plain)+chacha20poly1305.Overhead)
	copy(out[:recordMagicLen], recordMagic)
	nonce := out[recordMagicLen : recordMagicLen+chacha20poly1305.NonceSizeX]
	if _, err := rand.Read(nonce); err != nil {
		return nil, ErrStorageUnavailable
	}
	return aead.Seal(out, nonce, plain, aad), nil
}

func openVaultRecord(kekBytes, aad, raw []byte) ([]byte, error) {
	const minLen = recordMagicLen + chacha20poly1305.NonceSizeX + chacha20poly1305.Overhead + 1
	if len(raw) < minLen || len(raw) > maxCipherBytes {
		return nil, ErrDecryptFailed
	}
	if string(raw[:recordMagicLen]) != recordMagic {
		return nil, ErrDecryptFailed
	}
	aead, err := chacha20poly1305.NewX(kekBytes)
	if err != nil {
		return nil, ErrStorageUnavailable
	}
	nonce := raw[recordMagicLen : recordMagicLen+chacha20poly1305.NonceSizeX]
	ciphertext := raw[recordMagicLen+chacha20poly1305.NonceSizeX:]
	plain, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, ErrDecryptFailed
	}
	if len(plain) == 0 || len(plain) > maxRecord {
		clear(plain)
		return nil, ErrDecryptFailed
	}
	return plain, nil
}

func (s Store) Put(ns ports.Namespace, id string, plain []byte) error {
	if !validNamespace(ns) || id == "" || len(plain) == 0 || len(plain) > maxRecord {
		return ErrStorageUnavailable
	}
	cleanDir, kek, err := s.openKEK()
	if err != nil {
		return err
	}
	defer kek.Release()

	recPath, aad, err := recordLocation(cleanDir, ns, id)
	if err != nil {
		return err
	}
	sealed, err := sealVaultRecord(kek.buf, aad, plain)
	if err != nil {
		return err
	}
	return writeRegularPrivateFileAtomic(cleanDir, recPath, sealed)
}

func (s Store) Get(ns ports.Namespace, id string) ([]byte, error) {
	if !validNamespace(ns) || id == "" {
		return nil, ErrStorageUnavailable
	}
	cleanDir, kek, err := s.openKEK()
	if err != nil {
		return nil, err
	}
	defer kek.Release()

	recPath, aad, err := recordLocation(cleanDir, ns, id)
	if err != nil {
		return nil, err
	}
	raw, err := readRegularPrivateFile(recPath, maxCipherBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if dirErr := checkExistingVaultDir(cleanDir); dirErr != nil {
				return nil, ErrStorageUnavailable
			}
			return nil, ErrNotFound
		}
		if errors.Is(err, ErrDecryptFailed) {
			return nil, ErrDecryptFailed
		}
		return nil, ErrStorageUnavailable
	}
	return openVaultRecord(kek.buf, aad, raw)
}

func (s Store) Delete(ns ports.Namespace, id string) error {
	if !validNamespace(ns) || id == "" {
		return ErrStorageUnavailable
	}
	cleanDir, kek, err := s.openKEK()
	if err != nil {
		return err
	}
	kek.Release()

	recPath, _, err := recordLocation(cleanDir, ns, id)
	if err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(recPath, &st); err != nil {
		if errors.Is(err, unix.ENOENT) {
			if dirErr := checkExistingVaultDir(cleanDir); dirErr != nil {
				return ErrStorageUnavailable
			}
			return ErrNotFound
		}
		return ErrStorageUnavailable
	}
	if (uint32(st.Mode) & uint32(unix.S_IFMT)) != uint32(unix.S_IFREG) {
		return ErrStorageUnavailable
	}
	if err := os.Remove(recPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return ErrStorageUnavailable
	}
	return nil
}

// --- purego CoreFoundation + Security.framework DataProtectionKeychain ---

type darwinSecAPI struct {
	err error

	cfDictCreateMutable func(allocator uintptr, capacity int, keyCallBacks uintptr, valueCallBacks uintptr) uintptr
	cfDictSetValue      func(dict uintptr, key uintptr, value uintptr)
	cfStrCreateBytes    func(alloc uintptr, bytes *byte, numBytes int, encoding uint32, external bool) uintptr
	cfDataCreate        func(alloc uintptr, bytes *byte, length int) uintptr
	cfDataGetLength     func(data uintptr) int
	cfDataGetBytePtr    func(data uintptr) uintptr
	cfRelease           func(cf uintptr)

	dictKeyCallBacks   uintptr
	dictValueCallBacks uintptr
	cfBooleanTrue      uintptr

	secItemCopyMatching func(query uintptr, result *uintptr) int32
	secItemAdd          func(attributes uintptr, result *uintptr) int32

	kSecClass                                     uintptr
	kSecClassGenericPassword                      uintptr
	kSecAttrService                               uintptr
	kSecAttrAccount                               uintptr
	kSecAttrAccessible                            uintptr
	kSecAttrAccessibleWhenUnlockedThisDeviceOnly  uintptr
	kSecUseDataProtectionKeychain                 uintptr
	kSecValueData                                 uintptr
	kSecReturnData                                uintptr
	kSecMatchLimit                                uintptr
	kSecMatchLimitOne                             uintptr
}

func derefGlobalPtr(lib uintptr, name string) (uintptr, bool) {
	sym, err := purego.Dlsym(lib, name)
	if err != nil || sym == 0 {
		return 0, false
	}
	val := **(**uintptr)(unsafe.Pointer(&sym))
	return val, val != 0
}

func bindLibFunc(lib uintptr, fn any, name string) bool {
	sym, err := purego.Dlsym(lib, name)
	if err != nil || sym == 0 {
		return false
	}
	purego.RegisterFunc(fn, sym)
	return true
}

var loadDarwinSecAPI = sync.OnceValue(func() *darwinSecAPI {
	api := &darwinSecAPI{}
	cfLib, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		api.err = ErrStorageUnavailable
		return api
	}
	secLib, err := purego.Dlopen("/System/Library/Frameworks/Security.framework/Security", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		api.err = ErrStorageUnavailable
		return api
	}

	ok := bindLibFunc(cfLib, &api.cfDictCreateMutable, "CFDictionaryCreateMutable") &&
		bindLibFunc(cfLib, &api.cfDictSetValue, "CFDictionarySetValue") &&
		bindLibFunc(cfLib, &api.cfStrCreateBytes, "CFStringCreateWithBytes") &&
		bindLibFunc(cfLib, &api.cfDataCreate, "CFDataCreate") &&
		bindLibFunc(cfLib, &api.cfDataGetLength, "CFDataGetLength") &&
		bindLibFunc(cfLib, &api.cfDataGetBytePtr, "CFDataGetBytePtr") &&
		bindLibFunc(cfLib, &api.cfRelease, "CFRelease") &&
		bindLibFunc(secLib, &api.secItemCopyMatching, "SecItemCopyMatching") &&
		bindLibFunc(secLib, &api.secItemAdd, "SecItemAdd")
	if !ok {
		api.err = ErrStorageUnavailable
		return api
	}

	keyCB, err1 := purego.Dlsym(cfLib, "kCFTypeDictionaryKeyCallBacks")
	valCB, err2 := purego.Dlsym(cfLib, "kCFTypeDictionaryValueCallBacks")
	if err1 != nil || err2 != nil || keyCB == 0 || valCB == 0 {
		api.err = ErrStorageUnavailable
		return api
	}
	api.dictKeyCallBacks = keyCB
	api.dictValueCallBacks = valCB

	var okSym bool
	for _, entry := range []struct {
		dst  *uintptr
		lib  uintptr
		name string
	}{
		{&api.cfBooleanTrue, cfLib, "kCFBooleanTrue"},
		{&api.kSecClass, secLib, "kSecClass"},
		{&api.kSecClassGenericPassword, secLib, "kSecClassGenericPassword"},
		{&api.kSecAttrService, secLib, "kSecAttrService"},
		{&api.kSecAttrAccount, secLib, "kSecAttrAccount"},
		{&api.kSecAttrAccessible, secLib, "kSecAttrAccessible"},
		{&api.kSecAttrAccessibleWhenUnlockedThisDeviceOnly, secLib, "kSecAttrAccessibleWhenUnlockedThisDeviceOnly"},
		{&api.kSecUseDataProtectionKeychain, secLib, "kSecUseDataProtectionKeychain"},
		{&api.kSecValueData, secLib, "kSecValueData"},
		{&api.kSecReturnData, secLib, "kSecReturnData"},
		{&api.kSecMatchLimit, secLib, "kSecMatchLimit"},
		{&api.kSecMatchLimitOne, secLib, "kSecMatchLimitOne"},
	} {
		*entry.dst, okSym = derefGlobalPtr(entry.lib, entry.name)
		if !okSym {
			api.err = ErrStorageUnavailable
			return api
		}
	}
	return api
})

func (api *darwinSecAPI) newCFString(s string) uintptr {
	b := []byte(s)
	var ptr *byte
	if len(b) > 0 {
		ptr = &b[0]
	}
	ref := api.cfStrCreateBytes(0, ptr, len(b), cfStringEncodingUTF8, false)
	runtime.KeepAlive(b)
	return ref
}

func (api *darwinSecAPI) newCFData(b []byte) uintptr {
	var ptr *byte
	if len(b) > 0 {
		ptr = &b[0]
	}
	ref := api.cfDataCreate(0, ptr, len(b))
	runtime.KeepAlive(b)
	return ref
}

func (api *darwinSecAPI) copyCFDataBytes(dataRef uintptr) ([]byte, bool) {
	if dataRef == 0 {
		return nil, false
	}
	n := api.cfDataGetLength(dataRef)
	if n != chacha20poly1305.KeySize {
		return nil, false
	}
	rawPtr := api.cfDataGetBytePtr(dataRef)
	if rawPtr == 0 {
		return nil, false
	}
	base := *(*unsafe.Pointer)(unsafe.Pointer(&rawPtr))
	out := make([]byte, n)
	copy(out, unsafe.Slice((*byte)(base), n))
	return out, true
}

func darwinAccountForDir(cleanDir string) string {
	sum := sha256.Sum256([]byte(cleanDir))
	return "vault-" + hex.EncodeToString(sum[:16])
}

func darwinKeychainLookupOnce(api *darwinSecAPI, cfService, cfAccount uintptr) ([]byte, int32, error) {
	q := api.cfDictCreateMutable(0, 6, api.dictKeyCallBacks, api.dictValueCallBacks)
	if q == 0 {
		return nil, -1, ErrStorageUnavailable
	}
	defer api.cfRelease(q)

	api.cfDictSetValue(q, api.kSecClass, api.kSecClassGenericPassword)
	api.cfDictSetValue(q, api.kSecAttrService, cfService)
	api.cfDictSetValue(q, api.kSecAttrAccount, cfAccount)
	api.cfDictSetValue(q, api.kSecUseDataProtectionKeychain, api.cfBooleanTrue)
	api.cfDictSetValue(q, api.kSecReturnData, api.cfBooleanTrue)
	api.cfDictSetValue(q, api.kSecMatchLimit, api.kSecMatchLimitOne)

	var result uintptr
	status := api.secItemCopyMatching(q, &result)
	if status != errSecSuccess {
		if result != 0 {
			api.cfRelease(result)
		}
		return nil, status, ErrStorageUnavailable
	}
	defer func() {
		if result != 0 {
			api.cfRelease(result)
		}
	}()
	keyBytes, ok := api.copyCFDataBytes(result)
	if !ok {
		return nil, -1, ErrStorageUnavailable
	}
	return keyBytes, errSecSuccess, nil
}

func darwinKeychainGetOrCreateKEK(cleanDir string) ([]byte, int32, error) {
	api := loadDarwinSecAPI()
	if api.err != nil {
		return nil, -1, ErrStorageUnavailable
	}

	unlock := lockVaultDir(cleanDir)
	defer unlock()

	cfService := api.newCFString(darwinKeychainService)
	if cfService == 0 {
		return nil, -1, ErrStorageUnavailable
	}
	defer api.cfRelease(cfService)

	cfAccount := api.newCFString(darwinAccountForDir(cleanDir))
	if cfAccount == 0 {
		return nil, -1, ErrStorageUnavailable
	}
	defer api.cfRelease(cfAccount)

	existing, status, err := darwinKeychainLookupOnce(api, cfService, cfAccount)
	if err == nil && status == errSecSuccess {
		return existing, errSecSuccess, nil
	}
	if status != errSecItemNotFound {
		return nil, status, ErrStorageUnavailable
	}

	newKey := make([]byte, chacha20poly1305.KeySize)
	if _, rerr := rand.Read(newKey); rerr != nil {
		clear(newKey)
		return nil, -1, ErrStorageUnavailable
	}

	cfKeyData := api.newCFData(newKey)
	if cfKeyData == 0 {
		clear(newKey)
		return nil, -1, ErrStorageUnavailable
	}
	defer api.cfRelease(cfKeyData)

	addDict := api.cfDictCreateMutable(0, 6, api.dictKeyCallBacks, api.dictValueCallBacks)
	if addDict == 0 {
		clear(newKey)
		return nil, -1, ErrStorageUnavailable
	}
	defer api.cfRelease(addDict)

	api.cfDictSetValue(addDict, api.kSecClass, api.kSecClassGenericPassword)
	api.cfDictSetValue(addDict, api.kSecAttrService, cfService)
	api.cfDictSetValue(addDict, api.kSecAttrAccount, cfAccount)
	api.cfDictSetValue(addDict, api.kSecUseDataProtectionKeychain, api.cfBooleanTrue)
	api.cfDictSetValue(addDict, api.kSecAttrAccessible, api.kSecAttrAccessibleWhenUnlockedThisDeviceOnly)
	api.cfDictSetValue(addDict, api.kSecValueData, cfKeyData)

	addStatus := api.secItemAdd(addDict, nil)
	if addStatus == errSecSuccess {
		return newKey, errSecSuccess, nil
	}
	clear(newKey)
	if addStatus == errSecDuplicateItem {
		return darwinKeychainLookupOnce(api, cfService, cfAccount)
	}
	return nil, addStatus, ErrStorageUnavailable
}
