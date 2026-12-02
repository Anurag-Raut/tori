package provider

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Anurag-Raut/tori/internal/store"
)

// bothFixture has agy (keyring login) and one T3 Code instance, with a fake
// Google that answers email lookups by refresh token.
type bothFixture struct {
	*t3Fixture
	keyring *memKeyring
	warns   []string
	ran     [][]string
	emails  map[string]string // refresh token -> email
	mu      sync.Mutex
	lookups []string
}

func newBothFixture(t *testing.T) *bothFixture {
	t.Helper()
	f := &bothFixture{t3Fixture: newT3Fixture(t, "ok"), keyring: newMemKeyring(), emails: map[string]string{}}
	env := f.env
	bin := filepath.Join(env.Home, ".local", "bin", "agy")
	if err := store.WriteBytesAtomic(bin, []byte("stub"), 0o700, false); err != nil {
		t.Fatal(err)
	}
	f.useLegacyRuntime(t) // these tests use the old acp_token.json login
	env.Keyring = f.keyring
	env.DisableNetwork = false
	env.RunCommand = func(cmd *exec.Cmd) error { f.ran = append(f.ran, cmd.Args); return nil }
	env.Warn = func(m string) { f.warns = append(f.warns, m) }
	env.HTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch req.URL.String() {
		case "https://oauth2.googleapis.com/token":
			body, _ := io.ReadAll(req.Body)
			form, _ := url.ParseQuery(string(body))
			rt := form.Get("refresh_token")
			if form.Get("grant_type") != "refresh_token" || form.Get("client_id") != "cid" || form.Get("client_secret") != "csecret" {
				return jsonResponse(400, map[string]any{}), nil
			}
			if _, ok := f.emails[rt]; !ok {
				return jsonResponse(500, map[string]any{}), nil
			}
			return jsonResponse(200, map[string]any{"access_token": "AT-for-" + rt}), nil
		case agyUserinfoURL:
			f.lookups = append(f.lookups, req.Header.Get("Authorization"))
			rt := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer AT-for-")
			return jsonResponse(200, map[string]any{"email": f.emails[rt]}), nil
		}
		t.Errorf("unexpected request %s", req.URL)
		return jsonResponse(500, nil), nil
	})}
	return f
}

func (f *bothFixture) agyLive() string { return f.keyring.items[agyKeyringKey] }

func (f *bothFixture) t3Path() string {
	return filepath.Join(f.profile, "antigravity-acp", "acp_token.json")
}

func (f *bothFixture) setT3(t *testing.T, raw []byte) {
	t.Helper()
	if err := store.WriteBytesAtomic(f.t3Path(), raw, 0o600, false); err != nil {
		t.Fatal(err)
	}
}

func (f *bothFixture) t3Live() []byte { raw, _ := os.ReadFile(f.t3Path()); return raw }

