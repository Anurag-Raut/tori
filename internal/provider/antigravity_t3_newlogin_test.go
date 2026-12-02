package provider

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anurag-Raut/tori/internal/store"
)

// useLegacyRuntime points the fixture's instance at a fake old-style runtime
// (server plus localharness_external), whose login is acp_token.json.
func (f *t3Fixture) useLegacyRuntime(t *testing.T) {
	t.Helper()
	server, harness := t3ExeNames(f.env)
	f.bin = fakeRuntimeLink(t, server)
	touch(t, filepath.Join(filepath.Dir(f.bin), harness))
	f.writeSettings(t, map[string]any{
		"antigravity": map[string]any{"driver": "antigravity", "enabled": true, "config": map[string]any{"binaryPath": f.bin}},
	})
}

// useCLIRuntime points the instance at a fake agy CLI, whose login is
// antigravity-oauth-token.
func (f *t3Fixture) useCLIRuntime(t *testing.T) {
	t.Helper()
	f.bin = fakeRuntimeLink(t, "agy")
	f.writeSettings(t, map[string]any{
		"antigravity": map[string]any{"driver": "antigravity", "enabled": true, "config": map[string]any{"binaryPath": f.bin}},
	})
}

func (f *t3Fixture) cliPath() string { return t3TokenFile(f.profile, true) }
func (f *t3Fixture) oldPath() string { return t3TokenFile(f.profile, false) }

func writeFile(t *testing.T, p string, raw []byte) {
	t.Helper()
	if err := store.WriteBytesAtomic(p, raw, 0o600, false); err != nil {
		t.Fatal(err)
	}
}

// cliLoginJSON is a login in agy's format.
func cliLoginJSON(rt, email, expiry string) []byte {
	s := `{"token":{"access_token":"AT-` + rt + `","token_type":"Bearer","refresh_token":"` + rt + `","expiry":"` + expiry + `"},"auth_method":"consumer"`
	if email != "" {
		s += `,"id_token_email":"` + email + `"`
	}
	return []byte(s + "}")
}

func t3Target(t *testing.T, f *t3Fixture) Target {
	t.Helper()
	for _, tg := range (&Antigravity{}).Targets(f.env) {
		if tg.IsT3() {
			return tg
		}
	}
	t.Fatal("no T3 target")
	return Target{}
}

const farFuture = "2099-01-01T00:00:00Z"

func TestT3LoginFormatDetection(t *testing.T) {
	if !t3LoginIsCLI(cliLoginJSON("r", "", farFuture)) || t3LoginIsCLI(t3LoginJSON("r")) || t3LoginIsCLI([]byte("nope")) {
		t.Fatal("format detection wrong")
	}
	l, ok := parseT3LoginAny(cliLoginJSON("rt-1", "a@example.com", farFuture), "x")
	if !ok || l.fp != fingerprintOf("rt-1") || l.email != "a@example.com" {
		t.Fatalf("cli parse = %+v", l)
	}
	l, ok = parseT3LoginAny(t3LoginJSON("rt-2"), "x")
	if !ok || l.fp != fingerprintOf("rt-2") || l.email != "" {
		t.Fatalf("old parse = %+v", l)
	}
}

func TestT3ReadLiveFollowsRuntime(t *testing.T) {
	g := &Antigravity{}
	f := newT3Fixture(t, "ok")
	f.useCLIRuntime(t)
	tg := t3Target(t, f)
	writeFile(t, f.cliPath(), cliLoginJSON("rt-new", "a@example.com", farFuture))
	writeFile(t, f.oldPath(), t3LoginJSON("rt-old"))
	l, ok := g.readLive(f.env, tg)
	if !ok || l.fp != fingerprintOf("rt-new") || l.email != "a@example.com" || l.where != f.cliPath() {
		t.Fatalf("cli readLive = %+v ok=%v", l, ok)
	}
	if err := os.Remove(f.cliPath()); err != nil {
		t.Fatal(err)
	}
	if _, ok := g.readLive(f.env, tg); ok {
		t.Fatal("stale acp_token.json must be ignored by the CLI runtime")
	}

	f.useLegacyRuntime(t)
	tg = t3Target(t, f)
	writeFile(t, f.cliPath(), cliLoginJSON("rt-new", "a@example.com", farFuture))
	l, ok = g.readLive(f.env, tg)
	if !ok || l.fp != fingerprintOf("rt-old") || l.where != f.oldPath() {
		t.Fatalf("old readLive = %+v ok=%v", l, ok)
	}
	if err := os.Remove(f.oldPath()); err != nil {
		t.Fatal(err)
	}
	if _, ok := g.readLive(f.env, tg); ok {
		t.Fatal("the CLI login file must be ignored by the old runtime")
	}
}

