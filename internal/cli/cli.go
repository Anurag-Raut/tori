package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/Anurag-Raut/tori/internal/config"
	"github.com/Anurag-Raut/tori/internal/provider"
	"github.com/Anurag-Raut/tori/internal/tui"
	"github.com/Anurag-Raut/tori/internal/update"
)

const usageText = `usage: tori [command] [args]

  tori [--ascii]              picker (enter switch · a add · d remove · u meters)
  tori list                   accounts per tool (--no-usage, --refresh, --json)
  tori status                 current account per tool
  tori usage                  show usage meters per tool
  tori usage on|off <c|x|g|all> [--yes]   toggle meters (on shows a disclaimer)
  tori switch                 rotate Claude Code and Codex to their next account
  tori c|x|g <sub>            Claude Code / Codex / Antigravity, also agy (e.g. tori g switch work)
  tori completion bash|zsh|fish   print a shell completion script
  tori help | --version

Per tool: list, status, add [alias], add --api-key, run [args...], switch <ref>, remove <ref> [--yes], alias <ref> <name|--unset>
Antigravity: install, login [name], logout, cleanup, billing — see tori g help
  Targets: --agy, --t3, --t3=<instance>, --target <name> (default: last choice, else all installed)`

// IO configures streams and TTY state for CLI execution.
type IO struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	IsTTY  bool

	// Update, when non-nil, enables the "new version available" notice.
	// DefaultIO sets it only for interactive, non-CI runs of release builds.
	Update *update.Checker
}

// DefaultIO returns standard OS streams and detects TTY on stdin & stdout.
func DefaultIO() IO {
	isTTY := term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
	var checker *update.Checker
	if term.IsTerminal(os.Stdout.Fd()) && term.IsTerminal(os.Stderr.Fd()) && !update.Silenced(os.Getenv) {
		root, _ := config.RootDir()
		checker = &update.Checker{Root: root}
	}
	return IO{
		Update: checker,
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		IsTTY:  isTTY,
	}
}

// Execute runs the CLI with default environment and OS streams.
func Execute(args []string, version string) int {
	env := provider.NewEnv()
	ioCfg := DefaultIO()
	if ioCfg.Update != nil {
		ioCfg.Update.Version = version
	}
	return Run(env, args, version, ioCfg, tui.Run)
}

// updateWait is the longest a command waits for the background update check.
const updateWait = 300 * time.Millisecond