func TestBothTargetsGroupByEmailAndSwapExactBytes(t *testing.T) {
	f := newBothFixture(t)
	g := &Antigravity{}
	f.emails["rt-t3a"], f.emails["rt-t3b"] = "a@example.com", "b@example.com"
	a, b := agyLoginJSON("rt-a", "a@example.com"), agyLoginJSON("rt-b", "b@example.com")
	ta, tb := t3LoginJSON("rt-t3a"), t3LoginJSON("rt-t3b")

	f.keyring.items[agyKeyringKey] = a
	f.setT3(t, ta)
	out, err := g.Add(f.env, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.keyring.items[agyKeyringKey] = b
	f.setT3(t, tb)
	out2, err := g.Add(f.env, []string{"second"})
	if err != nil {
		t.Fatal(err)
	}
	slots, _ := g.Slots(f.env)
	if len(slots) != 2 {
		t.Fatalf("agy and T3 Code of one account must share a slot, got %d slots\n%v\n%v", len(slots), out, out2)
	}
	for _, s := range slots {
		if len(s.Meta.Fingerprints) != 2 || s.Meta.Email == "" {
			t.Fatalf("slot %d meta = %+v", s.Number, s.Meta)
		}
	}
	if cur := (&agyFixture{env: f.env}).current(t); cur != 2 {
		t.Fatalf("current = %d", cur)
	}
	if got := g.SignedInTargets(f.env, slots[1]); !reflect.DeepEqual(got, []string{"agy", "T3 Code"}) {
		t.Fatalf("live on %v", got)
	}

	var stdout strings.Builder
	f.env.Stdout = &stdout
	sw, err := Switch(f.env, g, "1")
	if err != nil {
		t.Fatal(err)
	}
	if f.agyLive() != a || !bytes.Equal(f.t3Live(), ta) {
		t.Fatalf("live logins are not account 1's exact bytes")
	}
	if len(f.ran) != 0 || len(f.calls(t)) != 0 || strings.Contains(stdout.String(), "open this link") {
		t.Fatalf("a saved login must not sign in: ran=%q runtime=%v", f.ran, f.calls(t))
	}
	if st, _ := os.Stat(f.t3Path()); runtimeNotWindows() && st.Mode().Perm() != 0o600 {
		t.Fatalf("T3 login mode = %v", st.Mode().Perm())
	}
	if stdout.Len() != 0 {
		t.Fatalf("a saved-login swap must print nothing, got:\n%s", stdout.String())
	}
	text := strings.Join(sw, "\n")
	if !strings.Contains(text, "Restart agy and the Antigravity App.") || !strings.Contains(text, "Restart T3 Code or start a new chat.") {
		t.Fatalf("out = %v", sw)
	}
	if _, err := Switch(f.env, g, "2"); err != nil {
		t.Fatal(err)
	}
	if f.agyLive() != b || !bytes.Equal(f.t3Live(), tb) {
		t.Fatal("live logins are not account 2's exact bytes")
	}
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	if f.agyLive() != a || !bytes.Equal(f.t3Live(), ta) {
		t.Fatal("round trip changed the bytes")
	}

	// Encrypted at rest; the one-time access token was never stored.
	assertNoPlaintext(t, f.env.Root, "rt-a", "rt-b", "rt-t3a", "rt-t3b", "csecret", "AT-for-")
	assertNoPlaintext(t, f.t3, "AT-for-")
	all := stdout.String() + strings.Join(out, "\n") + strings.Join(out2, "\n") + text + strings.Join(f.warns, "\n")
	for _, s := range []string{"rt-a", "rt-b", "rt-t3", "csecret", "AT-for-"} {
		if strings.Contains(all, s) {
			t.Fatalf("output contains %q", s)
		}
	}
	if len(f.lookups) != 2 {
		t.Fatalf("expected one lookup per new T3 login, got %d", len(f.lookups))
	}
}

func runtimeNotWindows() bool { return os.PathSeparator == '/' }

func TestT3ResavesCurrentLoginAndWarnsWhenUnsaved(t *testing.T) {
	f := newBothFixture(t)
	g := &Antigravity{}
	f.env.Targets = []string{"t3:antigravity"}
	f.emails["rt-t3a"], f.emails["rt-t3b"] = "a@example.com", "b@example.com"
	f.setT3(t, t3LoginJSON("rt-t3a"))
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	f.setT3(t, t3LoginJSON("rt-t3b"))
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	// T3 Code refreshed account 2's login (same token, new bytes): it is kept on switch.
	changed := bytes.Replace(t3LoginJSON("rt-t3b"), []byte("proj"), []byte("proj2"), 1)
	f.setT3(t, changed)
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := Switch(f.env, g, "2"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f.t3Live(), changed) {
		t.Fatal("the current login was not re-saved before switching")
	}
	// A login nobody saved is reported.
	f.setT3(t, t3LoginJSON("rt-stranger"))
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	if want := "The current T3 Code login isn't saved; run `tori g add` first to keep it."; !slices.Contains(f.warns, want) {
		t.Fatalf("warnings = %q", f.warns)
	}
	f.env.ProcessRunning = func(p string) bool { return p == "t3" }
	if _, err := Switch(f.env, g, "2"); err != nil {
		t.Fatal(err)
	}
	if want := "T3 Code is running; restart it now so it doesn't keep using the old login."; !slices.Contains(f.warns, want) {
		t.Fatalf("warnings = %q", f.warns)
	}
}

func TestT3SignsInFreshOnlyWithoutSavedLogin(t *testing.T) {
	f := newBothFixture(t)
	g := &Antigravity{}
	f.emails["rt-t3-new"] = "a@example.com"
	a := agyLoginJSON("rt-a", "a@example.com")
	f.keyring.items[agyKeyringKey] = a
	f.env.Targets = []string{TargetAgy}
	if _, err := g.Add(f.env, nil); err != nil { // only agy is saved for this account
		t.Fatal(err)
	}
	f.keyring.items[agyKeyringKey] = agyLoginJSON("rt-b", "b@example.com")
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	old := t3LoginJSON("rt-t3-old")
	f.setT3(t, old)
	f.rt = "rt-t3-new"

	f.env.Targets = []string{TargetAgy, "t3:antigravity"}
	out, err := Switch(f.env, g, "1")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"initialize", "authenticate"}; !reflect.DeepEqual(f.calls(t), want) {
		t.Fatalf("runtime calls = %v: sign-in must not log out", f.calls(t))
	}
	if !bytes.Equal(f.t3Live(), t3LoginJSON("rt-t3-new")) || f.agyLive() != a {
		t.Fatal("logins not swapped in")
	}
	if left, _ := os.ReadDir(filepath.Join(f.env.Root, "tmp")); len(left) != 0 {
		t.Fatalf("temporary profile left: %v", left)
	}
	slot := mustSlot(t, g, f.env, 1)
	if len(slot.Meta.Fingerprints) != 2 {
		t.Fatalf("T3 login not captured: %+v", slot.Meta)
	}
	if !slices.Contains(f.warns, "The current T3 Code login isn't saved; run `tori g add` first to keep it.") {
		t.Fatalf("warnings = %q", f.warns)
	}
	_ = out
	// Account 2 has no T3 login yet either; it signs in once.
	f.emails["rt-t3-b"] = "b@example.com"
	f.rt = "rt-t3-b"
	if _, err := Switch(f.env, g, "2"); err != nil {
		t.Fatal(err)
	}
	// From now on both are silent swaps.
	n := len(f.calls(t))
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	if len(f.calls(t)) != n {
		t.Fatalf("a second runtime sign-in happened")
	}
}

