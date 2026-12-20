<div align="center">
  <img src="docs/tori.svg" alt="Tori logo" width="150">
  <h1>Tori</h1>
  <p><strong>Switch between Claude Code, Codex CLI, and Antigravity accounts from your terminal.</strong></p>
  <p>Keep work and personal accounts in one list. Check your remaining quota before you switch.</p>
  <p>Linux · macOS · Windows</p>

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
    <a href="#install">Install</a> ·
    <a href="#quick-start">Quick start</a> ·
    <a href="#scripts-and-agents">Scripts and agents</a> ·
    <a href="#cli-reference">CLI</a> ·
    <a href="#privacy-and-terms">Privacy</a>
  </p>

  <img src="docs/screenshot.png" alt="Tori terminal UI listing Claude Code, Codex and Antigravity accounts with 5-hour and 7-day quota bars" width="820">
</div>

Tori saves encrypted copies of your logins on your computer. When you select an account, Tori restores its login.
Your tools connect directly to their providers. Tori runs without a proxy or background service.

## Install

If you have npm, run this command on Linux, macOS, or Windows.

```bash
npm install -g tori-switch
```

To try Tori without a global installation, run `npx tori-switch`.
For other options, see [Other installation methods](#other-installation-methods).

## Quick start

Start with a tool you already use. For Claude Code or Codex CLI, sign in before you save the account.
For Antigravity, read the [terms and risks](#privacy-and-terms) before you sign in.

1. Run `tori` to open the account picker.
2. Press `a`.
3. Select your tool.
4. Follow the prompts to save the account.
5. To save another account, sign in with that account.
6. Repeat steps 2 through 4.
7. Select a saved account with the arrow keys.
8. Press `Enter` to switch.

| Tool | After you switch |
|---|---|
| Claude Code | Start Claude Code with the selected login. |
| Codex CLI | Restart `codex`. It reads the login at startup. |
| Antigravity CLI and App | Restart `agy` and the App. |
| T3 Code | Restart T3 Code or start a new chat. |

### Switch between two Codex accounts

1. Run `codex login` to sign in to your work account.
2. Run `tori x add Work` to save it as `Work`.
3. Run `codex login` to sign in to your personal account.
4. Run `tori x add Personal` to save it as `Personal`.
5. Run `tori x switch Work` to return to your work account.
6. Run `tori x status` to check the active account.
7. Restart `codex`.

For Claude Code, use `/login` in `claude` to sign in. Replace `tori x` with `tori c` in the example.
For other sign-in methods, see [Antigravity](#antigravity) and [API keys](#api-keys).

## Scripts and agents

Use subcommands for automation. If you run `tori` without arguments, it opens the interactive picker.

List accounts without requesting quota data.

```bash
tori list --json --no-usage
```

For one tool, include its name.

```bash
tori codex list --json --no-usage
```

1. Check the exit code. If it is nonzero, stop and read standard error.
2. Parse standard output as JSON. Check that `schemaVersion` is `1`.
3. For all tools, select the required entry under `providers` (`claude`, `codex`, or `antigravity`).
4. For a single tool, read the result directly from the top level.

Each tool has an `accounts` array and an `activeAccountNumber`. If no account is active, `activeAccountNumber` is `null`.
Each account includes `number`, `email`, `alias`, and `active`. The alias can be `null`.

Match the requested account to exactly one entry. If the match is missing or ambiguous, stop.
Use its alias or current number. Account numbers can change after removal.
For example, if the user requests the saved Codex account named `Work`, run these commands.

```bash
tori codex switch Work && tori codex list --json --no-usage
```

Check that the requested account has `active` set to `true`.
For Antigravity, specify the [target](#antigravity) when you switch. Run `tori g status` to check each target. The JSON list omits target names.

> [!CAUTION]
> `tori switch` changes **both** Claude Code and Codex CLI. It skips Antigravity.
> If a command requests a sign-in, secret, or confirmation, stop for user input.

## CLI reference

Replace values in `<angle brackets>` with actual values. Square brackets indicate optional arguments. Omit the brackets.

| Tool | Use for `<tool>` |
|---|---|
| Claude Code | `c` or `claude` |
| Codex CLI | `x` or `codex` |
| Antigravity | `g`, `a`, `agy`, `antigravity`, or `gemini` |

Use an account number, email address, or alias for `<account>`.

| Command | Action |
|---|---|
| `tori [--ascii]` | Open the picker. |
| `tori list` | List accounts for all tools. |
| `tori status` | Show the active account for each tool. |
| `tori switch` | Switch Claude Code and Codex CLI to their next accounts. |
| `tori <tool> list` | List saved accounts for one tool. |
| `tori <tool> status` | Show the active account for one tool. |
| `tori <tool> add [alias]` | Save the current login. |
| `tori <tool> add --api-key` | Enter an API key at a hidden prompt. |
| `tori <tool> switch <account>` | Select a saved account. |
| `tori <tool> switch` | Select the next account for Claude Code or Codex CLI only. |
| `tori <tool> run [args...]` | Start the tool with the selected account. |
| `tori <tool> alias` | List aliases. |
| `tori <tool> alias <account> <name>` | Set an alias. Use `--unset` instead of the name to clear it. |
| `tori <tool> remove <account>` | Remove a saved account. Tori asks for confirmation. |
| `tori <tool> help` | Show commands for the tool. |
| `tori --version` | Show the installed version. |

Both list commands accept `--json`, `--no-usage`, and `--refresh`.
Use `--refresh` to request new readings when quota meters are on.

## Antigravity

A target is an application that uses an Antigravity login. Tori groups logins with the same email address into one account.

| Target | Setup | Flag |
|---|---|---|
| Antigravity CLI and App 2.x | Run `tori g install` to install the CLI. The App shares its login. | `--agy` |
| T3 Code | Install Antigravity in the T3 Code settings. | `--t3` for all instances or `--t3=<name>` for one instance |

Tori does not support Gemini CLI, the Antigravity IDE, or Antigravity Desktop 1.x.
The command `tori gemini` refers to Antigravity.

### Save and switch accounts

1. Close the target application. A running application can overwrite the login.
2. If you already signed in to `agy`, run `tori g add Work --agy` to save that login.
   Otherwise, run `tori g login Work --agy` to sign in.
3. To add another account, run `tori g login Personal --agy`.
4. Follow the Google sign-in prompts.
5. Run `tori g switch Work --agy` to restore the first login.
6. Run `tori g status` to check the active login for each target.
7. Restart the target application.

For T3 Code, use `--t3` instead of `--agy`. If a target has no saved login, Tori requests a Google sign-in.
After an upgrade to the new T3 Code runtime, sign in again for each saved account.

You can specify targets for `add`, `login`, `switch`, and `logout`. Without a flag, Tori uses your last selection.
If you have no previous selection, Tori uses all installed targets.

In the picker, press `Space` to select each target. Press `Enter` to confirm or `Esc` to cancel.
The `*` marks the active `agy` account. If `agy` has no active account, it marks the active T3 Code account.

> [!WARNING]
> If Tori reports an unsaved login, run `tori g add` before you switch.
> If you run `tori g logout`, Google can revoke the saved login.

### Additional targets and older versions

Run `tori g target list` to list targets. Run `tori g target help` for setup options.
To select several targets, separate their names with commas. For example, use `--target agy,box` after you configure `box`.

If you upgrade from Tori 0.3.0 or earlier, run `tori g cleanup` to review unused token files.
Tori asks for confirmation before it deletes them.

## API keys

Your provider can charge separately for API use. Tori does not show quota bars for API keys.

1. Run the command in the **Add a key** column.
2. Enter the key at the hidden prompt.
3. Select the saved key in the picker.
4. Start the tool with the command in the **Start** column.

| Tool | Add a key | Start | How the tool receives the key |
|---|---|---|---|
| Claude Code | `tori c add --api-key` | `tori c run` | `ANTHROPIC_API_KEY` |
| Codex CLI | `tori x add --api-key` | `codex` or `tori x run` | Codex login storage |
| Antigravity CLI | `tori g add --api-key` | `tori g run` | `GEMINI_API_KEY` |

For Claude Code, selecting a key keeps your subscription login. Use `tori c run` to supply the saved key.
For Codex, `tori x run` ignores the shell value of `OPENAI_API_KEY`.

For Antigravity, selecting a Gemini key changes `agy` to API billing. Run `tori agy billing status` to check the mode.
To restore subscription billing, run `tori agy billing subscription` or switch to a Google account with `--agy`.
A switch with only `--t3` does not change CLI billing.

> [!WARNING]
> In `file` mode, Codex stores the active key without encryption in `~/.codex/auth.json`.
> To use the OS keyring when available, set `cli_auth_credentials_store = "auto"` in `~/.codex/config.toml`.

## Interactive terminal UI (TUI)

Run `tori` to open the picker. Click a row to select it. Double-click to switch.

| Key | Action |
|---|---|
| `↑` `↓` / `j` `k` / scroll | Move the selection |
| `Enter` / double-click | Switch accounts. If the tool has no accounts, add one. For the active Antigravity account, sign in again or sign out |
| `Tab` | Go to the next tool |
| `a` | Add an account or API key |
| `d` / `Delete` | Remove the selected account (Tori asks first) |
| `u` | Turn usage meters on or off for the selected tool |
| `b` | Switch both Claude Code and Codex to the next account |
| `r` | Refresh usage now |
| `x` | Delete tokens from older versions (shows only when they exist) |
| `?` | Show the keybindings and the bar legend |
| `Esc` | Close the dialog |
| `q` / `Ctrl+C` | Quit |

## Quota bars and pace indicators

The filled part of the bar shows the remaining quota. Amber indicates 20% or less. Red indicates zero.
The vertical line (`│`) shows the fraction of time left before the quota resets.
If the bar ends before the line, you can run out of quota before the reset at your current rate.

Claude Code and Codex ChatGPT accounts show their own readings.
For Antigravity, Tori runs `agy usage` for the active CLI account. Other accounts show their last readings.

Run `tori usage` to check the meter settings. Use `tori usage off all` to disable all meters.
To enable meters for one tool, run `tori usage on` with `c`, `x`, or `g`.

## Other installation methods

### Install with a shell script on Linux or macOS

```bash
curl -fsSL https://raw.githubusercontent.com/Anurag-Raut/tori/main/install.sh | sh
```

The script installs `tori` in `~/.local/bin`. Add this directory to your `PATH`.
Use `PREFIX` to change the directory. Use `VERSION` to select a release.

### Windows binary

1. Download the `.zip` file for your architecture (`windows_amd64` or `windows_arm64`) from [GitHub Releases](https://github.com/Anurag-Raut/tori/releases).
2. Extract `tori.exe`.
3. Put `tori.exe` in a folder on your `PATH`.

### Install with Go

```bash
go install github.com/Anurag-Raut/tori@latest
```

### Download a binary or build from source

[GitHub Releases](https://github.com/Anurag-Raut/tori/releases) has archives for all platforms. To build from source, you need Go 1.24.4 or later.

```bash
git clone https://github.com/Anurag-Raut/tori.git
cd tori
go build -o tori .
```

### Shell completion

For Bash, add this line to `~/.bashrc`.

```bash
eval "$(tori completion bash)"
```

For Zsh, add this line after `compinit` in `~/.zshrc`.

```zsh
source <(tori completion zsh)
```

For Fish, run this command.

```fish
tori completion fish > ~/.config/fish/completions/tori.fish
```

## Configuration and environment

Tori stores settings in `~/.tori/config.json`. On Windows, `~` means `%USERPROFILE%`.
For Codex ChatGPT accounts on Windows, use `file` or `auto` storage. The login exceeds the Windows Credential Manager size limit.
On macOS, Keychain can request access the first time a tool reads a login.
T3 Code support on macOS and Windows is untested.

| Variable | Description |
|---|---|
| `TORI_HOME` | Change the storage folder (default: `~/.tori`) |
| `TORI_ASCII=1` | Use ASCII characters. Tori also uses ASCII when `TERM=linux`. |
| `TORI_NO_ANIM=1` | Turn off the spinner animation |
| `NO_COLOR=1` | Use monochrome output |
| `CLAUDE_CONFIG_DIR`, `CLAUDE_SECURESTORAGE_CONFIG_DIR`, `TORI_CLAUDE_CREDS`, `TORI_CLAUDE_CONFIG` | Change the Claude Code login and config paths |
| `CODEX_HOME`, `TORI_CODEX_AUTH` | Change the Codex CLI auth path |
| `TORI_AGY_BIN` | Change the path to `agy` |
| `TORI_AGY_CLI_TOKEN` | Change the path to the `agy` fallback token file |
| `T3CODE_HOME` | The T3 Code data folder (default: `~/.t3`) |

## Privacy and terms

Tori encrypts saved logins and API keys in `~/.tori/` with AES-256-GCM. It stores the encryption key in the OS keyring.
If no keyring is available, Tori can store the key in `~/.tori/vault.key` and display a notice.
**Do not share the `~/.tori` directory.**

When quota meters are on, Tori contacts Anthropic and OpenAI directly.
It can refresh expired tokens for inactive accounts. For Antigravity, Tori uses `agy` to request quota data.
Claude Code and Codex CLI can switch accounts offline. Antigravity installation and sign-in require a network connection.

> [!IMPORTANT]
> Before you use Antigravity, read Google's [terms](https://antigravity.google/terms) and [FAQ](https://antigravity.google/docs/faq).
> Google restricts direct use of Antigravity OAuth tokens in third-party software. Tori uses the unmodified `agy` CLI for quota checks.
> Do not assume that Google permits switching saved logins. A violation can result in suspension of your Antigravity access.

Tori is an independent open-source project. It has no affiliation with Anthropic, OpenAI, or Google.

## Development

```bash
go test -race ./...
go vet ./...
```

You can open issues and pull requests.

## License

[MIT License](LICENSE)
