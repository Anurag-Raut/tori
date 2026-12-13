package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Anurag-Raut/tori/internal/store"
)

// Saved Antigravity logins. Tori copies the live login of each target into the
// slot, sealed (see secrets.go), and writes it back when that account is
// switched to. The bytes are never reinterpreted: what is read is what is
// written back.
//
//	agy and the Antigravity App: OS keyring entry gemini/antigravity, else the
//	  token files agy and the App use when no keyring is available.
//	T3 Code: <profile>/antigravity-acp/antigravity-oauth-token (agy's format,
//	  T3 Code 0.1.11 and later) or acp_token.json (the old runtime). Which file
//	  is used follows the instance's runtime; a saved login of the other kind
//	  is not reused.

const (
	agyAppTokenRel = ".gemini/jetski-standalone-oauth-token"
	agyCLITokenRel = ".gemini/antigravity-cli/antigravity-oauth-token"
)

// liveLogin is a target's current login, as found on disk or in the keyring.
type liveLogin struct {
	raw   []byte
	fp    string // sha256 of the refresh token, hex
	email string
	where string // "keyring", or the file path
}

func fingerprintOf(refreshToken string) string {
	if refreshToken == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(refreshToken))
	return hex.EncodeToString(sum[:])
}

func (g *Antigravity) agyCLIFile(env *Env) string {
	if v := env.getenv("TORI_AGY_CLI_TOKEN"); v != "" {
		return v
	}
	if env.Home == "" {
		return ""
	}
	return filepath.Join(env.Home, filepath.FromSlash(agyCLITokenRel))
}

func (g *Antigravity) agyAppFile(env *Env) string {
	if env.Home == "" {
		return ""
	}
	return filepath.Join(env.Home, filepath.FromSlash(agyAppTokenRel))
}

func parseAgyLogin(raw []byte, where string) (liveLogin, bool) {
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil || len(doc) == 0 {
		return liveLogin{}, false
	}
	rt := getString(getMap(doc, "token"), "refresh_token")
	if rt == "" {
		rt = getString(doc, "refresh_token")
	}
	return liveLogin{raw: raw, fp: fingerprintOf(rt), email: strings.TrimSpace(getString(doc, "id_token_email")), where: where}, true
}

func (g *Antigravity) readAgyLive(env *Env) (liveLogin, bool) {
	if env.Keyring != nil {
		if secret, err := env.Keyring.Get(agyKeyringService, agyKeyringUser); err == nil && secret != "" {
			if l, ok := parseAgyLogin([]byte(secret), "keyring"); ok {
				return l, true
			}
		}
	}
	for _, p := range []string{g.agyCLIFile(env), g.agyAppFile(env)} {
		if p == "" {
			continue
		}
		if raw, err := os.ReadFile(p); err == nil {
			if l, ok := parseAgyLogin(raw, p); ok {
				return l, true
			}
		}
	}
	return liveLogin{}, false
}

func t3TokenPath(env *Env, t Target) string {
	profile := t3ProfileDir(env, t3InstanceID(t))
	if profile == "" {
		return ""
	}
	return t3TokenFile(profile, t3UsesCLI(env, t.t3))
}

func t3InstanceID(t Target) string { return strings.TrimPrefix(t.ID, t3TargetPrefix) }

func parseT3Login(raw []byte, where string) (liveLogin, bool) {
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil || len(doc) == 0 {
		return liveLogin{}, false
	}
	return liveLogin{raw: raw, fp: fingerprintOf(getString(doc, "refresh_token")), where: where}, true
}

// t3LoginIsCLI reports whether a T3 Code login is in agy's format (a token
// object) rather than the old flat acp_token.json.
func t3LoginIsCLI(raw []byte) bool {
	var doc map[string]any
	return json.Unmarshal(raw, &doc) == nil && getMap(doc, "token") != nil
}

