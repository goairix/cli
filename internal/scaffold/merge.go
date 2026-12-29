package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
	"gopkg.in/yaml.v3"
)

// Older Git checkouts may materialize LF templates as CRLF. Keep mixed endings and binary data intact.
func checkoutText(data []byte) ([]byte, bool) {
	pairs := bytes.Count(data, []byte("\r\n"))
	if pairs == 0 || pairs != bytes.Count(data, []byte("\n")) || bytes.IndexByte(data, 0) >= 0 {
		return data, false
	}
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")), true
}

func sameTemplateText(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	a, _ = checkoutText(a)
	b, _ = checkoutText(b)
	return bytes.Equal(a, b)
}

func mergeContent(path string, base, local, target []byte) ([]byte, []string, error) {
	switch {
	case strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml"):
		return mergeYAML(path, base, local, target, false)
	case path == "go.mod":
		out, err := mergeModule(base, local, target)
		return out, nil, err
	case strings.HasSuffix(path, ".go"):
		for _, p := range []*[]byte{&base, &target} {
			if data, err := format.Source(*p); err == nil {
				*p = data
			}
		}
	}
	if bytes.Equal(base, local) || bytes.Equal(local, target) {
		return target, nil, nil
	}
	if path == ".env.example" {
		if out, ok := addEnvExamples(base, local, target); ok {
			return out, nil, nil
		}
	}
	out, err := mergeText(path, base, local, target)
	if err != nil && strings.HasSuffix(path, ".go") {
		out, err = mergeGo(path, base, local, target)
	}
	return out, nil, err
}

var errOverlappingEdits = errors.New("overlapping edits")

func mergeText(path string, base, local, target []byte) ([]byte, error) {
	dir, err := os.MkdirTemp("", "goairix-merge-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	for i, data := range [][]byte{local, base, target} {
		if err := os.WriteFile(filepath.Join(dir, []string{"local", "base", "target"}[i]), data, 0600); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command("git", "merge-file", "-p", "--", "local", "base", "target")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		var status *exec.ExitError
		// git merge-file returns the conflict count (capped at 127), or 255 on error.
		if errors.As(err, &status) && status.ExitCode() > 0 && status.ExitCode() <= 127 {
			return nil, fmt.Errorf("%s: %w", path, errOverlappingEdits)
		}
		return nil, fmt.Errorf("%s: git merge-file: %w", path, err)
	}
	return out, nil
}

func mergeModule(base, local, target []byte) ([]byte, error) {
	var docs []*modfile.File
	for _, data := range [][]byte{base, local, target} {
		f, err := modfile.Parse("go.mod", data, nil)
		if err != nil {
			return nil, err
		}
		docs = append(docs, f)
	}
	// Merge new replacements by module path so independent local replaces survive an add.
	for _, r := range slices.Clone(docs[2].Replace) {
		samePath := func(other *modfile.Replace) bool { return other.Old.Path == r.Old.Path }
		if slices.ContainsFunc(docs[0].Replace, samePath) {
			continue
		}
		for _, other := range docs[1].Replace {
			if samePath(other) && (other.Old != r.Old || other.New != r.New) {
				return nil, fmt.Errorf("go.mod: conflicting replacement for %s", r.Old.Path)
			}
		}
		if err := docs[1].AddReplace(r.Old.Path, r.Old.Version, r.New.Path, r.New.Version); err != nil {
			return nil, err
		}
		if err := docs[2].DropReplace(r.Old.Path, r.Old.Version); err != nil {
			return nil, err
		}
	}
	type dep struct {
		version  string
		indirect bool
	}
	dependencies := func(f *modfile.File) map[string]dep {
		m := map[string]dep{}
		for _, r := range f.Require {
			m[r.Mod.Path] = dep{r.Mod.Version, r.Indirect}
		}
		return m
	}
	before, current, after := dependencies(docs[0]), dependencies(docs[1]), dependencies(docs[2])
	otherDirectives := func(f *modfile.File) ([]byte, error) {
		for _, r := range slices.Clone(f.Require) {
			if err := f.DropRequire(r.Mod.Path); err != nil {
				return nil, err
			}
		}
		f.Cleanup()
		return f.Format()
	}
	baseOther, err := otherDirectives(docs[0])
	if err != nil {
		return nil, err
	}
	targetOther, err := otherDirectives(docs[2])
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(baseOther, targetOther) {
		localOther, err := otherDirectives(docs[1])
		if err != nil {
			return nil, err
		}
		merged, err := mergeText("go.mod", baseOther, localOther, targetOther)
		if err != nil {
			return nil, err
		}
		docs[1], err = modfile.Parse("go.mod", merged, nil)
		if err != nil {
			return nil, err
		}
		for k, v := range current {
			docs[1].AddNewRequire(k, v.version, v.indirect)
		}
	}
	for k := range before {
		if _, ok := after[k]; !ok && current[k] == before[k] {
			if err := docs[1].DropRequire(k); err != nil {
				return nil, err
			}
		}
	}
	docs[1].Cleanup()
	for k, want := range after {
		if want == before[k] {
			continue
		}
		have, exists := current[k]
		if exists && have != before[k] && semver.Compare(have.version, want.version) > 0 {
			want.version = have.version
		}
		if err := docs[1].AddRequire(k, want.version); err != nil {
			return nil, err
		}
		for _, r := range docs[1].Require {
			if r.Mod.Path == k {
				r.Indirect = want.indirect
				break
			}
		}
	}
	docs[1].Cleanup()
	docs[1].SetRequire(docs[1].Require)
	docs[1].Cleanup()
	return docs[1].Format()
}