func TestT3WriteLiveFollowsRuntime(t *testing.T) {
	g := &Antigravity{}
	f := newT3Fixture(t, "ok")
	f.useCLIRuntime(t)
	tg := t3Target(t, f)
	newLogin, oldLogin := cliLoginJSON("rt-new", "", farFuture), t3LoginJSON("rt-old")

	if err := g.writeLive(f.env, tg, newLogin, liveLogin{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(f.cliPath()); !bytes.Equal(got, newLogin) {
		t.Fatalf("cli file = %q", got)
	}
	if fileExists(f.oldPath()) {
		t.Fatal("old file written for the CLI runtime")
	}
	err := g.writeLive(f.env, tg, oldLogin, liveLogin{})
	if err == nil || !strings.Contains(err.Error(), "different Antigravity runtime") {
		t.Fatalf("mismatch err = %v", err)
	}
	if got, _ := os.ReadFile(f.cliPath()); !bytes.Equal(got, newLogin) || fileExists(f.oldPath()) {
		t.Fatal("a mismatched login was written")
	}

	f.useLegacyRuntime(t)
	tg = t3Target(t, f)
	if err := g.writeLive(f.env, tg, newLogin, liveLogin{}); err == nil {
		t.Fatal("a CLI login must not be written for the old runtime")
	}
	if fileExists(f.oldPath()) {
		t.Fatal("old file written by a mismatched login")
	}
	if err := g.writeLive(f.env, tg, oldLogin, liveLogin{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(f.oldPath()); !bytes.Equal(got, oldLogin) {
		t.Fatalf("old file = %q", got)
	}
}

func TestT3NewLoginMatchesSlotAndIsCurrent(t *testing.T) {
	g := &Antigravity{}
	f := newT3Fixture(t, "ok")
	f.useCLIRuntime(t)
	f.env.Targets = []string{"t3:antigravity"}
	accts := []store.Slot{
		{Number: 1, Dir: filepath.Join(f.env.Root, "s1"), Meta: store.Meta{Email: "a@example.com", Fingerprints: map[string]string{"t3:antigravity": fingerprintOf("rt-a")}}},
		{Number: 2, Dir: filepath.Join(f.env.Root, "s2"), Meta: store.Meta{Email: "b@example.com"}},
	}
	writeFile(t, f.cliPath(), cliLoginJSON("rt-a", "", farFuture))
	if live := g.liveSlots(f.env, accts); live["t3:antigravity"] != 1 {
		t.Fatalf("liveSlots = %v", live)
	}
	if cur := g.Current(f.env, accts); cur == nil || *cur != 1 {
		t.Fatalf("Current = %v", cur)
	}
	if got := g.SignedInTargets(f.env, accts[0]); len(got) != 1 || got[0] != "T3 Code" {
		t.Fatalf("SignedInTargets = %v", got)
	}
	// A rotated token still matches by the login's own email.
	writeFile(t, f.cliPath(), cliLoginJSON("rt-rotated", "b@example.com", farFuture))
	if live := g.liveSlots(f.env, accts); live["t3:antigravity"] != 2 {
		t.Fatalf("liveSlots by email = %v", live)
	}
}

func TestT3ExchangeAndEmailNewFormat(t *testing.T) {
	g := &Antigravity{}
	env, _ := newTestEnv(t, nil)
	var tokenHits, infoHits atomic.Int32
	env.DisableNetwork = false
	env.HTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == agyUserinfoURL {
			infoHits.Add(1)
			if req.Header.Get("Authorization") != "Bearer AT-rt-fresh" {
				t.Errorf("auth = %q", req.Header.Get("Authorization"))
			}
			return jsonResponse(200, map[string]any{"email": "found@example.com"}), nil
		}
		tokenHits.Add(1)
		t.Errorf("unexpected request %s", req.URL)
		return jsonResponse(500, nil), nil
	})}
	fresh := cliLoginJSON("rt-fresh", "", farFuture)
	tok, err := g.t3ExchangeToken(env, fresh)
	if err != nil || tok.access != "AT-rt-fresh" || tokenHits.Load() != 0 {
		t.Fatalf("tok=%+v err=%v hits=%d", tok, err, tokenHits.Load())
	}
	if email, err := g.t3Email(env, fresh); err != nil || email != "found@example.com" || infoHits.Load() != 1 {
		t.Fatalf("email=%q err=%v", email, err)
	}
	// The login's own email needs no network at all.
	infoHits.Store(0)
	if email, err := g.t3Email(env, cliLoginJSON("rt-fresh", "own@example.com", farFuture)); err != nil || email != "own@example.com" || infoHits.Load() != 0 {
		t.Fatalf("email=%q err=%v", email, err)
	}
	// An expired token is not refreshed.
	old := cliLoginJSON("rt-old", "", env.now().Add(-time.Hour).UTC().Format(time.RFC3339))
	if _, err := g.t3ExchangeToken(env, old); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired err = %v", err)
	}
	if _, err := g.t3Email(env, old); err == nil || tokenHits.Load() != 0 {
		t.Fatalf("expired email err = %v", err)
	}
	// With the network off, a fresh token is not used.
	env.DisableNetwork = true
	if _, err := g.t3ExchangeToken(env, fresh); err == nil {
		t.Fatal("network off must fail")
	}
}

