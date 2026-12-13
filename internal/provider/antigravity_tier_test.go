package provider

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"reflect"
	"testing"
	"time"

	"github.com/Anurag-Raut/tori/internal/store"
)

func TestNormalizeAgyTier(t *testing.T) {
	cases := []struct {
		name string
		id   string
		want string
	}{
		{"Google AI Pro", "g1-pro-tier", "Pro"},
		{"Google AI Ultra", "g1-ultra-tier", "Ultra"},
		{"Google AI Plus", "g1-plus-tier", "Plus"},
		{"Gemini Enterprise", "enterprise-tier", "Enterprise"},
		{"Standard", "free-tier", "Free"},
		{"Google AI Custom", "custom-tier", "Custom"},
	}
	for _, tc := range cases {
		if got := normalizeAgyTier(tc.name, tc.id); got != tc.want {
			t.Errorf("normalizeAgyTier(%q, %q) = %q, want %q", tc.name, tc.id, got, tc.want)
		}
	}
}

func TestShouldCheckAgyTier(t *testing.T) {
	now := time.Unix(1700000000, 0)
	if !shouldCheckAgyTier(store.Meta{}, now) {
		t.Fatal("expected check when never checked")
	}
	if shouldCheckAgyTier(store.Meta{Plan: "Pro", PlanCheckedAt: now.Add(-23 * time.Hour).Unix()}, now) {
		t.Fatal("expected skip within 24h")
	}
	if !shouldCheckAgyTier(store.Meta{Plan: "Pro", PlanCheckedAt: now.Add(-24 * time.Hour).Unix()}, now) {
		t.Fatal("expected check after 24h")
	}
}

func TestAntigravityTierFetchedMaxOncePerDay(t *testing.T) {
	f, tokenFile := expiredAgyFixture(t)
	g := &Antigravity{}
	tierName := "Google AI Pro"
	tierID := "g1-pro-tier"
	acpCalls := 0

	f.env.RunCommand = func(cmd *exec.Cmd) error {
		if len(cmd.Args) >= 2 && cmd.Args[1] == "usage" {
			if err := os.WriteFile(tokenFile, []byte(agyTokenJSONFor("new-access", "rt-work", f.clock.Add(time.Hour))), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := cmd.Stdout.Write([]byte(agyUsageSample + "\n"))
			return err
		}
		if len(cmd.Args) >= 2 && cmd.Args[1] == "acp" {
			acpCalls++
			sc := bufio.NewScanner(cmd.Stdin)
			for sc.Scan() {
				var req map[string]any
				if json.Unmarshal(sc.Bytes(), &req) != nil {
					continue
				}
				switch getString(req, "method") {
				case "initialize":
					_, _ = io.WriteString(cmd.Stdout, `{"jsonrpc":"2.0","id":1,"result":{"authMethods":[{"id":"oauth-personal","name":"Log in with Google"}]}}`+"\n")
				case "authenticate":
					resp, _ := json.Marshal(map[string]any{
						"jsonrpc": "2.0",
						"id":      2,
						"result": map[string]any{
							"_meta": map[string]any{
								"antigravity": map[string]any{
									"tier": map[string]any{
										"name": tierName,
										"id":   tierID,
									},
								},
							},
						},
					})
					_, _ = io.WriteString(cmd.Stdout, string(resp)+"\n")
					return nil
				}
			}
			return nil
		}
		return nil
	}

	entries, _, err := Entries(f.env, g, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if acpCalls != 1 {
		t.Fatalf("acpCalls = %d, want 1", acpCalls)
	}
	if entries[0].Plan == nil || entries[0].Plan.Label != "Pro" {
		t.Fatalf("plan = %+v, want Pro", entries[0].Plan)
	}

	f.clock = f.clock.Add(time.Hour)
	tierName = "Google AI Ultra"
	tierID = "g1-ultra-tier"
	entries, _, err = Entries(f.env, g, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if acpCalls != 1 {
		t.Fatalf("acpCalls after 1h = %d, want 1", acpCalls)
	}
	if entries[0].Plan == nil || entries[0].Plan.Label != "Pro" {
		t.Fatalf("plan after 1h = %+v, want cached Pro", entries[0].Plan)
	}

	f.clock = f.clock.Add(24 * time.Hour)
	entries, _, err = Entries(f.env, g, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if acpCalls != 2 {
		t.Fatalf("acpCalls after 25h = %d, want 2", acpCalls)
	}
	if entries[0].Plan == nil || entries[0].Plan.Label != "Ultra" {
		t.Fatalf("plan after 25h = %+v, want Ultra", entries[0].Plan)
	}

	if !reflect.DeepEqual(entries[0].Plan, &PlanInfo{Label: "Ultra"}) {
		t.Fatalf("unexpected plan %+v", entries[0].Plan)
	}
}
