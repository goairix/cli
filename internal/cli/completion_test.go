package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestShellCompletion(t *testing.T) {
	root := t.TempDir()
	const manifest = `schemaVersion: 2
name: shop
infra:
  etcd:
    enabled: true
    ui: true
gateway:
  enabled: true
  listen: "127.0.0.1:8080"
  discovery: static
services:
  order:
    path: order
    configMode: etcd
  user:
    path: user
`
	if err := os.WriteFile(filepath.Join(root, "goairix.stack.yaml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ line, want string }{
		{"", "add adopt build check completion context dev doctor gen help module new proto skill stack upgrade version"},
		{"adopt --c", "--components"},
		{"adopt --components http,gr", "http,grpc http,grpc-client http,grpc-server"},
		{"adopt --d", "--dry-run"},
		{"adopt --j", "--json"},
		{"adopt --s", "--skill"},
		{"s", "skill stack"},
		{"stack ", "build check context dash deps down env gateway gen go help ide init link lint logs open proto restart routes service shell status sync test up upgrade web"},
		{"context --j", "--json"},
		{"stack context --j", "--json"},
		{"--lang=zh stack service ", "add new remove"},
		{"module ", "add"},
		{"proto ", "new release status"},
		{"proto new invoice --n", "--no-gen"},
		{"proto status --j", "--json"},
		{"proto release ", "major minor patch"},
		{"proto release patch --d", "--dry-run"},
		{"stack proto ", "status sync"},
		{"stack proto status --j", "--json"},
		{"stack proto sync ", "order user"},
		{"stack proto sync --d", "--dry-run"},
		{"module add user --w", "--with-repo"},
		{"stack ide ", "all goland vscode"},
		{"stack ide goland --o", "--open"},
		{"stack open ", "etcd gateway"},
		{"stack open --n", "--no-browser"},
		{"stack shell ", "mysql postgres redis"},
		{"stack shell postgres ", "order user"},
		{"stack shell redis ", ""},
		{"stack routes ", "--json"},
		{"stack dash ", "gateway order user"},
		{"stack dash --t", "--tail"},
		{"stack web --li", "--listen"},
		{"stack web --n", "--no-browser"},
		{"build --platform ", "all amd64 arm64 linux/amd64 linux/amd64,linux/arm64 linux/arm64"},
		{"build --file ", ":files"},
		{"build --output ", ":directories"},
		{"stack build ", "gateway order user"},
		{"stack build order --p", "--platform --push"},
		{"stack upgrade ", "gateway order user"},
		{"stack upgrade --d", "--dry-run"},
		{"stack upgrade --y", "--yes"},
		{"stack deps ", "sync"},
		{"stack deps sync ", "order user"},
		{"stack deps sync --n", "--no-tidy"},
		{"stack link ", "order user"},
		{"stack link order ", "user"},
		{"stack link order user --s", "--static"},
		{"stack link order user --u", "--unlink"},
		{"skill ", "install"},
		{"completion ", "bash powershell zsh"},
		{"stack restart ", "gateway order user"},
		{"stack logs ", "etcd etcd-manager gateway order user"},
		{"stack env ", "gateway order user"},
		{"stack env order --format ", "env json shell"},
		{"stack service remove ", "order user"},
		{"stack test ", "order user"},
		{"stack lint ", "order user"},
		{"stack gen ", "order user"},
		{"skill install --u", "--update"},
		{"module add user --n", "--no-wire"},
		{"stack up ", "gateway order user"},
		{"stack up --exclude ", "gateway order user"},
		{"stack up --exclude order,", "order,gateway order,user"},
		{"stack up --w", "--watch"},
		{"dev --config ", ":files"},
		{"dev --n", "--no-watch"},
		{"stack down --c", "--clean"},
		{"new hello --components http,gr", "http,grpc http,grpc-client http,grpc-server"},
		{"new hello --components=b", "--components=base"},
		{"new hello --components=f", "--components=full"},
		{"new hello --components=full,", ""},
		{"new hello --components=full,h", ""},
		{"stack service new auth --components b", "base"},
		{"stack service new auth --components f", "full"},
		{"stack service new auth --components=base,b", ""},
		{"add f", "full"},
		{"add full ", "--dry-run"},
		{"add full h", ""},
		{"new hello --components=http,ht", ""},
		{"new hello -components=http,grpc-s", "-components=http,grpc-server"},
		{"new hello -comp", "-components"},
		{"skill install -dir=src", ":directories"},
		{"stack -lang=z", ""},
		{"add grpc-client gr", "grpc grpc-server"},
		{"skill install --dir ", ":directories"},
		{"stack service add ", ":directories"},
		{"new hello --go-", "--go-module"},
		{"new hello --da", "--database"},
		{"stack init demo --go-", "--go-module-prefix --go-proxy --go-version"},
		{"stack init demo --go ", "stack system"},
		{"stack go ", "clean env install list status use"},
		{"stack go use ", "stack system"},
		{"stack go env --format ", "env json shell"},
		{"stack go clean --a", "--all"},
		{"stack sync --n", "--no-go"},
		{"stack gateway ", "add remove"},
		{"stack gateway add --r", "--repo --route-prefix"},
		{"stack gateway add --discovery ", "registry static"},
		{"stack gateway add --config-mode ", "etcd local"},
		{"stack init demo --da", "--database"},
		{"stack service new user --da", "--database"},
		{"stack service add ./user --da", "--database"},
		{"module add user --d", "--dry-run"},
		{"stack service new user --repo example.org --br", "--branch"},
		{"stack service add ./user --as me --as", ""},
		{"stack --lang=z", "--lang=zh"},
		{"stack --lang zh ser", "service"},
		{"stack nonsense ", ""},
		{"version ", "--json"},
		{"upgrade --d", "--dry-run"},
		{"upgrade --y", "--yes"},
		{"check ", "--json --staged"},
		{"doctor ", "--json"},
		{"stack check ", "--json"},
		{"stack status ", "--json"},
		{"version --dir ", ""},
		{"new --components ", ""},
		{"stack --unknown ", ""},
	} {
		t.Run(tc.line, func(t *testing.T) {
			args := append([]string{"__complete"}, strings.Split(tc.line, " ")...)
			var out bytes.Buffer
			if err := Run(t.Context(), root, args, nil, &out, false); err != nil {
				t.Fatal(err)
			}
			if got := strings.Fields(out.String()); !slices.Equal(got, strings.Fields(tc.want)) {
				t.Errorf("got %q; want %q", got, tc.want)
			}
		})
	}
}

func TestPowerShellCompletionScript(t *testing.T) {
	var out bytes.Buffer
	if err := Run(t.Context(), t.TempDir(), []string{"completion", "powershell"}, nil, &out, false); err != nil {
		t.Fatal(err)
	}
	script := out.String()
	for _, want := range []string{"Register-ArgumentCompleter", "-CommandName 'goairix'", "'__complete'", ":directories", ":files"} {
		if !strings.Contains(script, want) {
			t.Errorf("powershell completion missing %q", want)
		}
	}
}
