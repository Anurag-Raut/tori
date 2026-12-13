package cli

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/Anurag-Raut/tori/internal/config"
	"github.com/Anurag-Raut/tori/internal/provider"
)

// Shell completion. The command tree and all completion logic live here; the
// shell scripts only call `tori __complete` and hand the result to the shell.
//
// Both commands run on every shell start or <TAB>, so they only ever read slot
// folders, config.json and the files that say which targets are installed: no
// migration, network, keyring, vault, writes or update notice.
//
// `tori __complete` prints one "value<TAB>description" line per candidate. A
// line with an empty value is a directive: it asks the shell to complete paths.

const (
	completionCommand = "completion"
	// completeCommand is a hidden subcommand called by the completion scripts.
	completeCommand = "__complete"

	completeFiles = "files"
	completeDirs  = "dirs"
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
	// targetedOnly marks subcommands only providers with targets have.
	targetedOnly bool
	// takesAccount marks subcommands whose first argument is a saved account.
	takesAccount bool
}

var (
	yesFlag   = candidate{"--yes", "skip the confirmation"}
	helpFlag  = candidate{"--help", "show help"}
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
		{"--target", "targets by name"},
	}
	targetYesFlags = append(append([]candidate{}, targetFlags...), yesFlag)

	topFlags = []candidate{
		{"--ascii", "use plain ASCII glyphs"},
		helpFlag,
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
		{name: "add", desc: "save the current login", flags: []candidate{{"--api-key", "paste an API key"}}, targetFlags: targetFlags},
		{name: "switch", desc: "switch accounts", targetFlags: targetYesFlags, takesAccount: true},
		{name: "remove", desc: "forget a saved account", flags: []candidate{yesFlag}, takesAccount: true},
		// alias offers --unset only once it has an account; see providerCompletions.
		{name: "alias", desc: "set a short name", takesAccount: true},
		{name: "help", desc: "show help"},
		{name: "run", desc: "launch with selected account"},
		{name: "install", desc: "install agy", flags: []candidate{yesFlag}, signInOnly: true},
		{name: "login", desc: "sign in and save the login", targetFlags: targetYesFlags, signInOnly: true},
		{name: "logout", desc: "sign out", targetFlags: targetFlags, signInOnly: true},
		{name: "cleanup", desc: "delete old token files", flags: []candidate{yesFlag}, signInOnly: true},
		{name: "billing", desc: "choose agy billing", signInOnly: true},
		{name: "target", desc: "manage where logins live", targetedOnly: true},
	}

	jsonFlag = candidate{"--json", "machine-readable output"}

	// targetSubcommands follow `tori g target`.
	targetSubcommands = []commandSpec{
		{name: "list", desc: "every target and where its login lives", flags: []candidate{jsonFlag}},
		{name: "add", desc: "add or change a target"},
		{name: "remove", desc: "forget a target"},
		{name: "detect", desc: "find running agy processes", flags: []candidate{jsonFlag}},
		{name: "help", desc: "show help"},
	}
	// targetAddFlags are the options of `tori g target add`; each takes a value.
	targetAddFlags = []candidate{
		{"--file", "login file in agy's format"},
		{"--dir", "agy data folder"},
		{"--keyring", "OS keyring entry, service/user"},
		{"--app-data-dir", "app folder inside --dir"},
		{"--label", "name shown in lists"},
		{"--bin", "agy to sign in with"},
		{"--process", "program to warn about after a switch"},
	}
	targetLocationFlags = []string{"--file", "--dir", "--keyring"}

	// commandAliases are accepted in earlier words but never offered.
	commandAliases = map[string]string{"ls": "list", "sw": "switch", "rm": "remove", "targets": "target"}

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
	// Flags may appear anywhere, so only the other words fix the position. A
	// flag's value belongs to the flag.
	var pos []string
	var used []string // the flags on the line
	pending := ""     // the flag still waiting for its value
	for _, w := range words[:len(words)-1] {
		if w == "--ascii" { // the parser drops it before anything else
			continue
		}
		if pending != "" {
			// The parser rejects a flag as --target's value, so nothing can
			// complete such a line.
			if pending == "--target" && strings.HasPrefix(w, "-") {
				return nil
			}
			used = append(used, pending+"="+w)
			pending = ""
			continue
		}
		if !strings.HasPrefix(w, "-") {
			pos = append(pos, w)
			continue
		}
		if expectsCommand(pos) {
			return nil // the parser would take the flag for the command
		}
		if takesValue(pos, w) {
			pending = w
		} else {
			used = append(used, w)
		}
	}
	// Targets already picked on the line are not offered again.
	_, chosen, _ := parseTargetFlags(used)

	if pending != "" {
		return valueCompletions(env, pos, chosen, pending, "", cur)
	}
	if flag, value, ok := strings.Cut(cur, "="); ok {
		if takesValue(pos, flag) {
			return valueCompletions(env, pos, chosen, flag, flag+"=", value)
		}
		if flag == "--t3" && takesTargets(pos) {
			return matching(notChosen(t3Flags(env, pos[0]), chosen, "--t3="), cur)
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
		flags = unused(flags, used)
		if isTargetAdd(pos) {
			flags = unusedAddFlags(flags, used)
		}
		return matching(flags, cur)
	}
	return matching(args, cur)
}

