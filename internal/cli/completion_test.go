package cli

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Anurag-Raut/tori/internal/config"
	"github.com/Anurag-Raut/tori/internal/provider"
	"github.com/Anurag-Raut/tori/internal/store"
)

func forbidNetEnv(t *testing.T) *provider.Env {
	t.Helper()
	env, _ := setupCLIEnv(t, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected network call: %s", r.URL)
		return nil, errors.New("forbidden")
	}))
	return env
}

// seedSlot saves an account on disk the way `tori <tool> add` lays it out.
func seedSlot(t *testing.T, root, key, file string, num int, meta store.Meta) {
	t.Helper()
	dir := store.SlotDir(root, key, num)
	if err := store.WriteBytesAtomic(filepath.Join(dir, file), []byte("{}"), 0o600, false); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteJSONAtomic(filepath.Join(dir, "meta.json"), meta, 0o600, false); err != nil {
		t.Fatal(err)
	}
}

func seedAccounts(t *testing.T, root string) {
	t.Helper()
	seedSlot(t, root, "claude", "oauth.json", 1, store.Meta{Email: "ann@claude.example", Alias: "Office"})
	seedSlot(t, root, "codex", "auth.json", 1, store.Meta{Email: "work@codex.example", Alias: "Work"})
	seedSlot(t, root, "codex", "auth.json", 2, store.Meta{Email: "me@home.example", Alias: "My Side Gig"})
	seedSlot(t, root, "antigravity", "account.json", 1, store.Meta{Email: "zed@agy.example", Alias: "O'Brien $x&y"})
}

// completeValues runs `tori __complete words...` and returns the candidates
// without their descriptions.
func completeValues(t *testing.T, env *provider.Env, words ...string) []string {
	t.Helper()
	rc, out, errOut := runCmd(env, "", false, append([]string{"__complete"}, words...)...)
	if rc != 0 || errOut != "" {
		t.Fatalf("__complete %q: rc=%d stderr=%q", words, rc, errOut)
	}
	var values []string
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if line != "" {
			value, _, _ := strings.Cut(line, "\t")
			values = append(values, value)
		}
	}
	return values
}

