package scaffold

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

//go:embed all:templates
var templateFiles embed.FS

const (
	archiveLimit   = 32 << 20
	fileLimit      = 8 << 20
	manifestLimit  = 2 << 20
	fileCountLimit = 4096
)

type Manifest struct {
	Format    int        `json:"format"`
	Version   string     `json:"version"`
	AppCommit string     `json:"app_commit"`
	Catalog   Catalog    `json:"catalog"`
	Extras    []Extra    `json:"extras,omitempty"`
	Files     []PackFile `json:"files"`
}

type Extra struct {
	Requires []string          `json:"requires"`
	Modules  map[string]string `json:"modules"`
}

type PackFile struct {
	Source    string      `json:"source"`
	Target    string      `json:"target"`
	Component string      `json:"component"`
	Mode      fs.FileMode `json:"mode"`
}

type Pack struct {
	Manifest
	FS   fs.FS
	Lock TemplateLock
}

func exactTag(s string) bool {
	tag, _, _ := strings.Cut(s, "+")
	return len(s) <= 128 && semver.IsValid(s) && semver.Canonical(s) == tag
}

func isHex(s string, length int) bool {
	return len(s) == length && strings.Trim(s, "0123456789abcdef") == ""
}

// Keep every entry portable across archive readers and supported destination filesystems.
func safePackPath(name string) bool {
	if len(name) > 1024 || !fs.ValidPath(name) || module.CheckFilePath(name) != nil || strings.Contains(name, "\\") {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(name), "/") {
		switch part {
		case ".", ".git", ".env", ".goairix.yaml":
			return false
		}
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
	}
	return true
}

func parseManifest(data []byte) (Manifest, map[string]fs.FileMode, error) {
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, nil, fmt.Errorf("manifest.json: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return m, nil, fmt.Errorf("manifest.json: trailing data")
	}
	if m.Format < 1 || m.Format > 3 {
		return m, nil, fmt.Errorf("unsupported template pack format %d", m.Format)
	}
	if !exactTag(m.Version) || !isHex(m.AppCommit, 40) {
		return m, nil, fmt.Errorf("invalid manifest version or app commit")
	}
	if len(m.Files) == 0 || len(m.Files) >= fileCountLimit || len(m.Catalog.Entries) == 0 {
		return m, nil, fmt.Errorf("incomplete template manifest")
	}
	checkComponents := func(names []string) error {
		for _, n := range names {
			if _, ok := m.Catalog.Components[n]; !ok {
				return fmt.Errorf("unknown manifest component %q", n)
			}
		}
		return nil
	}
	checkModules := func(modules map[string]string) error {
		for name, v := range modules {
			if err := module.Check(name, v); err != nil {
				return fmt.Errorf("manifest module: %w", err)
			}
		}
		return nil
	}
	if err := checkComponents(m.Catalog.Entries); err != nil {
		return m, nil, err
	}
	for name, component := range m.Catalog.Components {
		if name == "base" || !validName.MatchString(name) || (component.Since != "" && !exactTag(component.Since)) {
			return m, nil, fmt.Errorf("invalid manifest component %q", name)
		}
		if err := checkComponents(component.Requires); err != nil {
			return m, nil, err
		}
		if err := checkComponents(component.RequiresAny); err != nil {
			return m, nil, err
		}
		if err := checkModules(component.Modules); err != nil {
			return m, nil, err
		}
	}
	for name, members := range m.Catalog.Aliases {
		if _, ok := m.Catalog.Components[name]; ok || !validName.MatchString(name) || len(members) == 0 {
			return m, nil, fmt.Errorf("invalid manifest alias %q", name)
		}
		if err := checkComponents(members); err != nil {
			return m, nil, err
		}
	}
	for _, e := range m.Extras {
		if len(e.Requires) == 0 {
			return m, nil, fmt.Errorf("manifest combination missing required components")
		}
		if err := checkComponents(e.Requires); err != nil {
			return m, nil, err
		}
		if err := checkModules(e.Modules); err != nil {
			return m, nil, err
		}
	}
	modes := map[string]fs.FileMode{"manifest.json": 0644}
	paths := map[string]string{}
	for _, f := range m.Files {
		prefix := "base/"
		if m.Format >= 3 && f.Component == "base" && strings.HasPrefix(f.Source, "tooling/") {
			prefix = "tooling/"
		} else if f.Component != "base" {
			if err := checkComponents([]string{f.Component}); err != nil {
				return m, nil, err
			}
			prefix = "components/" + f.Component + "/"
		}
		target, ok := strings.CutPrefix(f.Source, prefix)
		switch {
		case strings.HasSuffix(target, ".tmpl"):
			target = strings.TrimSuffix(target, ".tmpl")
		case strings.HasSuffix(target, ".raw"):
			target = strings.TrimSuffix(target, ".raw")
		}
		if !ok || !safePackPath(f.Source) || !safePackPath(f.Target) || target != f.Target || (f.Mode != 0644 && f.Mode != 0755) {
			return m, nil, fmt.Errorf("invalid manifest entry %q -> %q (%#o)", f.Source, f.Target, f.Mode)
		}
		if _, ok := modes[f.Source]; ok {
			return m, nil, fmt.Errorf("duplicate manifest entry %q", f.Source)
		}
		modes[f.Source] = f.Mode
		for name := f.Source; name != "."; name = path.Dir(name) {
			key := strings.ToLower(name)
			if old, ok := paths[key]; ok && old != name {
				return m, nil, fmt.Errorf("case-insensitive collision %q and %q", old, name)
			}
			paths[key] = name
		}
	}
	for name := range modes {
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if _, ok := modes[dir]; ok {
				return m, nil, fmt.Errorf("file is also a directory %q", dir)
			}
		}
	}
	return m, modes, nil
}

