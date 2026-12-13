package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Anurag-Raut/tori/internal/store"
)

const geminiKeyName = "antigravity/gemini-api-key"
const claudeKeyName = "claude/anthropic-api-key"
const legacyKeyID = "legacy"

type apiKeyRecord struct {
	ID    string `json:"id"`
	Alias string `json:"alias,omitempty"`
}

func keyName(tool string) string {
	if tool == "claude" {
		return claudeKeyName
	}
	return geminiKeyName
}

func apiKeyLabel(tool string) string {
	if tool == "claude" {
		return "Anthropic API key"
	}
	return "Gemini API key"
}

func apiKeyID(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:8])
}

func (e *Env) apiKeysDir(tool string) string {
	return filepath.Join(e.Root, tool, "api-keys")
}

func (e *Env) apiKeysIndexPath(tool string) string {
	return filepath.Join(e.apiKeysDir(tool), "index.json")
}

func (e *Env) apiKeyFilePath(tool, id string) string {
	if id == legacyKeyID {
		return filepath.Join(e.Root, keyName(tool))
	}
	return filepath.Join(e.apiKeysDir(tool), id+".key")
}

func (e *Env) apiActiveFilePath(tool string) string {
	if tool == "claude" {
		return filepath.Join(e.Root, "claude", "use-api-key")
	}
	return filepath.Join(e.Root, "antigravity", "active-api-key")
}

func (e *Env) loadAPIKeys(tool string) []apiKeyRecord {
	if tool != "claude" && tool != "antigravity" {
		return nil
	}
	var raw []apiKeyRecord
	if data, err := os.ReadFile(e.apiKeysIndexPath(tool)); err == nil {
		_ = json.Unmarshal(data, &raw)
	}
	var out []apiKeyRecord
	seen := map[string]bool{}
	for _, r := range raw {
		if r.ID == "" || seen[r.ID] {
			continue
		}
		if !fileExists(e.apiKeyFilePath(tool, r.ID)) {
			continue
		}
		seen[r.ID] = true
		out = append(out, r)
	}
	if !seen[legacyKeyID] && fileExists(e.apiKeyFilePath(tool, legacyKeyID)) {
		out = append([]apiKeyRecord{{ID: legacyKeyID}}, out...)
	}
	return out
}

