package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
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
		if !env.HasAPIKey("antigravity") && strings.TrimSpace(env.Getenv("GEMINI_API_KEY")) == "" {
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