// runInstall executes the update command. Tests replace it to avoid running npm.
var runInstall = func(name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

// promptUpdate prints the update notice and, on a terminal, offers to run the
// install command. It returns true when the update succeeded.
func promptUpdate(ioCfg IO, goos, exe, notice string) bool {
	if notice == "" {
		return false
	}
	stderr := ioCfg.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	name, args, canInstall := update.UpdateCommand(goos, exe)
	if !ioCfg.IsTTY || ioCfg.Stdin == nil || !canInstall {
		fmt.Fprintln(stderr, notice)
		return false
	}
	fmt.Fprintln(stderr, notice)
	fmt.Fprint(stderr, "Update now? [y/N] ")
	reader := bufio.NewReader(ioCfg.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		fmt.Fprintln(stderr)
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	if ans != "y" && ans != "yes" {
		return false
	}
	// Pass the terminal itself, not the bufio.Reader. For a non-*os.File
	// stdin, os/exec starts a copy goroutine that can keep Wait blocked.
	if err := runInstall(name, args, ioCfg.Stdin, ioCfg.Stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "tori: update failed: %v\n", err)
		fmt.Fprintf(stderr, "Update manually: %s\n", update.InstallCommand(goos, exe))
		return false
	}
	fmt.Fprintln(stderr, "Tori updated. Re-run tori to use the new version.")
	return true
}

// Run executes the CLI using the provided Env, IO, and TUI launcher. When
// ioCfg.Update is set it prints a one-line update notice to stderr afterwards
// (the picker shows it as a banner instead).
func Run(env *provider.Env, args []string, version string, ioCfg IO, runTUI func(*provider.Env) int) int {
	// Shell completion comes first: it must not migrate, write or print notices.
	if code, handled := runCompletion(env, args, ioCfg); handled {
		return code
	}
	u := ioCfg.Update
	if u == nil || hasFlag(args, "--json") || (len(args) > 0 && strings.HasPrefix(args[0], "__")) {
		return run(env, args, version, ioCfg, runTUI)
	}
	exe := update.ExecutablePath()
	notice := u.Notice(runtime.GOOS, exe)
	picker := len(filterFlags(args, "--ascii")) == 0
	if picker {
		env.UpdateNotice = notice
	}
	u.StartRefresh()
	code := run(env, args, version, ioCfg, runTUI)
	u.Wait(updateWait)
	promptUpdate(ioCfg, runtime.GOOS, exe, notice)
	return code
}

func run(env *provider.Env, args []string, version string, ioCfg IO, runTUI func(*provider.Env) int) int {
	if len(args) == 2 && args[0] == openURLCommand {
		return cmdOpenURL(args[1], ioCfg)
	}
	if version != "" {
		provider.Version = version
	}
	if ioCfg.Stdout == nil {
		ioCfg.Stdout = os.Stdout
	}
	if ioCfg.Stderr == nil {
		ioCfg.Stderr = os.Stderr
	}
	if ioCfg.Stdin == nil {
		ioCfg.Stdin = os.Stdin
	}
	env.Stdin, env.Stdout, env.Stderr = ioCfg.Stdin, ioCfg.Stdout, ioCfg.Stderr
	if env.Warn == nil {
		env.Warn = func(msg string) {
			fmt.Fprintf(ioCfg.Stderr, "tori: %s\n", msg)
		}
	}

	notices, warnings := provider.MigrateAll(env)
	for _, n := range notices {
		fmt.Fprintln(ioCfg.Stderr, n)
	}
	for _, w := range warnings {
		env.Warn(w)
	}
	if !isInfoCommand(args) {
		// Seal logins an older version saved as plain text.
		if _, err := provider.MigrateSecrets(env); err != nil {
			env.Warn("couldn't encrypt every saved login: " + err.Error())
		}
	}

	// Pass provider flags through verbatim, including --ascii.
	if len(args) >= 2 && args[1] == "run" {
		if p := provider.Find(args[0]); p != nil {
			if err := provider.RunCLI(env, p, args[2:]); err != nil {
				var exit *exec.ExitError
				if errors.As(err, &exit) {
					return exit.ExitCode()
				}
				fmt.Fprintln(ioCfg.Stderr, "tori:", err)
				return 1
			}
			return 0
		}
	}
	if hasFlag(args, "--ascii") {
		cloned := *env
		cloned.ASCII = true
		env = &cloned
		args = filterFlags(args, "--ascii")
	}

	if len(args) == 0 {
		if !ioCfg.IsTTY {
			fmt.Fprintln(ioCfg.Stderr, "tori: interactive mode needs a terminal; try `tori status`.")
			return 2
		}
		if runTUI == nil {
			runTUI = tui.Run
		}
		return runTUI(env)
	}

	cmd, rest := args[0], args[1:]

	if cmd == "--version" || cmd == "-v" || cmd == "version" {
		if version == "" {
			version = "dev"
		}
		fmt.Fprintf(ioCfg.Stdout, "tori %s\n", version)
		return 0
	}

	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		fmt.Fprintln(ioCfg.Stdout, usageText)
		return 0
	}

	if p := provider.Find(cmd); p != nil {
		if err := runProvider(env, p, rest, ioCfg); err != nil {
			fmt.Fprintf(ioCfg.Stderr, "tori: %s\n", err.Error())
			return 1
		}
		return 0
	}

	switch cmd {
	case "usage":
		return cmdUsage(env, rest, ioCfg)
	case "list", "ls":
		return cmdTopList(env, rest, ioCfg)
	case "status":
		return forEach(env, ioCfg, func(p provider.Provider) error {
			return printProviderStatus(env, p, ioCfg.Stdout)
		})
	case "switch", "sw":
		if len(rest) > 0 {
			fmt.Fprintln(ioCfg.Stderr, "tori: slot numbers differ per tool; use 'tori c|x|g switch <n>'.")
			return 2
		}
		return forEach(env, ioCfg, func(p provider.Provider) error {
			if _, ok := p.(provider.SignInProvider); ok {
				fmt.Fprintf(ioCfg.Stdout, "Not rotated: choose an account explicitly (tori %s switch <account>).\n", p.Short())
				return nil
			}
			out, err := provider.Switch(env, p, "")
			if err != nil {
				return err
			}
			for _, line := range out {
				fmt.Fprintln(ioCfg.Stdout, line)
			}
			return nil
		})
	default:
		fmt.Fprintf(ioCfg.Stderr, "tori: unknown command '%s'\n", cmd)
		fmt.Fprintln(ioCfg.Stderr, usageText)
		return 2
	}
}