// parseT3LoginAny parses a T3 Code login of either format.
func parseT3LoginAny(raw []byte, where string) (liveLogin, bool) {
	if t3LoginIsCLI(raw) {
		return parseAgyLogin(raw, where)
	}
	return parseT3Login(raw, where)
}

// readLive returns a target's current login.
func (g *Antigravity) readLive(env *Env, t Target) (liveLogin, bool) {
	if t.IsCustom() {
		return g.readCustomLive(env, t)
	}
	if !t.IsT3() {
		return g.readAgyLive(env)
	}
	p := t3TokenPath(env, t)
	if p == "" {
		return liveLogin{}, false
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return liveLogin{}, false
	}
	return parseT3LoginAny(raw, p)
}

// writeLive makes raw the target's login. prior is where the target's current
// login was read from (zero when there is none).
func (g *Antigravity) writeLive(env *Env, t Target, raw []byte, prior liveLogin) error {
	if t.IsCustom() {
		return g.writeCustomLive(env, t, raw)
	}
	if t.IsT3() {
		p := t3TokenPath(env, t)
		if p == "" {
			return Fail("can't find T3 Code's data folder.")
		}
		if t3LoginIsCLI(raw) != t3UsesCLI(env, t.t3) {
			return Fail("this saved T3 Code login is for a different Antigravity runtime; sign in again.")
		}
		if _, _, _, err := t3PrepareProfile(env, t.t3); err != nil {
			return Failf("can't prepare T3 Code's profile folder (%v).", err)
		}
		return store.WriteBytesAtomic(p, raw, 0o600, false)
	}
	// Wait for a running `agy usage`, which may be writing a renewed login.
	agyRunMu.Lock()
	defer agyRunMu.Unlock()
	cli, app := g.agyCLIFile(env), g.agyAppFile(env)
	where := prior.where
	if where == "" {
		// Nothing is signed in: prefer the keyring, then agy's own token file.
		if env.Keyring != nil && env.Keyring.Set(agyKeyringService, agyKeyringUser, string(raw)) == nil {
			where = "keyring"
		} else {
			where = cli
		}
	} else if where == "keyring" {
		if env.Keyring == nil {
			return Fail("agy's login is in the system keyring, which isn't available.")
		}
		if err := env.Keyring.Set(agyKeyringService, agyKeyringUser, string(raw)); err != nil {
			return Failf("couldn't write agy's login to the system keyring (%v).", err)
		}
	}
	if where != "keyring" {
		if where == "" {
			return Fail("can't find agy's login location.")
		}
		if err := store.WriteBytesAtomic(where, raw, 0o600, false); err != nil {
			return err
		}
	}
	if app != "" && app != where && fileExists(app) {
		if err := store.WriteBytesAtomic(app, raw, 0o600, true); err != nil {
			return err
		}
	}
	return nil
}

// loginFile is the saved login's file name for a target, without extension.
func loginFile(t Target) string {
	if t.IsCustom() {
		return customLoginFile(t)
	}
	if !t.IsT3() {
		return "agy"
	}
	sum := sha256.Sum256([]byte(t3InstanceID(t)))
	return "t3-" + hex.EncodeToString(sum[:])[:16]
}

func loginRel(t Target) string  { return filepath.Join("logins", loginFile(t)+".enc") }
func loginName(t Target) string { return secretName("antigravity", loginFile(t)) }

// savedLoginFor is savedLogin, except that a T3 Code login saved for the other
// runtime counts as missing, so the target signs in again.
func (g *Antigravity) savedLoginFor(env *Env, slot store.Slot, t Target) ([]byte, bool, error) {
	raw, has, err := g.savedLogin(env, slot, t)
	if err != nil || !has || !t.IsT3() {
		return raw, has, err
	}
	if t3LoginIsCLI(raw) != t3UsesCLI(env, t.t3) {
		return nil, false, nil
	}
	return raw, true, nil
}