// targeted returns the provider named by pos[0] when it has sign-in targets and
// a subcommand follows.
func targeted(pos []string) (provider.TargetedProvider, bool) {
	if len(pos) < 2 {
		return nil, false
	}
	p, ok := provider.Find(pos[0]).(provider.TargetedProvider)
	return p, ok
}

// expectsCommand reports whether the parser reads the word after pos as a
// command, so that no other flag may stand there.
func expectsCommand(pos []string) bool {
	switch len(pos) {
	case 0:
		return true
	case 1:
		return provider.Find(pos[0]) != nil
	case 2:
		_, ok := targeted(pos)
		return ok && canonicalCommand(pos[1]) == "target"
	}
	return false
}

// unused drops the flags already on the line, except those that can repeat.
func unused(flags []candidate, used []string) []candidate {
	var out []candidate
	for _, c := range flags {
		if c.value == "--target" || strings.HasSuffix(c.value, "=") || !slices.Contains(used, c.value) {
			out = append(out, c)
		}
	}
	return out
}

func isTargetAdd(pos []string) bool {
	_, ok := targeted(pos)
	return ok && len(pos) >= 3 && canonicalCommand(pos[1]) == "target" && pos[2] == "add"
}

// takesValue reports whether flag, coming after pos, is followed by a value.
func takesValue(pos []string, flag string) bool {
	if _, ok := targeted(pos); !ok {
		return false
	}
	if canonicalCommand(pos[1]) != "target" {
		return flag == "--target"
	}
	return isTargetAdd(pos) && slices.ContainsFunc(targetAddFlags, func(c candidate) bool { return c.value == flag })
}

// takesTargets reports whether the subcommand in pos offers the target flags.
func takesTargets(pos []string) bool {
	if _, ok := targeted(pos); !ok {
		return false
	}
	name := canonicalCommand(pos[1])
	return slices.ContainsFunc(providerCommands, func(c commandSpec) bool { return c.name == name && c.targetFlags != nil })
}

// valueCompletions completes the value of flag. value is what has been typed of
// it and prefix is what precedes it in the same word.
func valueCompletions(env *provider.Env, pos, chosen []string, flag, prefix, value string) []candidate {
	switch flag {
	case "--target":
		// A comma-separated list: complete the last name.
		done := value[:strings.LastIndex(value, ",")+1]
		chosen = append(chosen, targetIDs(done)...)
		var out []candidate
		for _, c := range notChosen(targetNames(env, pos[0]), chosen, "") {
			out = append(out, candidate{prefix + done + c.value, c.desc})
		}
		return matching(out, prefix+value)
	case "--file", "--bin":
		return []candidate{{desc: completeFiles}}
	case "--dir":
		return []candidate{{desc: completeDirs}}
	case "--app-data-dir":
		return matching([]candidate{
			{prefix + "antigravity-cli", "agy's default"},
			{prefix + "antigravity-acp", "apps running agy acp"},
		}, prefix+value)
	}
	return nil // free text
}

// targets lists what can be signed in to now. It only reads files.
func targets(env *provider.Env, tool string) []provider.Target {
	p, ok := provider.Find(tool).(provider.TargetedProvider)
	if !ok {
		return nil
	}
	return p.Targets(env)
}

// targetNames are the values --target accepts.
func targetNames(env *provider.Env, tool string) []candidate {
	var out []candidate
	hasT3 := false
	for _, t := range targets(env, tool) {
		if t.IsT3() && !hasT3 {
			hasT3 = true
			out = append(out, candidate{"t3", "all T3 Code instances"})
		}
		out = append(out, candidate{strings.TrimPrefix(t.ID, provider.CustomTargetID("")), t.Label})
	}
	return out
}

