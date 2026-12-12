package scaffold

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"strings"
)

// injectModuleSet inserts setName (e.g. "UserModuleSet") into `var ModulesSet = wire.NewSet(...)`
// inside internal/di/module.go using Go AST inspection.
// Returns (updatedSource, changed, err). If the file does not use the standard ModulesSet pattern,
// changed is false and err is nil so callers can gracefully fall back to manual wiring.
func injectModuleSet(src []byte, pkgAlias, setName string) ([]byte, bool, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "internal/di/module.go", src, parser.ParseComments)
	if err != nil {
		return nil, false, nil
	}
	var targetCall *ast.CallExpr
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, ident := range vs.Names {
				if ident.Name != "ModulesSet" || i >= len(vs.Values) {
					continue
				}
				call, ok := vs.Values[i].(*ast.CallExpr)
				if !ok {
					continue
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					continue
				}
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "wire" && sel.Sel.Name == "NewSet" {
					targetCall = call
				}
			}
		}
	}
	if targetCall == nil {
		return nil, false, nil
	}
	for _, arg := range targetCall.Args {
		switch expr := arg.(type) {
		case *ast.SelectorExpr:
			if x, ok := expr.X.(*ast.Ident); ok && x.Name == pkgAlias && expr.Sel.Name == setName {
				return src, false, nil
			}
		case *ast.Ident:
			if pkgAlias == "" && expr.Name == setName {
				return src, false, nil
			}
		}
	}

	// Insert before the closing ')' of wire.NewSet(...) to preserve all existing comments and formatting.
	rparenOffset := fset.Position(targetCall.Rparen).Offset
	if rparenOffset <= 0 || rparenOffset > len(src) {
		return nil, false, nil
	}
	entry := setName
	if pkgAlias != "" {
		entry = pkgAlias + "." + setName
	}
	before := src[:rparenOffset]
	after := src[rparenOffset:]

	var buf bytes.Buffer
	trimmedBefore := bytes.TrimRight(before, " \t")
	buf.Write(before)
	if len(targetCall.Args) == 0 {
		if !bytes.HasSuffix(trimmedBefore, []byte("\n")) {
			buf.WriteString("\n\t" + entry + ",\n")
		} else {
			buf.WriteString("\t" + entry + ",\n")
		}
	} else {
		// Check whether the previous argument already has a trailing comma.
		lastArgEnd := fset.Position(targetCall.Args[len(targetCall.Args)-1].End()).Offset
		between := string(src[lastArgEnd:rparenOffset])
		if !strings.Contains(between, ",") {
			buf.Reset()
			buf.Write(src[:lastArgEnd])
			buf.WriteString(",")
			buf.Write(src[lastArgEnd:rparenOffset])
		}
		if !strings.HasSuffix(buf.String(), "\n") {
			buf.WriteString("\n")
		}
		buf.WriteString("\t" + entry + ",\n")
	}
	buf.Write(after)

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, false, err
	}
	return formatted, true, nil
}
