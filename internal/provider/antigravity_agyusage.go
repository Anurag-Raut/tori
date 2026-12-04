package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Anurag-Raut/tori/internal/store"
)

// agyUsageTimeout bounds `agy usage`, which normally answers in a few seconds.
const agyUsageTimeout = 30 * time.Second

// errT3LoginExpired marks a T3 Code login in agy's format whose access token
// has expired. Tori can't renew it itself.
var errT3LoginExpired = errors.New("the T3 Code login's access token has expired")

// agyUsage reads quota for slot by running `agy usage --json`, which renews
// agy's own login when it has expired. Tori never touches the tokens: agy
// does the sign-in work. It only runs while slot is the account signed in to
// agy, and its answer is dropped if agy's login changed to another account.
func (g *Antigravity) agyUsage(env *Env, slot store.Slot) ([]Window, error) {
	// agy reports on whoever is signed in, so the login must match this slot's
	// own fingerprint; an old slot without one can't be told apart.
	if _, ok := g.liveAgyForSlot(env, slot, false); !ok {
		return nil, errors.New("agy is signed in to an unknown account")
	}
	bin, ok := g.binary(env)
	if !ok {
		return nil, errors.New("agy isn't installed")
	}
	if env.RunCommand == nil {
		return nil, errors.New("can't run external commands here")
	}
	ctx, cancel := context.WithTimeout(env.context(), agyUsageTimeout)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, "usage", "--json")
	// A neutral folder, no terminal input: agy must never wait on a prompt.
	cmd.Dir = os.TempDir()
	cmd.Stdout = &out
	detachFromTerminal(cmd)
	if err := env.RunCommand(cmd); err != nil {
		return nil, err
	}
	if _, ok := g.liveAgyForSlot(env, slot, false); !ok {
		return nil, &UsageError{Text: "another account is signed in"}
	}
	wins := parseAgyUsageOutput(out.Bytes())
	if len(wins) == 0 {
		return nil, errors.New("agy usage gave no quota")
	}
	return wins, nil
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