// isInfoCommand reports whether args only print help or the version.
func isInfoCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "version", "--version", "-v", "help", "-h", "--help":
		return true
	}
	if len(args) >= 2 && (args[1] == "help" || args[1] == "-h" || args[1] == "--help") {
		return true
	}
	return false
}

func forEach(env *provider.Env, ioCfg IO, fn func(provider.Provider) error) int {
	rc := 0
	for i, p := range provider.OrderedForEnv(env) {
		if i > 0 {
			fmt.Fprintln(ioCfg.Stdout)
		}
		fmt.Fprintf(ioCfg.Stdout, "== %s ==\n", p.Title())
		if err := fn(p); err != nil {
			fmt.Fprintf(ioCfg.Stderr, "tori: %s\n", err.Error())
			if rc == 0 {
				rc = 1
			}
		}
	}
	return rc
}

func hasFlag(args []string, flags ...string) bool {
	for _, a := range args {
		for _, f := range flags {
			if a == f {
				return true
			}
		}
	}
	return false
}

func filterFlags(args []string, flags ...string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		skip := false
		for _, f := range flags {
			if a == f {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, a)
		}
	}
	return out
}

func confirm(prompt string, yes bool, ioCfg IO) (bool, error) {
	if yes {
		return true, nil
	}
	if !ioCfg.IsTTY {
		return false, provider.Fail("confirmation needed; re-run with --yes to skip the prompt.")
	}
	fmt.Fprint(ioCfg.Stdout, prompt)
	reader := bufio.NewReader(ioCfg.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes", nil
}

func cmdUsage(env *provider.Env, rest []string, ioCfg IO) int {
	yes := hasFlag(rest, "--yes", "-y")
	rest = filterFlags(rest, "--yes", "-y")

	if len(rest) == 0 {
		for _, p := range provider.All() {
			state := "off"
			if config.UsageEnabled(env.Root, p.Key()) {
				state = "on"
			}
			fmt.Fprintf(ioCfg.Stdout, "%-12s usage %s\n", p.Title(), state)
		}
		fmt.Fprintln(ioCfg.Stdout, "Change with: tori usage on|off <c|x|g|all>")
		return 0
	}
	if (rest[0] != "on" && rest[0] != "off") || len(rest) != 2 {
		fmt.Fprintln(ioCfg.Stderr, "tori: usage: tori usage [on|off <c|x|g|all>] [--yes]")
		return 1
	}

	var targets []provider.Provider
	if rest[1] == "all" {
		targets = provider.All()
	} else {
		p := provider.Find(rest[1])
		if p == nil {
			fmt.Fprintf(ioCfg.Stderr, "tori: unknown tool '%s' (use c, x, g or all)\n", rest[1])
			return 1
		}
		targets = []provider.Provider{p}
	}

	keys := make([]string, len(targets))
	namesList := make([]string, len(targets))
	for i, p := range targets {
		keys[i] = p.Key()
		namesList[i] = p.Title()
	}
	names := strings.Join(namesList, ", ")

	if rest[0] == "off" {
		if err := config.SetUsage(env.Root, keys, false); err != nil {
			fmt.Fprintf(ioCfg.Stderr, "tori: %v\n", err)
			return 1
		}
		fmt.Fprintf(ioCfg.Stdout, "Usage meters off for %s.\n", names)
		return 0
	}

	var todo []provider.Provider
	for _, p := range targets {
		if !config.UsageEnabled(env.Root, p.Key()) {
			todo = append(todo, p)
		}
	}
	if len(todo) == 0 {
		fmt.Fprintf(ioCfg.Stdout, "Usage meters are already on for %s.\n", names)
		return 0
	}

	todoKeys := make([]string, len(todo))
	todoNames := make([]string, len(todo))
	for i, p := range todo {
		todoKeys[i] = p.Key()
		todoNames[i] = p.Title()
	}
	dl := config.DisclaimerLines(todoKeys)
	if len(dl) >= 2 {
		fmt.Fprintln(ioCfg.Stdout, dl[0])
		if len(dl) > 2 {
			fmt.Fprintln(ioCfg.Stdout)
			for _, mid := range dl[1 : len(dl)-1] {
				fmt.Fprintln(ioCfg.Stdout, mid)
			}
		}
		fmt.Fprintln(ioCfg.Stdout, "\n"+dl[len(dl)-1])
		fmt.Fprintln(ioCfg.Stdout)
	}

	ok, err := confirm(fmt.Sprintf("Turn on usage meters for %s? [y/N] ", strings.Join(todoNames, ", ")), yes, ioCfg)
	if err != nil {
		fmt.Fprintf(ioCfg.Stderr, "tori: %s\n", err.Error())
		return 1
	}
	if !ok {
		fmt.Fprintln(ioCfg.Stdout, "Cancelled.")
		return 0
	}
	if err := config.SetUsage(env.Root, todoKeys, true); err != nil {
		fmt.Fprintf(ioCfg.Stderr, "tori: %v\n", err)
		return 1
	}
	fmt.Fprintf(ioCfg.Stdout, "Usage meters on for %s.\n", strings.Join(todoNames, ", "))
	return 0
}

func cmdTopList(env *provider.Env, rest []string, ioCfg IO) int {
	for _, p := range provider.All() {
		if sp, ok := p.(provider.SignInProvider); ok {
			noticeLegacyTokens(env, sp)
		}
	}
	if hasFlag(rest, "--no-usage") {
		cloned := *env
		cloned.ForceUsageOff = true
		env = &cloned
	}
	if hasFlag(rest, "--json") {
		force := hasFlag(rest, "--refresh")
		providersMap := make(map[string]provider.JSONList)
		for _, p := range provider.OrderedForEnv(env) {
			entries, cur, err := listedAccounts(env, p, force)
			if err != nil {
				fmt.Fprintf(ioCfg.Stderr, "tori: %s\n", err.Error())
				return 1
			}
			providersMap[p.Key()] = provider.JSONList{
				SchemaVersion:       1,
				ActiveAccountNumber: cur,
				Accounts:            entries,
			}
		}
		enc := json.NewEncoder(ioCfg.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"schemaVersion": 1,
			"providers":     providersMap,
		})
		return 0
	}

	return forEach(env, ioCfg, func(p provider.Provider) error {
		return printProviderList(env, p, rest, ioCfg.Stdout)
	})
}

