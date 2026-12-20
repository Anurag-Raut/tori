<div align="center">
  <img src="docs/tori.svg" alt="Tori logo" width="150">
  <h1>Tori: account switcher for Claude Code, Codex CLI, and Antigravity CLI</h1>
  <p><strong>Switch between multiple accounts from your terminal, with live quota bars.</strong></p>
  <p>Linux · macOS · Windows · Independent open-source project, not affiliated with Anthropic, OpenAI, or Google.</p>

  <p>
    <a href="https://github.com/Anurag-Raut/tori/releases"><img src="https://img.shields.io/github/v/release/Anurag-Raut/tori?style=flat-square" alt="Release"></a>
    <a href="https://github.com/Anurag-Raut/tori/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/Anurag-Raut/tori/ci.yml?branch=main&style=flat-square&label=CI" alt="CI"></a>
    <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/Anurag-Raut/tori?style=flat-square" alt="Go Version"></a>
    <a href="LICENSE"><img src="https://img.shields.io/github/license/Anurag-Raut/tori?style=flat-square" alt="License"></a>
  </p>

  <p>
    <a href="https://buymeacoffee.com/anuragraut"><img src="https://img.shields.io/badge/Buy%20me%20a%20coffee-FFDD00?style=flat-square&logo=buymeacoffee&logoColor=black" alt="Buy me a coffee"></a>
    <a href="https://github.com/sponsors/Anurag-Raut"><img src="https://img.shields.io/badge/Sponsor-EA4AAA?style=flat-square&logo=githubsponsors&logoColor=white" alt="Sponsor on GitHub"></a>
  </p>

  <p>
    <a href="#features">Features</a> ·
    <a href="#install">Install</a> ·
    <a href="#quick-start">Quick start</a> ·
    <a href="#interactive-terminal-ui-tui">TUI</a> ·
    <a href="#cli-reference">CLI</a> ·
    <a href="#faq">FAQ</a>
  </p>

  <img src="docs/screenshot.png" alt="Tori terminal UI listing Claude Code, Codex and Antigravity accounts with 5-hour and 7-day quota bars" width="820">
</div>

## Features

- **Three tools, one picker** — Keep multiple **Claude Code**, **Codex CLI**, and **Antigravity** (`agy` and T3 Code) accounts in one list. Keep encrypted API keys in the same list.
- **Live quota and pace bars** — See the quota that is left, the reset time, and your pace. Claude Code accounts and Codex ChatGPT accounts show these bars. Antigravity shows them for the account that is signed in to `agy`, through Google's `agy usage`. API key rows have no quota meters.
- **No proxy, no daemon** — Tori swaps your local logins (files and OS keyring entries) only when you tell it to. Tori encrypts the saved logins. Your tools connect directly to their providers.
- **Interactive TUI and scriptable CLI** — Use the keyboard or the mouse in the picker. Use subcommands and `--json` in scripts.
- **Single static binary** — Tori has builds for Linux, macOS, and Windows (x64 and arm64). It has no runtime dependencies.

## Install

### npm (Linux, macOS & Windows)

The `tori-switch` package installs the `tori` command:

```bash
npm install -g tori-switch
```

To run Tori without a global install, use `npx`:

```bash
npx tori-switch
```

### Quick install (Linux & macOS)

```bash
curl -fsSL https://raw.githubusercontent.com/Anurag-Raut/tori/main/install.sh | sh
```

The script installs `tori` to `~/.local/bin`. To change the folder, set `PREFIX=/usr/local/bin`. To install a specific release, set `VERSION=v0.4.0`. Make sure that `~/.local/bin` is on your `PATH`.

### Windows binary

