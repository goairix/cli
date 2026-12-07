_goairix_complete() {
  local cur=$2 word reply item kind raw quote= prefix= skipped= i
  local -a args
  args=()
  COMPREPLY=()

  # Readline normally splits --option=value at '='. Pass the equivalent two words.
  for ((i=1; i<COMP_CWORD; i++)); do
    word=${COMP_WORDS[i]}
    if [[ $word == = && ${COMP_WORDS[i-1]} == -* ]]; then
      continue
    fi
    args+=("$word")
  done
  # Bash 3 keeps the whole assignment in COMP_WORDS but gives Readline only the value.
  if [[ ${COMP_WORDS[COMP_CWORD]} == -*=* && $cur != -*=* && $cur != = ]]; then
    skipped=${COMP_WORDS[COMP_CWORD]%%=*}=
    cur=$skipped$cur
  fi
  if [[ $cur == = && ${COMP_WORDS[COMP_CWORD-1]} == -* ]]; then
    cur=
  fi
  reply=$(command goairix __complete "${args[@]}" "$cur") || return 0
  [[ -n $reply ]] || return 0
  case $reply in
    :directories|:files)
      kind=file
      [[ $reply == :directories ]] && kind=directory
      if [[ $cur == -*=* ]]; then
        prefix=${cur%%=*}=
        cur=${cur#*=}
      fi
      raw=${COMP_WORDS[COMP_CWORD]}
      [[ $raw == -*=* ]] && raw=${raw#*=}
      case $raw in
        \'*|\"*) quote=${raw:0:1} ;;
      esac
      while IFS= read -r item; do
        [[ -d $item ]] && item=${item%/}/
        # Readline keeps the opening quote when it replaces the current word.
        case $quote in
          "'") word=${item//\'/\'\\\'\'} ;;
          '"')
            word=${item//\\/\\\\}
            word=${word//\"/\\\"}
            word=${word//\$/\\\$}
            word=${word//\`/\\\`}
            ;;
          *) printf -v word '%q' "$item" ;;
        esac
        COMPREPLY+=("${prefix#"$skipped"}$word")
      done < <(compgen -A "$kind" -- "$cur")
      ;;
    *)
      while IFS= read -r item; do
        COMPREPLY+=("${item#"$skipped"}")
      done <<< "$reply"
      ;;
  esac
  if [[ ${#COMPREPLY[@]} == 1 && -z $quote && ${COMPREPLY[0]} != */ ]]; then
    COMPREPLY[0]+=' '
  fi
}
complete -o nospace -F _goairix_complete goairix
