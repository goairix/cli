package scaffold

import (
	"bytes"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"text/scanner"

	"gopkg.in/yaml.v3"
)

// Infer code generator outputs from the projected working tree. They become writes
// only after validation shows a content change.
func (c ChangeSet) regeneratedPaths(dir *os.Root) ([]string, []string, error) {
	paths := map[string]bool{}
	for k, v := range c.inputs {
		if v.Mode.IsRegular() {
			paths[k] = true
		}
	}
	for k, v := range c.files {
		if v.After.Present {
			paths[k] = true
		} else {
			delete(paths, k)
		}
	}
	contents := func(k string) ([]byte, error) {
		if change, ok := c.files[k]; ok {
			return change.After.Data, nil
		}
		if !paths[k] {
			return nil, nil
		}
		return dir.ReadFile(k)
	}
	return generatedPaths(paths, c.apiModule, contents, func(name string) bool { _, changed := c.files[name]; return changed })
}

// GeneratedPaths lists the outputs of the pack's Wire and protobuf recipes for new --dry-run.
func GeneratedPaths(files map[string]File) ([]string, error) {
	paths := make(map[string]bool, len(files))
	for name := range files {
		paths[name] = true
	}
	outputs, _, err := generatedPaths(paths, paths["api/go.mod"], func(name string) ([]byte, error) { return files[name].Data, nil }, func(name string) bool { return paths[name] })
	return outputs, err
}

func generatedPaths(paths map[string]bool, apiModule bool, contents func(string) ([]byte, error), alreadyListed func(string) bool) ([]string, []string, error) {
	outputs := map[string]bool{"go.sum": true}
	if apiModule {
		outputs["api/go.mod"] = true
		outputs["api/go.sum"] = true
	}
	gen, err := contents("api/buf.gen.yaml")
	if err != nil {
		return nil, nil, err
	}
	var buf struct {
		Clean   bool
		Plugins []struct {
			Local, Out string
			Opt        yaml.Node
		}
	}
	// Custom generator layouts that cannot be inferred are determined during verification.
	if err := yaml.Unmarshal(gen, &buf); err != nil {
		buf.Plugins = nil
	}
	cfg, err := contents("api/buf.yaml")
	if err != nil {
		return nil, nil, err
	}
	var workspace struct{ Modules []struct{ Path string } }
	if err := yaml.Unmarshal(cfg, &workspace); err != nil {
		buf.Plugins = nil
	}
	for name := range paths {
		if path.Dir(name) == "internal/di" && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			body, err := contents(name)
			if err != nil {
				return nil, nil, err
			}
			if bytes.Contains(body, []byte("wire.Build(")) {
				outputs["internal/di/wire_gen.go"] = true
			}
		}
		if len(buf.Plugins) == 0 || !strings.HasPrefix(name, "api/") || !strings.HasSuffix(name, ".proto") {
			continue
		}
		source := strings.TrimPrefix(name, "api/")
		// Buf makes source_relative paths relative to the module containing the input.
		prefix := ""
		inModule := len(workspace.Modules) == 0
		for _, m := range workspace.Modules {
			if m.Path == "." {
				inModule = true
				continue
			}
			p := strings.TrimSuffix(m.Path, "/") + "/"
			if len(p) > len(prefix) && strings.HasPrefix(source, p) {
				prefix = p
				inModule = true
			}
		}
		if !inModule {
			continue
		}
		stem := strings.TrimSuffix(strings.TrimPrefix(source, prefix), ".proto")
		for _, plugin := range buf.Plugins {
			if !fs.ValidPath(plugin.Out) {
				continue
			}
			var options []string
			if plugin.Opt.Kind == yaml.ScalarNode {
				options = strings.Split(plugin.Opt.Value, ",")
			} else {
				_ = plugin.Opt.Decode(&options)
			}
			if !slices.Contains(options, "paths=source_relative") {
				continue
			}
			target := path.Join("api", plugin.Out, stem)
			switch plugin.Local {
			case "protoc-gen-go":
				outputs[target+".pb.go"] = true
			case "protoc-gen-go-grpc":
				body, err := contents(name)
				if err != nil {
					return nil, nil, err
				}
				var tokens scanner.Scanner
				tokens.Init(bytes.NewReader(body))
				tokens.Error = func(*scanner.Scanner, string) {}
				for tok := tokens.Scan(); tok != scanner.EOF; tok = tokens.Scan() {
					if tok == scanner.Ident && tokens.TokenText() == "service" && tokens.Scan() == scanner.Ident && tokens.Scan() == '{' {
						outputs[target+"_grpc.pb.go"] = true
						break
					}
				}
			}
		}
	}
	var removed []string
	if buf.Clean {
		for name := range paths {
			if outputs[name] || alreadyListed(name) || !strings.HasSuffix(name, ".pb.go") {
				continue
			}
			for _, plugin := range buf.Plugins {
				if !fs.ValidPath(plugin.Out) || !strings.HasPrefix(name, path.Join("api", plugin.Out)+"/") {
					continue
				}
				body, err := contents(name)
				if err != nil {
					return nil, nil, err
				}
				if generatedGoFile(name, body) {
					removed = append(removed, name)
				}
				break
			}
		}
		slices.Sort(removed)
	}
	maps.DeleteFunc(outputs, func(name string, _ bool) bool { return alreadyListed(name) })
	return slices.Sorted(maps.Keys(outputs)), removed, nil
}