func runProvider(env *provider.Env, p provider.Provider, argv []string, ioCfg IO) error {
	if len(argv) == 0 {
		argv = []string{"list"}
	}
	sub, rest := argv[0], argv[1:]

	if sub == "add" {
		for _, arg := range rest {
			if strings.HasPrefix(arg, "--api-key=") {
				return errors.New("paste the key at the hidden prompt, never as a command argument")
			}
		}
	}
	if sub == "add" && hasFlag(rest, "--api-key") {
		if len(rest) != 1 {
			return errors.New("use add --api-key alone and paste the key at the prompt")
		}
		var raw []byte
		var err error
		if input, ok := ioCfg.Stdin.(*os.File); ok && term.IsTerminal(input.Fd()) {
			fmt.Fprintf(ioCfg.Stderr, "%s API key (hidden): ", p.Title())
			raw, err = term.ReadPassword(input.Fd())
			fmt.Fprintln(ioCfg.Stderr)
		} else {
			raw, err = io.ReadAll(io.LimitReader(ioCfg.Stdin, 8193))
		}
		if err != nil {
			return err
		}
		if len(raw) > 8192 {
			return errors.New("API key too long")
		}
		if _, err := env.SaveAPIKey(p, string(raw)); err != nil {
			return err
		}
		fmt.Fprintln(ioCfg.Stdout, "API key saved. Select its row in tori to use it.")
		return nil
	}
	if p.Key() == "antigravity" && sub == "billing" {
		if len(rest) != 1 {
			return errors.New("usage: tori agy billing status|subscription|api")
		}
		mode, err := provider.AgyBilling(env, rest[0])
		if err != nil {
			return err
		}
		fmt.Fprintln(ioCfg.Stdout, "agy billing:", mode)
		if mode == "api" {
			fmt.Fprintln(ioCfg.Stdout, "Separate API billing. Check usage in Google AI Studio.")
			if env.HasAPIKey("antigravity") {
				fmt.Fprintln(ioCfg.Stdout, "Use tori agy run to launch with the saved key.")
			} else if strings.TrimSpace(env.Getenv("GEMINI_API_KEY")) == "" {
				fmt.Fprintln(ioCfg.Stdout, "GEMINI_API_KEY is missing in this environment.")
			}
		}
		if rest[0] != "status" {
			fmt.Fprintln(ioCfg.Stdout, "Restart agy to apply.")
		}
		return nil
	}
	if _, ok := p.(provider.TargetedProvider); ok && (sub == "target" || sub == "targets") {
		return cmdTarget(env, p, rest, ioCfg)
	}

	if tp, ok := p.(provider.TargetedProvider); ok {
		var ids []string
		var err error
		if rest, ids, err = parseTargetFlags(rest); err != nil && sub != "help" && sub != "-h" && sub != "--help" {
			return err
		}
		if len(ids) > 0 {
			cloned := *env
			cloned.Targets = ids
			env = &cloned
		}
		if sub == "login" || sub == "switch" || sub == "sw" {
			var err error
			if env, err = offerInstall(env, tp, rest, ioCfg); err != nil {
				return err
			}
		}
	}

	if sub != "help" && sub != "-h" && sub != "--help" {
		_, _ = p.Compact(env)
	}

	if sp, ok := p.(provider.SignInProvider); ok {
		if sub != "cleanup" {
			noticeLegacyTokens(env, sp)
		}
		if handled, err := runSignIn(env, sp, sub, rest, ioCfg); handled {
			return err
		}
	}

	switch sub {
	case "help", "-h", "--help":
		fmt.Fprintln(ioCfg.Stdout, providerHelp(p))
		return nil
	case "list", "ls":
		return printProviderList(env, p, rest, ioCfg.Stdout)
	case "status":
		return printProviderStatus(env, p, ioCfg.Stdout)
	case "add":
		out, err := p.Add(env, rest)
		if err != nil {
			return err
		}
		for _, line := range out {
			fmt.Fprintln(ioCfg.Stdout, line)
		}
		return nil
	case "switch", "sw":
		ref := ""
		if len(rest) > 0 {
			ref = rest[0]
		}
		out, err := provider.Switch(env, p, ref)
		if err != nil {
			return err
		}
		for _, line := range out {
			fmt.Fprintln(ioCfg.Stdout, line)
		}
		return nil
	case "remove", "rm":
		yes := hasFlag(rest, "-y", "--yes")
		clean := filterFlags(rest, "-y", "--yes")
		if len(clean) == 0 {
			return provider.Failf("usage: tori %s remove <num|email|alias> [--yes]", p.Short())
		}
		accts, err := p.Slots(env)
		if err != nil {
			return err
		}
		if key, ok := provider.ResolveLauncherKey(accts, env.LauncherKeys(p.Key()), clean[0]); ok && key.KeyID != "" {
			ok, err := confirm("Disable and remove the saved "+key.Email+"? [y/N] ", yes, ioCfg)
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(ioCfg.Stdout, "Cancelled.")
				return nil
			}
			if err := env.RemoveAPIKeyByID(p.Key(), key.KeyID); err != nil {
				return err
			}
			fmt.Fprintln(ioCfg.Stdout, "Saved API key removed.")
			return nil
		}
		slot, err := provider.Resolve(p, clean[0], accts)
		if err != nil {
			return err
		}
		ok, err := confirm(fmt.Sprintf("Remove slot %d: %s? This only forgets the saved login. [y/N] ",
			slot.Number, p.Label(slot.Number, slot.Meta)), yes, ioCfg)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Fprintln(ioCfg.Stdout, "Cancelled.")
			return nil
		}
		msg, err := provider.Remove(env, p, slot)
		if err != nil {
			return err
		}
		fmt.Fprintln(ioCfg.Stdout, msg)
		return nil
	case "alias":
		accts, err := p.Slots(env)
		if err != nil {
			return err
		}
		if len(rest) == 0 {
			for _, s := range accts {
				if s.Meta.Alias != "" {
					fmt.Fprintf(ioCfg.Stdout, "%d: %s\n", s.Number, s.Meta.Alias)
				}
			}
			next := provider.NextSlotNumber(accts)
			for i, k := range env.LauncherKeys(p.Key()) {
				if k.Alias != nil && *k.Alias != "" {
					fmt.Fprintf(ioCfg.Stdout, "%d: %s\n", next+i, *k.Alias)
				}
			}
			return nil
		}
		if len(rest) < 2 {
			return provider.Failf("usage: tori %s alias <num|email|alias> <name|--unset>", p.Short())
		}
		unset := rest[1] == "--unset"
		msg, err := provider.SetAlias(env, p, rest[0], rest[1], unset)
		if err != nil {
			return err
		}
		fmt.Fprintln(ioCfg.Stdout, msg)
		return nil
	default:
		return provider.Failf("unknown command '%s' (try: tori %s help)", sub, p.Short())
	}
}

