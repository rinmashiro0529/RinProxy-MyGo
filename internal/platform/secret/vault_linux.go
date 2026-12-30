//go:build linux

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

	kekSaltFileName   = "kek.salt"
	kekSaltBytes      = 16
	maxKeyFileReadCap = 4096
	minKeyDistinct    = 6

	argonTime      = uint32(3)
	argonMemoryKiB = uint32(64 * 1024)
	argonThreads   = uint8(4)
	argonKeyLen    = uint32(chacha20poly1305.KeySize)

	linuxSecretServiceName = "com.cpaquota.vault.kek"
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

// Store implements ports.SecretStore on Linux / Server using XChaCha20-Poly1305
// AEAD envelopes (AAD(ns, id), 0700 dir / 0600 atomic write + O_NOFOLLOW/Lstat
// symlink rejection) backed by a 32-byte mlocked KEK resolved strictly in priority:
//  1. CPA_VAULT_KEY_FILE (regular non-symlink file, current UID, 0400/0600, >= 32 high-entropy bytes)
//  2. Argon2id (t=3, m=64*1024 KiB, p=4, keyLen=32) from explicit passphrase + 0600 kek.salt
//  3. purego libsecret-1.so.0 (secret_password_lookup_sync / secret_password_store_sync)
//
// When no valid KEK source is configured or file permissions/symlinks violate policy,
// Store strictly fails closed returning ports.ErrStorageUnavailable.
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
	if (mode&0o7000) != 0 || perm&^0o600 != 0 || perm&0o400 == 0 {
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
		(fmode&0o7000) != 0 || fperm&^0o600 != 0 || fperm&0o400 == 0 ||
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

func hasSufficientKeyEntropy(raw []byte) bool {
	if len(raw) < chacha20poly1305.KeySize {
		return false
	}
	var seen [256]bool
	distinct := 0
	for _, b := range raw {
		if !seen[b] {
			seen[b] = true
			distinct++
			if distinct >= minKeyDistinct {
				return true
			}
		}
	}
	return false
}

func loadKeyFileKEK(path string) (*lockedKEK, error) {
	if strings.TrimSpace(path) == "" {
		return nil, ErrStorageUnavailable
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, ErrStorageUnavailable
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, ErrStorageUnavailable
	}
	if fi.Mode().Perm()&^0o600 != 0 || fi.Mode().Perm()&0o400 == 0 {
		return nil, ErrStorageUnavailable
	}

	raw, err := readRegularPrivateFile(path, maxKeyFileReadCap)
	if err != nil {
		return nil, ErrStorageUnavailable
	}
	defer clear(raw)

	if len(raw) < chacha20poly1305.KeySize || !hasSufficientKeyEntropy(raw) {
		return nil, ErrStorageUnavailable
	}
	if len(raw) == chacha20poly1305.KeySize {
		return newLockedKEK(raw)
	}
	sum := sha256.Sum256(raw)
	defer clear(sum[:])
	return newLockedKEK(sum[:])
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

	// Priority 1: CPA_VAULT_KEY_FILE (must strictly pass mode/UID/non-symlink/entropy checks; never skip on invalid file).
	if keyFile, exists := os.LookupEnv("CPA_VAULT_KEY_FILE"); exists && keyFile != "" {
		kek, err := loadKeyFileKEK(keyFile)
		if err != nil {
			return "", nil, ErrStorageUnavailable
		}
		if err := ensureVaultDir(cleanDir); err != nil {
			kek.Release()
			return "", nil, err
		}
		return cleanDir, kek, nil
	}

	// Priority 2: Argon2id (t=3, m=64*1024 KiB, p=4, keyLen=32) from explicit passphrase + 0600 kek.salt.
	pass, hasPass, passErr := s.resolvePassphrase()
	defer clear(pass)
	if hasPass {
		if passErr != nil || len(pass) == 0 {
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

	// Priority 3: purego libsecret-1.so.0 over D-Bus Secret Service.
	lookupFn := linuxLibsecretGetOrCreateKEK
	if s.nativeKEKHook != nil {
		lookupFn = s.nativeKEKHook
	}
	rawKey, status, err := lookupFn(cleanDir)
	defer clear(rawKey)
	if err != nil || status != 0 || len(rawKey) < chacha20poly1305.KeySize {
		return "", nil, ErrStorageUnavailable
	}
	if err := ensureVaultDir(cleanDir); err != nil {
		return "", nil, err
	}
	kek, lerr := newLockedKEK(rawKey)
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

// --- purego libsecret-1.so.0 D-Bus Secret Service integration ---

type linuxSecretAPI struct {
	err error

	busGetSync func(busType int32, cancellable uintptr, gerr *uintptr) uintptr

	hashTableNewFull func(hash, equal, keyDestroy, valueDestroy uintptr) uintptr
	hashTableInsert  func(table, key, value uintptr) bool
	hashTableUnref   func(table uintptr)
	strdup           func(s *byte) uintptr
	errorFree        func(e uintptr)

	strHashSym  uintptr
	strEqualSym uintptr
	freeSym     uintptr

	schemaNewv   func(name *byte, flags int32, attributes uintptr) uintptr
	passwordFree func(password uintptr)
	lookupSync   func(schema uintptr, cancellable uintptr, gerr *uintptr, k1, v1, k2, v2 *byte, end uintptr) uintptr
	storeSync    func(schema uintptr, collection, label, password *byte, cancellable uintptr, gerr *uintptr, k1, v1, k2, v2 *byte, end uintptr) bool

	schema uintptr
	busMu  sync.Mutex
	bus    uintptr
}

func cStringBytes(s string) []byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return b
}

func bindLinuxFunc(lib uintptr, fn any, name string) bool {
	sym, err := purego.Dlsym(lib, name)
	if err != nil || sym == 0 {
		return false
	}
	purego.RegisterFunc(fn, sym)
	return true
}

var loadLinuxSecretAPI = sync.OnceValue(func() *linuxSecretAPI {
	api := &linuxSecretAPI{}
	glib, err := purego.Dlopen("libglib-2.0.so.0", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		api.err = ErrStorageUnavailable
		return api
	}
	gio, err := purego.Dlopen("libgio-2.0.so.0", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		api.err = ErrStorageUnavailable
		return api
	}
	libsec, err := purego.Dlopen("libsecret-1.so.0", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		api.err = ErrStorageUnavailable
		return api
	}

	ok := bindLinuxFunc(gio, &api.busGetSync, "g_bus_get_sync") &&
		bindLinuxFunc(glib, &api.hashTableNewFull, "g_hash_table_new_full") &&
		bindLinuxFunc(glib, &api.hashTableInsert, "g_hash_table_insert") &&
		bindLinuxFunc(glib, &api.hashTableUnref, "g_hash_table_unref") &&
		bindLinuxFunc(glib, &api.strdup, "g_strdup") &&
		bindLinuxFunc(glib, &api.errorFree, "g_error_free") &&
		bindLinuxFunc(libsec, &api.schemaNewv, "secret_schema_newv") &&
		bindLinuxFunc(libsec, &api.passwordFree, "secret_password_free") &&
		bindLinuxFunc(libsec, &api.lookupSync, "secret_password_lookup_sync") &&
		bindLinuxFunc(libsec, &api.storeSync, "secret_password_store_sync")
	if !ok {
		api.err = ErrStorageUnavailable
		return api
	}

	var err1, err2, err3 error
	api.strHashSym, err1 = purego.Dlsym(glib, "g_str_hash")
	api.strEqualSym, err2 = purego.Dlsym(glib, "g_str_equal")
	api.freeSym, err3 = purego.Dlsym(glib, "g_free")
	if err1 != nil || err2 != nil || err3 != nil || api.strHashSym == 0 || api.strEqualSym == 0 || api.freeSym == 0 {
		api.err = ErrStorageUnavailable
		return api
	}

	kSvc := cStringBytes("service")
	kAcc := cStringBytes("account")
	schemaName := cStringBytes("org.freedesktop.Secret.Generic")

	types := api.hashTableNewFull(api.strHashSym, api.strEqualSym, api.freeSym, 0)
	if types == 0 {
		api.err = ErrStorageUnavailable
		return api
	}
	api.hashTableInsert(types, api.strdup(&kSvc[0]), 0) // SECRET_SCHEMA_ATTRIBUTE_STRING = 0
	api.hashTableInsert(types, api.strdup(&kAcc[0]), 0)
	api.schema = api.schemaNewv(&schemaName[0], 0, types) // SECRET_SCHEMA_NONE = 0
	api.hashTableUnref(types)
	runtime.KeepAlive(kSvc)
	runtime.KeepAlive(kAcc)
	runtime.KeepAlive(schemaName)

	if api.schema == 0 {
		api.err = ErrStorageUnavailable
	}
	return api
})

func (api *linuxSecretAPI) ensureSessionBus() error {
	if api.err != nil {
		return ErrStorageUnavailable
	}
	if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
		return ErrStorageUnavailable
	}
	api.busMu.Lock()
	defer api.busMu.Unlock()
	if api.bus != 0 {
		return nil
	}
	var gerr uintptr
	const gBusTypeSession = 2
	bus := api.busGetSync(gBusTypeSession, 0, &gerr)
	if gerr != 0 {
		api.errorFree(gerr)
		return ErrStorageUnavailable
	}
	if bus == 0 {
		return ErrStorageUnavailable
	}
	api.bus = bus
	return nil
}

func takeAndWipeSecretHexCString(api *linuxSecretAPI, ptr uintptr) ([]byte, bool) {
	if ptr == 0 {
		return nil, false
	}
	defer api.passwordFree(ptr)

	base := *(*unsafe.Pointer)(unsafe.Pointer(&ptr))
	const maxHexLen = chacha20poly1305.KeySize * 2
	var n int
	for n <= maxHexLen {
		if *(*byte)(unsafe.Add(base, n)) == 0 {
			break
		}
		n++
	}
	cSlice := unsafe.Slice((*byte)(base), n)
	defer clear(cSlice)

	if n != maxHexLen {
		return nil, false
	}
	decoded := make([]byte, chacha20poly1305.KeySize)
	dn, err := hex.Decode(decoded, cSlice)
	if err != nil || dn != chacha20poly1305.KeySize {
		clear(decoded)
		return nil, false
	}
	return decoded, true
}

func linuxAccountForDir(cleanDir string) string {
	sum := sha256.Sum256([]byte(cleanDir))
	return "vault-" + hex.EncodeToString(sum[:16])
}

func linuxLibsecretGetOrCreateKEK(cleanDir string) ([]byte, int32, error) {
	if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
		return nil, -1, ErrStorageUnavailable
	}
	api := loadLinuxSecretAPI()
	if err := api.ensureSessionBus(); err != nil {
		return nil, -1, ErrStorageUnavailable
	}

	unlock := lockVaultDir(cleanDir)
	defer unlock()

	kSvc := cStringBytes("service")
	vSvc := cStringBytes(linuxSecretServiceName)
	kAcc := cStringBytes("account")
	account := linuxAccountForDir(cleanDir)
	vAcc := cStringBytes(account)

	var gerr uintptr
	pwPtr := api.lookupSync(api.schema, 0, &gerr, &kSvc[0], &vSvc[0], &kAcc[0], &vAcc[0], 0)
	runtime.KeepAlive(kSvc)
	runtime.KeepAlive(vSvc)
	runtime.KeepAlive(kAcc)
	runtime.KeepAlive(vAcc)

	if gerr != 0 {
		api.errorFree(gerr)
		if pwPtr != 0 {
			api.passwordFree(pwPtr)
		}
		return nil, -1, ErrStorageUnavailable
	}
	if pwPtr != 0 {
		keyBytes, ok := takeAndWipeSecretHexCString(api, pwPtr)
		if !ok {
			return nil, -1, ErrStorageUnavailable
		}
		return keyBytes, 0, nil
	}

	newKey := make([]byte, chacha20poly1305.KeySize)
	if _, rerr := rand.Read(newKey); rerr != nil {
		clear(newKey)
		return nil, -1, ErrStorageUnavailable
	}

	hexBuf := make([]byte, chacha20poly1305.KeySize*2+1)
	hex.Encode(hexBuf[:chacha20poly1305.KeySize*2], newKey)
	defer clear(hexBuf)

	label := cStringBytes("CPA Quota Vault KEK (" + account + ")")
	var storeErr uintptr
	stored := api.storeSync(
		api.schema,
		nil, // default persistent Secret Service collection
		&label[0],
		&hexBuf[0],
		0,
		&storeErr,
		&kSvc[0], &vSvc[0],
		&kAcc[0], &vAcc[0],
		0,
	)
	runtime.KeepAlive(label)
	runtime.KeepAlive(hexBuf)
	runtime.KeepAlive(kSvc)
	runtime.KeepAlive(vSvc)
	runtime.KeepAlive(kAcc)
	runtime.KeepAlive(vAcc)

	if storeErr != 0 {
		api.errorFree(storeErr)
		clear(newKey)
		return nil, -1, ErrStorageUnavailable
	}
	if !stored {
		clear(newKey)
		return nil, -1, ErrStorageUnavailable
	}
	return newKey, 0, nil
}
