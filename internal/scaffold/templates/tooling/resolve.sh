#!/bin/sh
# Build the selected tool in its locked source graph. Only the binary path goes to stdout.
set -eu
export GOWORK=off GOTOOLCHAIN="${GOTOOLCHAIN:-auto}"
here=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
tool=${1:?tool name required}
row=$(awk -v t="$tool" '$1 == t && NF == 5 {print; exit}' "$here/versions.lock")
[ -n "$row" ] || { echo "unknown tool: $tool" >&2; exit 2; }
read -r tool module version sum cmd <<ROW
$row
ROW
hash() { if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi | cut -d' ' -f1; }
key=$(cat "$here/versions.lock" "$here/source/go.mod" "$here/source/go.sum" | hash)
base=${GOAIRIX_TOOL_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/goairix/tools}
platform=$(go env GOHOSTOS)-$(go env GOHOSTARCH)
binary=$tool
case "$platform" in
 windows-*) base=$(cygpath -au "$base"); binary=$tool.exe ;;
esac
base=$base/$(go env GOVERSION)/$platform/$key
umask 077
mkdir -p "$base"
dest=$base/$tool
if [ ! -d "$dest" ]; then
 temp=$(mktemp -d "$base/.build.XXXXXX")
 trap 'rm -rf "$temp"' EXIT
 if [ "$sum" = graph ]; then src=$here/source
 else
  if ! metadata=$(cd "$here/source" && go mod download -json "$module@$version"); then
   printf 'unable to verify %s@%s for %s: %s\n' "$module" "$version" "$tool" "$metadata" >&2
   exit 1
  fi
  actual=$(printf '%s\n' "$metadata" | sed -n 's/^[[:space:]]*"Sum": "\([^"]*\)".*/\1/p')
  [ "$sum" = "$actual" ] || { echo "$module@$version source checksum mismatch" >&2; exit 1; }
  src=$(go env GOMODCACHE)
  case "$platform" in windows-*) src=$(cygpath -au "$src") ;; esac
  src=$src/$module@$version
 fi
 (cd "$src" && go build -p 4 -mod=readonly -trimpath -buildvcs=false -o "$temp/$binary" "$cmd")
 hash <"$temp/$binary" >"$temp/checksum"
 go run "$here/publish.go" "$temp" "$dest"
fi
[ "$(hash <"$dest/$binary")" = "$(cat "$dest/checksum")" ] || { echo "corrupt tool cache: $dest" >&2; exit 1; }
printf '%s\n' "$dest/$binary"