func TestCompleteCommandTree(t *testing.T) {
	env := forbidNetEnv(t)

	top := []string{"list", "status", "usage", "switch", "completion", "help", "version", "c", "claude", "x", "codex", "g", "antigravity", "agy"}
	plain := []string{"list", "status", "add", "switch", "remove", "alias", "help", "run"}
	signIn := append(slices.Clone(plain), "install", "login", "logout", "cleanup", "billing", "target")
	list := []string{"--no-usage", "--refresh", "--json"}
	targets := []string{"--agy", "--t3", "--t3=", "--target"}
	targetsYes := append(slices.Clone(targets), "--yes")
	tools := []string{"c", "x", "g", "claude", "codex", "antigravity", "agy", "all"}
	yes := []string{"--yes"}

	for _, tc := range []struct {
		words []string
		want  []string
	}{
		{[]string{""}, top},
		{[]string{"-"}, []string{"--ascii", "--help", "--version"}},
		{[]string{"--v"}, []string{"--version"}},
		{[]string{"--ascii", ""}, top},
		{[]string{"co"}, []string{"completion", "codex"}},
		{[]string{"CO"}, []string{"completion", "codex"}},
		{[]string{"ls"}, nil},

		{[]string{"list", "--"}, list},
		{[]string{"ls", "--"}, list},
		{[]string{"list", "--json", "--r"}, []string{"--refresh"}},
		{[]string{"list", ""}, nil},
		{[]string{"status", ""}, nil},
		{[]string{"status", "--"}, nil},
		{[]string{"switch", ""}, nil},
		{[]string{"sw", ""}, nil},
		{[]string{"help", ""}, nil},

		{[]string{"usage", ""}, []string{"on", "off"}},
		{[]string{"usage", "--"}, yes},
		{[]string{"usage", "on", ""}, tools},
		{[]string{"usage", "--yes", "off", "c"}, []string{"c", "claude", "codex"}},
		{[]string{"usage", "on", "--"}, yes},
		{[]string{"usage", "on", "c", "--"}, yes},
		{[]string{"usage", "on", "c", ""}, nil},
		{[]string{"usage", "maybe", ""}, nil},

		{[]string{"completion", ""}, []string{"bash", "zsh", "fish"}},
		{[]string{"completion", "z"}, []string{"zsh"}},
		{[]string{"completion", "bash", ""}, nil},

		{[]string{"c", ""}, plain},
		{[]string{"claude", ""}, plain},
		{[]string{"x", ""}, plain},
		{[]string{"g", ""}, signIn},
		{[]string{"antigravity", ""}, signIn},
		{[]string{"gemini", "log"}, []string{"login", "logout"}},
		{[]string{"agy", "--ascii", ""}, signIn},
		// The parser takes a flag here for the command, so nothing follows it.
		{[]string{"agy", "--agy", ""}, nil},
		{[]string{"--help", "g", ""}, nil},
		{[]string{"c", "--"}, []string{"--help"}},
		{[]string{"list", "--json", "--"}, []string{"--no-usage", "--refresh"}},

		{[]string{"c", "list", "--"}, list},
		{[]string{"x", "ls", "--"}, list},
		{[]string{"c", "remove", "--"}, yes},
		{[]string{"x", "rm", "--"}, yes},
		{[]string{"c", "switch", "--"}, nil},
		{[]string{"c", "add", "--"}, []string{"--api-key"}},
		{[]string{"c", "add", ""}, nil},
		{[]string{"c", "status", ""}, nil},
		{[]string{"c", "alias", "--"}, nil},
		{[]string{"c", "alias", "1", "--"}, []string{"--unset"}},
		{[]string{"c", "alias", "1", ""}, nil},
		{[]string{"c", "alias", "1", "name", "--"}, nil},
		{[]string{"c", "install", "--"}, nil},

		{[]string{"g", "install", "--"}, yes},
		{[]string{"g", "cleanup", "--"}, yes},
		{[]string{"g", "remove", "--"}, yes},
		{[]string{"g", "add", "--"}, append([]string{"--api-key"}, targets...)},
		{[]string{"g", "logout", "--"}, targets},
		{[]string{"g", "login", "--"}, targetsYes},
		{[]string{"g", "switch", "--"}, targetsYes},
		{[]string{"g", "sw", "--t3"}, []string{"--t3", "--t3="}},
		{[]string{"c", "target", ""}, nil},
		{[]string{"c", "switch", "--target", ""}, nil},
		{[]string{"g", "switch", "--t3=wo"}, nil},
		{[]string{"g", "login", ""}, nil},
		{[]string{"g", "add", ""}, nil},
		{[]string{"g", "list", "--"}, list},

		{[]string{"nope", ""}, nil},
		{[]string{"nope", "--"}, nil},
		{[]string{"c", "nope", ""}, nil},
		{[]string{"c", "nope", "--"}, nil},
		{[]string{"c", "login", ""}, nil},
		{[]string{"", ""}, nil},
		{nil, nil},
	} {
		if got := completeValues(t, env, tc.words...); !slices.Equal(got, tc.want) {
			t.Errorf("__complete %q = %q, want %q", tc.words, got, tc.want)
		}
	}
}

func TestCompleteAccounts(t *testing.T) {
	env := forbidNetEnv(t)
	seedAccounts(t, env.Root)

	claude := []string{"1", "Office", "ann@claude.example"}
	codex := []string{"1", "Work", "work@codex.example", "2", "My Side Gig", "me@home.example"}
	agy := []string{"1", "O'Brien $x&y", "zed@agy.example"}

	for _, tc := range []struct {
		words []string
		want  []string
	}{
		{[]string{"c", "switch", ""}, claude},
		{[]string{"claude", "remove", ""}, claude},
		{[]string{"x", "alias", ""}, codex},
		{[]string{"x", "sw", ""}, codex},
		{[]string{"codex", "sw", ""}, codex},
		{[]string{"codex", "rm", ""}, codex},
		{[]string{"g", "switch", ""}, agy},
		{[]string{"agy", "remove", ""}, agy},
		{[]string{"codex", "switch", "wo"}, []string{"Work", "work@codex.example"}},
		{[]string{"codex", "switch", "WO"}, []string{"Work", "work@codex.example"}},
		{[]string{"codex", "switch", "my s"}, []string{"My Side Gig"}},
		{[]string{"codex", "switch", "off"}, nil},
		{[]string{"--ascii", "codex", "--ascii", "switch", "--yes", "wor"}, []string{"Work", "work@codex.example"}},
		{[]string{"codex", "--yes", "switch", "wor"}, nil},
		{[]string{"g", "--t3=x", "switch", ""}, nil},
		{[]string{"g", "switch", "--t3=x", "--agy", ""}, agy},
		{[]string{"codex", "switch", "Work", ""}, nil},
		{[]string{"codex", "remove", "1", ""}, nil},
		{[]string{"codex", "alias", "1", ""}, nil},
		{[]string{"codex", "list", ""}, nil},
		{[]string{"codex", "add", ""}, nil},
		{[]string{"switch", ""}, nil},
	} {
		if got := completeValues(t, env, tc.words...); !slices.Equal(got, tc.want) {
			t.Errorf("__complete %q = %q, want %q", tc.words, got, tc.want)
		}
	}

	_, out, _ := runCmd(env, "", false, "__complete", "codex", "switch", "my")
	if want := "My Side Gig\tme@home.example [My Side Gig]\n"; out != want {
		t.Errorf("described candidate = %q, want %q", out, want)
	}
}

