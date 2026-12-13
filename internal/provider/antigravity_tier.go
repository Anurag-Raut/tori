package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Anurag-Raut/tori/internal/store"
)

const (
	agyTierTTL     = 24 * time.Hour
	agyTierTimeout = 15 * time.Second
)

func shouldCheckAgyTier(m store.Meta, now time.Time) bool {
	if m.PlanCheckedAt <= 0 {
		return true
	}
	return now.Unix()-m.PlanCheckedAt >= int64(agyTierTTL/time.Second)
}

func normalizeAgyTier(name, id string) string {
	combined := strings.ToLower(strings.TrimSpace(name + " " + id))
	switch {
	case strings.Contains(combined, "ultra"):
		return "Ultra"
	case strings.Contains(combined, "pro"):
		return "Pro"
	case strings.Contains(combined, "plus"):
		return "Plus"
	case strings.Contains(combined, "enterprise"):
		return "Enterprise"
	case strings.Contains(combined, "free"), strings.Contains(combined, "standard"):
		return "Free"
	}
	cleaned := strings.TrimSpace(name)
	for _, prefix := range []string{"Google AI ", "Gemini "} {
		if len(cleaned) > len(prefix) && strings.EqualFold(cleaned[:len(prefix)], prefix) {
			cleaned = strings.TrimSpace(cleaned[len(prefix):])
		}
	}
	return cleaned
}

func (g *Antigravity) refreshAgyTier(env *Env, slot store.Slot, bin string) {
	now := env.now()
	if !shouldCheckAgyTier(slot.Meta, now) || env.RunCommand == nil {
		return
	}
	tier, ok := g.fetchAgyTier(env, bin)
	if !ok {
		return
	}
	if _, stillLive := g.liveAgyForSlot(env, slot, false); !stillLive {
		return
	}
	metaPath := filepath.Join(slot.Dir, "meta.json")
	meta := slot.Meta
	_ = store.ReadJSON(metaPath, &meta)
	meta.PlanCheckedAt = now.Unix()
	if tier != "" {
		meta.Plan = tier
	}
	_ = store.WriteJSONAtomic(metaPath, meta, 0o600, false)
}

func (g *Antigravity) fetchAgyTier(env *Env, bin string) (string, bool) {
	ctx, cancel := context.WithTimeout(env.context(), agyTierTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "acp")
	cmd.Dir = os.TempDir()
	cmd.Env = agyUsageEnv(env.procEnviron())
	cmd.Cancel = func() error { terminateProc(cmd); return nil }
	cmd.WaitDelay = 2 * time.Second
	detachFromTerminal(cmd)

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return "", false
	}
	defer stdinR.Close()
	var closeOnce sync.Once
	closeStdin := func() { closeOnce.Do(func() { _ = stdinW.Close() }) }
	defer closeStdin()

	stdoutR, stdoutW := io.Pipe()
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = io.Discard

	doneCh := make(chan error, 1)
	go func() {
		defer stdoutW.Close()
		doneCh <- env.RunCommand(cmd)
	}()

	msgCh := make(chan map[string]any, 8)
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		defer close(msgCh)
		sc := bufio.NewScanner(stdoutR)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if !strings.HasPrefix(line, "{") {
				continue
			}
			var doc map[string]any
			if json.Unmarshal([]byte(line), &doc) == nil {
				msgCh <- doc
			}
		}
		_, _ = io.Copy(io.Discard, stdoutR)
	}()

	waitForID := func(want float64) (map[string]any, bool) {
		for {
			select {
			case <-ctx.Done():
				return nil, false
			case msg, ok := <-msgCh:
				if !ok {
					return nil, false
				}
				if id, ok := msg["id"].(float64); ok && id == want {
					return msg, true
				}
			}
		}
	}

	finish := func() {
		closeStdin()
		cancel()
		<-doneCh
		for range msgCh {
		}
		<-scanDone
	}

	if _, err := io.WriteString(stdinW, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}`+"\n"); err != nil {
		finish()
		return "", false
	}
	initResp, ok := waitForID(1)
	if !ok {
		finish()
		return "", false
	}
	initRes := getMap(initResp, "result")
	methodID := pickAgyAuthMethod(initRes)
	if methodID == "" {
		finish()
		return "", true
	}

	req, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "authenticate",
		"params":  map[string]any{"methodId": methodID},
	})
	if _, err := io.WriteString(stdinW, string(req)+"\n"); err != nil {
		finish()
		return "", false
	}
	authResp, ok := waitForID(2)
	finish()
	if !ok {
		return "", false
	}
	res := getMap(authResp, "result")
	tierObj := getMap(getMap(getMap(res, "_meta"), "antigravity"), "tier")
	return normalizeAgyTier(getString(tierObj, "name"), getString(tierObj, "id")), true
}

func pickAgyAuthMethod(initRes map[string]any) string {
	methods, _ := initRes["authMethods"].([]any)
	fallback := ""
	for _, raw := range methods {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id := getString(m, "id")
		if id == "oauth-personal" {
			return id
		}
		if fallback == "" && strings.HasPrefix(id, "oauth-") {
			fallback = id
		}
	}
	return fallback
}
