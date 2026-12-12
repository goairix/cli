package scaffold

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"go/format"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"golang.org/x/mod/module"

	"github.com/goairix/cli/internal/locale"
)

// These additive recipes use the project's Go module and inbound component selection.
// They live outside the immutable packs used to reproduce new and component add.
//
//go:embed module_templates/*.tmpl
var moduleTemplates embed.FS

var moduleSources = template.Must(template.ParseFS(moduleTemplates, "module_templates/*.tmpl"))
var businessName = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

type moduleSource struct {
	component, path, template, pkg, typ, boundary string
}

// Each recipe describes the package layout of a released project template.
var appModuleLayout = []moduleSource{
	{"", "internal/domain/NAME/model/NAME.go", "model", "model", "", ""},
	{"", "internal/domain/NAME/service/NAME.go", "domain", "service", "TITLEDomainService", ""},
	{"", "internal/application/NAME/service/NAME.go", "application", "service", "TITLEApplicationService", ""},
	{"", "internal/application/NAME/dto/command/NAME.go", "dto", "command", "TITLECommand", "application input"},
	{"", "internal/application/NAME/dto/response/NAME.go", "dto", "response", "TITLEResponse", "application output"},
	{"", "internal/di/modules/NAME.go", "providers", "modules", "", ""},
	{"http", "internal/interfaces/http/dto/request/NAME/NAME.go", "dto", "NAME", "TITLERequest", "HTTP input"},
	{"http", "internal/interfaces/http/dto/response/NAME/NAME.go", "dto", "NAME", "TITLEResponse", "HTTP output"},
	{"http", "internal/interfaces/http/handler/NAME/NAME.go", "adapter", "NAME", "Handler", "HTTP"},
	{"grpc-server", "internal/interfaces/grpc/service/NAME.go", "adapter", "service", "TITLEService", "gRPC"},
	{"websocket", "internal/interfaces/websocket/NAME/handler.go", "adapter", "NAME", "Handler", "WebSocket"},
	{"mq", "internal/application/NAME/event/handler/handler.go", "adapter", "handler", "Handler", "event"},
}

// The original flat layout shares each protocol package and the di package across modules.
var flatModuleLayout = []moduleSource{
	{"", "internal/domain/NAME/NAME.go", "model", "NAME", "", ""},
	{"", "internal/domain/NAME/domain_service.go", "domain", "NAME", "TITLEDomainService", ""},
	{"", "internal/application/NAME/service.go", "application", "NAME", "TITLEApplicationService", ""},
	{"", "internal/application/NAME/command.go", "dto", "NAME", "TITLECommand", "application input"},
	{"", "internal/application/NAME/response.go", "dto", "NAME", "TITLEResponse", "application output"},
	{"", "internal/di/NAME_module.go", "providers", "di", "", ""},
	{"http", "internal/interfaces/http/NAME_request.go", "dto", "http", "TITLERequest", "HTTP input"},
	{"http", "internal/interfaces/http/NAME_response.go", "dto", "http", "TITLEResponse", "HTTP output"},
	{"http", "internal/interfaces/http/NAME.go", "adapter", "http", "TITLEHandler", "HTTP"},
	{"grpc-server", "internal/interfaces/grpc/NAME.go", "adapter", "grpc", "TITLEService", "gRPC"},
	{"websocket", "internal/interfaces/websocket/NAME.go", "adapter", "websocket", "TITLEHandler", "WebSocket"},
	{"mq", "internal/interfaces/event/NAME.go", "adapter", "event", "TITLEHandler", "event"},
}

// Select using the verified manifest, even when the local Hello example was removed.
func lockedModuleLayout(pack *Pack) ([]moduleSource, error) {
	for _, f := range pack.Files {
		switch f.Target {
		case "internal/application/hello/service/hello.go":
			return appModuleLayout, nil
		case "internal/application/hello/service.go":
			return flatModuleLayout, nil
		}
	}
	return nil, fmt.Errorf("template %s: unsupported business module layout", pack.Version)
}

type moduleProvider struct{ Alias, Import, Type string }

type moduleTemplateData struct {
	Name, Title, Package, Type, Boundary string
	DomainPath, ApplicationPath          string
	Providers                            []moduleProvider
}

// Reserve module directories and individual files in shared packages, including inactive protocols.
func modulePaths(layout []moduleSource, name string) []string {
	// Earlier CLI versions placed MQ handlers here, even in app-layout projects.
	paths := map[string]bool{"internal/interfaces/event/" + name: true}
	for _, src := range layout {
		target := src.path
		if prefix, _, ok := strings.Cut(target, "/NAME/"); ok {
			target = prefix + "/NAME"
		}
		paths[strings.ReplaceAll(target, "NAME", name)] = true
	}
	return slices.Sorted(maps.Keys(paths))
}