// A reference holding a newline or tab can't be sent as one line, so it is
// left out, and a description is flattened.
func TestCompleteAccountsWithControlCharacters(t *testing.T) {
	env := forbidNetEnv(t)
	seedSlot(t, env.Root, "codex", "auth.json", 1, store.Meta{Email: "a@b.example", Alias: "two\nlines\there"})
	_, out, _ := runCmd(env, "", false, "__complete", "x", "switch", "")
	label := "a@b.example [two lines here]"
	if want := "1\t" + label + "\na@b.example\t" + label + "\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

// Slot numbers may have gaps until the next command renumbers them; completion
// must not renumber.
func TestCompleteDoesNotCompact(t *testing.T) {
	env := forbidNetEnv(t)
	seedSlot(t, env.Root, "codex", "auth.json", 3, store.Meta{})
	if got := completeValues(t, env, "x", "switch", ""); !slices.Equal(got, []string{"3"}) {
		t.Errorf("got %q", got)
	}
	if _, err := os.Stat(store.SlotDir(env.Root, "codex", 3)); err != nil {
		t.Errorf("slot was moved: %v", err)
	}
}

type forbiddenKeyring struct{ t *testing.T }

func (k forbiddenKeyring) Get(string, string) (string, error) {
	k.t.Error("unexpected keyring read")
	return "", errors.New("forbidden")
}

func (k forbiddenKeyring) Set(string, string, string) error {
	k.t.Error("unexpected keyring write")
	return errors.New("forbidden")
}

func (k forbiddenKeyring) Delete(string, string) error {
	k.t.Error("unexpected keyring delete")
	return errors.New("forbidden")
}

func TestCompletionHasNoSideEffects(t *testing.T) {
	env := forbidNetEnv(t)
	env.Keyring = forbiddenKeyring{t}
	// A folder from an old release, which every other command would move.
	legacy := filepath.Join(env.Home, ".codexswap")
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"__complete", ""},
		{"__complete", "codex", "switch", ""},
		{"__complete", "g", "switch", ""},
		{"__complete", "--ascii", "x", "rm", ""},
		{"completion", "bash"},
		{"completion", "zsh"},
		{"completion", "fish"},
		{"--ascii", "completion", "bash"},
	} {
		rc, _, errOut := runCmd(env, "", false, args...)
		if rc != 0 || errOut != "" {
			t.Errorf("%q: rc=%d stderr=%q", args, rc, errOut)
		}
		out, errOut, _ := runWithUpdate(env, updateChecker(t), args...)
		if errOut != "" || strings.Contains(out, "is available") {
			t.Errorf("%q must not print an update notice: stdout=%q stderr=%q", args, out, errOut)
		}
	}

	if _, err := os.Stat(env.Root); !os.IsNotExist(err) {
		t.Errorf("completion created %s (err=%v)", env.Root, err)
	}
	entries, err := os.ReadDir(env.Home)
	if err != nil || len(entries) != 1 || entries[0].Name() != ".codexswap" {
		t.Errorf("home changed: %v err=%v", entries, err)
	}
}

func TestCompletionScripts(t *testing.T) {
	env := forbidNetEnv(t)
	for _, shell := range []string{"bash", "zsh", "fish"} {
		rc, out, errOut := runCmd(env, "", false, "completion", shell)
		if rc != 0 || errOut != "" || !strings.Contains(out, "tori __complete") {
			t.Errorf("completion %s: rc=%d stderr=%q stdout=%q", shell, rc, errOut, out)
		}
	}
	for _, args := range [][]string{
		{"completion"},
		{"completion", "powershell"},
		{"completion", "help"},
		{"completion", "bash", "extra"},
	} {
		rc, out, errOut := runCmd(env, "", false, args...)
		if rc != 2 || out != "" || !strings.Contains(errOut, "tori completion bash|zsh|fish") {
			t.Errorf("%q: rc=%d stdout=%q stderr=%q", args, rc, out, errOut)
		}
	}
}

