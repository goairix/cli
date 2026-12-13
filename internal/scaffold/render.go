package scaffold

import (
	"bytes"
	"fmt"
	"go/format"
	"io/fs"
	"path"
	"slices"
	"strings"
	"text/template"

	"gopkg.in/yaml.v3"
)

// File contains exactly what will be written to the project.
type File struct {
	Data []byte
	Mode fs.FileMode
}

type renderData struct {
	Project
	Modules map[string]string
}

// Render evaluates one component combination entirely against the verified pack.
func (p *Pack) Render(project Project) (map[string]File, error) {
	if err := project.Validate(); err != nil {
		return nil, err
	}
	data := renderData{project, map[string]string{}}
	include := func(modules map[string]string) error {
		for mod, v := range modules {
			if prev := data.Modules[mod]; prev != "" && prev != v {
				return fmt.Errorf("inconsistent versions for %s: %s and %s", mod, prev, v)
			}
			data.Modules[mod] = v
		}
		return nil
	}
	for _, c := range project.Components {
		spec, ok := p.Catalog.Components[c]
		if !ok {
			return nil, fmt.Errorf("unknown component %q", c)
		}
		if err := include(spec.Modules); err != nil {
			return nil, err
		}
	}
	for _, e := range p.Extras {
		if !slices.ContainsFunc(e.Requires, func(n string) bool { return !project.Has(n) }) {
			if err := include(e.Modules); err != nil {
				return nil, err
			}
		}
	}
	common := template.New("root").Option("missingkey=error")
	for _, f := range p.Files {
		if strings.HasPrefix(f.Source, "base/_partials/") {
			b, err := fs.ReadFile(p.FS, f.Source)
			if err != nil {
				return nil, err
			}
			if _, err = common.New(strings.TrimSuffix(path.Base(f.Source), ".tmpl")).Parse(string(b)); err != nil {
				return nil, err
			}
		}
	}
	files := map[string]File{}
	for _, f := range p.Files {
		if strings.HasPrefix(f.Source, "tooling/") {
			continue
		}
		if (f.Component != "base" && f.Component != "" && !project.Has(f.Component)) || strings.HasPrefix(f.Source, "base/_partials/") {
			continue
		}
		if f.Component == "grpc-server" && strings.HasPrefix(f.Target, "api/proto/") && strings.Contains(f.Target, "__contract__") {
			f.Target = strings.ReplaceAll(f.Target, "__contract__", project.ProtoFilePrefix())
		}
		if _, ok := files[f.Target]; ok || f.Target == ".goairix.yaml" {
			return nil, fmt.Errorf("%s collides with project file %s", f.Source, f.Target)
		}
		b, err := fs.ReadFile(p.FS, f.Source)
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(f.Source, ".tmpl") {
			t, cloneErr := common.Clone()
			if cloneErr != nil {
				return nil, cloneErr
			}
			t, err = t.New(f.Source).Parse(string(b))
			if err != nil {
				return nil, err
			}
			var buf bytes.Buffer
			if err = t.Execute(&buf, data); err != nil {
				return nil, err
			}
			b = buf.Bytes()
		}
		if strings.HasSuffix(f.Target, ".go") {
			// Format 2 lets adapters shared by several optional components omit an entire Go file.
			if p.Format >= 2 && strings.HasSuffix(f.Source, ".tmpl") && len(bytes.TrimSpace(b)) == 0 {
				continue
			}
			b, err = format.Source(b)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f.Source, err)
			}
		} else if f.Target == "configs/config.yaml" && strings.HasSuffix(f.Source, ".tmpl") {
			b = normalizeConfigYAML(b)
		}
		files[f.Target] = File{b, f.Mode}
	}
	var recBuf bytes.Buffer
	enc := yaml.NewEncoder(&recBuf)
	enc.SetIndent(2)
	if err := enc.Encode(project); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	files[".goairix.yaml"] = File{recBuf.Bytes(), 0644}
	return files, nil
}

// normalizeConfigYAML trims leading blank lines and collapses consecutive empty
// lines left behind when optional component blocks are omitted during template rendering.
func normalizeConfigYAML(in []byte) []byte {
	lines := strings.Split(strings.ReplaceAll(string(in), "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	prevBlank := true
	for _, line := range lines {
		blank := strings.TrimSpace(line) == ""
		if blank {
			if prevBlank {
				continue
			}
			out = append(out, "")
			prevBlank = true
			continue
		}
		out = append(out, line)
		prevBlank = false
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return nil
	}
	return []byte(strings.Join(out, "\n") + "\n")
}
