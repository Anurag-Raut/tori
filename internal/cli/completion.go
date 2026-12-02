package cli

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/Anurag-Raut/tori/internal/provider"
)

// Shell completion. The command tree and all completion logic live here; the
// shell scripts only call `tori __complete` and hand the result to the shell.
//
// Both commands run on every shell start or <TAB>, so they only ever read slot
// folders: no migration, network, keyring, vault, writes or update notice.

const (
	completionCommand = "completion"
	// completeCommand is a hidden subcommand called by the completion scripts.
	completeCommand = "__complete"
)

const completionUsage = "tori: usage: tori completion bash|zsh|fish"

// candidate is one completion with an optional description.
type candidate struct {
	value, desc string
}

// commandSpec is one top-level command or provider subcommand.
type commandSpec struct {
	name, desc string
	flags      []candidate
	// targetFlags are added for providers with several sign-in targets.
	targetFlags []candidate
	// signInOnly marks subcommands only sign-in providers have.
	signInOnly bool
	// takesAccount marks subcommands whose first argument is a saved account.
	takesAccount bool
}

var (
	yesFlag   = candidate{"--yes", "skip the confirmation"}
	unsetFlag = candidate{"--unset", "clear the alias"}

	listFlags = []candidate{
		{"--no-usage", "hide usage meters"},
		{"--refresh", "re-read usage now"},
		{"--json", "machine-readable output"},
	}
	targetFlags = []candidate{
		{"--agy", "agy CLI and App"},
		{"--t3", "all T3 Code instances"},
		{"--t3=", "one T3 Code instance"},
	}
	targetYesFlags = append(append([]candidate{}, targetFlags...), yesFlag)

	topFlags = []candidate{
		{"--ascii", "use plain ASCII glyphs"},
		{"--help", "show help"},
		{"--version", "print the version"},
	}
	topCommands = []commandSpec{
		{name: "list", desc: "accounts per tool", flags: listFlags},
		{name: "status", desc: "current account per tool"},
		{name: "usage", desc: "show or toggle usage meters"},
		{name: "switch", desc: "rotate to the next account"},
		{name: completionCommand, desc: "print a shell completion script"},
		{name: "help", desc: "show help"},
		{name: "version", desc: "print the version"},
	}

	providerCommands = []commandSpec{
		{name: "list", desc: "list saved accounts", flags: listFlags},
		{name: "status", desc: "show the current account"},
		{name: "add", desc: "save the current login", targetFlags: targetFlags},
		{name: "switch", desc: "switch accounts", targetFlags: targetYesFlags, takesAccount: true},
		{name: "remove", desc: "forget a saved account", flags: []candidate{yesFlag}, takesAccount: true},
		// alias offers --unset only once it has an account; see providerCompletions.
		{name: "alias", desc: "set a short name", takesAccount: true},
		{name: "help", desc: "show help"},
		{name: "install", desc: "install agy", flags: []candidate{yesFlag}, signInOnly: true},
		{name: "login", desc: "sign in and save the login", targetFlags: targetYesFlags, signInOnly: true},
		{name: "logout", desc: "sign out", targetFlags: targetFlags, signInOnly: true},
		{name: "cleanup", desc: "delete old token files", flags: []candidate{yesFlag}, signInOnly: true},
	}

	// commandAliases are accepted in earlier words but never offered.
	commandAliases = map[string]string{"ls": "list", "sw": "switch", "rm": "remove"}

	completionShells = []struct{ name, script string }{
		{"bash", bashCompletion},
		{"zsh", zshCompletion},
		{"fish", fishCompletion},
	}
)

// runCompletion handles `tori completion` and `tori __complete`. handled is
// false for every other command.
func runCompletion(env *provider.Env, args []string, ioCfg IO) (code int, handled bool) {
	stdout, stderr := ioCfg.Stdout, ioCfg.Stderr
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	if len(args) > 0 && args[0] == completeCommand {
		// Words after __complete are the user's command line: keep them as is.
		cmdComplete(env, args[1:], stdout)
		return 0, true
	}
	if rest := filterFlags(args, "--ascii"); len(rest) > 0 && rest[0] == completionCommand {
		return cmdCompletion(rest[1:], stdout, stderr), true
	}
	return 0, false
}

func cmdCompletion(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 {
		for _, s := range completionShells {
			if s.name == args[0] {
				_, _ = io.WriteString(stdout, s.script)
				return 0
			}
		}
	}
	fmt.Fprintln(stderr, completionUsage)
	return 2
}

// cmdComplete prints one "value" or "value<TAB>description" line per
// candidate. It stays silent on any failure: an error message or a panic trace
// would land in the middle of the user's prompt.
func cmdComplete(env *provider.Env, words []string, stdout io.Writer) {
	defer func() { _ = recover() }()
	for _, c := range completions(env, words) {
		if c.desc == "" {
			fmt.Fprintln(stdout, c.value)
		} else {
			fmt.Fprintf(stdout, "%s\t%s\n", c.value, oneLine(c.desc))
		}
	}
}

