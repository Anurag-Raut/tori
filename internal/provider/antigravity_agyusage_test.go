package provider

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Anurag-Raut/tori/internal/config"
	"github.com/Anurag-Raut/tori/internal/store"
)

// agyUsageSample is what agy 1.5.24 prints for `agy usage --json`.
const agyUsageSample = `{"conversation_id":"","status":"SUCCESS","response":"Gemini Models\tWeekly Limit Remaining\t64%\n","command":{"name":"usage","data":{"groups":[` +
	`{"name":"Gemini Models","buckets":[` +
	`{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.6382501125335693,"reset_time":"2026-12-08T16:39:55Z"},` +
	`{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":1,"reset_time":"2026-12-04T16:10:58Z"}]},` +
	`{"name":"Claude and GPT models","buckets":[` +
	`{"id":"3p-weekly","window":"weekly","remaining_fraction":0.1,"reset_time":"1970-01-01T00:00:00Z"},` +
	`{"id":"3p-5h","window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]}]}}}`

func TestParseAgyUsageOutput(t *testing.T) {
	want := []Window{
		{Label: "5h", Pct: 0, ResetsAt: "2026-12-04T16:10:58Z"},
		{Label: "7d", Pct: 36.2, ResetsAt: "2026-12-08T16:39:55Z"},
	}
	for name, raw := range map[string]string{
		"plain":      agyUsageSample,
		"with notes": "A new version of agy is available.\n" + agyUsageSample + "\n",
	} {
		if got := parseAgyUsageOutput([]byte(raw)); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, want %+v", name, got, want)
		}
	}
	for _, raw := range []string{"", "not json", `{"status":"ERROR","command":{"data":{}}}`} {
		if got := parseAgyUsageOutput([]byte(raw)); got != nil {
			t.Errorf("%q: got %+v, want nothing", raw, got)
		}
	}
}

// expiredAgyFixture has one saved account signed in to agy whose access token
// has expired, with meters on. Any HTTP request fails the test.
func expiredAgyFixture(t *testing.T) (*agyFixture, string) {
	t.Helper()
	f := newAgyFixture(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Errorf("Tori must not use an expired login itself: %s", req.URL)
		return nil, errors.New("forbidden")
	}))
	tokenFile := filepath.Join(f.env.Home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := store.WriteBytesAtomic(tokenFile, []byte(agyTokenJSONFor("old-access", "rt-work", f.clock.Add(-time.Hour))), 0o600, false); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Antigravity{}).Add(f.env, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	if err := config.SetUsage(f.env.Root, []string{"antigravity"}, true); err != nil {
		t.Fatal(err)
	}
	return f, tokenFile
}

func TestAntigravityExpiredLoginReadViaAgyUsage(t *testing.T) {
	f, tokenFile := expiredAgyFixture(t)
	g := &Antigravity{}
	var ran [][]string
	f.env.RunCommand = func(cmd *exec.Cmd) error {
		ran = append(ran, cmd.Args)
		if cmd.Stdin != nil {
			t.Error("agy usage must get no terminal input")
		}
		// agy renews its own login and answers.
		if err := os.WriteFile(tokenFile, []byte(agyTokenJSONFor("new-access", "rt-work", f.clock.Add(time.Hour))), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := cmd.Stdout.Write([]byte(agyUsageSample + "\n"))
		return err
	}
	entries, _, err := Entries(f.env, g, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{f.bin, "usage", "--json"}}; !reflect.DeepEqual(ran, want) {
		t.Fatalf("ran %v, want %v", ran, want)
	}
	u := entries[0].Usage
	if u == nil || u.Error != nil || len(u.Windows) != 2 || u.Windows[0].Pct != 0 || u.Windows[1].Pct != 36.2 {
		t.Fatalf("usage = %+v", u)
	}
}

func TestAntigravityAgyUsageFailureSaysOpenAgy(t *testing.T) {
	f, _ := expiredAgyFixture(t)
	g := &Antigravity{}
	runs := 0
	f.env.RunCommand = func(*exec.Cmd) error {
		runs++
		return errors.New("exit status 1")
	}
	entries, _, err := Entries(f.env, g, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if u := entries[0].Usage; runs != 1 || u == nil || u.Error == nil || *u.Error != g.PermError() {
		t.Fatalf("runs=%d usage=%+v, want the %q hint", runs, u, g.PermError())
	}
}

func TestAntigravityAgyUsageDroppedAfterAccountChange(t *testing.T) {
	f, tokenFile := expiredAgyFixture(t)
	g := &Antigravity{}
	f.env.RunCommand = func(cmd *exec.Cmd) error {
		// Someone signed in to another account in agy meanwhile.
		if err := os.WriteFile(tokenFile, []byte(agyTokenJSONFor("other", "rt-other", f.clock.Add(time.Hour))), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := cmd.Stdout.Write([]byte(agyUsageSample))
		return err
	}
	slots, err := g.Slots(f.env)
	if err != nil || len(slots) != 1 {
		t.Fatalf("slots %v err=%v", slots, err)
	}
	_, err = g.Fetch(f.env, slots[0], false, nil)
	var ue *UsageError
	if !errors.As(err, &ue) || ue.Text != "another account is signed in" {
		t.Fatalf("err = %v, want another account", err)
	}
}

// An expired agy-format T3 Code login used to hide the "open agy to renew"
// hint behind its own error, which the picker showed as "offline".
func TestExpiredCLILoginShowsRenewHint(t *testing.T) {
	g := &Antigravity{}
	f := newT3Fixture(t, "ok")
	f.useCLIRuntime(t)
	tg := t3Target(t, f)
	slot := store.Slot{Number: 1, Dir: filepath.Join(f.env.Root, "antigravity", "accounts", "1")}
	if err := os.MkdirAll(slot.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f.env.DisableNetwork = false // Fetch only runs with network on; this login needs none.
	raw := cliLoginJSON("rt-a", "", "2000-01-01T00:00:00Z")
	if err := g.saveLogin(f.env, &slot, tg, liveLogin{raw: raw, fp: fingerprintOf("rt-a")}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Fetch(f.env, slot, true, nil); !errors.Is(err, ErrPerm) {
		t.Fatalf("active: err = %v, want ErrPerm", err)
	}
	_, err := g.Fetch(f.env, slot, false, nil)
	var ue *UsageError
	if !errors.As(err, &ue) || ue.Text != "not signed in" {
		t.Fatalf("inactive: err = %v, want not signed in", err)
	}
}
