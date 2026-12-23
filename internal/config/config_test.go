package config

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Anurag-Raut/tori/internal/store"
)

func TestUsageDefaultsAndSetUsage(t *testing.T) {
	root := t.TempDir()

	for _, k := range ToolKeys {
		if !UsageEnabled(root, k) {
			t.Fatalf("expected usage on by default for %s", k)
		}
	}

	if err := SetUsage(root, []string{"claude"}, false); err != nil {
		t.Fatalf("SetUsage failed: %v", err)
	}
	info, err := os.Stat(Path(root))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected config.json mode 0600, got %o", info.Mode().Perm())
	}

	if UsageEnabled(root, "claude") {
		t.Fatal("expected claude usage disabled")
	}
	if !UsageEnabled(root, "codex") {
		t.Fatal("expected codex usage still on")
	}
	if !UsageEnabled(root, "antigravity") {
		t.Fatal("changing another tool must keep antigravity usage on")
	}

	if err := SetUsage(root, []string{"claude"}, true); err != nil {
		t.Fatal(err)
	}
	if !UsageEnabled(root, "claude") {
		t.Fatal("expected claude usage on after re-enabling")
	}
}

func TestAntigravityUsageOnByDefault(t *testing.T) {
	if !UsageEnabled(t.TempDir(), "antigravity") {
		t.Fatal("antigravity meters must be on by default")
	}

	root := t.TempDir()
	// Earlier releases kept a separate consent flag; it no longer matters.
	if err := os.WriteFile(Path(root), []byte(`{"usage":{"antigravity":true},"usageOptIn":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !UsageEnabled(root, "antigravity") {
		t.Fatal("usage.antigravity = true must turn meters on")
	}
	if err := SetUsage(root, []string{"antigravity"}, false); err != nil {
		t.Fatal(err)
	}
	if UsageEnabled(root, "antigravity") {
		t.Fatal("expected antigravity usage off after turning it off")
	}
	if raw := store.ReadJSONMap(Path(root)); raw["usageOptIn"] != nil {
		t.Fatalf("usageOptIn should be dropped, got %v", raw)
	}
	if err := SetUsage(root, []string{"claude"}, false); err != nil {
		t.Fatal(err)
	}
	if UsageEnabled(root, "antigravity") {
		t.Fatal("changing another tool must keep antigravity off")
	}
}

func TestUsageTTLFor(t *testing.T) {
	for key, minutes := range map[string]time.Duration{"claude": 15, "codex": 5, "antigravity": 10} {
		if got := UsageTTLFor(key); got != minutes*time.Minute {
			t.Errorf("%s refresh interval = %v", key, got)
		}
	}
}

func TestDisclaimerLines(t *testing.T) {
	claudeLines := DisclaimerLines([]string{"claude"})
	if len(claudeLines) != 2 || claudeLines[0] != DisclaimerHead || claudeLines[1] != DisclaimerTail {
		t.Fatalf("unexpected claude disclaimer lines: %v", claudeLines)
	}
	joined := strings.Join(DisclaimerLines([]string{"claude", "antigravity"}), "\n")
	for _, want := range []string{DisclaimerHead, DisclaimerNote["antigravity"], DisclaimerTail, "agy usage"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("disclaimer missing %q: %s", want, joined)
		}
	}
	for _, gone := range []string{"internal quota API", "flagged"} {
		if strings.Contains(joined, gone) {
			t.Fatalf("disclaimer still mentions %q", gone)
		}
	}
}
