package vault

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zalando/go-keyring"
)

type fakeKeyring struct {
	mu     sync.Mutex
	items  map[string]string
	getErr error
	setErr error
}

func newFake() *fakeKeyring { return &fakeKeyring{items: map[string]string{}} }

func (k *fakeKeyring) Get(service, user string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.getErr != nil {
		return "", k.getErr
	}
	v, ok := k.items[service+"/"+user]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}

func (k *fakeKeyring) Set(service, user, secret string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.setErr != nil {
		return k.setErr
	}
	k.items[service+"/"+user] = secret
	return nil
}

func TestRoundTripAndFormat(t *testing.T) {
	v := New(t.TempDir(), newFake(), nil)
	plain := []byte(`{"refresh_token":"super-secret"}` + "\n")
	a, err := v.Seal("codex/auth.json", plain)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := v.Seal("codex/auth.json", plain)
	if !IsSealed(a) || !bytes.HasPrefix(a, []byte("TORI1")) || bytes.Contains(a, []byte("super-secret")) {
		t.Fatalf("not sealed: %q", a)
	}
	if bytes.Equal(a, b) {
		t.Fatal("two seals of the same text must differ (random nonce)")
	}
	got, err := v.Open("codex/auth.json", a)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("open: %q %v", got, err)
	}
	if IsSealed(plain) {
		t.Fatal("plain JSON must not look sealed")
	}
}

func TestTamperAndWrongName(t *testing.T) {
	v := New(t.TempDir(), newFake(), nil)
	sealed, _ := v.Seal("claude/oauth.json", []byte("secret"))
	if _, err := v.Open("codex/auth.json", sealed); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("a blob swapped to another file opened: %v", err)
	}
	for _, i := range []int{len(Magic), len(Magic) + nonceSize, len(sealed) - 1} {
		bad := append([]byte(nil), sealed...)
		bad[i] ^= 1
		if _, err := v.Open("claude/oauth.json", bad); !errors.Is(err, ErrDecrypt) {
			t.Fatalf("tampered byte %d opened: %v", i, err)
		}
	}
	if _, err := v.Open("claude/oauth.json", sealed[:10]); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("truncated blob: %v", err)
	}
	if _, err := v.Open("claude/oauth.json", []byte("{}")); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("plain blob: %v", err)
	}
}

func TestWrongKey(t *testing.T) {
	v1 := New(t.TempDir(), newFake(), nil)
	v2 := New(t.TempDir(), newFake(), nil)
	sealed, _ := v1.Seal("x/y", []byte("secret"))
	if _, err := v2.Open("x/y", sealed); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("a different key opened the blob: %v", err)
	}
}

func TestKeyringBackend(t *testing.T) {
	root := t.TempDir()
	kr := newFake()
	var warns []string
	v := New(root, kr, func(m string) { warns = append(warns, m) })
	sealed, err := v.Seal("n", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	stored := kr.items[KeyringService+"/"+KeyringUser]
	raw, err := base64.StdEncoding.DecodeString(stored)
	if err != nil || len(raw) != 32 {
		t.Fatalf("the keyring must hold 32 random bytes in base64, got %d (%v)", len(raw), err)
	}
	if _, err := os.Stat(filepath.Join(root, "vault.key")); err == nil {
		t.Fatal("no key file expected with a working keyring")
	}
	marker, _ := os.ReadFile(filepath.Join(root, "vault.json"))
	if !strings.Contains(string(marker), `"keyring"`) || strings.Contains(string(marker), stored) {
		t.Fatalf("marker = %s", marker)
	}
	if len(warns) != 0 {
		t.Fatalf("warnings = %v", warns)
	}
	// A new run finds the same key.
	v2 := New(root, kr, nil)
	if got, err := v2.Open("n", sealed); err != nil || string(got) != "secret" {
		t.Fatalf("second run: %q %v", got, err)
	}
}

func TestFileKeyFallbackWarnsOnce(t *testing.T) {
	for name, kr := range map[string]Keyring{
		"no keyring":        nil,
		"unreachable":       &fakeKeyring{items: map[string]string{}, getErr: errors.New("no secret service")},
		"cannot be written": &fakeKeyring{items: map[string]string{}, setErr: errors.New("locked")},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			var warns []string
			warn := func(m string) { warns = append(warns, m) }
			v := New(root, kr, warn)
			sealed, err := v.Seal("n", []byte("secret"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := v.Seal("n2", []byte("x")); err != nil {
				t.Fatal(err)
			}
			if len(warns) != 1 || !strings.HasPrefix(warns[0], "No system keyring found; saved logins are encrypted with a key in ") || !strings.HasSuffix(warns[0], "vault.key.") {
				t.Fatalf("warnings = %q", warns)
			}
			if strings.Contains(warns[0], base64.StdEncoding.EncodeToString([]byte("x"))) {
				t.Fatal("warning leaked something")
			}
			st, err := os.Stat(filepath.Join(root, "vault.key"))
			if err != nil {
				t.Fatal(err)
			}
			if st.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
				t.Fatalf("key file mode = %v", st.Mode().Perm())
			}
			// Another run with the same root opens it, without making a new key.
			v2 := New(root, kr, nil)
			if got, err := v2.Open("n", sealed); err != nil || string(got) != "secret" {
				t.Fatalf("second run: %q %v", got, err)
			}
		})
	}
}

