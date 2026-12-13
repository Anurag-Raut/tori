<div align="center">
  <img src="docs/tori.svg" alt="Tori logo" width="150">
  <h1>Tori: account switcher for Claude Code, Codex CLI, and Antigravity CLI</h1>
  <p><strong>Switch between multiple accounts from your terminal, with live quota bars.</strong></p>
  <p>Linux · macOS · Windows. Independent open-source project, not affiliated with Anthropic, OpenAI, or Google.</p>

  <p>
    <a href="https://github.com/Anurag-Raut/tori/releases"><img src="https://img.shields.io/github/v/release/Anurag-Raut/tori?style=flat-square" alt="Release"></a>
    <a href="https://github.com/Anurag-Raut/tori/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/Anurag-Raut/tori/ci.yml?branch=main&style=flat-square&label=CI" alt="CI"></a>
    <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/Anurag-Raut/tori?style=flat-square" alt="Go Version"></a>
    <a href="LICENSE"><img src="https://img.shields.io/github/license/Anurag-Raut/tori?style=flat-square" alt="License"></a>
  </p>

  <img src="docs/screenshot.png" alt="Tori terminal UI listing Claude Code, Codex and Antigravity accounts with 5-hour and 7-day quota bars" width="820">
</div>

## Features

- **Three tools, one picker** — manage multiple **Claude Code**, **Codex CLI**, and **Antigravity** (`agy` and T3 Code) accounts side by side.
- **Live quota and pace bars** — see remaining quota (such as 5-hour and 7-day windows), reset timers, and whether you're ahead or behind pace for saved Claude Code accounts and Codex ChatGPT sign-ins. API key rows have no quota meters. Antigravity meters cover the account signed in to `agy`, read with Google's own `agy usage`.
- **No proxy, no daemon** — Tori swaps your own Claude Code and Codex logins (files and OS keyring entries) only when you ask it to, and swaps Antigravity logins the same way. Saved logins are encrypted. Your tools keep talking directly to their providers.
- **Interactive TUI + scriptable CLI** — navigate with keyboard or mouse in the Bubble Tea picker, or automate workflows with subcommands and `--json`.
- **Linux, macOS, and Windows** — a single static Go binary for x64 and arm64, with zero runtime dependencies.

## Install

### npm (Linux, macOS & Windows)

The `tori-switch` package installs the `tori` command.

```bash
npm install -g tori-switch
```

Or run without installing globally:

```bash
npx tori-switch
```

### Quick install (Linux & macOS)

```bash
curl -fsSL https://raw.githubusercontent.com/Anurag-Raut/tori/main/install.sh | sh
```

Installs `tori` to `~/.local/bin` (override with `PREFIX=/usr/local/bin` or pin a version with `VERSION=v0.4.0`). Make sure `~/.local/bin` is on your `PATH`.

### Windows binary