// runSignIn handles the commands only sign-in providers have.
func runSignIn(env *provider.Env, p provider.SignInProvider, sub string, rest []string, ioCfg IO) (bool, error) {
	yes := hasFlag(rest, "-y", "--yes")
	args := filterFlags(rest, "-y", "--yes")
	var out []string
	var err error

	switch sub {
	case "help", "-h", "--help":
		out = []string{signInHelp(p)}
	case "install":
		if !p.Installed(env) {
			fmt.Fprintf(ioCfg.Stdout, "This runs Google's official installer, which may update your shell PATH:\n  %s\n\n", p.InstallCommand(env))
			ok, cerr := confirm("Run it? [y/N] ", yes, ioCfg)
			if cerr != nil {
				return true, cerr
			}
			if !ok {
				fmt.Fprintln(ioCfg.Stdout, "Cancelled.")
				return true, nil
			}
		}
		out, err = p.Install(env)
	case "login":
		if len(args) > 1 {
			return true, provider.Failf("usage: tori %s login [name]", p.Short())
		}
		name := ""
		if len(args) == 1 {
			name = args[0]
		}
		out, err = p.Login(env, name)
	case "logout":
		out, err = p.Logout(env)
	case "cleanup":
		files := p.LegacyTokenFiles(env)
		if len(files) == 0 {
			out = []string{"No saved tokens from older versions."}
			break
		}
		fmt.Fprintln(ioCfg.Stdout, "Tokens saved by an older version of Tori:")
		for _, f := range files {
			fmt.Fprintf(ioCfg.Stdout, "  %s\n", f)
		}
		ok, cerr := confirm("Delete them? Account names are kept. [y/N] ", yes, ioCfg)
		if cerr != nil {
			return true, cerr
		}
		if !ok {
			fmt.Fprintln(ioCfg.Stdout, "Cancelled.")
			return true, nil
		}
		n, derr := p.DeleteLegacyTokens(env)
		if derr != nil {
			return true, derr
		}
		out = []string{fmt.Sprintf("Deleted %d token file(s).", n)}
	default:
		return false, nil
	}
	if err != nil {
		return true, err
	}
	for _, line := range out {
		fmt.Fprintln(ioCfg.Stdout, line)
	}
	return true, nil
}