func mapping(n *yaml.Node) bool { return n != nil && n.Kind == yaml.MappingNode }

func equalYAML(a, b *yaml.Node) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Kind != b.Kind || a.ShortTag() != b.ShortTag() || a.Value != b.Value || len(a.Content) != len(b.Content) {
		return false
	}
	if mapping(a) {
		for i := 0; i < len(a.Content); i += 2 {
			_, v := yamlEntry(b, a.Content[i].Value)
			if !equalYAML(a.Content[i+1], v) {
				return false
			}
		}
		return true
	}
	for i := range a.Content {
		if !equalYAML(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}
func yamlEntry(n *yaml.Node, key string) (int, *yaml.Node) {
	if mapping(n) {
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				return i, n.Content[i+1]
			}
		}
	}
	return -1, nil
}
func yamlKeys(path string, n *yaml.Node) []string {
	if !mapping(n) || len(n.Content) == 0 {
		return []string{path}
	}
	var keys []string
	for i := 0; i < len(n.Content); i += 2 {
		keys = append(keys, yamlKeys(strings.TrimPrefix(path+"."+n.Content[i].Value, "."), n.Content[i+1])...)
	}
	return keys
}

func mergeYAML(path string, base, local, target []byte, disableNewPublication bool) ([]byte, []string, error) {
	nodes := make([]*yaml.Node, 3)
	var localDocument *yaml.Node
	for i, input := range [][]byte{base, local, target} {
		if len(input) == 0 {
			continue
		}
		var doc yaml.Node
		var value any
		dec := yaml.NewDecoder(bytes.NewReader(input))
		if err := dec.Decode(&doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Decode(&value) != nil {
			return nil, nil, fmt.Errorf("%s: invalid YAML", path)
		}
		if dec.Decode(new(yaml.Node)) != io.EOF {
			return nil, nil, fmt.Errorf("%s: add requires a single YAML document", path)
		}
		nodes[i] = doc.Content[0]
		if i == 1 {
			localDocument = &doc
		}
	}
	if disableNewPublication {
		// In v2 an omitted flag inherits server.grpc.enabled. A component addition
		// must opt out explicitly unless the project already chose a value.
		grpcNode := func(n *yaml.Node) *yaml.Node {
			_, etcd := yamlEntry(n, "etcd")
			_, grpc := yamlEntry(etcd, "grpc")
			return grpc
		}
		after := grpcNode(nodes[2])
		_, localFlag := yamlEntry(grpcNode(nodes[1]), "enabled")
		_, targetFlag := yamlEntry(after, "enabled")
		if mapping(after) && localFlag == nil && targetFlag == nil {
			after.Content = append(after.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "enabled"}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "false"})
		}
	}
	var keys []string
	var merge func(string, *yaml.Node, *yaml.Node, *yaml.Node) (*yaml.Node, error)
	merge = func(key string, b, l, t *yaml.Node) (*yaml.Node, error) {
		if equalYAML(b, t) {
			return l, nil
		}
		if mapping(t) && (mapping(b) || b == nil) && (mapping(l) || l == nil && b == nil) {
			if l == nil {
				n := *t
				n.Content = nil
				l = &n
			}
			var fields []*yaml.Node
			for i := 0; i < len(t.Content); i += 2 {
				fields = append(fields, t.Content[i])
			}
			if b != nil {
				for i := 0; i < len(b.Content); i += 2 {
					if j, _ := yamlEntry(t, b.Content[i].Value); j < 0 {
						fields = append(fields, b.Content[i])
					}
				}
			}
			for _, k := range fields {
				_, bv := yamlEntry(b, k.Value)
				at, lv := yamlEntry(l, k.Value)
				_, tv := yamlEntry(t, k.Value)
				next, err := merge(strings.TrimPrefix(key+"."+k.Value, "."), bv, lv, tv)
				if err != nil {
					return nil, err
				}
				switch {
				case at >= 0 && next == nil:
					l.Content = slices.Delete(l.Content, at, at+2)
				case at >= 0:
					l.Content[at+1] = next
				case next != nil:
					l.Content = append(l.Content, k, next)
				}
			}
			return l, nil
		}
		if b == nil && t != nil && strings.HasPrefix(path, "configs/") && t.ShortTag() == "!!bool" && strings.HasSuffix(key, ".enabled") && (strings.Count(key, ".") == 1 || strings.HasPrefix(key, "server.") || key == "etcd.grpc.enabled" || key == "database.migration.enabled") && t.Value == "true" {
			t.Value = "false"
		}
		if !equalYAML(l, b) && !equalYAML(l, t) {
			return nil, fmt.Errorf("%s: conflict at %s", path, key)
		}
		if path != ".goairix.yaml" {
			keys = append(keys, yamlKeys(key, t)...)
		}
		if l != nil && t != nil && l.Kind == t.Kind {
			t.HeadComment = l.HeadComment
			t.LineComment = l.LineComment
			t.FootComment = l.FootComment
		}
		return t, nil
	}
	result, err := merge("", nodes[0], nodes[1], nodes[2])
	if err != nil {
		return nil, nil, err
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if localDocument != nil {
		localDocument.Content = []*yaml.Node{result}
		result = localDocument
	}
	if err := enc.Encode(result); err != nil {
		return nil, nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, nil, err
	}
	slices.Sort(keys)
	return out.Bytes(), keys, nil
}