Download the `.zip` for your architecture (`windows_amd64` or `windows_arm64`) from [GitHub Releases](https://github.com/Anurag-Raut/tori/releases), extract `tori.exe`, and put it in a folder on your `PATH`.

### Go (any OS)

```bash
go install github.com/Anurag-Raut/tori@latest
```

### Prebuilt binaries & source

Archives for every platform are on [GitHub Releases](https://github.com/Anurag-Raut/tori/releases). To build from source (Go 1.24+):

```bash
git clone https://github.com/Anurag-Raut/tori.git
cd tori
go build -o tori .
```

### Shell completion

```bash
eval "$(tori completion bash)"                            # in ~/.bashrc
source <(tori completion zsh)                             # in ~/.zshrc, after compinit
tori completion fish > ~/.config/fish/completions/tori.fish
```

## Quick start

Run `tori` and press `a` for the guided add flow. The picker is the main interface; every tool can also be managed from the CLI. For Claude Code and Codex, save each account once and Tori handles switching from there:

### API keys

Press `a`, choose a tool, and pick its API key option. Paste into the masked field (press `Tab` to set an optional alias) and press Enter to save. Select the new row to use it, or select a subscription account to switch back. API usage may incur charges.

| Tool | Hidden CLI prompt | Launch after selecting a row |
|---|---|---|
| Claude Code | `tori claude add --api-key` | `tori claude run` |
| Codex | `tori codex add --api-key` | `tori codex run` |
| Antigravity CLI | `tori agy add --api-key` | `tori agy run` |

Tori encrypts saved keys and supports multiple API keys per provider (name them with `tori <tool> alias`). Claude and Gemini keys are passed to the CLI at launch — plain `claude` and `agy` cannot read Tori’s vault. Codex uses its own credential store when selected, which can be a plaintext `auth.json` file. For Antigravity, include `agy` when switching back to a Google account. T3-only switches leave CLI billing unchanged.

### Claude Code

```bash
claude             # /login with your first account
tori c add Work
claude             # /login with your next account
tori c add Personal
```

### Codex CLI

```bash
codex login        # first account (ChatGPT OAuth or API key)
tori x add Work
codex login        # next account
tori x add Personal
```

Codex reads its login at startup, so restart `codex` after switching.

### Antigravity

Tori switches Antigravity in two places, which it calls targets:

- **Antigravity CLI and App (`agy`).** Google's docs say the Antigravity App (desktop 2.x) shares `agy`'s sign-in, so one target covers both.
- **T3 Code.** T3 Code runs its own copy of Google's Antigravity runtime. Tori never installs or downloads it: install Antigravity in T3 Code's settings first. Both runtimes work: T3 Code 0.1.10 and earlier, and 0.1.11 and later. After upgrading T3 Code, each saved account signs in once more for T3 Code.

Like Claude Code and Codex, Tori saves each account's login (encrypted) and swaps it in with one key, with no sign-in page. Tori copies the live login of `agy` (OS keyring entry `gemini`/`antigravity`, or agy's token files) and of T3 Code (its login file), and writes it back byte for byte. Logins with the same email are one account, so one slot can hold both an `agy` and a T3 Code login. If an account has no saved login for a target, Tori runs Google's sign-in once (for T3 Code, in a temporary profile that is deleted afterwards) and saves the result. After switching, restart agy and the App, or T3 Code, or start a new chat.

Gemini CLI, the Antigravity IDE and Antigravity Desktop 1.x are not supported.

Everything is available in the picker:

- **Add:** press `a`, choose Antigravity, name the account, and sign in with Google, save the login that is already live, or add a Gemini API key.
- **Install:** if no Antigravity is found, Tori offers to install `agy` with Google's official installer, then carries on. For T3 Code, install Antigravity in T3 Code's settings instead.
- **Switch:** select an account and press `Enter`. With more than one target, a checklist asks where to switch (`Space` toggles, `Enter` starts, `Esc` cancels). Tori remembers your last choice.
- **Sign in again or sign out:** press `Enter` on the account marked signed in. Sign-out shows the same checklist.

The same actions from the command line:

```bash
tori agy billing status   # show the default CLI billing source
tori agy billing api      # enable separate API billing
tori agy run              # launch agy with the saved key in API mode
tori agy billing subscription  # return to Google sign-in
tori g install            # run Google's official installer (asks first)
tori g add                # save the logins live on agy, the App and T3 Code (groups them by email)
tori g add work           # same, and name the account "work"
tori g login personal     # sign in with Google and save the login
tori g switch work        # swap in the saved login; signs in only if none is saved
tori g logout             # may cancel the login at Google, so the saved copy may stop working
tori g login work --t3    # pick targets: --agy, --t3 (all T3 Code instances), --t3=<instance>, --target <name>
```

- **A sign-in happens only when no login is saved.** For `agy`, it prints a link; open it, choose the account, and paste the code back. Press `Ctrl+D` to cancel (`Ctrl+Z`, then `Enter`, on Windows). For T3 Code 0.1.11 and later it works the same way. For older T3 Code, Tori opens Google's page once and also prints the link; finish in the browser, or press `Ctrl+C` to cancel. Tori never signs out as part of `add` or `switch`, because signing out can revoke the login at Google.
- **Switching saves the current login first.** If the live login matches no saved account, Tori warns "The current login isn't saved; run `tori g add` first to keep it." and goes on. It also warns when T3 Code or the Antigravity App looks to be running (Linux and macOS only): restart it, or it may keep using the old login.
- **Targets.** Each T3 Code Antigravity instance that uses Google sign-in is one target ("T3 Code", or "T3 Code: name" if there are several). Without a flag, Tori uses your last choice, or every installed target.
- **No automatic rotation.** Name the account you want; `tori switch` and `b` in the picker skip Antigravity.
- **The `*` marks the account that is live on `agy`**, else on T3 Code, found by comparing the live login with the saved ones. `tori g list` and `tori g status` show where each account is live now, for example `(agy, T3 Code)`.
- **Your own targets.** Any other app that keeps an Antigravity login somewhere else can be added as a target, and then switches like the others. For example, agy over SSH (or a Paseo daemon started over SSH) uses a token file instead of the keyring, and an app that runs `agy acp --gemini-dir <folder>` has its own login:

  ```bash
  tori g target add paseo-ssh --file ~/.gemini/antigravity-cli/antigravity-oauth-token
  tori g target add box --dir ~/box/.gemini --app-data-dir antigravity-acp --label "Box" --process box
  tori g target add other --keyring <service>/<user>   # an OS keyring entry
  tori g target detect                                 # finds running agy processes with their own folder
  tori g target list                                   # every target and where its login lives
  tori g switch work --target agy,box                  # pick targets by name
  ```

  `--bin <path>` picks the agy used for a first sign-in. `tori g target help` lists every option.
- **Quota comes from `agy usage`.** Tori runs Google's own `agy usage --json` for the account signed in to `agy` (every 5 minutes while the picker is open, or on `r`) and reads its subscription tier at most once a day via `agy acp`; `agy` renews its own login when needed. Tori never sends an Antigravity login anywhere itself. Other accounts keep their last reading, and a window whose reset time has passed shows as full; after 30 minutes their age shows in the warning color, and switching to one refreshes it. Turn meters off with `tori usage off g`.

#### Upgrading from 0.3.0 or earlier

Your account names are kept, but token files saved by 0.3.0 or earlier are no longer used. To delete them, press `x` in the picker, or run:

```bash
tori g cleanup            # lists the files and asks first
```

### Platform support

| Tool | Linux | macOS | Windows | Notes |
|---|---|---|---|---|
| **Claude Code** | Supported | Supported | Supported | `.credentials.json` (Linux/Windows), macOS Keychain (`Claude Code-credentials`), `CLAUDE_CONFIG_DIR`, and `CLAUDE_SECURESTORAGE_CONFIG_DIR` |
| **Codex CLI** | Supported | Supported | Supported | ChatGPT OAuth & API keys via `auth.json` and OS keyring (`Codex Auth`). On Windows, Credential Manager's 2,560-byte limit fits API keys only; OAuth logins use `file` (default) or `auto` |
| **Antigravity CLI and App** | Supported | Supported | Supported | Saves and swaps `agy`'s login (OS keyring entry or token file); the App shares it. Quota through `agy usage` |
| **T3 Code (Antigravity)** | Supported | Supported (untested) | Supported (untested) | Saves and swaps T3 Code's login file (T3 Code 0.1.10 and earlier, and 0.1.11+); first sign-in uses T3 Code's own copy of Google's runtime. Tori never downloads it |

> **macOS Keychain note:** On macOS, the first time `claude`, `codex`, or `agy` reads a Keychain item written by Tori, or Tori reads `agy`'s item or its own vault key, macOS may show a one-time "Allow access" prompt.

## Quota bars and pace indicators

- **Fill = quota remaining** — neutral slate-blue when healthy, amber (`!`) at 20% left or under, and red (`✕`) at 0%.
- **Pace line (`│`) = time left until reset** — fill past `│` means quota to spare; fill short of `│` means you're burning faster than the window resets.
- **Responsive layout** — displays both quota windows side by side on wide terminals (`100+` columns), and collapses unselected rows to their tightest window on narrow terminals (`42–99` columns).
- **Caching & backoff** — readings are cached locally for 3 minutes, refreshes are deduplicated and rate-limited, and transient errors or HTTP 429 responses back off automatically while keeping your last known numbers.
- **Per-tool control** — toggle quota meters off for any tool with `u` in the picker or `tori usage off <c|x|g|all>` for zero network requests.

## Interactive terminal UI (TUI)

Run `tori` with no arguments to open the interactive picker. Mouse navigation is supported throughout (hover rows, click to select, double-click to switch, click footer hints or dialog choices).

| Key | Action |
|---|---|
| `↑` `↓` / `j` `k` / scroll | Move selection |
| `Enter` / double-click | Switch to the selected account (or add on an empty tool). On the signed-in Antigravity account: sign in again or sign out |
| `Tab` | Jump to the next tool |
| `a` | Add an account or API key |
| `d` / `Delete` | Remove the selected account (with confirmation) |
| `u` | Toggle usage meters for the selected tool |
| `b` | Rotate Claude Code and Codex to their next account |
| `r` | Refresh usage now |
| `x` | Delete tokens saved by older versions (shown only when there are some) |
| `?` | Show keybindings and bar legend |
| `Esc` | Close active dialog |
| `q` / `Ctrl+C` | Quit |

## CLI reference

```bash
tori [--ascii]                # interactive picker
tori list                     # all accounts (--no-usage, --refresh, --json)
tori status                   # active account per tool
tori switch                   # rotate Claude Code and Codex to their next account
tori usage                    # show meter status per tool
tori usage on|off <c|x|g|all> # toggle quota checks (--yes skips confirmation)
tori --version                # print version
```

Tool prefixes: `c` / `claude` (Claude Code), `x` / `codex` (Codex CLI), `g` / `a` / `agy` / `antigravity` / `gemini` (Antigravity). Running `tori <tool>` by itself runs `list`.

```bash
tori c switch 2          # switch by slot number, email, or alias
tori c switch            # rotate to the next Claude account
tori x alias 1 Work      # set an alias (--unset to clear; omit args to list)
tori g remove 2          # forget a saved account (--yes skips prompt)
tori c list --json       # machine-readable JSON output
```

Every tool supports `list` (`ls`), `status`, `add [alias]`, `add --api-key`, `switch` (`sw`), `run`, `remove` (`rm`), `alias`, and `help`. Antigravity `add` needs a live login, `switch` needs an account (slot number, email, or alias), and it also has `install`, `login`, `logout`, `billing`, and `cleanup`.

## Configuration & environment

Preferences live in `~/.tori/config.json` and saved logins (encrypted) under `~/.tori/{claude,codex,antigravity}`. `~/.tori/vault.json` records where the encryption key lives (no secret in it). Antigravity slots also hold cached quota; token files saved by 0.3.0 or earlier stay there until you delete them. On Windows, `~` is your user profile (`%USERPROFILE%`).

| Variable | Description |
|---|---|
| `TORI_HOME` | Override the storage directory (default: `~/.tori`) |
| `TORI_ASCII=1` | Use plain ASCII glyphs (same as `tori --ascii`; auto-enabled on `TERM=linux`) |
| `TORI_NO_ANIM=1` | Disable spinner animation |
| `NO_COLOR=1` | Monochrome output |
| `CLAUDE_CONFIG_DIR`, `CLAUDE_SECURESTORAGE_CONFIG_DIR`, `TORI_CLAUDE_CREDS`, `TORI_CLAUDE_CONFIG` | Override Claude Code credential/config paths |
| `CODEX_HOME`, `TORI_CODEX_AUTH` | Override Codex CLI auth path |
| `TORI_AGY_BIN` | Override the path to `agy` |
| `TORI_AGY_CLI_TOKEN` | Override the `agy` fallback token file path |
| `T3CODE_HOME` | T3 Code's data folder (default `~/.t3`), the same variable T3 Code reads |

## Privacy & terms

- **Local only and encrypted** — saved logins (Claude Code, Codex and Antigravity) stay on your machine under `~/.tori/`, written atomically and encrypted with AES-256-GCM. The key is 32 random bytes in your OS keyring (service `tori`, user `vault-key`). With no usable keyring (a container, SSH), Tori keeps the key in `~/.tori/vault.key` (mode `0600`) and says so once per run; keyring-backed vaults are never silently switched to a key file. Logins saved by earlier versions are encrypted on first run. Files are created with `0600` permissions on Linux and macOS; on Windows they inherit your folder's permissions. Anyone who can read both the key and `~/.tori` can read your logins, so never share that folder.
- **Direct connections** — Tori is not a proxy and runs no background service. When quota meters are enabled, requests go directly to Anthropic and OpenAI to read usage (and refresh expired tokens of saved Claude Code and Codex accounts that aren't in use). For Antigravity, Tori makes no requests itself: it runs `agy usage`. Turning meters off (`tori usage off all` or `--no-usage`) stops Tori's own network traffic; Claude Code and Codex switching works offline. Antigravity sign-in and installation need a connection.
- **Antigravity note** — Google's [terms](https://antigravity.google/terms) and [FAQ](https://antigravity.google/docs/faq) forbid using Antigravity logins (OAuth tokens) directly in third-party software, and allow running the unmodified `agy`, including in headless mode. Tori's meters only run `agy usage`. Saving and switching between your own logins, which Tori does, isn't addressed by the terms, and violations can suspend your Antigravity access. Use it only if you accept that risk.

## FAQ

### How do I switch between multiple Claude Code or Codex accounts?

Sign in with `claude` or `codex login`, save the account in Tori, and repeat for the next account. Then pick one in `tori`, or run `tori c switch <account>` or `tori x switch <account>`.

### Does Tori support Gemini CLI or the Antigravity IDE?

No. For Google accounts Tori supports the Antigravity CLI and App (`agy`, which the App shares) and T3 Code's Antigravity provider. The Antigravity IDE, Antigravity Desktop 1.x and Gemini CLI are not supported. `tori gemini` is only a command alias for Antigravity.

### How does Antigravity account switching work?

Tori saves each account's login, encrypted, and writes it back into `agy`'s keyring entry or token file and into T3 Code's login file for the targets you pick. A sign-in happens only for an account with no saved login. Restart agy and the App, or T3 Code, or start a new chat afterwards. Unverified with real accounts: Google may invalidate a saved refresh token after another sign-in, and a running app may overwrite the swapped login. Tori doesn't rotate Antigravity accounts, and its quota meters are off by default.

### Is Tori made by Anthropic, OpenAI, or Google?

No. Tori is an independent, MIT-licensed project.

## Development

```bash
go test -race ./...
go vet ./...
```

Issues and pull requests are welcome.

## License

MIT — see [LICENSE](LICENSE).
