package provider

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Anurag-Raut/tori/internal/store"
)

const geminiKeyName = "antigravity/gemini-api-key"
const claudeKeyName = "claude/anthropic-api-key"

func keyName(tool string) string {
	if tool == "claude" {
		return claudeKeyName
	}
	return geminiKeyName
}

func (e *Env) HasAPIKey(tool string) bool {
	return (tool == "claude" || tool == "antigravity") && fileExists(filepath.Join(e.Root, keyName(tool)))
}

// LauncherKey describes the additional CLI-only row. Codex keys are already
// ordinary account slots. No key material is opened when listing accounts.
func (e *Env) LauncherKey(tool string) *AccountEntry {
	var active bool
	var label string
	switch tool {
	case "claude":
		active = e.ClaudeAPIActive()
		label = "Anthropic API key"
	case "antigravity":
		mode, _ := AgyBilling(e, "status")
		active = mode == "api"
		label = "Gemini API key"
	default:
		return nil
	}
	if !active && !e.HasAPIKey(tool) && !(tool == "antigravity" && strings.TrimSpace(e.Getenv("GEMINI_API_KEY")) != "") {
		return nil
	}
	return &AccountEntry{Email: label, Note: "API key", Active: active, Plan: &PlanInfo{Label: "API"}}
}

// WithLauncherKey preserves the real login slots for account management while
// presenting a single selected row for the CLI the user will launch.
func WithLauncherKey(accounts []AccountEntry, key *AccountEntry) []AccountEntry {
	if key == nil {
		return accounts
	}
	out := append([]AccountEntry(nil), accounts...)
	row := *key
	row.Number = 1
	for i, a := range out {
		row.Number = max(row.Number, a.Number+1)
		if row.Active {
			out[i].Active = false
		}
	}
	return append(out, row)
}

// SaveAPIKey stores a pasted key without changing the current login. Codex
// already supports encrypted API slots, so it uses its normal account store.
func (e *Env) SaveAPIKey(p Provider, value string) error {
	value = strings.TrimSpace(value)
	if len(value) > 8192 {
		return errors.New("API key too long")
	}
	if value == "" || strings.IndexFunc(value, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return errors.New("paste a single API key without spaces")
	}
	if x, ok := p.(*Codex); ok {
		_, err := x.saveAccount(e, map[string]any{"auth_mode": "apikey", "OPENAI_API_KEY": value}, nil)
		return err
	}
	if p.Key() != "claude" && p.Key() != "antigravity" {
		return errors.New("unsupported API key provider")
	}
	name := keyName(p.Key())
	return e.writeSecret(filepath.Join(e.Root, name), name, []byte(value))
}

func (e *Env) ClaudeAPIActive() bool {
	return fileExists(filepath.Join(e.Root, "claude", "use-api-key"))
}

// SetAPIActive changes only the launch preference, preserving saved logins.
func (e *Env) SetAPIActive(tool string, active bool) error {
	if tool == "antigravity" {
		mode := "subscription"
		if active {
			mode = "api"
		}
		_, err := AgyBilling(e, mode)
		return err
	}
	if tool != "claude" {
		return errors.New("unsupported launcher")
	}
	path := filepath.Join(e.Root, "claude", "use-api-key")
	if active {
		if !e.HasAPIKey(tool) {
			return errors.New("add an Anthropic API key first")
		}
		return store.WriteBytesAtomic(path, []byte("1\n"), 0600, false)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (e *Env) RemoveAPIKey(tool string) error {
	if err := e.SetAPIActive(tool, false); err != nil {
		return err
	}
	return os.Remove(filepath.Join(e.Root, keyName(tool)))
}

// RunCLI injects a vault key only into the selected provider's child environment.
// Codex uses its native login store and does not need key injection.
func RunCLI(env *Env, p Provider, args []string) error {
	tool := p.Key()
	bin := tool
	variable := ""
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
			if env.HasAPIKey(tool) {
				if env.Getenv("GOOGLE_GEMINI_BASE_URL") != "" {
					return errors.New("unset GOOGLE_GEMINI_BASE_URL before using the saved key")
				}
				variable = "GEMINI_API_KEY"
			} else if strings.TrimSpace(env.Getenv("GEMINI_API_KEY")) == "" {
				return errors.New("add a Gemini API key first")
			}
		}
	} else if tool == "claude" && env.ClaudeAPIActive() {
		for _, name := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
			if env.Getenv(name) != "" {
				return fmt.Errorf("unset %s before using the saved Anthropic key", name)
			}
		}
		variable = "ANTHROPIC_API_KEY"
	}
	cmd := exec.Command(bin, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = env.Stdin, env.Stdout, env.Stderr
	cmd.Env = []string{}
	for _, item := range env.procEnviron() {
		name, _, _ := strings.Cut(item, "=")
		if (tool == "claude" && strings.EqualFold(name, "ANTHROPIC_API_KEY")) || (variable != "" && strings.EqualFold(name, variable)) {
			continue
		}
		cmd.Env = append(cmd.Env, item)
	}
	if variable != "" {
		name := keyName(tool)
		sealed, err := os.ReadFile(filepath.Join(env.Root, name))
		if err != nil {
			return err
		}
		key, err := env.openVault().Open(name, sealed)
		if err != nil {
			return fmt.Errorf("cannot open saved API key: %w", err)
		}
		cmd.Env = append(cmd.Env, variable+"="+string(key))
	}
	if env.RunCommand == nil {
		return errors.New("cannot launch CLI here")
	}
	return env.RunCommand(cmd)
}
