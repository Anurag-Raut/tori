package provider

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/Anurag-Raut/tori/internal/store"
	"github.com/Anurag-Raut/tori/internal/vault"
)

// Saved logins are sealed with internal/vault. Files that hold no secret
// (meta.json, usage.json, account.json) stay plain.

func (e *Env) openVault() *vault.Vault {
	if e.Vault != nil {
		return e.Vault
	}
	var kr vault.Keyring
	if e.Keyring != nil {
		kr = e.Keyring
	}
	return vault.New(e.Root, kr, e.warn)
}

// secretName is the logical name bound to a saved login file.
func secretName(providerKey, file string) string { return providerKey + "/" + file }

// readSlotSecret returns the plain text of a saved login. A legacy plain file
// is read as is and sealed in place. A missing file returns os.ErrNotExist.
func (e *Env) readSlotSecret(slot store.Slot, rel, name string) ([]byte, error) {
	path := filepath.Join(slot.Dir, rel)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	v := e.openVault()
	if vault.IsSealed(raw) {
		plain, err := v.Open(name, raw)
		if err != nil {
			if errors.Is(err, vault.ErrDecrypt) {
				return nil, Failf("can't decrypt the saved login for slot %d; add the account again.", slot.Number)
			}
			return nil, Fail(err.Error())
		}
		return plain, nil
	}
	if sealed, err := v.Seal(name, raw); err == nil {
		_ = store.WriteBytesAtomic(path, sealed, 0o600, false)
	} else {
		e.warn(err.Error())
	}
	return raw, nil
}

// readSlotSecretMap reads a saved login that is a JSON object. It returns nil
// for a missing or invalid file, and an error when the file can't be decrypted.
func (e *Env) readSlotSecretMap(slot store.Slot, rel, name string) (map[string]any, error) {
	plain, err := e.readSlotSecret(slot, rel, name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var m map[string]any
	if json.Unmarshal(plain, &m) != nil {
		return nil, nil
	}
	return m, nil
}

// writeSecret seals plain and writes it atomically with mode 0600.
func (e *Env) writeSecret(path, name string, plain []byte) error {
	sealed, err := e.openVault().Seal(name, plain)
	if err != nil {
		return Fail(err.Error())
	}
	return store.WriteBytesAtomic(path, sealed, 0o600, false)
}

// writeSecretJSON seals v as indented JSON, like store.WriteJSONAtomic.
func (e *Env) writeSecretJSON(path, name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return e.writeSecret(path, name, append(data, '\n'))
}

// secretFile names a saved login file of a provider that keeps one per slot.
type secretFile struct {
	provider string
	slotFile string
}

var legacySecretFiles = []secretFile{
	{"claude", "oauth.json"}, {"claude", "oauth.json.bak"},
	{"codex", "auth.json"}, {"codex", "auth.json.bak"},
}

// MigrateSecrets seals every saved Claude Code, Codex and Antigravity login
// still stored as plain text. It needs the key only when it finds a plain file.
// It returns how many files it sealed.
func MigrateSecrets(env *Env) (int, error) {
	n := 0
	var firstErr error
	sealFile := func(path, name string) {
		raw, err := os.ReadFile(path)
		if err != nil || vault.IsSealed(raw) {
			return
		}
		sealed, err := env.openVault().Seal(name, raw)
		if err == nil {
			err = store.WriteBytesAtomic(path, sealed, 0o600, false)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return
		}
		n++
	}
	for _, sf := range legacySecretFiles {
		slots, err := store.Slots(env.Root, sf.provider, "oauth.json")
		if sf.provider == "codex" {
			slots, err = store.Slots(env.Root, sf.provider, "auth.json")
		}
		if err != nil {
			continue
		}
		base := sf.slotFile
		if len(base) > 4 && base[len(base)-4:] == ".bak" {
			base = base[:len(base)-4]
		}
		for _, s := range slots {
			sealFile(filepath.Join(s.Dir, sf.slotFile), secretName(sf.provider, base))
		}
	}
	if slots, err := (&Antigravity{}).Slots(env); err == nil {
		for _, s := range slots {
			loginsDir := filepath.Join(s.Dir, "logins")
			entries, err := os.ReadDir(loginsDir)
			if err != nil {
				continue
			}
			for _, ent := range entries {
				if ent.IsDir() {
					continue
				}
				name := ent.Name()
				if len(name) <= 4 || name[len(name)-4:] != ".enc" {
					continue
				}
				base := name[:len(name)-4]
				sealFile(filepath.Join(loginsDir, name), secretName("antigravity", base))
			}
		}
	}
	return n, firstErr
}
