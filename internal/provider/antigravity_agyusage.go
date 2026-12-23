package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Anurag-Raut/tori/internal/store"
)

// agyUsageTimeout bounds `agy usage`, which normally answers in a few seconds.
const agyUsageTimeout = 30 * time.Second

// agyRunMu runs one `agy usage` at a time and keeps a switch from writing
// agy's login while agy may be renewing it.
var agyRunMu sync.Mutex

// agyUsageEnvDrop are variables that would make agy use another login or
// folder than the one Tori checked.
var agyUsageEnvDrop = []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "GEMINI_HOME", "GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_GENAI_USE_VERTEXAI", "AGY_CLI_DISABLE_AUTO_UPDATE"}

var agyRateLimit = regexp.MustCompile(`(?i)\b429\b|too many requests|rate[_ -]limit(ed| exceeded|_error)?\b`)

// agyUsage reads quota for slot by running `agy usage --json`, which renews
// agy's own login when it has expired. Tori never touches the tokens: agy
// does the sign-in work. It only runs while slot is the account signed in to
// agy, and its answer is dropped if agy's login changed to another account.
func (g *Antigravity) agyUsage(env *Env, slot store.Slot) ([]Window, error) {
	agyRunMu.Lock()
	defer agyRunMu.Unlock()
	if mode, err := AgyBilling(env, "status"); err != nil {
		return nil, err
	} else if mode == "api" {
		return nil, errSkipUsage
	}
	// agy reports on whoever is signed in, so the login must match this slot's
	// own fingerprint; an old slot without one can't be told apart.
	tok, ok := g.liveAgyForSlot(env, slot, false)
	if !ok {
		return nil, &UsageError{Text: "not signed in to agy"}
	}
	bin, ok := g.binary(env)
	if !ok {
		return nil, &UsageError{Text: "agy isn't installed"}
	}
	if env.RunCommand == nil {
		return nil, errors.New("can't run external commands here")
	}
	ctx, cancel := context.WithTimeout(env.context(), agyUsageTimeout)
	defer cancel()
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, "usage", "--json")
	// A neutral folder, no terminal input: agy must never wait on a prompt.
	cmd.Dir = os.TempDir()
	cmd.Env = agyUsageEnv(env.procEnviron())
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	cmd.Cancel = func() error { terminateProc(cmd); return nil }
	cmd.WaitDelay = 2 * time.Second
	detachFromTerminal(cmd)
	runErr := env.RunCommand(cmd)
	if _, ok := g.liveAgyForSlot(env, slot, false); !ok {
		return nil, &UsageError{Text: "another account is signed in"}
	}
	wins := parseAgyUsageOutput(out.Bytes())
	if runErr != nil || len(wins) == 0 {
		msg := strings.ToLower(errOut.String() + out.String())
		if agyRateLimit.MatchString(msg) {
			return nil, &HTTPError{StatusCode: 429}
		}
		if strings.Contains(msg, "sign in") || !agyTokenFresh(tok, env.now()) {
			// agy couldn't renew its login: opening agy signs in again.
			return nil, ErrPerm
		}
		if runErr != nil {
			return nil, runErr
		}
		return nil, errors.New("agy usage gave no quota")
	}
	g.refreshAgyTier(env, slot, bin)
	return wins, nil
}

// agyUsageEnv is Tori's environment for `agy usage`, without variables that
// redirect agy's login, and with agy's self-update off for the check.
func agyUsageEnv(base []string) []string {
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		drop := false
		for _, d := range agyUsageEnvDrop {
			if strings.EqualFold(k, d) {
				drop = true
			}
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return append(out, "AGY_CLI_DISABLE_AUTO_UPDATE=true")
}

// parseAgyUsageOutput reads the JSON printed by `agy usage --json`. Its buckets
// use snake_case keys; they are renamed to the quota API's keys for parseSummary.
func parseAgyUsageOutput(raw []byte) []Window {
	for i := range raw {
		// A JSON value starts a line; agy may print other lines around it.
		if raw[i] != '{' || (i > 0 && raw[i-1] != '\n') {
			continue
		}
		var doc map[string]any
		if json.NewDecoder(bytes.NewReader(raw[i:])).Decode(&doc) != nil {
			continue
		}
		if !strings.EqualFold(getString(doc, "status"), "SUCCESS") {
			return nil
		}
		data := getMap(getMap(doc, "command"), "data")
		groups, _ := data["groups"].([]any)
		for _, rg := range groups {
			gm, _ := rg.(map[string]any)
			buckets, _ := gm["buckets"].([]any)
			for _, rb := range buckets {
				b, ok := rb.(map[string]any)
				if !ok {
					continue
				}
				for from, to := range map[string]string{
					"remaining_fraction": "remainingFraction",
					"reset_time":         "resetTime",
					"id":                 "bucketId",
				} {
					if v, ok := b[from]; ok {
						if _, has := b[to]; !has {
							b[to] = v
						}
					}
				}
				// agy reports buckets with no reset as 1970; show no timer for them.
				if rt := getString(b, "resetTime"); strings.HasPrefix(rt, "1970-") {
					delete(b, "resetTime")
				}
			}
		}
		return (&Antigravity{}).parseSummary(data)
	}
	return nil
}
