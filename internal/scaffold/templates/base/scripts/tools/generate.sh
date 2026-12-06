#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
export GOWORK=off GOTOOLCHAIN=go1.26.11
case "${1:-all}" in
all|proto)
 if [ -f api/buf.gen.yaml ]; then
  buf=$(scripts/tools/resolve.sh buf)
  gen=$(scripts/tools/resolve.sh protoc-gen-go)
  grpc=$(scripts/tools/resolve.sh protoc-gen-go-grpc)
  (cd api && PATH="$(dirname "$gen"):$(dirname "$grpc"):$PATH" "$buf" generate)
  if [ -d api/generated/go ]; then
   imports=$(scripts/tools/resolve.sh goimports)
   find api/generated/go -type f -name '*_grpc.pb.go' -exec gofmt -w -r 'interface{} -> any' {} +
   find api/generated/go -type f -name '*.pb.go' -exec "$imports" -w {} +
  fi
  if [ -f api/go.mod ]; then (cd api && go mod tidy); fi
 fi
 [ "${1:-all}" = proto ] && exit 0
 ;;
wire) ;;
*) exit 2 ;;
esac
# Preserve checksums for local dependencies and verify every shared version against the template lock.
seed=$(mktemp)
trap 'rm -f "$seed"' EXIT
old=go.sum
[ -f "$old" ] || old=/dev/null
awk '
  FILENAME == ARGV[1] { trusted[$1 " " $2]=$3; next }
  {
    key=$1 " " $2
    if (key in trusted && trusted[key] != $3) {
      print "checksum conflict for " key > "/dev/stderr"
      exit 1
    }
    seen[key]=1
    print
  }
  END { for (key in trusted) if (!(key in seen)) print key, trusted[key] }
' scripts/tools/modules.sum "$old" > "$seed"
LC_ALL=C sort "$seed" > go.sum
go mod tidy
wire=$(scripts/tools/resolve.sh wire)
"$wire" ./internal/di
go mod tidy
