package main

import (
	"fmt"
	"os"
)

func printCompletion(shell string) int {
	switch shell {
	case "zsh":
		fmt.Print(zshCompletion)
		return 0
	case "bash":
		fmt.Print(bashCompletion)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "how: unsupported shell %q (supported: zsh, bash)\n", shell)
		return 2
	}
}

const zshCompletion = `#compdef how

_how() {
  local context state state_descr line
  typeset -A opt_args

  _arguments -C \
    '(- *)-version[Print version and exit]' \
    '(- *)-h[Show help]' \
    '(- *)-help[Show help]' \
    '(- *)-completion[Print shell completion script]:shell:(zsh bash)' \
    '-config[Path to config file]:file:_files' \
    '-init-config[Create default config file at ~/.config/how/config.toml]' \
    '-force[Overwrite existing config file when used with -init-config]' \
    '-auth[Resolve and cache Gemini API key or op:// reference in keychain]' \
    '-clear-auth[Remove cached Gemini API key from keychain]' \
    '-model[Override Gemini model for this query]:model:(gemini-4-hydrogen gemini-2.5-flash gemini-3.1-pro-preview)' \
    '-research[Perform online search-grounded research]' \
    '-cmd[Print only the generated command without prompting]' \
    '-no-prompt[Print output without interactive prompts]' \
    '-json[Output structured JSON]' \
    '-v[Show context summary, model, and token counts]' \
    '*: :->args'

  case "$state" in
    args)
      [[ "$PREFIX" == -* ]] && return 0
      _command_names -e
      ;;
  esac
}

_how "$@"
`

const bashCompletion = `_how() {
  local cur prev opts
  COMPREPLY=()
  cur="${COMP_WORDS[COMP_CWORD]}"
  prev="${COMP_WORDS[COMP_CWORD-1]}"
  opts="-config -init-config -force -auth -clear-auth -model -research -cmd -no-prompt -json -v -completion -version -help"

  case "$prev" in
    -completion)
      COMPREPLY=( $(compgen -W "zsh bash" -- "$cur") )
      return 0
      ;;
    -config)
      COMPREPLY=( $(compgen -f -- "$cur") )
      return 0
      ;;
    -model)
      COMPREPLY=( $(compgen -W "gemini-4-hydrogen gemini-2.5-flash gemini-3.1-pro-preview" -- "$cur") )
      return 0
      ;;
  esac

  if [[ "$cur" == -* ]]; then
    COMPREPLY=( $(compgen -W "$opts" -- "$cur") )
    return 0
  fi

  COMPREPLY=( $(compgen -c -- "$cur") )
}

complete -F _how how
`