func TestVanishedKeyringIsRefusedNotReplaced(t *testing.T) {
	root := t.TempDir()
	kr := newFake()
	v := New(root, kr, nil)
	sealed, err := v.Seal("n", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	for name, gone := range map[string]Keyring{
		"no keyring":  nil,
		"unreachable": &fakeKeyring{items: map[string]string{}, getErr: errors.New("dbus: no session bus")},
		"entry lost":  newFake(),
	} {
		t.Run(name, func(t *testing.T) {
			v2 := New(root, gone, func(string) { t.Error("must not warn about a file key") })
			if _, err := v2.Open("n", sealed); !errors.Is(err, ErrKey) {
				t.Fatalf("open: %v", err)
			}
			if _, err := v2.Seal("n", []byte("new")); !errors.Is(err, ErrKey) {
				t.Fatalf("seal: %v", err)
			}
			if _, err := os.Stat(filepath.Join(root, "vault.key")); err == nil {
				t.Fatal("a file key was created behind the user's back")
			}
		})
	}
	// The keyring coming back restores access.
	if got, err := New(root, kr, nil).Open("n", sealed); err != nil || string(got) != "secret" {
		t.Fatalf("after the keyring came back: %q %v", got, err)
	}
}

func TestFileKeyMissingIsRefused(t *testing.T) {
	root := t.TempDir()
	v := New(root, nil, func(string) {})
	sealed, _ := v.Seal("n", []byte("secret"))
	if err := os.Remove(filepath.Join(root, "vault.key")); err != nil {
		t.Fatal(err)
	}
	// A working keyring must not take over a vault whose key file went missing.
	v2 := New(root, newFake(), nil)
	if _, err := v2.Open("n", sealed); !errors.Is(err, ErrKey) {
		t.Fatalf("open: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "vault.key")); err == nil {
		t.Fatal("a key file appeared")
	}
}

func TestKeyNeverInErrors(t *testing.T) {
	root := t.TempDir()
	kr := newFake()
	v := New(root, kr, nil)
	_, _ = v.Seal("n", []byte("x"))
	key := kr.items[KeyringService+"/"+KeyringUser]
	_, err := New(root, &fakeKeyring{items: map[string]string{KeyringService + "/" + KeyringUser: key[:10]}}, nil).Seal("n", []byte("x"))
	if err == nil || strings.Contains(err.Error(), key[:10]) {
		t.Fatalf("err = %v", err)
	}
}

func TestCorruptMarkerIsRefused(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "vault.json"), []byte(`{"version":1,"backend":"unknown"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	v := New(root, newFake(), nil)
	if _, err := v.Seal("n", []byte("x")); !errors.Is(err, ErrKey) {
		t.Fatalf("expected ErrKey for unknown marker, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "vault.key")); err == nil {
		t.Fatal("corrupt marker must not create a key file")
	}
}

func TestNilWarnDoesNotSuppressLaterWarning(t *testing.T) {
	root := t.TempDir()
	if _, err := New(root, nil, nil).Seal("n", []byte("x")); err != nil {
		t.Fatal(err)
	}
	var warns []string
	if _, err := New(root, nil, func(m string) { warns = append(warns, m) }).Seal("n", []byte("y")); err != nil {
		t.Fatal(err)
	}
	if len(warns) != 1 {
		t.Fatalf("expected 1 warning after nil-warn run, got %q", warns)
	}
}

