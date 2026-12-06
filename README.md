# how

A zero-dependency Go CLI companion to [`swhatis`](https://github.com/msjurset/swhatis) that answers how to accomplish a system task—or how an installed command, alias, or shell function works—strictly using the tools, utilities, files, and session context already available on your machine.

## Install

### Homebrew (macOS & Linux)

```sh
brew install msjurset/tap/how
```

This installs the `how` binary, man page (`man how`), and Zsh/Bash completions.

### Go Install

```sh
go install github.com/msjurset/how@latest
```

### Build from Source

```sh
git clone https://github.com/msjurset/how.git
cd how
make install
```

`make install` compiles `how` and installs:
- Binary: `~/.local/bin/how` (and `~/workspace/go/bin/how` if present)
- Man page: `~/.local/share/man/man1/how.1`
- Zsh completion: `~/.oh-my-zsh/custom/completions/_how` (if that directory exists)

---

## Features

- **Concurrent Session & System Context**:
  - Captures OS/version, architecture, `$SHELL`, CWD contents (capped at 80 entries), git branch, project hints (`Makefile` targets, `package.json` scripts, `go.mod`, `Cargo.toml`, `pyproject.toml`, `Dockerfile`, `docker-compose.yml`), installed `$PATH` binaries, and macOS `/Applications`.
  - **Strict Secret Redaction**: Environment variables whose names match secret patterns (`KEY`, `SECRET`, `TOKEN`, `PASS`, `AUTH`, `CRED`, `PRIVATE`, `COOKIE`, `SESSION`, `JWT`, `BEARER`, `API`, `CERT`, `SALT`, `SIGN`) are never sent with their values—only their key names are listed so the model knows a variable is defined without leaking secrets.
  - **Shadowing-Alias Awareness**: Detects interactive shell aliases that shadow `$PATH` binaries (such as `ls=eza`, `cp='cp -i'`, `rm='rm -i'`) so generated commands never pass incompatible flags to an aliased command.
- **Verified Local-Only Guarantee**:
  - Instructs the model to use only tools installed on your machine, then **verifies every executable locally** via `exec.LookPath` and shell builtins.
  - If the model references an uninstalled tool, `how` automatically retries once with a correction or reports the task as locally unavailable.
- **Command & Function Explainer Mode**:
  - Pass a single installed command (e.g. `how op`, `how jq`) to get a concise usage guide grounded in `<cmd> --help` (~5x fewer input tokens than full task mode).
  - With the optional Zsh wrapper, also explains your own custom Zsh functions and aliases (e.g. `how mybrewapps`, `how what`).
- **Interactive `[y/n/c/e]` Action Prompt**:
  - `y` — Execute the command in `$SHELL` in your current working directory (and add it to live Zsh history via the Zsh wrapper so Up Arrow immediately recalls it).
  - `n` — Cancel without executing (default on Enter).
  - `c` — Copy the command to your system clipboard (`pbcopy` on macOS; `wl-copy`, `xclip`, or `xsel` on Linux).
  - `e` — Edit before running: with the Zsh wrapper, pushes the command straight onto your live Zsh input buffer (`print -z`) ready to tweak and hit Enter; otherwise opens `$VISUAL`/`$EDITOR`.
  - Automatically warns when a command modifies shell state (`cd`, `export`, `source`, `alias`) and suggests `c` or `e`.
- **Pipe-Aware Data Sampling**:
  - Pipe sample data into `how` (e.g. `curl -s https://api.example.com | how 'extract all unique emails'`) — `how` samples the first 2 KB of stdin so the model generates an exact `jq`/`awk`/`sed`/`rg` filter for your actual data shape, and prompts `[c/e/n]` via `/dev/tty`.
- **Honest Local-Gap Detection + Online Research**:
  - When a task cannot be done locally, explains what is missing, lists external options with install hints, and prompts `[y/N]` to run Google Search-grounded online research.
- **1Password + Keychain Integration**:
  - Configured via `~/.config/how/config.toml` with `op://` resolution and platform keychain caching so biometric unlock only happens once.

---

## Configuration

Generate the default config file at `~/.config/how/config.toml`:

```sh
how -init-config
```

Default `~/.config/how/config.toml`:

```toml
# Gemini API key: supports a 1Password CLI reference (op://...) or a raw key.
api_key = "op://Private/Gemini API Key/credential"

# Primary model for local-tool command synthesis.
model = "gemini-4-hydrogen"

# Fast-failover models used if the primary model is unavailable.
fallback_models = ["gemini-2.5-flash", "gemini-3.1-pro-preview"]

# Model used when you opt in to online research (uses Google Search grounding).
research_model = "gemini-4-hydrogen"

# Cost & context bounds
max_output_tokens = 2048
max_dir_entries = 80
max_path_tools = 1500
timeout_seconds = 25

# Print model and token usage after each query
show_usage = false
```

### Authentication

API keys are resolved in order:
1. System keychain cache (service `how`)
2. Environment variables (`HOW_API_KEY`, `GEMINI_PAID_API_KEY`, `GEMINI_API_KEY`)
3. `api_key` in `~/.config/how/config.toml` (raw key or `op://` reference)
4. 1Password CLI fallback (`HOW_OP_REF` / `GEMINI_OP_REF` / default ref)

```sh
# Pre-authorize via 1Password (triggers Touch ID once and caches in Keychain)
how -auth

# Or pass an explicit 1Password reference or raw key
how -auth "op://Private/Gemini API Key/credential"

# Evict cached key from Keychain
how -clear-auth
```

---

## Usage

```sh
# Ask how to accomplish a task (quoted or unquoted)
how 'I want to list top 10 most recently modified directories'
how find all files larger than 50MB in this directory

# Explain how an installed command or custom Zsh function works
how op
how mybrewapps

# Print only the generated command (no interactive prompt)
how -cmd 'count lines of Go code in this repo'

# Go straight to search-grounded online research
how -research 'batch convert HEIC to AVIF on macOS'

# Structured JSON output
how -json 'list open TCP ports'

# Verbose mode (context summary + model + token usage)
how -v 'show disk usage by subdirectory'
```

### Flags

| Flag | Description |
|------|-------------|
| `-config <path>` | Path to config file (default `~/.config/how/config.toml`) |
| `-init-config` | Create default config file at `~/.config/how/config.toml` |
| `-force` | Overwrite existing config file when used with `-init-config` |
| `-auth [ref\|key]` | Resolve and cache a Gemini API key or `op://` reference in the system keychain |
| `-clear-auth` | Remove cached Gemini API key from the system keychain |
| `-model <name>` | Override the Gemini model for this query |
| `-research` | Perform online search-grounded research instead of local-only mode |
| `-cmd` | Print only the generated command without prompting |
| `-no-prompt` | Print output without interactive prompts |
| `-json` | Output structured JSON |
| `-v` | Show context summary, model used, and token counts |
| `-completion <shell>` | Print shell completion script (`zsh` or `bash`) |
| `-version` | Print version and exit |

---

## Optional Zsh Wrapper (`~/.zsh.d/how.zsh`)

Adding this wrapper to `~/.zsh.d/how.zsh` (or `~/.zshrc`) gives `how` three extra capabilities with zero subshell overhead:
1. Passes your live interactive aliases (`HOW_ALIASES`) so `how` never spawns `zsh -ic alias`.
2. Passes your custom `~/.zfuncs` functions (`HOW_SHELL_CONTEXT`) and single-token alias/function definitions (`HOW_SINGLE_SHELL_DEF`).
3. Records any command executed via `y` directly into your live Zsh history (`print -s`) so pressing **Up Arrow** recalls it immediately.

```zsh
how() {
  local passthru=0
  local query_words=()
  local skip_next=0
  for arg in "$@"; do
    if (( skip_next )); then
      skip_next=0
      continue
    fi
    case "$arg" in
      -h|--help|-version|-auth|-clear-auth|-init-config|-completion) passthru=1 ;;
      -config|-model) skip_next=1 ;;
      -*) ;;
      *) query_words+=("$arg") ;;
    esac
  done

  if (( passthru )) || (( ${#query_words[@]} == 0 )); then
    command how "$@"
    return $?
  fi

  local live_aliases=$(alias 2>/dev/null)
  local shell_ctx=""
  if [[ -d "$HOME/.zfuncs" ]]; then
    local f fname fhelp
    for f in "$HOME/.zfuncs/"*(N); do
      fname="${f:t}"
      [[ "$fname" == _* || "$fname" == "zshaddhistory" ]] && continue
      fhelp=""
      if (( $+functions[_func_help] )); then
        fhelp=$(_func_help "$fname" 2>/dev/null | head -n 1)
        [[ "$fhelp" == "No help available"* ]] && fhelp=""
      fi
      shell_ctx+="${fname}: ${fhelp:-custom zsh function}"$'\n'
    done
  fi

  local single_def=""
  if (( ${#query_words[@]} == 1 )) && [[ "${query_words[1]}" != *[[:space:]]* ]]; then
    local target="${query_words[1]}"
    local wv=$(whence -v "$target" 2>/dev/null)
    if [[ -n "$wv" && "$wv" != *"/$target" && "$wv" != *"not found"* ]]; then
      if [[ "$wv" == *"shell function"* ]]; then
        single_def="$wv"$'\n'
        (( $+functions[_func_help] )) && single_def+=$(_func_help "$target" 2>/dev/null)$'\n'
        single_def+=$(whence -f "$target" 2>/dev/null | head -c 1600)
      elif [[ "$wv" == *"is an alias for "* ]]; then
        single_def="$wv"
      fi
    fi
  fi

  local exec_log=$(mktemp -t how-exec.XXXXXX 2>/dev/null)
  HOW_ALIASES="$live_aliases" \
  HOW_SHELL_CONTEXT="$shell_ctx" \
  HOW_SINGLE_SHELL_DEF="$single_def" \
  HOW_EXEC_LOG="$exec_log" \
    command how "$@"
  local ret=$?

  if [[ -n "$exec_log" ]]; then
    if [[ -s "$exec_log" ]]; then
      local executed_cmd=$(<"$exec_log")
      [[ -n "$executed_cmd" ]] && print -rs -- "$executed_cmd"
    fi
    rm -f "$exec_log"
  fi
  return $ret
}

(( $+functions[compdef] )) && compdef _how how
```

---

## Shell Completions & Man Page

```sh
# Zsh
how -completion zsh > ~/.oh-my-zsh/custom/completions/_how

# Bash
source <(how -completion bash)

# Man page
man how
```

## License

[MIT](LICENSE)