func TestT3EmailLookupFailureSavesWithoutEmail(t *testing.T) {
	f := newBothFixture(t) // the fake Google doesn't know this token: 500
	g := &Antigravity{}
	f.setT3(t, t3LoginJSON("rt-unknown"))
	out, err := g.Add(f.env, nil)
	if err != nil || !strings.Contains(strings.Join(out, "\n"), "Saved without an email") {
		t.Fatalf("out=%v err=%v", out, err)
	}
	slot := mustSlot(t, g, f.env, 1)
	if slot.Meta.Email != "" || len(slot.Meta.Fingerprints) != 1 {
		t.Fatalf("meta = %+v", slot.Meta)
	}
	// Re-adding finds the same slot by fingerprint, with no new lookup.
	n := len(f.lookups)
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	if slots, _ := g.Slots(f.env); len(slots) != 1 || len(f.lookups) != n {
		t.Fatalf("slots=%d lookups=%d", len(slots), len(f.lookups))
	}
}

func TestT3EmailLookupWithTestServer(t *testing.T) {
	var gotForm url.Values
	var gotAuth string
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotForm, _ = url.ParseQuery(string(body))
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Errorf("bad token request %s %s", r.Method, r.Header.Get("Content-Type"))
		}
		_, _ = w.Write([]byte(`{"access_token":"tmp-access","expires_in":3599}`))
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"email":" Person@Example.com "}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	oldAllowed, oldInfo := tokenURIAllowed, googleUserinfoURL
	tokenURIAllowed = func(string) bool { return true }
	googleUserinfoURL = srv.URL + "/userinfo"
	defer func() { tokenURIAllowed, googleUserinfoURL = oldAllowed, oldInfo }()

	env, _ := newTestEnv(t, http.DefaultTransport)
	raw := []byte(`{"client_id":"cid","client_secret":"cs","refresh_token":"rt-1","token_uri":"` + srv.URL + `/token","scopes":["x"],"project_id":"p"}`)
	email, err := (&Antigravity{}).t3Email(env, raw)
	if err != nil || email != "Person@Example.com" {
		t.Fatalf("email=%q err=%v", email, err)
	}
	if gotForm.Get("grant_type") != "refresh_token" || gotForm.Get("client_id") != "cid" || gotForm.Get("client_secret") != "cs" || gotForm.Get("refresh_token") != "rt-1" {
		t.Fatalf("form = %v", gotForm)
	}
	if gotAuth != "Bearer tmp-access" {
		t.Fatalf("auth = %q", gotAuth)
	}
	// Nothing is written anywhere.
	if _, err := os.Stat(env.Root); err == nil {
		t.Fatal("lookup wrote files")
	}
}

