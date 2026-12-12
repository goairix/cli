# Load after compinit.
_goairix() {
  local reply
  local -a candidates
  reply=$(command goairix __complete "${(@)words[2,CURRENT-1]}" "$PREFIX") || return 1
  case $reply in
    :directories|:files)
      compset -P '(-|--)(config|dir|file|out)='
      if [[ $reply == :directories ]]; then
        _files -/
      else
        _files
      fi
      ;;
    '')
      return 1 ;;
    *)
      candidates=("${(@f)reply}")
      compadd -a candidates ;;
  esac
}
compdef _goairix goairix