// notChosen drops the targets in chosen (target IDs). A candidate's value is
// trim followed by a --target name.
func notChosen(all []candidate, chosen []string, trim string) []candidate {
	var out []candidate
	for _, c := range all {
		ids := targetIDs(strings.TrimPrefix(c.value, trim))
		if trim == "--t3=" {
			ids = []string{"t3:" + strings.TrimPrefix(c.value, trim)}
		}
		id := ids[0]
		if slices.Contains(chosen, id) || strings.HasPrefix(id, "t3:") && slices.Contains(chosen, provider.TargetT3All) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// t3Flags are the --t3=<instance> forms.
func t3Flags(env *provider.Env, tool string) []candidate {
	var out []candidate
	for _, t := range targets(env, tool) {
		if t.IsT3() {
			out = append(out, candidate{"--t3=" + strings.TrimPrefix(t.ID, "t3:"), t.Label})
		}
	}
	return out
}

// unusedAddFlags drops the `target add` options already given as --flag=value,
// and the other locations once one is chosen.
func unusedAddFlags(flags []candidate, used []string) []candidate {
	given := map[string]bool{}
	for _, w := range used {
		name, _, _ := strings.Cut(w, "=")
		given[name] = true
	}
	location := slices.ContainsFunc(targetLocationFlags, func(f string) bool { return given[f] })
	var out []candidate
	for _, c := range flags {
		switch {
		case given[c.value]:
		case location && slices.Contains(targetLocationFlags, c.value):
		case c.value == "--app-data-dir" && (given["--file"] || given["--keyring"]):
		default:
			out = append(out, c)
		}
	}
	return out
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
		if slices.Contains(p.Names(), "agy") {
			args = append(args, candidate{"agy", p.Title()})
		}
	}
	return args, topFlags
}

// commandCompletions completes after a top-level command. pos holds the
// non-flag words that follow it.
func commandCompletions(cmd string, pos []string) (args, flags []candidate) {
	switch cmd {
	case "usage":
		if len(pos) == 0 {
			return []candidate{{"on", "turn usage meters on"}, {"off", "turn usage meters off"}}, []candidate{yesFlag}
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
			if p := provider.Find("agy"); p != nil {
				args = append(args, candidate{"agy", p.Title()})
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
	_, hasTargets := p.(provider.TargetedProvider)
	has := func(c commandSpec) bool { return (signsIn || !c.signInOnly) && (hasTargets || !c.targetedOnly) }
	if len(pos) == 0 {
		for _, c := range providerCommands {
			if has(c) {
				args = append(args, candidate{c.name, c.desc})
			}
		}
		return args, []candidate{helpFlag}
	}
	name, after := canonicalCommand(pos[0]), len(pos)-1
	for _, c := range providerCommands {
		if c.name != name || !has(c) {
			continue
		}
		if name == "billing" && after == 0 {
			return []candidate{{"status", "show agy billing"}, {"subscription", "use Google sign-in"}, {"api", "use GEMINI_API_KEY"}}, nil
		}
		if name == "target" {
			return targetCompletions(env, pos[1:])
		}
		flags = append(flags, c.flags...)
		if hasTargets {
			flags = append(flags, c.targetFlags...)
		}
		if name == "alias" && after == 1 {
			flags = append(flags, unsetFlag)
		}
		if c.takesAccount && after == 0 {
			args = accountCompletions(env, p, name)
		}
		break
	}
	return args, flags
}

// targetCompletions completes after `tori g target`. pos holds the non-flag
// words that follow it.
func targetCompletions(env *provider.Env, pos []string) (args, flags []candidate) {
	if len(pos) == 0 {
		for _, c := range targetSubcommands {
			args = append(args, candidate{c.name, c.desc})
		}
		return args, []candidate{helpFlag}
	}
	name := canonicalCommand(pos[0])
	switch name {
	case "add":
		return nil, targetAddFlags // the name is free text
	case "remove":
		if len(pos) == 1 {
			for _, c := range config.CustomTargets(env.Root) {
				if strings.IndexFunc(c.Name, unicode.IsControl) < 0 {
					args = append(args, candidate{c.Name, provider.CustomWhere(env, c)})
				}
			}
		}
		return args, nil
	}
	for _, c := range targetSubcommands {
		if c.name == name {
			return nil, c.flags
		}
	}
	return nil, nil
}

// accountCompletions offers every reference provider.Resolve accepts for p's
// saved accounts: slot number, alias and email.
func accountCompletions(env *provider.Env, p provider.Provider, command string) []candidate {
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
	if command == "switch" || command == "remove" || command == "alias" {
		next := provider.NextSlotNumber(slots)
		for i, k := range env.LauncherKeys(p.Key()) {
			if command != "switch" && k.KeyID == "" {
				continue
			}
			label := k.Email
			if k.Alias != nil && *k.Alias != "" {
				label += " [" + *k.Alias + "]"
			}
			refs := []string{strconv.Itoa(next + i)}
			if k.Alias != nil && *k.Alias != "" {
				refs = append(refs, *k.Alias)
			}
			for _, ref := range refs {
				if ref == "" || seen[ref] || strings.IndexFunc(ref, unicode.IsControl) >= 0 {
					continue
				}
				seen[ref] = true
				out = append(out, candidate{ref, label})
			}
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