func TestTokenAddressIsRestrictedToGoogle(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://oauth2.googleapis.com/token":              true,
		"https://accounts.google.com/o/oauth2/token":       true,
		"http://oauth2.googleapis.com/token":               false,
		"https://evil.example/token":                       false,
		"https://oauth2.googleapis.com.evil.example/token": false,
		"https://user@oauth2.googleapis.com/token":         false,
	} {
		if got := tokenURIAllowed(raw); got != want {
			t.Errorf("%s: %v, want %v", raw, got, want)
		}
	}
	env, _ := newTestEnv(t, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("must not send anything to %s", r.URL)
		return nil, io.EOF
	}))
	raw := []byte(`{"client_id":"c","client_secret":"s","refresh_token":"r","token_uri":"https://evil.example/token"}`)
	if _, err := (&Antigravity{}).t3Email(env, raw); err == nil || strings.Contains(err.Error(), "evil") && strings.Contains(err.Error(), "s") && strings.Contains(err.Error(), "refresh") {
		t.Fatalf("err = %v", err)
	}
}

func TestAddCapturesAllTargetsIgnoringRememberedSelection(t *testing.T) {
	f := newBothFixture(t)
	g := &Antigravity{}
	// Remember only agy as the last switch/login target.
	f.keyring.items[agyKeyringKey] = agyLoginJSON("rt-agy-1", "a@example.com")
	f.env.Targets = []string{TargetAgy}
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	// Persist remembered target = agy via a switch.
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	if rem := g.Remembered(f.env); len(rem) != 1 || rem[0] != TargetAgy {
		t.Fatalf("remembered = %v", rem)
	}
	// Now clear env.Targets and put a live T3 login for the same account.
	// `tori g add` with no flags must still capture T3 as well as agy.
	f.env.Targets = nil
	f.emails["rt-t3-1"] = "a@example.com"
	f.setT3(t, t3LoginJSON("rt-t3-1"))
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	slot := mustSlot(t, g, f.env, 1)
	if len(slot.Meta.Fingerprints) != 2 {
		t.Fatalf("expected both agy and T3 captured, got %+v", slot.Meta)
	}
	// Remembered switch targets remain untouched by add.
	if rem := g.Remembered(f.env); len(rem) != 1 || rem[0] != TargetAgy {
		t.Fatalf("add overwrote remembered targets: %v", rem)
	}
}

