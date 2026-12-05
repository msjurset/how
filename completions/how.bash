_how() {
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
