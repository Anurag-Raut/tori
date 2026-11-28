package provider

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anurag-Raut/tori/internal/store"
	"github.com/Anurag-Raut/tori/internal/vault"
)

// assertNoPlaintext fails if any file under root contains any of secrets.
func assertNoPlaintext(t *testing.T, root string, secrets ...string) {
	t.Helper()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, _ := os.ReadFile(p)
		for _, s := range secrets {
			if bytes.Contains(raw, []byte(s)) {
				t.Errorf("%s holds the plain text %q", p, s)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func seedPlainSlots(t *testing.T, env *Env) {
	t.Helper()
	for _, w := range []struct {
		dir  string
		file string
		v    map[string]any
	}{
		{store.SlotDir(env.Root, "claude", 1), "oauth.json", map[string]any{"accessToken": "at-plain-c", "refreshToken": "rt-plain-c"}},
		{store.SlotDir(env.Root, "claude", 1), "oauth.json.bak", map[string]any{"refreshToken": "rt-plain-bak"}},
		{store.SlotDir(env.Root, "codex", 1), "auth.json", map[string]any{"tokens": map[string]any{"access_token": "at-plain-x", "refresh_token": "rt-plain-x"}}},
		{store.SlotDir(env.Root, "antigravity", 1), agyAccountFile, map[string]any{}},
		{filepath.Join(store.SlotDir(env.Root, "antigravity", 1), "logins"), "agy.enc", map[string]any{"token": map[string]any{"refresh_token": "rt-plain-agy"}, "id_token_email": "agy@example.com"}},
		{filepath.Join(store.SlotDir(env.Root, "antigravity", 1), "logins"), "t3-0123456789abcdef.enc", map[string]any{"refresh_token": "rt-plain-t3", "token_uri": "https://oauth2.googleapis.com/token"}},
	} {
		if err := store.WriteJSONAtomic(filepath.Join(w.dir, w.file), w.v, 0o600, false); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMigrateSecretsSealsAllProviderSlots(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	env.Keyring = newMemKeyring()
	seedPlainSlots(t, env)

	n, err := MigrateSecrets(env)
	if err != nil || n != 5 {
		t.Fatalf("migrated %d files: %v", n, err)
	}
	// The plain copies are gone across Claude, Codex, and Antigravity.
	assertNoPlaintext(t, env.Root, "at-plain-c", "rt-plain-c", "rt-plain-bak", "at-plain-x", "rt-plain-x", "rt-plain-agy", "rt-plain-t3")
	for _, p := range []string{
		filepath.Join(store.SlotDir(env.Root, "claude", 1), "oauth.json"),
		filepath.Join(store.SlotDir(env.Root, "codex", 1), "auth.json"),
		filepath.Join(store.SlotDir(env.Root, "antigravity", 1), "logins", "agy.enc"),
		filepath.Join(store.SlotDir(env.Root, "antigravity", 1), "logins", "t3-0123456789abcdef.enc"),
	} {
		raw, _ := os.ReadFile(p)
		if !vault.IsSealed(raw) {
			t.Fatalf("%s is not sealed: %q", p, raw)
		}
	}
	// The data still opens, and a second pass does nothing.
	slot := store.Slot{Number: 1, Dir: store.SlotDir(env.Root, "claude", 1)}
	m, err := env.readSlotSecretMap(slot, "oauth.json", secretName("claude", "oauth.json"))
	if err != nil || getString(m, "refreshToken") != "rt-plain-c" {
		t.Fatalf("read back claude: %v %v", m, err)
	}
	agySlot := store.Slot{Number: 1, Dir: store.SlotDir(env.Root, "antigravity", 1)}
	agyRaw, err := env.readSlotSecret(agySlot, filepath.Join("logins", "agy.enc"), secretName("antigravity", "agy"))
	if err != nil || !strings.Contains(string(agyRaw), "rt-plain-agy") {
		t.Fatalf("read back antigravity agy: %q %v", agyRaw, err)
	}
	t3Raw, err := env.readSlotSecret(agySlot, filepath.Join("logins", "t3-0123456789abcdef.enc"), secretName("antigravity", "t3-0123456789abcdef"))
	if err != nil || !strings.Contains(string(t3Raw), "rt-plain-t3") {
		t.Fatalf("read back antigravity t3: %q %v", t3Raw, err)
	}
	if n, _ := MigrateSecrets(env); n != 0 {
		t.Fatalf("second pass sealed %d", n)
	}
}

func TestPlainLoginIsSealedWhenRead(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	env.Keyring = newMemKeyring()
	seedPlainSlots(t, env)
	slot := store.Slot{Number: 1, Dir: store.SlotDir(env.Root, "codex", 1)}
	m, err := env.readSlotSecretMap(slot, "auth.json", secretName("codex", "auth.json"))
	if err != nil || len(m) == 0 {
		t.Fatalf("legacy plain read: %v %v", m, err)
	}
	assertNoPlaintext(t, store.AccountsDir(env.Root, "codex"), "rt-plain-x")
}

func TestUnreadableLoginNamesTheSlot(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	env.Keyring = newMemKeyring()
	seedPlainSlots(t, env)
	if _, err := MigrateSecrets(env); err != nil {
		t.Fatal(err)
	}
	c := &Claude{}
	accts, _ := c.Slots(env)
	path := filepath.Join(accts[0].Dir, "oauth.json")
	raw, _ := os.ReadFile(path)
	raw[len(raw)-1] ^= 1
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := c.Activate(env, accts[0], accts, nil)
	if err == nil || !strings.Contains(err.Error(), "can't decrypt the saved login for slot 1; add the account again") {
		t.Fatalf("err = %v", err)
	}
	// Quota code must surface the decrypt error rather than reporting "offline".
	env.DisableNetwork = false
	if res := UsageForSlot(env, c, accts[0], false, nil, true, true); res == nil || res.Error == nil || !strings.Contains(*res.Error, "can't decrypt the saved login for slot 1") {
		t.Fatalf("usage error = %+v", res)
	}
	// A different key (a vault from another machine) gives the same clear error.
	env2, _ := newTestEnv(t, nil)
	env2.Keyring = newMemKeyring()
	env2.Root = env.Root
	if err := os.Remove(filepath.Join(env.Root, "vault.json")); err != nil {
		t.Fatal(err)
	}
	accts, _ = (&Codex{}).Slots(env2)
	_, err = (&Codex{}).Activate(env2, accts[0], accts, nil)
	if err == nil || !strings.Contains(err.Error(), "can't decrypt the saved login for slot 1") {
		t.Fatalf("err = %v", err)
	}
}

func TestVanishedKeyringStopsSavedLoginsClearly(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	env.Keyring = newMemKeyring()
	seedPlainSlots(t, env)
	if _, err := MigrateSecrets(env); err != nil {
		t.Fatal(err)
	}
	env.Keyring = failingKeyring{err: errors.New("no session bus")}
	c := &Claude{}
	accts, _ := c.Slots(env)
	_, err := c.Activate(env, accts[0], accts, nil)
	if err == nil || !strings.Contains(err.Error(), "Tori won't create a new key") {
		t.Fatalf("err = %v", err)
	}
	if fileExists(filepath.Join(env.Root, "vault.key")) {
		t.Fatal("a key file was created")
	}
	raw, _ := os.ReadFile(filepath.Join(accts[0].Dir, "oauth.json"))
	if !bytes.HasPrefix(raw, []byte(vault.Magic)) {
		t.Fatal("the saved login was damaged")
	}
}

func TestNoKeyringUsesKeyFileAndWarnsOnce(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	var warns []string
	env.Warn = func(m string) { warns = append(warns, m) }
	seedPlainSlots(t, env)
	if _, err := MigrateSecrets(env); err != nil {
		t.Fatal(err)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "No system keyring found; saved logins are encrypted with a key in") {
		t.Fatalf("warnings = %q", warns)
	}
}