func TestAddAliasNotDuplicatedAcrossDifferentAccounts(t *testing.T) {
	f := newBothFixture(t)
	g := &Antigravity{}
	f.emails["rt-t3-b"] = "b@example.com"
	f.keyring.items[agyKeyringKey] = agyLoginJSON("rt-agy-a", "a@example.com")
	f.setT3(t, t3LoginJSON("rt-t3-b"))
	if _, err := g.Add(f.env, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	slots, err := g.Slots(f.env)
	if err != nil || len(slots) != 2 {
		t.Fatalf("slots=%+v err=%v", slots, err)
	}
	withAlias := 0
	for _, s := range slots {
		if s.Meta.Alias == "work" {
			withAlias++
		}
	}
	if withAlias != 1 {
		t.Fatalf("expected alias 'work' on exactly 1 slot, got %d (%+v)", withAlias, slots)
	}
}

func TestCurrentFollowsRememberedTarget(t *testing.T) {
	f := newBothFixture(t)
	g := &Antigravity{}
	f.emails["rt-t3-1"] = "a@example.com"
	f.emails["rt-t3-2"] = "b@example.com"

	f.keyring.items[agyKeyringKey] = agyLoginJSON("rt-agy-1", "a@example.com")
	f.setT3(t, t3LoginJSON("rt-t3-1"))
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	f.keyring.items[agyKeyringKey] = agyLoginJSON("rt-agy-2", "b@example.com")
	f.setT3(t, t3LoginJSON("rt-t3-2"))
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	// Put both on slot 1 initially.
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	slots, err := g.Slots(f.env)
	if err != nil {
		t.Fatal(err)
	}
	if cur := g.Current(f.env, slots); cur == nil || *cur != 1 {
		t.Fatalf("initial current = %v, want 1", cur)
	}

	// Switch only T3 Code to slot 2: agy stays on 1, T3 moves to 2.
	f.env.Targets = []string{t3TargetID("antigravity")}
	if _, err := Switch(f.env, g, "2"); err != nil {
		t.Fatal(err)
	}
	if cur := g.Current(f.env, slots); cur == nil || *cur != 2 {
		t.Fatalf("after T3-only switch to 2, current = %v, want 2", cur)
	}

	// Switch only T3 Code back to slot 1.
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	if cur := g.Current(f.env, slots); cur == nil || *cur != 1 {
		t.Fatalf("after T3-only switch to 1, current = %v, want 1", cur)
	}

	// Switch only agy to slot 2: current follows agy.
	f.env.Targets = []string{TargetAgy}
	if _, err := Switch(f.env, g, "2"); err != nil {
		t.Fatal(err)
	}
	if cur := g.Current(f.env, slots); cur == nil || *cur != 2 {
		t.Fatalf("after agy-only switch to 2, current = %v, want 2", cur)
	}

	// If the remembered target signs out, fall back to the remaining live target.
	delete(f.keyring.items, agyKeyringKey)
	if cur := g.Current(f.env, slots); cur == nil || *cur != 1 {
		t.Fatalf("fallback current = %v, want 1", cur)
	}
}

func TestReconcileLiveUpdatesRotatedT3Token(t *testing.T) {
	f := newBothFixture(t)
	g := &Antigravity{}
	f.emails["rt-t3-1"] = "a@example.com"
	f.emails["rt-t3-2"] = "b@example.com"
	f.emails["rt-t3-2-rotated"] = "b@example.com"

	f.keyring.items[agyKeyringKey] = agyLoginJSON("rt-agy-1", "a@example.com")
	f.setT3(t, t3LoginJSON("rt-t3-1"))
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	f.keyring.items[agyKeyringKey] = agyLoginJSON("rt-agy-2", "b@example.com")
	f.setT3(t, t3LoginJSON("rt-t3-2"))
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	// Put agy on slot 1, T3 Code on slot 2 (remembered target = T3 Code).
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	f.env.Targets = []string{t3TargetID("antigravity")}
	if _, err := Switch(f.env, g, "2"); err != nil {
		t.Fatal(err)
	}

	// Simulate T3 Code rotating acp_token.json's refresh_token in the background.
	f.setT3(t, t3LoginJSON("rt-t3-2-rotated"))

	// Networked Entries reconciles the rotated token back to slot 2 so Current stays 2.
	entries, cur, err := Entries(f.env, g, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if cur == nil || *cur != 2 || !entries[1].Active || entries[0].Active {
		t.Fatalf("after rotated T3 token, cur=%v entries=%+v", cur, entries)
	}
	if !slices.Contains(entries[1].SignedIn, "T3 Code") {
		t.Fatalf("expected slot 2 SignedIn to include T3 Code, got %v", entries[1].SignedIn)
	}
	// Subsequent offline check must now match immediately without network.
	f.env.DisableNetwork = true
	slots, _ := g.Slots(f.env)
	if cur := g.Current(f.env, slots); cur == nil || *cur != 2 {
		t.Fatalf("offline current after reconcile = %v, want 2", cur)
	}
}