func moduleAvailable(root *os.Root, paths []string) error {
	for _, path := range paths {
		if _, err := root.Lstat(path); err == nil {
			return locale.Errorf("module conflicts with existing %s", "业务模块与已有路径 %s 冲突", path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// PlanModule previews the complete, add-only business scaffold in a goairix project.
func PlanModule(ctx context.Context, root, name string) (ChangeSet, error) {
	if len(name) > 100 || !businessName.MatchString(name) || token.Lookup(name).IsKeyword() || module.CheckFilePath(name) != nil {
		return ChangeSet{}, locale.Errorf("invalid module name %q: use a lowercase Go package name", "模块名 %q 无效，请使用小写 Go 包名", name)
	}
	switch name {
	case "main", "init", "internal", "vendor", "testdata", "shared", "secrets", "uploads":
		return ChangeSet{}, locale.Errorf("reserved module name %q", "%q 是保留的模块名", name)
	}
	c, dir, err := openPlan(root)
	if err != nil {
		return c, err
	}
	defer func() { _ = dir.Close() }()
	c.inputs, err = snapshot(ctx, dir, nil, c.files)
	if err != nil {
		return c, err
	}
	p, err := ReadProject(dir)
	if err != nil {
		return c, err
	}
	pack, err := ResolvePack(ctx, p.Template)
	if err != nil {
		return c, err
	}
	if p.Components, err = pack.Catalog.Resolve(p.Components, nil); err != nil {
		return c, err
	}
	layout, err := lockedModuleLayout(pack)
	if err != nil {
		return c, err
	}
	c.modulePaths = modulePaths(layout, name)
	if err := moduleAvailable(dir, c.modulePaths); err != nil {
		return c, err
	}
	data := moduleTemplateData{Name: name, Title: strings.ToUpper(name[:1]) + name[1:]}
	replacer := strings.NewReplacer("NAME", name, "TITLE", data.Title)
	var sources []moduleSource
	for _, src := range layout {
		if src.component != "" && !p.Has(src.component) {
			continue
		}
		src.path = replacer.Replace(src.path)
		src.pkg = replacer.Replace(src.pkg)
		src.typ = replacer.Replace(src.typ)
		sources = append(sources, src)
		// Derive Wire and service imports from the same paths as the generated files.
		importPath := path.Join(p.Module, path.Dir(src.path))
		alias := src.template
		switch src.template {
		case "domain":
			data.DomainPath = importPath
		case "application":
			data.ApplicationPath = importPath
		case "adapter":
			alias = strings.TrimSuffix(src.component, "-server")
		default:
			continue
		}
		data.Providers = append(data.Providers, moduleProvider{alias, importPath, src.typ})
	}

	for _, src := range sources {
		// readState also verifies each parent is a real directory, not a link.
		before, err := readState(dir, src.path)
		if err != nil {
			return c, err
		}
		if before.Present {
			return c, locale.Errorf("%s already exists", "%s 已存在", src.path)
		}
		data.Package, data.Type, data.Boundary = src.pkg, src.typ, src.boundary
		var buf bytes.Buffer
		if err := moduleSources.ExecuteTemplate(&buf, src.template+".tmpl", data); err != nil {
			return c, err
		}
		formatted, err := format.Source(buf.Bytes())
		if err != nil {
			return c, fmt.Errorf("%s: %w", src.path, err)
		}
		c.files[src.path] = replacement{Path: src.path, After: fileState{Present: true, Mode: 0644, Data: formatted}}
	}
	// Automatically wire the new module's provider set into internal/di/module.go when present.
	const diModulePath = "internal/di/module.go"
	if before, err := readState(dir, diModulePath); err == nil && before.Present {
		pkgAlias := "modules"
		if len(layout) > 0 && layout[0].path == flatModuleLayout[0].path {
			pkgAlias = ""
		}
		updated, changed, err := injectModuleSet(before.Data, pkgAlias, data.Title+"ModuleSet")
		if err != nil {
			return c, fmt.Errorf("%s: %w", diModulePath, err)
		}
		if changed {
			c.files[diModulePath] = replacement{
				Path:   diModulePath,
				Before: before,
				After:  fileState{Present: true, Mode: before.Mode, Data: updated},
			}
		}
	}
	return c, nil
}
