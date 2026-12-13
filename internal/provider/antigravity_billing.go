package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Anurag-Raut/tori/internal/store"
)

// AgyBilling reads or changes the default CLI provider without touching logins.
// Preserve unknown settings, including numbers too large for float64.
func AgyBilling(env *Env, action string) (string, error) {
	if env.Home == "" {
		return "", errors.New("cannot locate agy settings without a home directory")
	}
	path := filepath.Join(env.Home, ".gemini", "antigravity-cli", "settings.json")
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return "", err
		}
	}
	settings := map[string]json.RawMessage{}
	data, err := os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(data, &settings) != nil || settings == nil {
			return "", fmt.Errorf("expected a JSON object in %s", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	mode := "subscription"
	if raw, ok := settings["modelProvider"]; ok {
		var name string
		if json.Unmarshal(raw, &name) != nil || name != "gemini" {
			return "", errors.New("unrecognized agy modelProvider, leaving settings unchanged")
		}
		mode = "api"
	}
	switch action {
	case "status":
		return mode, nil
	case "api":
		if !env.HasGeminiKey() && strings.TrimSpace(env.Getenv("GEMINI_API_KEY")) == "" {
			return "", errors.New("add a Gemini API key in Tori or export GEMINI_API_KEY first")
		}
		settings["modelProvider"] = json.RawMessage(`"gemini"`)
	case "subscription":
		delete(settings, "modelProvider")
	default:
		return "", errors.New("usage: tori agy billing status|subscription|api")
	}
	if action != mode {
		if err := store.WriteJSONAtomic(path, settings, 0600, true); err != nil {
			return "", err
		}
	}
	return action, nil
}

const geminiKeyName = "antigravity/gemini-api-key"

func (e *Env) HasGeminiKey() bool {
	_, err := os.Stat(filepath.Join(e.Root, geminiKeyName))
	return err == nil
}

// SaveGeminiKey validates pasted input and writes only the sealed value to disk.
func (e *Env) SaveGeminiKey(value string) error {
	value = strings.TrimSpace(value)
	if value == "" || strings.IndexFunc(value, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return errors.New("paste a single API key without spaces")
	}
	return e.writeSecret(filepath.Join(e.Root, geminiKeyName), geminiKeyName, []byte(value))
}

// RemoveGeminiKey keeps the CLI usable if this is the only available key.
func (e *Env) RemoveGeminiKey() error {
	mode, err := AgyBilling(e, "status")
	if err != nil {
		return err
	}
	if mode == "api" {
		return errors.New("select subscription before removing the key")
	}
	return os.Remove(filepath.Join(e.Root, geminiKeyName))
}

// RunCLI gives only the launched agy process the saved key, and only in API mode.
func (g *Antigravity) RunCLI(env *Env, args []string) error {
	bin, ok := g.binary(env)
	if !ok {
		return errors.New("agy is not installed")
	}
	mode, err := AgyBilling(env, "status")
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = env.Stdin, env.Stdout, env.Stderr
	cmd.Env = env.procEnviron()
	if mode == "api" {
		sealed, err := os.ReadFile(filepath.Join(env.Root, geminiKeyName))
		if err == nil {
			if env.Getenv("GOOGLE_GEMINI_BASE_URL") != "" {
				return errors.New("unset GOOGLE_GEMINI_BASE_URL before launching agy with a saved key")
			}
			key, err := env.openVault().Open(geminiKeyName, sealed)
			if err != nil {
				return fmt.Errorf("cannot open saved Gemini API key: %w", err)
			}
			cmd.Env = append(cmd.Env, "GEMINI_API_KEY="+string(key))
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		} else if strings.TrimSpace(env.Getenv("GEMINI_API_KEY")) == "" {
			return errors.New("add a Gemini API key in Tori first")
		}
	}
	if env.RunCommand == nil {
		return errors.New("cannot launch agy here")
	}
	return env.RunCommand(cmd)
}