func noticeLegacyTokens(env *provider.Env, p provider.SignInProvider) {
	if len(p.LegacyTokenFiles(env)) > 0 {
		env.Warn(fmt.Sprintf("%s tokens saved by an older version are still on disk and no longer used. Delete them with `tori %s cleanup`.", p.Title(), p.Short()))
	}
}

func signInHelp(p provider.SignInProvider) string {
	s := p.Short()
	return fmt.Sprintf(`usage: tori %[1]s <command> [args]

%[2]s

  install              run Google's official agy installer (asks first)
  login [name]         sign in with Google, save as name
  logout               sign out (may cancel the saved login at Google)
  add --api-key        paste a Gemini API key (hidden)
  add [name]           save the logins live now
  switch <ref>         swap in a saved login (signs in only if none is saved)
  list | status        saved accounts / where the current one is live
  remove <ref>         forget a saved account (--yes skips the question)
  alias <ref> <name>   set a short name (--unset clears)
  billing status|subscription|api   select agy billing
  run [args...]        launch agy with the saved key in API mode
  cleanup              delete tokens saved by older versions (asks first)
  target               list, add or remove where logins live (tori %[1]s target help)

Targets: --agy (CLI and App), --t3 (all T3 Code), --t3=<name>, --target <name>
(repeat, or a,b; also agy, t3 and your own targets). Default: last choice.
e.g. tori %[1]s login work · tori %[1]s switch work --t3 · tori %[1]s cleanup

%[3]s`, s, p.HelpTitle(), p.SetupText())
}

