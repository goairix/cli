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
	"os"
	"regexp"
	"strings"
	"text/template"

	"golang.org/x/mod/module"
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

// moduleLayout mirrors app's DDD packages. A client-only gRPC selection has no server adapter.
var moduleLayout = []moduleSource{
	{path: "internal/domain/NAME/model/NAME.go", template: "model"},
	{path: "internal/domain/NAME/service/NAME.go", template: "domain"},
	{path: "internal/application/NAME/service/NAME.go", template: "application"},
	{path: "internal/application/NAME/dto/command/NAME.go", template: "dto", pkg: "command", typ: "TITLECommand", boundary: "application input"},
	{path: "internal/application/NAME/dto/response/NAME.go", template: "dto", pkg: "response", typ: "TITLEResponse", boundary: "application output"},
	{path: "internal/di/modules/NAME.go", template: "providers"},
	{"http", "internal/interfaces/http/dto/request/NAME/NAME.go", "dto", "NAME", "TITLERequest", "HTTP input"},
	{"http", "internal/interfaces/http/dto/response/NAME/NAME.go", "dto", "NAME", "TITLEResponse", "HTTP output"},
	{"http", "internal/interfaces/http/handler/NAME/NAME.go", "adapter", "NAME", "Handler", "HTTP"},
	{"grpc-server", "internal/interfaces/grpc/service/NAME.go", "adapter", "service", "TITLEService", "gRPC"},
	{"websocket", "internal/interfaces/websocket/NAME/handler.go", "adapter", "NAME", "Handler", "WebSocket"},
	{"mq", "internal/interfaces/event/NAME/handler.go", "adapter", "NAME", "Handler", "event"},
}

// Refuse an existing module even if its owner removed or renamed every scaffold file.
func moduleAvailable(root *os.Root, name string) error {
	for _, prefix := range []string{
		"internal/domain/", "internal/application/", "internal/interfaces/http/handler/",
		"internal/interfaces/http/dto/request/", "internal/interfaces/http/dto/response/",
		"internal/interfaces/websocket/", "internal/interfaces/event/",
		"internal/di/modules/", "internal/interfaces/grpc/service/",
	} {
		path := prefix + name
		if prefix == "internal/di/modules/" || prefix == "internal/interfaces/grpc/service/" {
			path += ".go"
		}
		if _, err := root.Lstat(path); err == nil {
			return fmt.Errorf("module %q conflicts with existing %s", name, path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// PlanModule previews the complete, add-only business scaffold in a goairix project.
func PlanModule(ctx context.Context, root, name string) (ChangeSet, error) {
	if len(name) > 100 || !businessName.MatchString(name) || token.Lookup(name).IsKeyword() || module.CheckFilePath(name) != nil {
		return ChangeSet{}, fmt.Errorf("invalid module name %q: use a lowercase Go package name", name)
	}
	switch name {
	case "main", "init", "internal", "vendor", "testdata", "shared", "secrets", "uploads":
		return ChangeSet{}, fmt.Errorf("reserved module name %q", name)
	}
	c, dir, err := openPlan(root)
	if err != nil {
		return c, err
	}
	defer func() { _ = dir.Close() }()
	c.inputs, err = snapshot(ctx, dir, nil)
	if err != nil {
		return c, err
	}
	p, err := readProject(dir)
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
	if err := moduleAvailable(dir, name); err != nil {
		return c, err
	}

	title := strings.ToUpper(name[:1]) + name[1:]
	replacer := strings.NewReplacer("NAME", name, "TITLE", title)
	for _, src := range moduleLayout {
		if src.component != "" && !p.Has(src.component) {
			continue
		}
		path := replacer.Replace(src.path)
		// readState also verifies each parent is a real directory, not a link.
		before, err := readState(dir, path)
		if err != nil {
			return c, err
		}
		if before.Present {
			return c, fmt.Errorf("%s already exists", path)
		}
		data := struct {
			Project
			Name, Title, Package, Type, Boundary string
		}{p, name, title, replacer.Replace(src.pkg), replacer.Replace(src.typ), src.boundary}
		var buf bytes.Buffer
		if err := moduleSources.ExecuteTemplate(&buf, src.template+".tmpl", data); err != nil {
			return c, err
		}
		formatted, err := format.Source(buf.Bytes())
		if err != nil {
			return c, fmt.Errorf("%s: %w", path, err)
		}
		c.files[path] = replacement{Path: path, After: fileState{Present: true, Mode: 0644, Data: formatted}}
	}
	c.moduleName = name
	return c, nil
}