// savedLogin returns the slot's saved login for a target.
func (g *Antigravity) savedLogin(env *Env, slot store.Slot, t Target) ([]byte, bool, error) {
	raw, err := env.readSlotSecret(slot, loginRel(t), loginName(t))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

// saveLogin seals a login into the slot and records its fingerprint and email.
func (g *Antigravity) saveLogin(env *Env, slot *store.Slot, t Target, l liveLogin) error {
	if err := env.writeSecret(filepath.Join(slot.Dir, loginRel(t)), loginName(t), l.raw); err != nil {
		return err
	}
	if slot.Meta.Fingerprints == nil {
		slot.Meta.Fingerprints = map[string]string{}
	}
	slot.Meta.Fingerprints[t.ID] = l.fp
	if l.email != "" {
		slot.Meta.Email = l.email
	}
	if err := store.WriteJSONAtomic(filepath.Join(slot.Dir, "meta.json"), slot.Meta, 0o600, false); err != nil {
		return err
	}
	marker := filepath.Join(slot.Dir, agyAccountFile)
	if !fileExists(marker) {
		return store.WriteJSONAtomic(marker, map[string]any{}, 0o600, false)
	}
	return nil
}

// matchSlot finds the saved account a login belongs to: by fingerprint, else by email.
func matchSlot(accts []store.Slot, l liveLogin) *store.Slot {
	if l.fp != "" {
		for i := range accts {
			for _, fp := range accts[i].Meta.Fingerprints {
				if fp == l.fp {
					return &accts[i]
				}
			}
		}
	}
	if l.email != "" {
		for i := range accts {
			if strings.EqualFold(accts[i].Meta.Email, l.email) {
				return &accts[i]
			}
		}
	}
	return nil
}

// liveSlots maps each available target to the saved account that is live there.
func (g *Antigravity) liveSlots(env *Env, accts []store.Slot) map[string]int {
	out := map[string]int{}
	mode, _ := AgyBilling(env, "status")
	for _, t := range g.Targets(env) {
		if t.ID == TargetAgy && mode == "api" {
			continue
		}
		if l, ok := g.readLive(env, t); ok {
			if s := matchSlot(accts, l); s != nil {
				out[t.ID] = s.Number
			}
		}
	}
	return out
}

// Current is the account live on the chosen target(s), else on agy or the
// first T3 Code target.
func (g *Antigravity) Current(env *Env, accts []store.Slot) *int {
	live := g.liveSlots(env, accts)
	for _, id := range g.Remembered(env) {
		if n, ok := live[id]; ok {
			return &n
		}
	}
	for _, t := range g.Targets(env) {
		if n, ok := live[t.ID]; ok {
			return &n
		}
	}
	return nil
}

// ReconcileLive keeps saved logins in step when an app renewed its login and
// got a new refresh token: a live T3 Code or custom login that matches an
// account by the email inside it replaces that account's saved copy. It runs
// locally; a login without an email is left alone.
func (g *Antigravity) ReconcileLive(env *Env, accts []store.Slot) []store.Slot {
	if len(accts) == 0 {
		return accts
	}
	out := slices.Clone(accts)
	for _, t := range g.Targets(env) {
		if t.ID == TargetAgy {
			continue
		}
		l, ok := g.readLive(env, t)
		if !ok || l.fp == "" || l.email == "" {
			continue
		}
		s := matchSlot(out, l)
		if s == nil {
			continue
		}
		// Only replace a login this account already saved for this target.
		if prev := s.Meta.Fingerprints[t.ID]; prev == "" || prev == l.fp {
			continue
		}
		_ = g.saveLogin(env, s, t, l)
	}
	return out
}

// SignedInTargets lists where the slot's account is live now.
func (g *Antigravity) SignedInTargets(env *Env, slot store.Slot) []string {
	live := g.liveSlots(env, []store.Slot{slot})
	var out []string
	for _, t := range g.Targets(env) {
		if _, ok := live[t.ID]; ok && !slices.Contains(out, t.Short) {
			out = append(out, t.Short)
		}
	}
	return out
}