// completions lists the candidates for the last of words, which are everything
// after "tori" on the command line.
func completions(env *provider.Env, words []string) []candidate {
	if len(words) == 0 {
		return nil
	}
	cur := words[len(words)-1]
	// Flags may appear anywhere, so only the other words fix the position.
	var pos []string
	for _, w := range words[:len(words)-1] {
		if !strings.HasPrefix(w, "-") {
			pos = append(pos, w)
		}
	}

	var args, flags []candidate
	switch {
	case len(pos) == 0:
		args, flags = topCompletions()
	case provider.Find(pos[0]) != nil:
		args, flags = providerCompletions(env, provider.Find(pos[0]), pos[1:])
	default:
		args, flags = commandCompletions(canonicalCommand(pos[0]), pos[1:])
	}
	if strings.HasPrefix(cur, "-") {
		return matching(flags, cur)
	}
	return matching(args, cur)
}

func canonicalCommand(name string) string {
	if full, ok := commandAliases[name]; ok {
		return full
	}
	return name
}

func topCompletions() (args, flags []candidate) {
	for _, c := range topCommands {
		args = append(args, candidate{c.name, c.desc})
	}
	for _, p := range provider.All() {
		args = append(args, candidate{p.Short(), p.Title()}, candidate{p.Key(), p.Title()})
	}
	return args, topFlags
}

// commandCompletions completes after a top-level command. pos holds the
// non-flag words that follow it.
func commandCompletions(cmd string, pos []string) (args, flags []candidate) {
	switch cmd {
	case "usage":
		if len(pos) == 0 {
			return []candidate{{"on", "turn usage meters on"}, {"off", "turn usage meters off"}}, nil
		}
		if pos[0] != "on" && pos[0] != "off" || len(pos) > 2 {
			return nil, nil
		}
		if len(pos) == 1 {
			for _, p := range provider.All() {
				args = append(args, candidate{p.Short(), p.Title()})
			}
			for _, p := range provider.All() {
				args = append(args, candidate{p.Key(), p.Title()})
			}
			args = append(args, candidate{"all", "every tool"})
		}
		return args, []candidate{yesFlag}
	case completionCommand:
		if len(pos) == 0 {
			for _, s := range completionShells {
				args = append(args, candidate{value: s.name})
			}
		}
		return args, nil
	}
	if len(pos) == 0 {
		for _, c := range topCommands {
			if c.name == cmd {
				return nil, c.flags
			}
		}
	}
	return nil, nil
}

// providerCompletions completes after a tool name. pos holds the non-flag
// words that follow it.
func providerCompletions(env *provider.Env, p provider.Provider, pos []string) (args, flags []candidate) {
	_, signsIn := p.(provider.SignInProvider)
	_, targeted := p.(provider.TargetedProvider)
	if len(pos) == 0 {
		for _, c := range providerCommands {
			if signsIn || !c.signInOnly {
				args = append(args, candidate{c.name, c.desc})
			}
		}
		return args, nil
	}
	name, after := canonicalCommand(pos[0]), len(pos)-1
	for _, c := range providerCommands {
		if c.name != name || c.signInOnly && !signsIn {
			continue
		}
		flags = append(flags, c.flags...)
		if targeted {
			flags = append(flags, c.targetFlags...)
		}
		if name == "alias" && after == 1 {
			flags = append(flags, unsetFlag)
		}
		if c.takesAccount && after == 0 {
			args = accountCompletions(env, p)
		}
		break
	}
	return args, flags
}

// accountCompletions offers every reference provider.Resolve accepts for p's
// saved accounts: slot number, alias and email.
func accountCompletions(env *provider.Env, p provider.Provider) []candidate {
	slots, err := p.Slots(env)
	if err != nil {
		return nil
	}
	var out []candidate
	seen := map[string]bool{}
	for _, s := range slots {
		label := p.Label(s.Number, s.Meta)
		for _, ref := range []string{strconv.Itoa(s.Number), s.Meta.Alias, s.Meta.Email} {
			// A control character would break the one-per-line protocol.
			if ref == "" || seen[ref] || strings.IndexFunc(ref, unicode.IsControl) >= 0 {
				continue
			}
			seen[ref] = true
			out = append(out, candidate{ref, label})
		}
	}
	return out
}

// matching keeps the candidates starting with prefix, ignoring case.
func matching(all []candidate, prefix string) []candidate {
	prefix = strings.ToLower(prefix)
	var out []candidate
	for _, c := range all {
		if strings.HasPrefix(strings.ToLower(c.value), prefix) {
			out = append(out, c)
		}
	}
	return out
}

func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