func TestT3LoginsForSlotIncludesNewFormat(t *testing.T) {
	g := &Antigravity{}
	f := newT3Fixture(t, "ok")
	tg := t3Target(t, f)
	slot := store.Slot{Number: 1, Dir: filepath.Join(f.env.Root, "antigravity", "accounts", "1"),
		Meta: store.Meta{Email: "a@example.com"}}
	if err := os.MkdirAll(slot.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := cliLoginJSON("rt-a", "a@example.com", farFuture)
	if err := g.saveLogin(f.env, &slot, tg, liveLogin{raw: raw, fp: fingerprintOf("rt-a")}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.cliPath(), raw)
	got := g.t3LoginsForSlot(f.env, slot)
	if len(got) != 1 || !bytes.Equal(got[0], raw) {
		t.Fatalf("logins = %q", got)
	}
}

func TestActivateOldSavedT3LoginForCLIRuntimeSignsInAgain(t *testing.T) {
	g := &Antigravity{}
	f := newBothFixture(t)
	f.emails["rt-t3-old"] = "a@example.com"
	f.env.Targets = []string{"t3:antigravity"}
	old := t3LoginJSON("rt-t3-old")
	f.setT3(t, old)
	if _, err := g.Add(f.env, nil); err != nil { // saves the old-format login
		t.Fatal(err)
	}
	slot := mustSlot(t, g, f.env, 1)
	if _, has, _ := g.savedLoginFor(f.env, slot, t3Target(t, f.t3Fixture)); !has {
		t.Fatal("old login should be usable on the old runtime")
	}
	f.setT3(t, t3LoginJSON("rt-other")) // something else is live now

	// T3 Code moves to the agy CLI runtime.
	f.useCLIRuntime(t)
	tg := t3Target(t, f.t3Fixture)
	if _, has, err := g.savedLoginFor(f.env, slot, tg); err != nil || has {
		t.Fatalf("old saved login must not count on the CLI runtime (has=%v err=%v)", has, err)
	}
	_, err := g.Activate(f.env, slot, []store.Slot{slot}, nil)
	// The fake runtime can't yet produce an agy-format login, so the sign-in
	// may fail; what matters is that it is tried and the old blob is not written.
	if fileExists(f.cliPath()) {
		if got, _ := os.ReadFile(f.cliPath()); !t3LoginIsCLI(got) {
			t.Fatalf("non-agy login written to %s", f.cliPath())
		}
	}
	if len(f.calls(t)) == 0 && err == nil {
		t.Fatal("expected a sign-in attempt")
	}
	if !strings.Contains(f.out.String(), "new Antigravity runtime; sign in to") {
		t.Fatalf("no notice said: %q", f.out.String())
	}
}

// An inactive account whose only T3 Code login is agy-format with an expired
// access token keeps its cached reading, like agy.
func TestCanFetchUsageSkipsExpiredCLILogin(t *testing.T) {
	g := &Antigravity{}
	f := newT3Fixture(t, "ok")
	f.useCLIRuntime(t)
	tg := t3Target(t, f)
	slot := store.Slot{Number: 1, Dir: filepath.Join(f.env.Root, "antigravity", "accounts", "1")}
	if err := os.MkdirAll(slot.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	save := func(expiry string) {
		raw := cliLoginJSON("rt-a", "", expiry)
		if err := g.saveLogin(f.env, &slot, tg, liveLogin{raw: raw, fp: fingerprintOf("rt-a")}); err != nil {
			t.Fatal(err)
		}
	}
	save("2000-01-01T00:00:00Z")
	if g.CanFetchUsage(f.env, slot, false) {
		t.Fatal("an expired agy-format T3 login must not be fetched")
	}
	save(farFuture)
	if !g.CanFetchUsage(f.env, slot, false) {
		t.Fatal("a fresh agy-format T3 login should be fetched")
	}
}