// Include launcher keys in text and JSON lists using the same numbers as the picker.
func listedAccounts(env *provider.Env, p provider.Provider, force bool) ([]provider.AccountEntry, *int, error) {
	entries, cur, err := provider.Entries(env, p, true, force)
	if err != nil {
		return nil, nil, err
	}
	keys := env.LauncherKeys(p.Key())
	entries = provider.WithLauncherKeys(entries, keys)
	for i := range entries {
		if entries[i].Active {
			n := entries[i].Number
			cur = &n
			break
		}
	}
	return entries, cur, nil
}

func printProviderList(env *provider.Env, p provider.Provider, args []string, w io.Writer) error {
	if hasFlag(args, "--no-usage") {
		cloned := *env
		cloned.ForceUsageOff = true
		env = &cloned
	}
	force := hasFlag(args, "--refresh")
	entries, cur, err := listedAccounts(env, p, force)
	if err != nil {
		return err
	}
	if hasFlag(args, "--json") {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(provider.JSONList{
			SchemaVersion:       1,
			ActiveAccountNumber: cur,
			Accounts:            entries,
		})
	}
	if len(entries) == 0 {
		fmt.Fprintf(w, "No accounts yet. %s\n", p.SetupHint())
		return nil
	}

	accts, _ := p.Slots(env)
	cols := 100
	if termW, _, err := term.GetSize(os.Stdout.Fd()); err == nil && termW > 0 {
		cols = termW
	}

	lefts := make([]string, len(entries))
	lines := make([]string, len(entries))
	leftW := 0
	maxLine := 0
	for i, e := range entries {
		mark := " "
		if e.Active {
			mark = "*"
		}
		label := e.Email
		if i < len(accts) && accts[i].Number == e.Number {
			label = p.Label(e.Number, accts[i].Meta)
		} else if e.Alias != nil && *e.Alias != "" {
			label = fmt.Sprintf("%s [%s]", e.Email, *e.Alias)
		}
		left := fmt.Sprintf(" %s %d: %s", mark, e.Number, label)
		if len(e.SignedIn) > 0 {
			left += "  (" + strings.Join(e.SignedIn, ", ") + ")"
		}
		line := provider.UsageLine(e.Usage, e.Note)
		if e.SwitchToCheck && line != "" && e.Usage.AgeSeconds != nil {
			line += fmt.Sprintf("   (read %s, switch to refresh)", provider.FmtAge(*e.Usage.AgeSeconds))
		}
		lefts[i] = left
		lines[i] = line
		if len([]rune(left)) > leftW {
			leftW = len([]rune(left))
		}
		if len([]rune(line)) > maxLine {
			maxLine = len([]rune(line))
		}
	}
	inline := maxLine > 0 && leftW+3+maxLine <= cols
	for i := range entries {
		if lines[i] != "" && inline {
			fmt.Fprintf(w, "%-*s   %s\n", leftW, lefts[i], lines[i])
		} else if lines[i] != "" {
			fmt.Fprintln(w, lefts[i])
			fmt.Fprintf(w, "      %s\n", lines[i])
		} else {
			fmt.Fprintln(w, lefts[i])
		}
	}
	return nil
}