func boundedRead(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("exceeds size limit of %d bytes", limit)
	}
	return b, err
}

func readSource(src fs.FS, name string, limit int64) ([]byte, error) {
	f, err := src.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := boundedRead(f, limit)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return b, nil
}

// WritePack encodes only inventoried regular files, in canonical order and with portable modes.
func WritePack(dst io.Writer, src fs.FS) error {
	data, err := readSource(src, "manifest.json", manifestLimit)
	if err != nil {
		return err
	}
	_, modes, err := parseManifest(data)
	if err != nil {
		return err
	}
	var names []string
	err = fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if _, ok := modes[p]; !ok || !d.Type().IsRegular() {
			return fmt.Errorf("unlisted or non-regular template file %q", p)
		}
		names = append(names, p)
		return nil
	})
	if err != nil {
		return err
	}
	if len(names) != len(modes) {
		return fmt.Errorf("manifest lists missing template files")
	}
	slices.Sort(names)
	w := zip.NewWriter(dst)
	total := 0
	for _, name := range names {
		payload := data
		if name != "manifest.json" {
			payload, err = readSource(src, name, fileLimit)
			if err != nil {
				return err
			}
		}
		total += len(payload) + 2*len(name) + 256
		if total > archiveLimit {
			return fmt.Errorf("template pack exceeds size limit")
		}
		// Store and the DOS epoch (1980-01-01) avoid platform, timezone and compressor differences.
		h := &zip.FileHeader{Name: name, Method: zip.Store, ModifiedDate: 33}
		h.SetMode(modes[name])
		f, err := w.CreateHeader(h)
		if err != nil {
			return err
		}
		if _, err = f.Write(payload); err != nil {
			return err
		}
	}
	return w.Close()
}

func readPack(data []byte, lock TemplateLock) (*Pack, error) {
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	if lock.SHA256 != "" && lock.SHA256 != sum {
		return nil, fmt.Errorf("template SHA-256 mismatch: got %s, want %s", sum, lock.SHA256)
	}
	if len(data) > archiveLimit {
		return nil, fmt.Errorf("oversized template pack")
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	if len(z.File) == 0 || len(z.File) > fileCountLimit {
		return nil, fmt.Errorf("invalid template file count")
	}
	seen := map[string]bool{}
	var size uint64
	for _, f := range z.File {
		if seen[f.Name] || !safePackPath(f.Name) || !f.Mode().IsRegular() || f.Method != zip.Store || f.UncompressedSize64 > fileLimit || f.UncompressedSize64 != f.CompressedSize64 {
			return nil, fmt.Errorf("invalid ZIP entry %q", f.Name)
		}
		size += f.UncompressedSize64
		if size > archiveLimit {
			return nil, fmt.Errorf("template pack exceeds size limit")
		}
		seen[f.Name] = true
	}
	manifest, err := readSource(z, "manifest.json", manifestLimit)
	if err != nil {
		return nil, err
	}
	m, modes, err := parseManifest(manifest)
	if err != nil {
		return nil, err
	}
	if lock.Version != "" && m.Version != lock.Version {
		return nil, fmt.Errorf("template version %s does not match lock %s", m.Version, lock.Version)
	}
	if lock.AppCommit != "" && m.AppCommit != lock.AppCommit {
		return nil, fmt.Errorf("template app commit %s does not match lock %s", m.AppCommit, lock.AppCommit)
	}
	if len(z.File) != len(modes) {
		return nil, fmt.Errorf("template ZIP differs from manifest inventory")
	}
	for _, f := range z.File {
		mode, listed := modes[f.Name]
		if !listed || f.Mode() != mode {
			return nil, fmt.Errorf("template file %q missing from inventory or wrong mode", f.Name)
		}
		if f.Name != "manifest.json" {
			if _, err := readSource(z, f.Name, fileLimit); err != nil {
				return nil, err
			}
		}
	}
	return &Pack{Manifest: m, FS: z, Lock: TemplateLock{Version: m.Version, SHA256: sum, AppCommit: m.AppCommit}}, nil
}

var loadEmbeddedPack = sync.OnceValues(func() (*Pack, error) {
	src, err := fs.Sub(templateFiles, "templates")
	if err != nil {
		return nil, err
	}
	var data bytes.Buffer
	if err = WritePack(&data, src); err != nil {
		return nil, err
	}
	return readPack(data.Bytes(), TemplateLock{})
})

func EmbeddedPack() (*Pack, error) {
	p, err := loadEmbeddedPack()
	if err != nil {
		return nil, err
	}
	copy := *p
	return &copy, nil
}

// EmbeddedCatalog reads the component choices without building the template archive.
func EmbeddedCatalog() (Catalog, error) {
	data, err := templateFiles.ReadFile("templates/manifest.json")
	if err != nil {
		return Catalog{}, err
	}
	var header struct{ Catalog Catalog }
	err = json.Unmarshal(data, &header)
	return header.Catalog, err
}