func (e *Env) saveAPIKeysIndex(tool string, recs []apiKeyRecord) error {
	if len(recs) == 0 {
		if err := os.Remove(e.apiKeysIndexPath(tool)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return store.WriteJSONAtomic(e.apiKeysIndexPath(tool), recs, 0o600, false)
}

func (e *Env) HasAPIKey(tool string) bool {
	return len(e.loadAPIKeys(tool)) > 0
}

func (e *Env) readActiveKeyIDFile(tool string) string {
	data, err := os.ReadFile(e.apiActiveFilePath(tool))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (e *Env) resolveKeyID(recs []apiKeyRecord, wanted string) string {
	if len(recs) == 0 {
		return ""
	}
	for _, r := range recs {
		if r.ID == wanted {
			return r.ID
		}
	}
	return recs[0].ID
}

func (e *Env) activeAPIKeyID(tool string) string {
	recs := e.loadAPIKeys(tool)
	switch tool {
	case "claude":
		if !e.ClaudeAPIActive() {
			return ""
		}
		return e.resolveKeyID(recs, e.readActiveKeyIDFile(tool))
	case "antigravity":
		mode, _ := AgyBilling(e, "status")
		if mode != "api" {
			return ""
		}
		return e.resolveKeyID(recs, e.readActiveKeyIDFile(tool))
	default:
		return ""
	}
}

func (e *Env) LauncherKeys(tool string) []AccountEntry {
	if tool != "claude" && tool != "antigravity" {
		return nil
	}
	recs := e.loadAPIKeys(tool)
	apiMode := false
	if tool == "claude" {
		apiMode = e.ClaudeAPIActive()
	} else {
		mode, _ := AgyBilling(e, "status")
		apiMode = mode == "api"
	}
	label := apiKeyLabel(tool)
	if len(recs) == 0 {
		if tool == "antigravity" && (apiMode || strings.TrimSpace(e.Getenv("GEMINI_API_KEY")) != "") {
			return []AccountEntry{{Email: label, Note: "API key", Active: apiMode, Plan: &PlanInfo{Label: "API"}}}
		}
		return nil
	}
	activeID := ""
	if apiMode {
		activeID = e.resolveKeyID(recs, e.readActiveKeyIDFile(tool))
	}
	out := make([]AccountEntry, 0, len(recs))
	for _, r := range recs {
		var aliasPtr *string
		if r.Alias != "" {
			a := r.Alias
			aliasPtr = &a
		}
		out = append(out, AccountEntry{
			Email:  label,
			Alias:  aliasPtr,
			Note:   "API key",
			Active: apiMode && r.ID == activeID,
			Plan:   &PlanInfo{Label: "API"},
			KeyID:  r.ID,
		})
	}
	return out
}

func (e *Env) LauncherKey(tool string) *AccountEntry {
	keys := e.LauncherKeys(tool)
	if len(keys) == 0 {
		return nil
	}
	for i := range keys {
		if keys[i].Active {
			k := keys[i]
			return &k
		}
	}
	k := keys[0]
	return &k
}

func WithLauncherKeys(accounts []AccountEntry, keys []AccountEntry) []AccountEntry {
	if len(keys) == 0 {
		return accounts
	}
	out := append([]AccountEntry(nil), accounts...)
	next := 1
	for _, a := range out {
		next = max(next, a.Number+1)
	}
	anyActive := false
	for _, k := range keys {
		if k.Active {
			anyActive = true
			break
		}
	}
	if anyActive {
		for i := range out {
			out[i].Active = false
		}
	}
	for i, k := range keys {
		row := k
		row.Number = next + i
		out = append(out, row)
	}
	return out
}

func WithLauncherKey(accounts []AccountEntry, key *AccountEntry) []AccountEntry {
	if key == nil {
		return accounts
	}
	return WithLauncherKeys(accounts, []AccountEntry{*key})
}

func ResolveLauncherKey(accts []store.Slot, keys []AccountEntry, ref string) (AccountEntry, bool) {
	if ref == "" || len(keys) == 0 {
		return AccountEntry{}, false
	}
	next := NextSlotNumber(accts)
	for i, k := range keys {
		row := k
		row.Number = next + i
		if ref == strconv.Itoa(row.Number) {
			return row, true
		}
		if row.Alias != nil && strings.EqualFold(*row.Alias, ref) {
			return row, true
		}
	}
	return AccountEntry{}, false
}

func validateAPIKeyValue(value string) (string, error) {
	value = strings.TrimSpace(value)
	if len(value) > 8192 {
		return "", errors.New("API key too long")
	}
	if value == "" || strings.IndexFunc(value, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return "", errors.New("paste a single API key without spaces")
	}
	return value, nil
}

func (e *Env) SaveAPIKey(p Provider, value string) (int, error) {
	return e.SaveAPIKeyWithAlias(p, value, "")
}

func (e *Env) SaveAPIKeyWithAlias(p Provider, value, alias string) (int, error) {
	value, err := validateAPIKeyValue(value)
	if err != nil {
		return 0, err
	}
	alias = strings.TrimSpace(alias)
	if x, ok := p.(*Codex); ok {
		var args []string
		if alias != "" {
			args = []string{alias}
		}
		n, _, err := x.saveAccount(e, map[string]any{"auth_mode": "apikey", "OPENAI_API_KEY": value}, args)
		return n, err
	}
	tool := p.Key()
	if tool != "claude" && tool != "antigravity" {
		return 0, errors.New("unsupported API key provider")
	}
	slots, _ := p.Slots(e)
	base := NextSlotNumber(slots)
	id := apiKeyID(value)
	recs := e.loadAPIKeys(tool)
	for i, r := range recs {
		matched := r.ID == id
		if !matched && r.ID == legacyKeyID {
			if sealed, err := os.ReadFile(e.apiKeyFilePath(tool, legacyKeyID)); err == nil {
				if plain, err := e.openVault().Open(keyName(tool), sealed); err == nil && string(plain) == value {
					matched = true
				}
			}
		}
		if matched {
			if alias != "" && recs[i].Alias != alias {
				recs[i].Alias = alias
				if err := e.saveAPIKeysIndex(tool, recs); err != nil {
					return 0, err
				}
			}
			return base + i, nil
		}
	}
	if err := e.writeSecret(e.apiKeyFilePath(tool, id), keyName(tool), []byte(value)); err != nil {
		return 0, err
	}
	recs = append(recs, apiKeyRecord{ID: id, Alias: alias})
	if err := e.saveAPIKeysIndex(tool, recs); err != nil {
		return 0, err
	}
	return base + len(recs) - 1, nil
}

func (e *Env) ReplaceAPIKey(p Provider, keyID, value, alias string) (int, error) {
	value, err := validateAPIKeyValue(value)
	if err != nil {
		return 0, err
	}
	alias = strings.TrimSpace(alias)
	tool := p.Key()
	if tool != "claude" && tool != "antigravity" {
		return e.SaveAPIKeyWithAlias(p, value, alias)
	}
	recs := e.loadAPIKeys(tool)
	idx := -1
	for i, r := range recs {
		if r.ID == keyID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return e.SaveAPIKeyWithAlias(p, value, alias)
	}
	slots, _ := p.Slots(e)
	base := NextSlotNumber(slots)
	newID := apiKeyID(value)
	for i, r := range recs {
		if i != idx && r.ID == newID {
			return base + i, nil
		}
	}
	if err := e.writeSecret(e.apiKeyFilePath(tool, newID), keyName(tool), []byte(value)); err != nil {
		return 0, err
	}
	oldID := recs[idx].ID
	recs[idx].ID = newID
	recs[idx].Alias = alias
	if err := e.saveAPIKeysIndex(tool, recs); err != nil {
		return 0, err
	}
	if oldID != newID {
		_ = os.Remove(e.apiKeyFilePath(tool, oldID))
		if e.readActiveKeyIDFile(tool) == oldID || (tool == "claude" && e.readActiveKeyIDFile(tool) == "1" && idx == 0) {
			_ = store.WriteBytesAtomic(e.apiActiveFilePath(tool), []byte(newID+"\n"), 0o600, false)
		}
	}
	return base + idx, nil
}

func (e *Env) ClaudeAPIActive() bool {
	return fileExists(filepath.Join(e.Root, "claude", "use-api-key"))
}

func (e *Env) SetAPIKeyActive(tool, keyID string) error {
	if tool == "antigravity" {
		recs := e.loadAPIKeys(tool)
		if keyID != "" {
			found := false
			for _, r := range recs {
				if r.ID == keyID {
					found = true
					break
				}
			}
			if !found {
				return errors.New("API key not found")
			}
			if err := store.WriteBytesAtomic(e.apiActiveFilePath(tool), []byte(keyID+"\n"), 0o600, false); err != nil {
				return err
			}
		} else if len(recs) > 0 {
			chosen := e.resolveKeyID(recs, e.readActiveKeyIDFile(tool))
			if err := store.WriteBytesAtomic(e.apiActiveFilePath(tool), []byte(chosen+"\n"), 0o600, false); err != nil {
				return err
			}
		} else {
			_ = os.Remove(e.apiActiveFilePath(tool))
		}
		_, err := AgyBilling(e, "api")
		return err
	}
	if tool != "claude" {
		return errors.New("unsupported launcher")
	}
	recs := e.loadAPIKeys(tool)
	if len(recs) == 0 {
		return errors.New("add an Anthropic API key first")
	}
	chosen := keyID
	if chosen == "" {
		chosen = e.resolveKeyID(recs, e.readActiveKeyIDFile(tool))
	} else {
		found := false
		for _, r := range recs {
			if r.ID == chosen {
				found = true
				break
			}
		}
		if !found {
			return errors.New("API key not found")
		}
	}
	return store.WriteBytesAtomic(e.apiActiveFilePath(tool), []byte(chosen+"\n"), 0o600, false)
}

func (e *Env) SetAPIActive(tool string, active bool) error {
	if active {
		return e.SetAPIKeyActive(tool, "")
	}
	if tool == "antigravity" {
		_, err := AgyBilling(e, "subscription")
		return err
	}
	if tool != "claude" {
		return errors.New("unsupported launcher")
	}
	if err := os.Remove(e.apiActiveFilePath(tool)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (e *Env) RemoveAPIKeyByID(tool, keyID string) error {
	recs := e.loadAPIKeys(tool)
	if len(recs) == 0 {
		return os.ErrNotExist
	}
	idx := -1
	if keyID == "" {
		active := e.activeAPIKeyID(tool)
		for i, r := range recs {
			if r.ID == active {
				idx = i
				break
			}
		}
		if idx < 0 {
			idx = 0
		}
	} else {
		for i, r := range recs {
			if r.ID == keyID {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		return os.ErrNotExist
	}
	targetID := recs[idx].ID
	wasActive := e.activeAPIKeyID(tool) == targetID
	if err := os.Remove(e.apiKeyFilePath(tool, targetID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	next := append(recs[:idx], recs[idx+1:]...)
	if err := e.saveAPIKeysIndex(tool, next); err != nil {
		return err
	}
	if wasActive {
		if tool == "antigravity" {
			_ = os.Remove(e.apiActiveFilePath(tool))
		}
		if err := e.SetAPIActive(tool, false); err != nil {
			return err
		}
	}
	return nil
}

func (e *Env) RemoveAPIKey(tool string) error {
	return e.RemoveAPIKeyByID(tool, "")
}

func (e *Env) SetAPIKeyAlias(tool, keyID, alias string, unset bool) (string, error) {
	recs := e.loadAPIKeys(tool)
	for i, r := range recs {
		if r.ID == keyID {
			if unset {
				recs[i].Alias = ""
			} else {
				recs[i].Alias = alias
			}
			if err := e.saveAPIKeysIndex(tool, recs); err != nil {
				return "", err
			}
			label := apiKeyLabel(tool)
			if recs[i].Alias != "" {
				label += " [" + recs[i].Alias + "]"
			}
			return label, nil
		}
	}
	return "", errors.New("API key not found")
}

func RunCLI(env *Env, p Provider, args []string) error {
	tool := p.Key()
	bin := tool
	var variable string
	var activeKeyID string
	useShellGemini := false
	if g, ok := p.(*Antigravity); ok {
		var found bool
		bin, found = g.binary(env)
		if !found {
			return errors.New("agy is not installed")
		}
		mode, err := AgyBilling(env, "status")
		if err != nil {
			return err
		}
		if mode == "api" {
			if id := env.activeAPIKeyID(tool); id != "" {
				variable = "GEMINI_API_KEY"
				activeKeyID = id
			} else {
				useShellGemini = true
			}
		}
	} else if tool == "claude" && env.ClaudeAPIActive() {
		variable = "ANTHROPIC_API_KEY"
		activeKeyID = env.activeAPIKeyID(tool)
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = []string{}
	shellKeyPresent := false
	for _, item := range env.procEnviron() {
		name, value, _ := strings.Cut(item, "=")
		switch strings.ToUpper(name) {
		case "ANTHROPIC_API_KEY":
			if tool == "claude" {
				continue
			}
		case "OPENAI_API_KEY":
			if tool == "codex" {
				continue
			}
		case "GEMINI_API_KEY":
			if tool == "antigravity" {
				if !useShellGemini {
					continue
				}
				shellKeyPresent = strings.TrimSpace(value) != ""
			}
		case "GOOGLE_GEMINI_BASE_URL":
			if variable == "GEMINI_API_KEY" && value != "" {
				return errors.New("unset GOOGLE_GEMINI_BASE_URL before using the saved key")
			}
		case "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY":
			if variable == "ANTHROPIC_API_KEY" && value != "" {
				return fmt.Errorf("unset %s before using the saved Anthropic key", name)
			}
		}
		cmd.Env = append(cmd.Env, item)
	}
	if useShellGemini && !shellKeyPresent {
		return errors.New("add a Gemini API key first")
	}
	if variable != "" {
		if activeKeyID == "" {
			return errors.New("saved API key missing, add it again in Tori")
		}
		sealed, err := os.ReadFile(env.apiKeyFilePath(tool, activeKeyID))
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("saved API key missing, add it again in Tori")
		}
		if err != nil {
			return err
		}
		key, err := env.openVault().Open(keyName(tool), sealed)
		if err != nil {
			return fmt.Errorf("cannot open saved API key: %w", err)
		}
		cmd.Env = append(cmd.Env, variable+"="+string(key))
	}
	return env.runInteractive(cmd)
}