func printProviderStatus(env *provider.Env, p provider.Provider, w io.Writer) error {
	if key := env.LauncherKey(p.Key()); key != nil && key.Active {
		label := key.Email
		if key.Alias != nil && *key.Alias != "" {
			label = fmt.Sprintf("%s [%s]", key.Email, *key.Alias)
		}
		fmt.Fprintf(w, "Selected for tori %s run: %s\n", p.Short(), label)
		return nil
	}
	st, err := p.Status(env)
	if err != nil {
		return err
	}
	if st.Message != "" {
		fmt.Fprintln(w, st.Message)
		return nil
	}
	if !st.LoggedIn {
		return nil
	}
	fmt.Fprintf(w, "Current: %s\n", st.DisplayName)
	if st.ManagedSlot != nil {
		fmt.Fprintf(w, "Managed: slot %d\n", *st.ManagedSlot)
	} else {
		fmt.Fprintf(w, "Managed: no (run `%s`)\n", p.AddHint())
	}
	return nil
}

func providerHelp(p provider.Provider) string {
	s := p.Short()
	return fmt.Sprintf(`usage: tori %[1]s <command> [args]

%[2]s

  tori %[1]s list                     list accounts (* = current), with usage if on
                               (--json; with usage meters on: --no-usage hides them,
                               --refresh re-reads now; see `+"`tori usage`"+`)
  tori %[1]s status                   show the signed-in account
  tori %[1]s add --api-key           paste an API key (hidden)
  tori %[1]s run [args...]           launch with the selected account
  tori %[1]s add [alias]              save the account currently signed in
  tori %[1]s switch                   rotate to the next account
  tori %[1]s switch <num|email|alias> switch to a specific account
  tori %[1]s remove <num|email|alias> forget an account (asks first; --yes skips)
  tori %[1]s alias <ref> <name>       set a short name (--unset to clear)

%[3]s`, s, p.HelpTitle(), p.SetupText())
}
