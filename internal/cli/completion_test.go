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
	const manifest = `schemaVersion: 1
name: shop
backends:
  shared: {driver: etcd, mode: managed, members: 1}
configCenter: {backend: shared, keyPrefix: /shop/config/}
gateway: {mode: managed, listen: "127.0.0.1:8080", discovery: static, routesFrom: {type: file}}
services:
  order: {path: order, configKey: /shop/config/order}
  user: {path: user}
`
	if err := os.WriteFile(filepath.Join(root, "goairix.stack.yaml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ line, want string }{
		{"", "add completion help module new skill stack version"},
		{"s", "skill stack"},
		{"stack ", "config dev down help init logs plan service status up"},
		{"--lang=zh stack service ", "add new"},
		{"stack --lang zh config ", "diff get publish render"},
		{"module ", "add"},
		{"skill ", "install"},
		{"completion ", "bash powershell zsh"},
		{"stack dev ", "gateway order user"},
		{"stack logs ", "gateway order user"},
		{"stack config publish ", "order"},
		{"stack config diff ", "order"},
		{"stack config get ", "order"},
		{"stack config render ", "gateway order user"},
		{"stack config render order --out ", ":files"},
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
		{"stack up -boot", ""},
		{"stack -lang=z", ""},
		{"add grpc-client gr", "grpc grpc-server"},
		{"skill install --dir ", ":directories"},
		{"stack service add ", ":directories"},
		{"stack config publish order --file ", ":files"},
		{"new hello --go-", "--go-module"},
		{"stack init demo --go-", "--go-module-prefix"},
		{"stack up --b", "--bootstrap"},
		{"module add user --d", "--dry-run"},
		{"stack service new user --repo example.org --br", "--branch"},
		{"stack service add ./user --as me --as", ""},
		{"stack --lang=z", "--lang=zh"},
		{"stack --lang zh ser", "service"},
		{"stack nonsense ", ""},
		{"version ", "--json"},
		{"stack plan ", "--json"},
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
