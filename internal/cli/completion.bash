_goairix_complete() {
  local line=${COMP_LINE:0:COMP_POINT} raw= value word reply item kind prefix= quote= skipped i
  local -a args=(__complete)
  COMPREPLY=()

  # Bash 3 keeps '=' in a word; newer versions may split it into multiple COMP_WORDS.
  # Rejoin adjacent fragments using the original separators, up to the cursor only.
  line=${line#*"${COMP_WORDS[0]}"}
  for ((i=1; i<COMP_CWORD; i++)); do
    word=${COMP_WORDS[i]}
    raw+=$word
    line=${line#*"$word"}
    if [[ $line == [[:space:]]* ]]; then
      args+=("$raw")
      raw=
    fi
  done
  raw+=${line#"${line%%[![:space:]]*}"}
  # Readline replaces only $2; leave any earlier '=' or opening quote in the buffer.
  skipped=${raw%"$2"}
  value=$raw
  case $raw in
    -*=*) prefix=${raw%%=*}=; value=${raw#*=} ;;
  esac
  case $value in
    \'*|\"*) quote=${value:0:1} ;;
  esac
  reply=$(command goairix "${args[@]}" "$prefix${value#"$quote"}") || return 0
  [[ -n $reply ]] || return 0
  case $reply in
    :directories|:files)
      kind=file
      [[ $reply == :directories ]] && kind=directory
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
        word=$prefix$quote$word
        COMPREPLY+=("${word#"$skipped"}")
      done < <(compgen -A "$kind" -- "$value")
      ;;
    *)
      while IFS= read -r item; do
        word=$prefix$quote${item#"$prefix"}
        COMPREPLY+=("${word#"$skipped"}")
      done <<< "$reply"
      ;;
  esac
  if [[ ${#COMPREPLY[@]} == 1 && -z $quote && ${COMPREPLY[0]} != */ ]]; then
    COMPREPLY[0]+=' '
  fi
}
complete -o nospace -F _goairix_complete goairix
