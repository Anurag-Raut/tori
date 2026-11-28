// Package vault encrypts the logins Tori saves. Each file is sealed with
// AES-256-GCM under one master key that lives in the OS keyring, or, when no
// keyring is usable, in a 0600 key file next to the saved accounts.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zalando/go-keyring"

	"github.com/Anurag-Raut/tori/internal/store"
)

const (
	// Magic starts every sealed file. The digit is the format version.
	Magic = "TORI1"

	KeyringService = "tori"
	KeyringUser    = "vault-key"

	keyFileName    = "vault.key"
	markerFileName = "vault.json"

	backendKeyring = "keyring"
	backendFile    = "file"

	nonceSize = 12
	keySize   = 32
)

var (
	// ErrDecrypt means a sealed file didn't open: wrong key, or the file was changed.
	ErrDecrypt = errors.New("can't decrypt")
	// ErrKey means the master key isn't available.
	ErrKey = errors.New("saved-login key unavailable")
)

// Keyring is the part of the OS keyring the vault needs.
type Keyring interface {
	Get(service, user string) (string, error)
	Set(service, user, secret string) error
}

// Vault seals and opens saved logins.
type Vault struct {
	root string
	kr   Keyring
	warn func(string)

	mu  sync.Mutex
	key []byte
}

// New returns a vault that keeps its marker and fallback key under root. kr may
// be nil when no keyring exists. warn receives the one-per-run key file notice.
func New(root string, kr Keyring, warn func(string)) *Vault {
	return &Vault{root: root, kr: kr, warn: warn}
}

type marker struct {
	Version int    `json:"version"`
	Backend string `json:"backend"`
}

// IsSealed reports whether data is a sealed file rather than a legacy plain one.
func IsSealed(data []byte) bool {
	return len(data) >= len(Magic) && string(data[:len(Magic)]) == Magic
}

// Seal encrypts plain. name is the file's logical name; it is bound to the
// ciphertext so a sealed file can't be swapped for another kind of file.
func (v *Vault) Seal(name string, plain []byte) ([]byte, error) {
	key, err := v.loadKey()
	if err != nil {
		return nil, err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(Magic)+nonceSize+len(plain)+gcm.Overhead())
	out = append(out, Magic...)
	out = append(out, nonce...)
	return gcm.Seal(out, nonce, plain, []byte(name)), nil
}

// Open decrypts a sealed file. A wrong key, a changed file or a different
// logical name gives ErrDecrypt.
func (v *Vault) Open(name string, sealed []byte) ([]byte, error) {
	if !IsSealed(sealed) || len(sealed) < len(Magic)+nonceSize+16 {
		return nil, ErrDecrypt
	}
	key, err := v.loadKey()
	if err != nil {
		return nil, err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	body := sealed[len(Magic):]
	plain, err := gcm.Open(nil, body[:nonceSize], body[nonceSize:], []byte(name))
	if err != nil {
		return nil, ErrDecrypt
	}
	return plain, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (v *Vault) keyFile() string    { return filepath.Join(v.root, keyFileName) }
func (v *Vault) markerFile() string { return filepath.Join(v.root, markerFileName) }

func keyErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrKey, fmt.Sprintf(format, args...))
}

func decodeKey(s string) ([]byte, bool) {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(k) != keySize {
		return nil, false
	}
	return k, true
}

func (v *Vault) writeMarker(backend string) {
	_ = store.WriteJSONAtomic(v.markerFile(), marker{Version: 1, Backend: backend}, 0o600, false)
}

// warned remembers which roots already printed the key file notice this run.
var warned sync.Map

// WithWarn returns a Vault sharing the same root and keyring with a different
// warning callback. It returns nil if v is nil.
func (v *Vault) WithWarn(warn func(string)) *Vault {
	if v == nil {
		return nil
	}
	v.mu.Lock()
	key := v.key
	v.mu.Unlock()
	return &Vault{root: v.root, kr: v.kr, warn: warn, key: key}
}

func (v *Vault) noticeFileKey() {
	if v.warn == nil {
		return
	}
	if _, dup := warned.LoadOrStore(v.root, true); dup {
		return
	}
	v.warn("No system keyring found; saved logins are encrypted with a key in " + displayPath(v.keyFile()) + ".")
}

func displayPath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, err := filepath.Rel(home, p); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return p
}

func (v *Vault) loadKey() ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.key != nil {
		return v.key, nil
	}
	key, err := v.resolveKey()
	if err != nil {
		return nil, err
	}
	v.key = key
	return key, nil
}

func (v *Vault) resolveKey() ([]byte, error) {
	var m marker
	haveMarker := store.ReadJSON(v.markerFile(), &m) && (m.Backend == backendKeyring || m.Backend == backendFile)
	if !haveMarker {
		if _, err := os.Stat(v.markerFile()); err == nil {
			return nil, keyErr("the vault marker %s is damaged or unsupported; Tori won't create a new key, because the saved logins would stop opening", displayPath(v.markerFile()))
		}
	}

	if haveMarker && m.Backend == backendKeyring {
		if v.kr == nil {
			return nil, keyErr("the key for your saved logins is in the system keyring, which isn't available here. Tori won't create a new key, because the saved logins would stop opening")
		}
		secret, err := v.kr.Get(KeyringService, KeyringUser)
		if err != nil {
			return nil, keyErr("the key for your saved logins is in the system keyring, but the keyring can't be read now. Unlock it and try again; Tori won't create a new key, because the saved logins would stop opening")
		}
		key, ok := decodeKey(secret)
		if !ok {
			return nil, keyErr("the key in the system keyring is damaged")
		}
		return key, nil
	}
	if haveMarker && m.Backend == backendFile {
		return v.readKeyFile(true)
	}

	// No marker: a new vault, or one whose marker was lost.
	if _, err := os.Stat(v.keyFile()); err == nil {
		key, err := v.readKeyFile(true)
		if err == nil {
			v.writeMarker(backendFile)
		}
		return key, err
	}
	if v.kr != nil {
		secret, err := v.kr.Get(KeyringService, KeyringUser)
		switch {
		case err == nil:
			if key, ok := decodeKey(secret); ok {
				v.writeMarker(backendKeyring)
				return key, nil
			}
			return nil, keyErr("the key in the system keyring is damaged")
		case errors.Is(err, keyring.ErrNotFound):
			key, gerr := newKey()
			if gerr != nil {
				return nil, gerr
			}
			if v.kr.Set(KeyringService, KeyringUser, base64.StdEncoding.EncodeToString(key)) == nil {
				v.writeMarker(backendKeyring)
				return key, nil
			}
		}
	}
	key, err := newKey()
	if err != nil {
		return nil, err
	}
	if err := store.WriteBytesAtomic(v.keyFile(), []byte(base64.StdEncoding.EncodeToString(key)+"\n"), 0o600, false); err != nil {
		return nil, keyErr("can't write the key file: %v", err)
	}
	v.writeMarker(backendFile)
	v.noticeFileKey()
	return key, nil
}

func (v *Vault) readKeyFile(notice bool) ([]byte, error) {
	raw, err := os.ReadFile(v.keyFile())
	if err != nil {
		return nil, keyErr("the key file %s is missing, so the saved logins can't be opened", displayPath(v.keyFile()))
	}
	key, ok := decodeKey(string(raw))
	if !ok {
		return nil, keyErr("the key file %s is damaged", displayPath(v.keyFile()))
	}
	if notice {
		v.noticeFileKey()
	}
	return key, nil
}

func newKey() ([]byte, error) {
	k := make([]byte, keySize)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	return k, nil
}