// The completer must not offer a command the help doesn't know about.
func TestCompletionMatchesHelp(t *testing.T) {
	env := forbidNetEnv(t)

	for _, p := range provider.All() {
		help := providerHelp(p)
		// A command line reads "  tori c add ..." or "  list | status ...".
		prefix := `(?m)^  tori ` + p.Short() + ` +`
		if sp, ok := p.(provider.SignInProvider); ok {
			help = signInHelp(sp)
			prefix = `(?m)^  (\w+ \| )*`
		}
		for _, sub := range completeValues(t, env, p.Short(), "") {
			if sub == "help" { // the command that prints this text
				continue
			}
			if !regexp.MustCompile(prefix + sub + `\b`).MatchString(help) {
				t.Errorf("tori %s %s is offered but not in its help:\n%s", p.Short(), sub, help)
			}
		}
	}

	for _, cmd := range completeValues(t, env, "") {
		pattern := `(?m)^  tori (\S+ \| )?(--)?` + cmd + `\b`
		if p := provider.Find(cmd); p != nil {
			pattern = `(?m)^  tori c\|x\|g <sub> .*(?i:\b` + cmd + `\b)`
			if cmd == "c" || cmd == "x" || cmd == "g" {
				pattern = `(?m)^  tori (\w\|)*` + cmd + `\b`
			}
		}
		if !regexp.MustCompile(pattern).MatchString(usageText) {
			t.Errorf("tori %s is offered but not in usageText", cmd)
		}
	}
}