1. Download the `.zip` file for your architecture (`windows_amd64` or `windows_arm64`) from [GitHub Releases](https://github.com/Anurag-Raut/tori/releases).
2. Extract `tori.exe`.
3. Put `tori.exe` in a folder on your `PATH`.

### Go (any OS)

```bash
go install github.com/Anurag-Raut/tori@latest
```

### Prebuilt binaries & source

[GitHub Releases](https://github.com/Anurag-Raut/tori/releases) has archives for all platforms. To build from source, you need Go 1.24 or later:

```bash
git clone https://github.com/Anurag-Raut/tori.git
cd tori
go build -o tori .
```

### Shell completion

Bash (add to `~/.bashrc`):

```bash
eval "$(tori completion bash)"
```

Zsh (add to `~/.zshrc`, after `compinit`):

```zsh
source <(tori completion zsh)
```

Fish:

```fish
tori completion fish > ~/.config/fish/completions/tori.fish
```

## Quick start

Run `tori`, then press `a` to add an account. The picker is the main interface. The CLI can do all the same actions.

### Claude Code

1. Run `claude` and sign in to your first account with `/login`.
2. Save the account in Tori:

```bash
tori c add Work
```

3. In `claude`, sign in to your next account with `/login`. Then save it:

```bash
tori c add Personal
```

### Codex CLI

1. Sign in to your first account (ChatGPT or API key). Then save it:

```bash
codex login
tori x add Work
```

2. Sign in to your next account. Then save it:

```bash
codex login
tori x add Personal
```

> [!NOTE]
> Codex reads its login only at startup. After a switch, restart `codex`.

### Antigravity

Tori switches Antigravity logins in two built-in targets:

- **Antigravity CLI and App (`agy`)** — The Antigravity App (desktop 2.x) uses the same login as `agy`. One target covers both.
- **T3 Code** — T3 Code runs its own copy of Google's Antigravity runtime. Install Antigravity in the T3 Code settings first. Tori does not download or install it. Tori supports T3 Code 0.1.10 and earlier, and 0.1.11 and later. After you upgrade T3 Code to the new runtime, each saved account signs in to T3 Code one more time.

Tori does not support Gemini CLI, the Antigravity IDE, or Antigravity Desktop 1.x.

Tori encrypts each account's login and writes it back byte for byte when you switch. For `agy`, the login is the OS keyring entry `gemini`/`antigravity` or the `agy` token files. For T3 Code, the login is its login file. Logins with the same email go into one slot. Thus one account can hold an `agy` login and a T3 Code login. Tori starts a Google sign-in only when an account has no saved login for a target. For T3 Code, this sign-in runs in a temporary profile, and Tori deletes the profile after it. After a switch, restart `agy` and the App. For T3 Code, restart it or start a new chat.

**In the picker (`tori`):**

- **Add (`a`)** — Choose Antigravity and type a name. Then sign in with Google, save the login that is live now, or add a Gemini API key. If no Antigravity target is installed, Tori offers to run Google's official `agy` installer.
- **Switch (`Enter`)** — If there is more than one target, a checklist shows. Use it to choose the targets (`Space` selects, `Enter` confirms, `Esc` cancels). Tori remembers your last choice.
- **Sign in again or sign out** — Press `Enter` on the Antigravity account that is signed in now.

**From the CLI:**

| Command | Action |
|---|---|
| `tori g install` | Run Google's official `agy` installer (Tori asks first) |
| `tori g add [name]` | Save the live logins from `agy`, the App, and T3 Code (grouped by email) |
| `tori g login [name]` | Sign in with Google and save the login |
| `tori g switch <account>` | Write a saved login back (sign-in only if a target has no saved login) |
| `tori g logout` | Sign out. Google can revoke the login, and then the saved copy stops working |
| `tori agy billing status\|api\|subscription` | Show or change the `agy` CLI billing mode |
| `tori agy run [args...]` | Start `agy` with the selected Gemini API key |

The target flags work with `login`, `switch`, `logout`, and `add`:

- `--agy`
- `--t3` (all T3 Code instances)
- `--t3=<instance>`
- `--target <name>` (repeat the flag, or use a comma-separated list)

If you give no target flag, Tori uses your last choice. If there is no last choice, Tori uses all installed targets.

**Good to know:**

- **Sign-in** — For `agy` and T3 Code 0.1.11 and later, Tori shows a Google sign-in link. Open the link, choose the account, and paste the code back. To cancel, press `Ctrl+D` (on Windows, press `Ctrl+Z`, then `Enter`). For older T3 Code, finish the sign-in in the browser. To cancel, press `Ctrl+C`. Tori does not sign out during `add` or `switch`. A sign-out can revoke the saved login at Google.
- **Safety checks** — Before a switch, Tori saves the current live login. If the live login matches no saved account, Tori shows a warning. To keep that login, run `tori g add`. On Linux and macOS, Tori also shows a warning if T3 Code or the Antigravity App is running. Restart the app, or it can continue to use the old login.
- **No automatic rotation** — Always choose the Antigravity account yourself. `tori switch` and `b` in the picker skip Antigravity.
- **Active marker (`*`)** — The `*` shows the account that is live on `agy`. If no account is live on `agy`, it shows the account live on T3 Code. `tori g list` and `tori g status` show all targets where each account is live, for example `(agy, T3 Code)`.
- **Quota meters** — Tori runs Google's `agy usage --json` for the account that is signed in to `agy`. It does this every 5 minutes while the picker is open, and when you press `r`. Tori reads the subscription tier with `agy acp`, one time per day at most. The other accounts keep their last reading. If the reset time of a window has passed, that window shows as full. After 30 minutes, the age of the reading shows in the warning color. A switch to an account refreshes its reading. To turn the meters off, run `tori usage off g`.
- **Custom targets** — Add any other app that keeps an Antigravity login in a token file, a `--gemini-dir` folder, or an OS keyring entry. Examples are `agy` over SSH, or an app that runs `agy acp --gemini-dir <folder>`:

```bash
tori g target add paseo-ssh --file ~/.gemini/antigravity-cli/antigravity-oauth-token
tori g target add box --dir ~/box/.gemini --app-data-dir antigravity-acp --label "Box" --process box
tori g target add other --keyring <service>/<user>
tori g target detect
tori g target list
tori g switch work --target agy,box
```

To choose the `agy` binary for the first sign-in, use `--bin <path>`. To see all options, run `tori g target help`.

#### Upgrading from 0.3.0 or earlier

Tori keeps your account names. Tori does not use the token files from 0.3.0 or earlier. To delete them, press `x` in the picker, or run:

```bash
tori g cleanup
```

This command shows the old files. It asks you to confirm before it deletes them.

### API keys

Tori encrypts saved API keys in its local vault. You can save more than one key for each tool. To name a key, use `tori <tool> alias <ref> <name>`. API keys can cause separate charges from the provider. API key rows have no quota meters.

To add a key in the picker:

1. Press `a` and choose a tool.
2. Choose the API key option.
3. Paste the key into the masked field.
4. Optional: press `Tab` and type an alias.
5. Press `Enter` to save.

To use a key, select its row. To go back to a subscription, select a subscription account.

| Tool | Hidden CLI prompt | Start after you select a key | Key delivery |
|---|---|---|---|
| **Claude Code** | `tori claude add --api-key` | `tori claude run` | `ANTHROPIC_API_KEY` |
| **Codex CLI** | `tori codex add --api-key` | `codex` or `tori codex run` | Codex login storage |
| **Antigravity CLI (`agy`)** | `tori agy add --api-key` | `tori agy run` | `GEMINI_API_KEY` |

- **Claude Code** — Claude Code reads an API key only from `ANTHROPIC_API_KEY`. Thus, start it with `tori claude run`. This command gives the selected key from the vault to `claude`. A key selection does not change your subscription login. Plain `claude` continues to use your subscription.
- **Antigravity CLI (`agy`)** — A Gemini API key selection sets `agy` to API billing (`modelProvider: "gemini"` in `~/.gemini/antigravity-cli/settings.json`). `agy` reads an API key only from `GEMINI_API_KEY`. Thus, start it with `tori agy run`. Plain `agy` stays in API mode and needs `GEMINI_API_KEY` in your shell. To go back to Google sign-in, include `agy` when you switch to a Google account. For example, run `tori g switch <account> --agy`, or select `agy` in the picker checklist. You can also run `tori agy billing subscription`. A switch for T3 Code only (`--t3`) does not change the CLI billing.
- **Codex CLI** — Codex keeps an API key like any other login (the same as `codex login --with-api-key`). Thus, plain `codex` uses the selected key. `tori codex run` also works. It ignores an `OPENAI_API_KEY` in your shell.

> [!WARNING]
> In the default Codex `file` mode, Codex writes the active key unencrypted to `~/.codex/auth.json`. To keep the key in your OS keyring, set `cli_auth_credentials_store = "auto"` in `~/.codex/config.toml`. Tori does not change `config.toml`.

### Platform support

| Tool | Linux | macOS | Windows | Notes |
|---|---|---|---|---|
| **Claude Code** | Supported | Supported | Supported | `.credentials.json` (Linux/Windows), macOS Keychain (`Claude Code-credentials`), `CLAUDE_CONFIG_DIR`, and `CLAUDE_SECURESTORAGE_CONFIG_DIR` |
| **Codex CLI** | Supported | Supported | Supported | ChatGPT logins and API keys in `auth.json` or the OS keyring (`Codex Auth`). The Windows Credential Manager limit is 2,560 bytes. Only API keys fit, so ChatGPT logins use `file` (default) or `auto` |
| **Antigravity CLI and App** | Supported | Supported | Supported | Saves and swaps the `agy` login (OS keyring entry or token file). The App uses the same login. Quota comes from `agy usage` |
| **T3 Code (Antigravity)** | Supported | Supported (untested) | Supported (untested) | Saves and swaps the T3 Code login file (T3 Code 0.1.10 and earlier, and 0.1.11 and later). The first sign-in uses the T3 Code copy of Google's runtime. Tori does not download it |

> [!NOTE]
> On macOS, a one-time "Allow access" prompt can show. This occurs the first time `claude`, `codex`, or `agy` reads a Keychain item from Tori. It also occurs when Tori reads the `agy` item or its own vault key.

## Interactive terminal UI (TUI)

To open the picker, run `tori` with no arguments. You can use the mouse: hover over rows, click to select, double-click to switch, and click footer hints or dialog choices.

| Key | Action |
|---|---|
| `↑` `↓` / `j` `k` / scroll | Move the selection |
| `Enter` / double-click | Switch to the selected account (on an empty tool, add one). On the signed-in Antigravity account: sign in again or sign out |
| `Tab` | Go to the next tool |
| `a` | Add an account or API key |
| `d` / `Delete` | Remove the selected account (Tori asks first) |
| `u` | Turn usage meters on or off for the selected tool |
| `b` | Rotate Claude Code and Codex to their next account |
| `r` | Refresh usage now |
| `x` | Delete tokens from older versions (shows only when they exist) |
| `?` | Show the keybindings and the bar legend |
| `Esc` | Close the dialog |
| `q` / `Ctrl+C` | Quit |

## Quota bars and pace indicators

- **Fill = quota left** — The bar is slate-blue when the quota is healthy. It is amber (`!`) at 20% or less, and red (`✕`) at 0%.
- **Pace line (`│`) = time left until reset** — If the fill goes past `│`, you have quota to spare. If the fill stops before `│`, you use quota faster than the window resets.
- **Layout** — On wide terminals (`100+` columns), Tori shows both quota windows side by side. On narrow terminals (`42–99` columns), rows that are not selected show only their tightest window.
- **Cache and backoff** — Tori keeps readings in a local cache: 3 minutes for Claude Code and Codex, 5 minutes for Antigravity. Tori joins duplicate refreshes and limits their rate. After errors or HTTP 429 responses, Tori waits longer and keeps your last numbers.
- **Per-tool control** — To turn quota meters off for a tool, press `u` in the picker or run `tori usage off <c|x|g|all>`. Then Tori sends no network requests for that tool.

## CLI reference

| Command | Description |
|---|---|
| `tori [--ascii]` | Open the picker |
| `tori list` | List all accounts (`--no-usage`, `--refresh`, `--json`) |
| `tori status` | Show the active account for each tool |
| `tori switch` | Rotate Claude Code and Codex to their next account |
| `tori usage` | Show the usage meter status for each tool |
| `tori usage on\|off <c\|x\|g\|all>` | Turn quota checks on or off (`--yes` skips the prompt) |
| `tori --version` | Show the Tori version |

**Tool prefixes:** `c` / `claude` (Claude Code), `x` / `codex` (Codex CLI), `g` / `a` / `agy` / `antigravity` / `gemini` (Antigravity). `tori <tool>` with no subcommand runs `list`.

Each tool has `list` (`ls`), `status`, `add [alias]`, `add --api-key`, `switch` (`sw`), `run`, `remove` (`rm`), `alias`, and `help`. For Antigravity, `add` needs a live login. For Antigravity, `switch` needs an account (slot number, email, or alias). Antigravity also has `install`, `login`, `logout`, `billing`, `cleanup`, and `target`.

Examples:

```bash
tori c switch 2
tori c switch
tori x alias 1 Work
tori x alias 1 --unset
tori g remove 2 --yes
tori c list --json
```

To list the aliases, run `tori <tool> alias` with no arguments.

## Configuration & environment

Tori keeps its settings in `~/.tori/config.json`. Tori keeps encrypted logins in `~/.tori/{claude,codex,antigravity}`. `~/.tori/vault.json` records where the encryption key is. It contains no secret. Antigravity slots also keep cached quota. Token files from 0.3.0 or earlier stay until you run `tori g cleanup`. On Windows, `~` is `%USERPROFILE%`.

| Variable | Description |
|---|---|
| `TORI_HOME` | Change the storage folder (default: `~/.tori`) |
| `TORI_ASCII=1` | Use plain ASCII glyphs (the same as `tori --ascii`; on automatically when `TERM=linux`) |
| `TORI_NO_ANIM=1` | Turn off the spinner animation |
| `NO_COLOR=1` | Use monochrome output |
| `CLAUDE_CONFIG_DIR`, `CLAUDE_SECURESTORAGE_CONFIG_DIR`, `TORI_CLAUDE_CREDS`, `TORI_CLAUDE_CONFIG` | Change the Claude Code login and config paths |
| `CODEX_HOME`, `TORI_CODEX_AUTH` | Change the Codex CLI auth path |
| `TORI_AGY_BIN` | Change the path to `agy` |
| `TORI_AGY_CLI_TOKEN` | Change the path to the `agy` fallback token file |
| `T3CODE_HOME` | The T3 Code data folder (default: `~/.t3`) |

## Privacy & terms

- **Local and encrypted** — Saved logins stay on your machine in `~/.tori/`. Tori writes them atomically and encrypts them with AES-256-GCM. The 32-byte key is in your OS keyring (service `tori`, user `vault-key`).
- **No keyring** — In containers and SSH sessions, there can be no keyring. Then Tori keeps the key in `~/.tori/vault.key` (mode `0600`) and shows a notice one time per run. Tori never moves a keyring vault to a key file without notice.
- **Old logins** — Tori encrypts plaintext logins from earlier versions on the first run.
- **File permissions** — On Linux and macOS, files have `0600` permissions. On Windows, files get the permissions of their folder. Do not share `~/.tori`.
- **Direct connections** — Tori is not a proxy and runs no background service. When quota meters are on, Tori sends requests directly to Anthropic and OpenAI. It can also refresh expired tokens of Claude Code and Codex accounts that are not in use. For Antigravity, Tori sends no network requests itself. It only runs `agy usage`.
- **Offline use** — To stop all Tori network traffic, run `tori usage off all` or use `--no-usage`. Claude Code and Codex switches work offline. Antigravity sign-in and install need a connection.

> [!IMPORTANT]
> **Antigravity terms:** Google's [terms](https://antigravity.google/terms) and [FAQ](https://antigravity.google/docs/faq) forbid using Antigravity OAuth tokens directly in third-party software, while allowing unmodified `agy` (including headless mode). Tori's quota meters only run `agy usage`. Saving and switching between your own logins is not addressed by Google's terms, and violations can suspend your Antigravity access. Use this feature only if you accept that risk.

## FAQ

### How do I switch between multiple Claude Code or Codex accounts?

1. Sign in with `claude` or `codex login`.
2. Save the account in Tori.
3. Do steps 1 and 2 again for each account.

Then select an account in `tori`, or run `tori c switch <account>` or `tori x switch <account>`.

### Does Tori support Gemini CLI or the Antigravity IDE?

No. For Google accounts, Tori supports the Antigravity CLI and App (`agy`) and the T3 Code Antigravity provider. Tori does not support the Antigravity IDE, Antigravity Desktop 1.x, or Gemini CLI. `tori gemini` is only another command name for Antigravity.

### How does Antigravity account switching work?

Tori encrypts each account's login. When you switch, Tori writes the login back to the targets that you select. For `agy`, that is its keyring entry or token file. For T3 Code, that is its login file. Tori starts a Google sign-in only for accounts with no saved login. After a switch, restart `agy` and the App. For T3 Code, restart it or start a new chat.

Two risks are not tested with real accounts. Google can revoke a saved refresh token after another sign-in. A running app can overwrite the login that Tori wrote. Tori does not rotate Antigravity accounts automatically. To turn the quota meters off, run `tori usage off g` or press `u` in the picker.

### Is Tori made by Anthropic, OpenAI, or Google?

No. Tori is an independent project with the MIT license.

## Development

```bash
go test -race ./...
go vet ./...
```

You can open issues and pull requests.

## License

MIT — see [LICENSE](LICENSE).