// TestShellIntegration runs the real scripts in each shell that is installed.
func TestShellIntegration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts are tested on Linux and macOS")
	}
	bin := t.TempDir()
	// -buildvcs=false: the test doesn't need a version stamp, and stamping fails
	// in some checkouts.
	build := exec.Command("go", "build", "-buildvcs=false", "-o", filepath.Join(bin, "tori"), "github.com/Anurag-Raut/tori")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	root, home := t.TempDir(), t.TempDir()
	seedAccounts(t, root)
	seedTargets(t, root, filepath.Join(home, ".t3"))
	if err := os.MkdirAll(filepath.Join(home, "logins", "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "logins", "token file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	spaced := filepath.Join(home, "spaced", "a dir")
	if err := os.MkdirAll(filepath.Join(spaced, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spaced, "my token"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	shellRun := func(t *testing.T, shell string, args ...string) string {
		t.Helper()
		cmd := exec.Command(shell, args...)
		cmd.Dir = home
		cmd.Env = append(os.Environ(),
			"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"TORI_HOME="+root,
			"HOME="+home,
			"XDG_CONFIG_HOME="+filepath.Join(home, "config"),
			"XDG_DATA_HOME="+filepath.Join(home, "data"),
			"T3CODE_HOME="+filepath.Join(home, ".t3"),
			"TORI_AGY_BIN="+filepath.Join(home, "no-agy"),
		)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil || stderr.Len() > 0 {
			t.Fatalf("%s %q: %v\nstderr: %s", shell, args, err, stderr.String())
		}
		return string(out)
	}
	need := func(t *testing.T, shell string) {
		t.Helper()
		if _, err := exec.LookPath(shell); err != nil {
			t.Skip(shell + " is not installed")
		}
	}
	script := func(t *testing.T, shell string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "completion."+shell)
		if err := os.WriteFile(path, []byte(shellRun(t, filepath.Join(bin, "tori"), "completion", shell)), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	t.Run("bash", func(t *testing.T) {
		need(t, "bash")
		path := script(t, "bash")
		// Arguments: script, mode, line up to the cursor, COMP_WORDS. Mode
		// "words" reads each reply back as shell input, to check its quoting.
		const driver = `source "$1"; mode=$2; COMP_LINE=$3; COMP_POINT=${#3}; shift 3
COMP_WORDS=("$@"); COMP_CWORD=$(($# - 1))
complete -p tori >/dev/null || exit 1
[[ $mode == opts ]] && compopt() { printf 'compopt %s\n' "$*"; }
_tori_complete tori "${COMP_WORDS[COMP_CWORD]}"
for reply in "${COMPREPLY[@]}"; do
    if [[ $mode == words ]]; then eval "set -- $reply"; printf '%s|%s\n' "$#" "$1"
    else printf '%s\n' "$reply"; fi
done`
		words := func(values ...string) []string {
			for i, v := range values {
				values[i] = "1|" + v
			}
			return values
		}
		codex := []string{"1", "Work", "work@codex.example", "2", "My Side Gig", "me@home.example"}
		agy := []string{"1", "O'Brien $x&y", "zed@agy.example"}
		for _, tc := range []struct {
			name, mode, line string
			compWords        []string
			want             []string
		}{
			{"top prefix", "raw", "tori co", []string{"tori", "co"}, []string{"completion", "codex"}},
			{"accounts", "words", "tori codex sw ", []string{"tori", "codex", "sw", ""}, words(slices.Clone(codex)...)},
			{"special characters", "words", "tori g switch ", []string{"tori", "g", "switch", ""}, words(slices.Clone(agy)...)},
			{"alias with a space", "raw", "tori codex sw My", []string{"tori", "codex", "sw", "My"}, []string{`My\ Side\ Gig`}},
			{"escaped space typed", "raw", `tori codex sw My\ S`, []string{"tori", "codex", "sw", `My\ S`}, []string{`My\ Side\ Gig`}},
			{"inside double quotes", "raw", `tori g sw "O`, []string{"tori", "g", "sw", `"O`}, []string{`O'Brien \$x&y`}},
			{"inside single quotes", "raw", `tori g sw 'O`, []string{"tori", "g", "sw", `'O`}, []string{`O'\''Brien $x&y`}},
			{"after --t3=work", "words", "tori g switch --t3=work ", []string{"tori", "g", "switch", "--t3", "=", "work", ""}, words(slices.Clone(agy)...)},
			{"at --t3=", "raw", "tori g switch --t3=", []string{"tori", "g", "switch", "--t3", "="}, []string{"antigravity", "work"}},
			{"flags", "raw", "tori g switch --t", []string{"tori", "g", "switch", "--t"}, []string{"--t3", "--t3=", "--target"}},
			{"email split at @", "raw", "tori codex sw me@h", []string{"tori", "codex", "sw", "me", "@", "h"}, []string{"@home.example"}},
			{"cursor inside the line", "raw", "tori comp", []string{"tori", "comp"}, []string{"completion"}},
			{"nothing to offer", "raw", "tori status ", []string{"tori", "status", ""}, nil},
			{"account after --target", "words", "tori g switch --target box ", []string{"tori", "g", "switch", "--target", "box", ""}, words(slices.Clone(agy)...)},
			{"target list keeps its comma", "raw", "tori g switch --target box,pa", []string{"tori", "g", "switch", "--target", "box,pa"}, []string{"box,paseo-ssh"}},
			{"target list after =", "raw", "tori g switch --target=box,pa", []string{"tori", "g", "switch", "--target", "=", "box,pa"}, []string{"box,paseo-ssh"}},
			{"T3 target split at :", "raw", "tori g switch --target t3:w", []string{"tori", "g", "switch", "--target", "t3", ":", "w"}, []string{"work"}},
			{"files after --file", "opts", "tori g target add x --file lo", []string{"tori", "g", "target", "add", "x", "--file", "lo"}, []string{"compopt -o default"}},
			{"folders after --dir=", "opts", "tori g target add x --dir=lo", []string{"tori", "g", "target", "add", "x", "--dir", "=", "lo"}, []string{"compopt -o dirnames"}},
			{"no paths elsewhere", "opts", "tori g target add x --label lo", []string{"tori", "g", "target", "add", "x", "--label", "lo"}, nil},
			{"--t3=<instance>", "raw", "tori g switch --t3=w", []string{"tori", "g", "switch", "--t3", "=", "w"}, []string{"work"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				args := append([]string{"--norc", "--noprofile", "-c", driver, "bash", path, tc.mode, tc.line}, tc.compWords...)
				var got []string
				if out := strings.TrimSuffix(shellRun(t, "bash", args...), "\n"); out != "" {
					got = strings.Split(out, "\n")
				}
				if !slices.Equal(got, tc.want) {
					t.Errorf("%q: COMPREPLY = %q, want %q", tc.line, got, tc.want)
				}
			})
		}
	})

	t.Run("fish", func(t *testing.T) {
		need(t, "fish")
		for _, tc := range []struct {
			line string
			want []string
		}{
			{"tori codex sw ", []string{"1", "Work", "work@codex.example", "2", "My Side Gig", "me@home.example"}},
			{`tori codex sw "My S`, []string{"My Side Gig"}},
			{`tori codex sw My\ S`, []string{"My Side Gig"}},
			{"tori g switch --t3=work ", []string{"1", "O'Brien $x&y", "zed@agy.example"}},
			{"tori co", []string{"completion", "codex"}},
			{"tori status ", nil},
			{"tori g switch --target box ", []string{"1", "O'Brien $x&y", "zed@agy.example"}},
			{"tori g switch --target box,pa", []string{"box,paseo-ssh"}},
			{"tori g switch --target=pa", []string{"--target=paseo-ssh"}},
			{"tori g switch --t3=w", []string{"--t3=work"}},
			{"tori g target add x --file logins/", []string{"logins/inner/", "logins/token file"}},
			{"tori g target add x --file=logins/t", []string{"--file=logins/token file"}},
			{"tori g target add x --dir logins/", []string{"logins/inner/"}},
			{"tori g target add x --dir=logins/", []string{"--dir=logins/inner/"}},
			{`tori g target add x --file spaced/a\ dir/m`, []string{"spaced/a dir/my token"}},
			{`tori g target add x --file=spaced/a\ dir/m`, []string{"--file=spaced/a dir/my token"}},
			{`tori g target add x --file "spaced/a dir/m`, []string{"spaced/a dir/my token"}},
			{`tori g target add x --file="spaced/a dir/m`, []string{"--file=spaced/a dir/my token"}},
			{`tori g target add x "--file=spaced/a dir/m`, []string{"--file=spaced/a dir/my token"}},
			{`tori g target add x --dir 'spaced/a dir/`, []string{"spaced/a dir/sub/"}},
			{"tori g target add x --file ~/spaced/a", []string{"~/spaced/a dir/"}},
			{"tori g target add x --file=$HOME/logins/t", []string{"--file=$HOME/logins/token file"}},
		} {
			out := shellRun(t, "fish", "--no-config", "-c",
				"tori completion fish | source; complete -C $argv[1]", tc.line)
			var got []string
			for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
				if line != "" {
					value, _, _ := strings.Cut(line, "\t")
					got = append(got, value)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("%q: completions = %q, want %q", tc.line, got, tc.want)
			}
		}
	})

	t.Run("zsh", func(t *testing.T) {
		need(t, "zsh")
		path := script(t, "zsh")
		shellRun(t, "zsh", "-f", "-n", path)
		// Functions shadow the completion builtins and print what they get.
		const driver = `compdef() { :; }
compadd() {
    local -a skip; zparseopts -D -E l=skip S:=skip M:=skip d:=skip a=skip
    local name; for name in "$@"; do print -rl -- "${(@P)name}"; done
}
compset() { [[ $1 == -P ]] && PREFIX=${PREFIX#${~2}}; }
_files() { print -r -- "_files $* [$PREFIX]"; }
source "$1"; shift
words=("$@"); CURRENT=$#; PREFIX=${words[CURRENT]}
_tori || true # 1 means nothing to offer`
		for _, tc := range []struct {
			words []string
			want  []string
		}{
			{[]string{"tori", "codex", "sw", ""}, []string{"1", "Work", "work@codex.example", "2", "My Side Gig", "me@home.example"}},
			{[]string{"tori", "codex", "sw", `My\ S`}, []string{"My Side Gig"}},
			{[]string{"tori", "g", "switch", "--t"}, []string{"--t3", "--target", "--t3="}},
			{[]string{"tori", "g", "switch", "--target", "box", "z"}, []string{"zed@agy.example"}},
			{[]string{"tori", "g", "switch", "--target", "box,pa"}, []string{"box,paseo-ssh"}},
			{[]string{"tori", "g", "target", "add", "x", "--file", "lo"}, []string{"_files  [lo]"}},
			{[]string{"tori", "g", "target", "add", "x", "--dir=lo"}, []string{"_files -/ [lo]"}},
			{[]string{"tori", "status", ""}, nil},
		} {
			var got []string
			if out := strings.TrimSuffix(shellRun(t, "zsh", append([]string{"-f", "-c", driver, "zsh", path}, tc.words...)...), "\n"); out != "" {
				got = strings.Split(out, "\n")
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("%q: got %q, want %q", tc.words, got, tc.want)
			}
		}
	})
}

// seedTargets adds two custom targets and two T3 Code instances whose runtime
// is a stand-in agy.
func seedTargets(t *testing.T, root, t3Home string) {
	t.Helper()
	agy := filepath.Join(t3Home, "agy")
	if err := store.WriteBytesAtomic(agy, []byte("#!/bin/sh\n"), 0o700, false); err != nil {
		t.Fatal(err)
	}
	instance := map[string]any{"driver": "antigravity", "enabled": true, "config": map[string]any{"binaryPath": agy}}
	settings := map[string]any{"providerInstances": map[string]any{"antigravity": instance, "work": instance}}
	if err := store.WriteJSONAtomic(filepath.Join(t3Home, "userdata", "settings.json"), settings, 0o600, false); err != nil {
		t.Fatal(err)
	}
	if err := config.SetCustomTargets(root, []config.CustomTarget{
		{Name: "box", Dir: filepath.Join(root, "box")},
		{Name: "paseo-ssh", Keyring: "service/user", Label: "Paseo"},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteTargets(t *testing.T) {
	env := forbidNetEnv(t)
	env.Keyring = forbiddenKeyring{t}
	seedAccounts(t, env.Root)
	seedTargets(t, env.Root, filepath.Join(env.Home, ".t3"))

	agy := []string{"1", "O'Brien $x&y", "zed@agy.example"}
	names := []string{"t3", "t3:antigravity", "t3:work", "box", "paseo-ssh"}
	prefixed := func(prefix string, values ...string) []string {
		out := make([]string, len(values))
		for i, v := range values {
			out[i] = prefix + v
		}
		return out
	}
	addFlags := []string{"--file", "--dir", "--keyring", "--app-data-dir", "--label", "--bin", "--process"}
	files, dirs := []string{"\tfiles"}, []string{"\tdirs"}

	for _, tc := range []struct {
		words []string
		want  []string
	}{
		{[]string{"g", "switch", "--target", ""}, names},
		{[]string{"g", "login", "--target", "P"}, []string{"paseo-ssh"}},
		{[]string{"g", "add", "--target", "t3"}, []string{"t3", "t3:antigravity", "t3:work"}},
		{[]string{"g", "logout", "--target", "box,"}, prefixed("box,", "t3", "t3:antigravity", "t3:work", "paseo-ssh")},
		{[]string{"g", "switch", "--target", "box,t3,pa"}, []string{"box,t3,paseo-ssh"}},
		{[]string{"g", "switch", "--target="}, prefixed("--target=", names...)},
		{[]string{"g", "switch", "--target=box,pa"}, []string{"--target=box,paseo-ssh"}},
		{[]string{"g", "remove", "--target", ""}, names},
		{[]string{"g", "switch", "--target", "-"}, nil},
		{[]string{"g", "switch", "--t3="}, []string{"--t3=antigravity", "--t3=work"}},
		{[]string{"g", "switch", "--t3=w"}, []string{"--t3=work"}},

		// Targets already picked are not offered again.
		{[]string{"g", "switch", "--agy", "--target", ""}, names},
		{[]string{"g", "switch", "--target", "box", "--target", ""}, []string{"t3", "t3:antigravity", "t3:work", "paseo-ssh"}},
		{[]string{"g", "switch", "--target=paseo-ssh", "--target", "box,"}, prefixed("box,", "t3", "t3:antigravity", "t3:work")},
		{[]string{"g", "switch", "--t3", "--target", ""}, []string{"box", "paseo-ssh"}},
		{[]string{"g", "switch", "--t3=work", "--target", ""}, []string{"t3", "t3:antigravity", "box", "paseo-ssh"}},
		{[]string{"g", "switch", "--target", "t3:work", "--t3="}, []string{"--t3=antigravity"}},

		// The value of --target is not the account.
		{[]string{"g", "switch", "--target", "box", ""}, agy},
		{[]string{"g", "switch", "--target=box", ""}, agy},
		{[]string{"g", "sw", "--target", "box", "--target", "agy", ""}, agy},
		{[]string{"g", "remove", "--target", "box", ""}, agy},
		{[]string{"g", "switch", "--target", "--yes", ""}, nil},
		{[]string{"g", "switch", "work", "--target", "box", ""}, nil},

		{[]string{"g", "target", ""}, []string{"list", "add", "remove", "detect", "help"}},
		{[]string{"g", "targets", "de"}, []string{"detect"}},
		{[]string{"g", "target", "--"}, []string{"--help"}},
		{[]string{"g", "target", "--json", ""}, nil},
		{[]string{"g", "switch", "--agy", "--"}, []string{"--t3", "--t3=", "--target", "--yes"}},
		{[]string{"g", "switch", "--target", "box", "--"}, []string{"--agy", "--t3", "--t3=", "--target", "--yes"}},
		{[]string{"g", "switch", "--target", "--ascii", "box", ""}, agy},
		// A value that looks like an option doesn't count as that option.
		{[]string{"g", "target", "add", "x", "--label", "--dir", "--"}, []string{"--file", "--dir", "--keyring", "--app-data-dir", "--bin", "--process"}},
		{[]string{"g", "target", "list", "--"}, []string{"--json"}},
		{[]string{"g", "target", "ls", "--"}, []string{"--json"}},
		{[]string{"g", "target", "detect", "--"}, []string{"--json"}},
		{[]string{"g", "target", "help", "--"}, nil},
		{[]string{"g", "target", "remove", ""}, []string{"box", "paseo-ssh"}},
		{[]string{"g", "targets", "rm", "P"}, []string{"paseo-ssh"}},
		{[]string{"g", "target", "remove", "--"}, nil},
		{[]string{"g", "target", "remove", "box", ""}, nil},

		{[]string{"g", "target", "add", ""}, nil},
		{[]string{"g", "target", "add", "--"}, addFlags},
		{[]string{"g", "target", "add", "x", "--dir", "d", "--"}, []string{"--app-data-dir", "--label", "--bin", "--process"}},
		{[]string{"g", "target", "add", "x", "--file=f", "--"}, []string{"--label", "--bin", "--process"}},
		{[]string{"g", "target", "add", "--file", ""}, files},
		{[]string{"g", "target", "add", "x", "--file", "/tm"}, files},
		{[]string{"g", "target", "add", "x", "--file=/tm"}, files},
		{[]string{"g", "target", "add", "x", "--bin", ""}, files},
		{[]string{"g", "target", "add", "x", "--dir", ""}, dirs},
		{[]string{"g", "target", "add", "x", "--dir="}, dirs},
		{[]string{"g", "target", "add", "x", "--app-data-dir", ""}, []string{"antigravity-cli", "antigravity-acp"}},
		{[]string{"g", "target", "add", "x", "--app-data-dir=antigravity-a"}, []string{"--app-data-dir=antigravity-acp"}},
		{[]string{"g", "target", "add", "x", "--label", ""}, nil},
		{[]string{"g", "target", "add", "x", "--keyring", "-"}, nil},
		{[]string{"g", "target", "add", "x", "--process", ""}, nil},
		// A value is not the target's name or a flag.
		{[]string{"g", "target", "add", "--label", "--dir", "--dir", ""}, dirs},
	} {
		got := completeValues(t, env, tc.words...)
		// A directive has an empty value; read its name instead.
		if len(got) == 1 && got[0] == "" {
			_, out, _ := runCmd(env, "", false, append([]string{"__complete"}, tc.words...)...)
			got = []string{strings.TrimSuffix(out, "\n")}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("__complete %q = %q, want %q", tc.words, got, tc.want)
		}
	}
}

// Every command and option the Antigravity help mentions must be completable.
func TestHelpIsFullyCompleted(t *testing.T) {
	env := forbidNetEnv(t)
	offered := map[string]bool{}
	collect := func(words ...string) {
		for _, v := range completeValues(t, env, words...) {
			offered[strings.TrimSuffix(v, "=")] = true
		}
	}
	collect("-")
	for _, cmd := range []string{"list", "usage on"} {
		collect(append(strings.Fields(cmd), "-")...)
	}
	for _, p := range provider.All() {
		collect(p.Short(), "")
		for _, sub := range completeValues(t, env, p.Short(), "") {
			collect(p.Short(), sub, "-")
		}
		collect(p.Short(), "alias", "1", "-")
	}
	collect("g", "target", "")
	for _, sub := range completeValues(t, env, "g", "target", "") {
		collect("g", "target", sub, "-")
	}

	help := usageText + targetUsage
	for _, p := range provider.All() {
		help += providerHelp(p)
		if sp, ok := p.(provider.SignInProvider); ok {
			help += signInHelp(sp)
		}
	}
	// --gemini-dir is agy's own option.
	for _, flag := range regexp.MustCompile(`--[a-z][a-z0-9-]*`).FindAllString(help, -1) {
		if flag != "--gemini-dir" && !offered[flag] {
			t.Errorf("%s is in the help but never completed", flag)
		}
	}
	for _, m := range regexp.MustCompile(`(?m)^  (list|add|remove|detect)\b`).FindAllStringSubmatch(targetUsage, -1) {
		if !offered[m[1]] {
			t.Errorf("target %s is never completed", m[1])
		}
	}
	for _, sub := range []string{"install", "login", "logout", "add", "switch", "list", "status", "remove", "alias", "cleanup", "target"} {
		if !offered[sub] {
			t.Errorf("%s is never completed", sub)
		}
	}
}
