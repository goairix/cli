package scaffold

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

const (
	rpcModulePath         = "github.com/goairix/rpc"
	legacyRPCMetadataPath = "github.com/goairix/rpc/metadata"
	v1RPCNamingPath       = "github.com/goairix/rpc/naming"
)

func goModRPCMajor(data []byte) string {
	f, err := modfile.ParseLax("go.mod", data, nil)
	if err != nil {
		return ""
	}
	for _, r := range f.Require {
		if r.Mod.Path == rpcModulePath && semver.IsValid(r.Mod.Version) {
			return semver.Major(r.Mod.Version)
		}
	}
	return ""
}

func targetUsesRPCV1(goMod []byte) bool {
	major := goModRPCMajor(goMod)
	return major != "" && major != "v0"
}

func projectUsesLegacyRPCMetadata(dir *os.Root, pack *Pack) bool {
	if state, err := readState(dir, "go.mod"); err == nil && state.Present {
		if major := goModRPCMajor(state.Data); major != "" {
			return major == "v0"
		}
	}
	if pack != nil {
		if comp, ok := pack.Catalog.Components["grpc-server"]; ok {
			if ver := comp.Modules[rpcModulePath]; semver.IsValid(ver) {
				return semver.Major(ver) == "v0"
			}
		}
	}
	return false
}

// listGRPCServiceFiles returns relative paths of all .go files (including tests) under
// internal/interfaces/grpc/service so legacy rpc/metadata imports in both service adapters
// and custom unit tests are migrated or surfaced before build/test validation.
func listGRPCServiceFiles(dir *os.Root) ([]string, error) {
	const baseDir = "internal/interfaces/grpc/service"
	entries, err := fs.ReadDir(dir.FS(), baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		out = append(out, path.Join(baseDir, name))
	}
	slices.Sort(out)
	return out, nil
}

// chooseNamingIdent picks a non-colliding package identifier for github.com/goairix/rpc/naming.
// If the file already imports another package or declares an identifier named "naming", it falls
// back to an explicit alias such as "rpcnaming".
func chooseNamingIdent(file *ast.File, metaImport *ast.ImportSpec, hasNamingImport bool, existingNamingIdent string) (ident string, needAlias bool) {
	if hasNamingImport {
		return existingNamingIdent, false
	}
	used := map[string]bool{}
	for _, imp := range file.Imports {
		if imp == metaImport {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name != "_" && imp.Name.Name != "." {
				used[imp.Name.Name] = true
			}
			continue
		}
		if p, err := strconv.Unquote(imp.Path.Value); err == nil {
			used[path.Base(p)] = true
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Field:
			for _, name := range x.Names {
				used[name.Name] = true
			}
		case *ast.ValueSpec:
			for _, name := range x.Names {
				used[name.Name] = true
			}
		case *ast.TypeSpec:
			used[x.Name.Name] = true
		case *ast.FuncDecl:
			used[x.Name.Name] = true
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE {
				for _, lhs := range x.Lhs {
					if id, ok := lhs.(*ast.Ident); ok {
						used[id.Name] = true
					}
				}
			}
		}
		return true
	})
	if !used["naming"] {
		return "naming", false
	}
	if !used["rpcnaming"] {
		return "rpcnaming", true
	}
	for i := 1; ; i++ {
		cand := fmt.Sprintf("rpcnaming%d", i)
		if !used[cand] {
			return cand, true
		}
	}
}

func formatNamingImportSpec(ident string, needAlias bool) string {
	if needAlias {
		return ident + " " + strconv.Quote(v1RPCNamingPath)
	}
	return strconv.Quote(v1RPCNamingPath)
}

// hasLeadingCommaToken reports whether the first non-comment Go token in slice is ','.
func hasLeadingCommaToken(slice []byte) bool {
	var s scanner.Scanner
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(slice))
	s.Init(file, slice, nil, 0)
	for {
		_, tok, _ := s.Scan()
		switch tok {
		case token.COMMA:
			return true
		case token.SEMICOLON:
			// Ignore auto-inserted semicolons caused by newlines before checking further tokens.
			continue
		default:
			return false
		}
	}
}

func isRemovedLegacyMetadataSymbol(name string) bool {
	switch name {
	case "ServiceRegisterMetadata", "UnimplementedServiceRegister", "DefaultVersion":
		return true
	default:
		return false
	}
}

// migrateLegacyGRPCServiceAdapter rewrites a user/module-generated gRPC service adapter
// from github.com/goairix/rpc/metadata (v0.x) to github.com/goairix/rpc/naming (v1.x).
// It preserves all custom fields, comments, and RPC methods. If the file uses metadata
// APIs that cannot be migrated mechanically (such as reading .AppName from metadata),
// it leaves the source untouched and returns descriptive unresolved reasons.
func migrateLegacyGRPCServiceAdapter(filePath string, src []byte) ([]byte, bool, []string) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filePath, src, parser.ParseComments)
	if err != nil {
		return src, false, nil
	}

	var metaImport *ast.ImportSpec
	var metaImportDecl *ast.GenDecl
	metaIdent := "metadata"
	existingNamingIdent := "naming"
	hasNamingImport := false

	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.IMPORT {
			continue
		}
		for _, spec := range gen.Specs {
			imp, ok := spec.(*ast.ImportSpec)
			if !ok {
				continue
			}
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			switch p {
			case legacyRPCMetadataPath:
				metaImport = imp
				metaImportDecl = gen
				if imp.Name != nil {
					if imp.Name.Name == "_" || imp.Name.Name == "." {
						return src, false, []string{"unsupported blank or dot import of " + legacyRPCMetadataPath}
					}
					metaIdent = imp.Name.Name
				}
			case v1RPCNamingPath:
				hasNamingImport = true
				if imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
					existingNamingIdent = imp.Name.Name
				}
			}
		}
	}
	if metaImport == nil {
		return src, false, nil
	}

	namingIdent, needNamingAlias := chooseNamingIdent(file, metaImport, hasNamingImport, existingNamingIdent)
	offset := func(pos token.Pos) int { return fset.Position(pos).Offset }

	// Track struct fields and local/param identifiers typed as metadata.ServiceRegisterMetadata
	// (including copies such as `m := s.meta`) so we can detect unsupported reads like `.AppName`.
	metaTypedNames := map[string]bool{}
	isMetaSelector := func(expr ast.Expr, sel string) bool {
		s, ok := expr.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		id, ok := s.X.(*ast.Ident)
		return ok && id.Name == metaIdent && s.Sel.Name == sel
	}

	// Pass 1: collect explicitly typed fields and var/const declarations.
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Field:
			if isMetaSelector(x.Type, "ServiceRegisterMetadata") {
				for _, name := range x.Names {
					metaTypedNames[name.Name] = true
				}
			}
		case *ast.ValueSpec:
			if isMetaSelector(x.Type, "ServiceRegisterMetadata") {
				for _, name := range x.Names {
					metaTypedNames[name.Name] = true
				}
			}
		}
		return true
	})
	// Pass 2: propagate through assignments (composite literals, RegisterMetadata(), and copies like m := s.meta).
	for changed := true; changed; {
		changed = false
		ast.Inspect(file, func(n ast.Node) bool {
			x, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for i, rhs := range x.Rhs {
				if i >= len(x.Lhs) {
					continue
				}
				id, ok := x.Lhs[i].(*ast.Ident)
				if !ok || metaTypedNames[id.Name] {
					continue
				}
				switch r := rhs.(type) {
				case *ast.CompositeLit:
					if isMetaSelector(r.Type, "ServiceRegisterMetadata") {
						metaTypedNames[id.Name] = true
						changed = true
					}
				case *ast.CallExpr:
					if sel, ok := r.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "RegisterMetadata" {
						metaTypedNames[id.Name] = true
						changed = true
					}
				case *ast.Ident:
					if metaTypedNames[r.Name] {
						metaTypedNames[id.Name] = true
						changed = true
					}
				case *ast.SelectorExpr:
					if metaTypedNames[r.Sel.Name] {
						metaTypedNames[id.Name] = true
						changed = true
					}
				}
			}
			return true
		})
	}

	var unresolved []string
	var edits []goEdit

	// 1. Replace or drop the legacy metadata import.
	if hasNamingImport {
		startPos, endPos := metaImport.Pos(), metaImport.End()
		if metaImportDecl != nil && !metaImportDecl.Lparen.IsValid() {
			startPos, endPos = metaImportDecl.Pos(), metaImportDecl.End()
		}
		start, end := lineSpan(src, offset(startPos), offset(endPos))
		edits = append(edits, goEdit{start: start, end: end, text: ""})
	} else {
		edits = append(edits, goEdit{
			start: offset(metaImport.Pos()),
			end:   offset(metaImport.End()),
			text:  formatNamingImportSpec(namingIdent, needNamingAlias),
		})
	}

	// Track composite literal types we rewrite directly so we don't double-edit them.
	handledExprs := map[ast.Node]bool{}

	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil || handledExprs[n] {
			return false
		}
		switch x := n.(type) {
		case *ast.StructType:
			for _, field := range x.Fields.List {
				if len(field.Names) == 0 && isMetaSelector(field.Type, "UnimplementedServiceRegister") {
					handledExprs[field.Type] = true
					start, end := structFieldSpan(src, offset(field.Pos()), offset(field.End()))
					edits = append(edits, goEdit{start: start, end: end, text: ""})
				}
			}
		case *ast.CompositeLit:
			if !isMetaSelector(x.Type, "ServiceRegisterMetadata") {
				return true
			}
			handledExprs[x.Type] = true
			edits = append(edits, goEdit{
				start: offset(x.Type.Pos()),
				end:   offset(x.Type.End()),
				text:  namingIdent + ".Instance",
			})
			hasWeight := false
			keyed := true
			var keptElts []ast.Expr
			for _, elt := range x.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					keyed = false
					keptElts = append(keptElts, elt)
					continue
				}
				keyIdent, ok := kv.Key.(*ast.Ident)
				if !ok {
					keptElts = append(keptElts, elt)
					continue
				}
				switch keyIdent.Name {
				case "AppName":
					start, end := entrySpan(src, offset(kv.Pos()), offset(kv.End()))
					edits = append(edits, goEdit{start: start, end: end, text: ""})
				case "Weight":
					hasWeight = true
					keptElts = append(keptElts, elt)
				default:
					keptElts = append(keptElts, elt)
				}
			}
			if !keyed && len(x.Elts) > 0 {
				unresolved = append(unresolved, "unkeyed ServiceRegisterMetadata composite literal")
				return true
			}
			if !hasWeight && len(x.Elts) > 0 {
				rbrace := offset(x.Rbrace)
				insertText := fmt.Sprintf("\tWeight: %s.DefaultWeight,\n", namingIdent)
				if len(keptElts) > 0 {
					lastKept := keptElts[len(keptElts)-1]
					if !hasLeadingCommaToken(src[offset(lastKept.End()):rbrace]) {
						insertText = ",\n" + insertText
					}
				}
				edits = append(edits, goEdit{start: rbrace, end: rbrace, text: insertText})
			}
		case *ast.SelectorExpr:
			if x.Sel.Name == "AppName" {
				switch base := x.X.(type) {
				case *ast.Ident:
					if metaTypedNames[base.Name] {
						unresolved = append(unresolved, fmt.Sprintf("uses removed field %s.AppName", base.Name))
					}
				case *ast.SelectorExpr:
					if metaTypedNames[base.Sel.Name] {
						unresolved = append(unresolved, fmt.Sprintf("uses removed field %s.AppName", exprText(base)))
					}
				case *ast.CallExpr:
					if sel, ok := base.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "RegisterMetadata" {
						unresolved = append(unresolved, "uses removed field RegisterMetadata().AppName")
					}
				}
				return true
			}
			id, ok := x.X.(*ast.Ident)
			if !ok || id.Name != metaIdent {
				return true
			}
			switch x.Sel.Name {
			case "ServiceRegisterMetadata":
				edits = append(edits, goEdit{
					start: offset(x.Pos()),
					end:   offset(x.End()),
					text:  namingIdent + ".Instance",
				})
			case "DefaultVersion":
				edits = append(edits, goEdit{
					start: offset(x.Pos()),
					end:   offset(x.End()),
					text:  `"v1.0.0"`,
				})
			case "DefaultWeight":
				edits = append(edits, goEdit{
					start: offset(x.Pos()),
					end:   offset(x.End()),
					text:  namingIdent + ".DefaultWeight",
				})
			default:
				unresolved = append(unresolved, fmt.Sprintf("unsupported %s.%s reference", metaIdent, x.Sel.Name))
			}
		}
		return true
	})

	if len(unresolved) > 0 {
		slices.Sort(unresolved)
		unresolved = slices.Compact(unresolved)
		return src, false, unresolved
	}

	edited := editGo(string(src), edits)
	formatted, err := format.Source([]byte(edited))
	if err != nil {
		return src, false, []string{"migrated source failed formatting: " + err.Error()}
	}

	// Verify the migrated AST cleanly parses with no remaining legacy metadata references.
	checkFset := token.NewFileSet()
	checkFile, err := parser.ParseFile(checkFset, filePath, formatted, parser.ParseComments)
	if err != nil {
		return src, false, []string{"migrated source failed parsing: " + err.Error()}
	}
	for _, imp := range checkFile.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err == nil && p == legacyRPCMetadataPath {
			return src, false, []string{"legacy metadata import remained after migration"}
		}
	}
	var leftover string
	ast.Inspect(checkFile, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if (metaIdent != namingIdent && id.Name == metaIdent) ||
			(id.Name == namingIdent && isRemovedLegacyMetadataSymbol(sel.Sel.Name)) {
			leftover = fmt.Sprintf("%s.%s", id.Name, sel.Sel.Name)
			return false
		}
		return true
	})
	if leftover != "" {
		return src, false, []string{"remaining legacy reference " + leftover}
	}

	if bytes.Equal(formatted, src) {
		return src, false, nil
	}
	return formatted, true, nil
}

// migrateLegacyGRPCRegistry upgrades a customized internal/interfaces/grpc/grpc.go
// whose ServiceRegistry.Bind still uses v0.x rpc.LocalServer / srv.Bind / metadata.ServiceRegisterMetadata
// into v1.x rpc.Server / rpc.RegisterService / naming.Instance while preserving all user-registered services.
func migrateLegacyGRPCRegistry(local []byte) ([]byte, bool) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "internal/interfaces/grpc/grpc.go", local, parser.ParseComments)
	if err != nil {
		return nil, false
	}

	var metaImport *ast.ImportSpec
	var metaImportDecl *ast.GenDecl
	metaIdent := "metadata"
	existingNamingIdent := "naming"
	hasNamingImport := false
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.IMPORT {
			continue
		}
		for _, spec := range gen.Specs {
			imp, ok := spec.(*ast.ImportSpec)
			if !ok {
				continue
			}
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			switch p {
			case legacyRPCMetadataPath:
				metaImport = imp
				metaImportDecl = gen
				if imp.Name != nil {
					if imp.Name.Name == "_" || imp.Name.Name == "." {
						return nil, false
					}
					metaIdent = imp.Name.Name
				}
			case v1RPCNamingPath:
				hasNamingImport = true
				if imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
					existingNamingIdent = imp.Name.Name
				}
			}
		}
	}
	if metaImport == nil {
		return nil, false
	}
	namingIdent, needNamingAlias := chooseNamingIdent(file, metaImport, hasNamingImport, existingNamingIdent)

	var bindFn *ast.FuncDecl
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Bind" || fn.Recv == nil || len(fn.Recv.List) != 1 {
			continue
		}
		if exprText(fn.Recv.List[0].Type) == "*ServiceRegistry" {
			bindFn = fn
			break
		}
	}
	if bindFn == nil || bindFn.Body == nil || bindFn.Type.Params == nil || len(bindFn.Type.Params.List) != 1 {
		return nil, false
	}
	srvParam := bindFn.Type.Params.List[0]
	if len(srvParam.Names) != 1 || exprText(srvParam.Type) != "rpc.LocalServer" {
		return nil, false
	}
	srvName := srvParam.Names[0].Name

	if bindFn.Type.Results == nil || len(bindFn.Type.Results.List) != 2 {
		return nil, false
	}
	wantRetSlice := "[]" + metaIdent + ".ServiceRegisterMetadata"
	if exprText(bindFn.Type.Results.List[0].Type) != wantRetSlice || exprText(bindFn.Type.Results.List[1].Type) != "error" {
		return nil, false
	}

	// Collect service receiver expressions that expose RegisterMetadata() in return statements.
	metaServices := map[string]bool{}
	ast.Inspect(bindFn.Body, func(n ast.Node) bool {
		ret, ok := n.(*ast.ReturnStmt)
		if !ok || len(ret.Results) == 0 {
			return true
		}
		comp, ok := ret.Results[0].(*ast.CompositeLit)
		if !ok || exprText(comp.Type) != wantRetSlice {
			return true
		}
		for _, elt := range comp.Elts {
			call, ok := elt.(*ast.CallExpr)
			if !ok || len(call.Args) != 0 {
				continue
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if ok && sel.Sel.Name == "RegisterMetadata" {
				metaServices[exprText(sel.X)] = true
			}
		}
		return true
	})

	offset := func(pos token.Pos) int { return fset.Position(pos).Offset }
	var edits []goEdit

	if hasNamingImport {
		startPos, endPos := metaImport.Pos(), metaImport.End()
		if metaImportDecl != nil && !metaImportDecl.Lparen.IsValid() {
			startPos, endPos = metaImportDecl.Pos(), metaImportDecl.End()
		}
		start, end := lineSpan(local, offset(startPos), offset(endPos))
		edits = append(edits, goEdit{start: start, end: end, text: ""})
	} else {
		edits = append(edits, goEdit{
			start: offset(metaImport.Pos()),
			end:   offset(metaImport.End()),
			text:  formatNamingImportSpec(namingIdent, needNamingAlias),
		})
	}

	edits = append(edits,
		goEdit{
			start: offset(srvParam.Type.Pos()),
			end:   offset(srvParam.Type.End()),
			text:  "rpc.Server",
		},
		goEdit{
			start: offset(bindFn.Type.Results.List[0].Type.Pos()),
			end:   offset(bindFn.Type.Results.List[0].Type.End()),
			text:  "[]" + namingIdent + ".Instance",
		},
	)

	attachedMeta := map[string]bool{}
	matchBindCall := func(expr ast.Expr) (implExpr, regFnExpr ast.Expr, ok bool) {
		call, ok := expr.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return nil, nil, false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Bind" {
			return nil, nil, false
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || id.Name != srvName {
			return nil, nil, false
		}
		return call.Args[0], call.Args[1], true
	}

	for _, stmt := range bindFn.Body.List {
		switch x := stmt.(type) {
		case *ast.IfStmt:
			if x.Else != nil {
				continue
			}
			assign, ok := x.Init.(*ast.AssignStmt)
			if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
				continue
			}
			implExpr, regFnExpr, ok := matchBindCall(assign.Rhs[0])
			if !ok {
				continue
			}
			implStr := exprText(implExpr)
			regFnStr := exprText(regFnExpr)
			isMetadataSvc := strings.HasSuffix(regFnStr, ".RegisterMetadataServiceServer") || regFnStr == "RegisterMetadataServiceServer"
			errVar := exprText(assign.Lhs[0])
			condStr := string(local[offset(x.Cond.Pos()):offset(x.Cond.End())])
			bodyStr := string(local[offset(x.Body.Pos()):offset(x.Body.End())])

			var replacement string
			if metaServices[implStr] && !isMetadataSvc && !attachedMeta[implStr] {
				attachedMeta[implStr] = true
				metaVar := "meta"
				if implStr == "meta" {
					metaVar = "svcMeta"
				}
				replacement = fmt.Sprintf(`{
	%s := %s.RegisterMetadata()
	if %s %s rpc.RegisterService(
		%s,
		%s,
		%s,
		rpc.WithServiceName(%s.ServiceName),
		rpc.WithServiceVersion(%s.Version),
		rpc.WithServiceEnv(%s.Env),
		rpc.WithServiceWeight(%s.Weight),
		rpc.WithServiceTags(%s.Tags...),
		rpc.WithServiceMetadata(%s.Metadata),
	); %s %s
}`, metaVar, implStr, errVar, assign.Tok.String(), srvName, regFnStr, implStr, metaVar, metaVar, metaVar, metaVar, metaVar, metaVar, condStr, bodyStr)
			} else {
				replacement = fmt.Sprintf(`if %s %s rpc.RegisterService(
	%s,
	%s,
	%s,
); %s %s`, errVar, assign.Tok.String(), srvName, regFnStr, implStr, condStr, bodyStr)
			}
			edits = append(edits, goEdit{
				start: offset(x.Pos()),
				end:   offset(x.End()),
				text:  replacement,
			})
		case *ast.ReturnStmt:
			if len(x.Results) > 0 {
				if comp, ok := x.Results[0].(*ast.CompositeLit); ok && exprText(comp.Type) == wantRetSlice {
					edits = append(edits, goEdit{
						start: offset(comp.Type.Pos()),
						end:   offset(comp.Type.End()),
						text:  "[]" + namingIdent + ".Instance",
					})
				}
			}
		}
	}

	edited := editGo(string(local), edits)
	formatted, err := format.Source([]byte(edited))
	if err != nil {
		return nil, false
	}

	// Verify the migrated file has no leftover v0.x rpc/metadata or rpc.LocalServer / srv.Bind calls.
	checkFset := token.NewFileSet()
	checkFile, err := parser.ParseFile(checkFset, "internal/interfaces/grpc/grpc.go", formatted, parser.ParseComments)
	if err != nil {
		return nil, false
	}
	for _, imp := range checkFile.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err == nil && p == legacyRPCMetadataPath {
			return nil, false
		}
	}
	clean := true
	ast.Inspect(checkFile, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if (metaIdent != namingIdent && id.Name == metaIdent) ||
			(id.Name == namingIdent && isRemovedLegacyMetadataSymbol(sel.Sel.Name)) ||
			(id.Name == "rpc" && sel.Sel.Name == "LocalServer") ||
			(id.Name == srvName && sel.Sel.Name == "Bind") {
			clean = false
			return false
		}
		return true
	})
	if !clean {
		return nil, false
	}
	return formatted, true
}

// mergeMigrationGoPreservingCustomSeed resolves a conflict on internal/infrastructure/migration/migration.go
// when the template wraps Seed() in withMigrationLock while the user customized Seed() (for example after
// replacing the hello sample entity). It preserves the user's Seed() while still applying all other template
// upgrades (withMigrationLock, migrationLockName, Migrate lock wrapping, and imports).
func mergeMigrationGoPreservingCustomSeed(base, local, target []byte) ([]byte, bool) {
	// Normalize template baselines with gofmt (matching mergeContent) so whitespace-only
	// formatting differences in historical templates (such as v1.4.0's migration.go.tmpl)
	// never cause false conflicts on migrations() or Rollback().
	if formatted, err := format.Source(base); err == nil {
		base = formatted
	}
	if formatted, err := format.Source(target); err == nil {
		target = formatted
	}

	b, err := parseUnits("internal/infrastructure/migration/migration.go", base)
	if err != nil {
		return nil, false
	}
	l, err := parseUnits("internal/infrastructure/migration/migration.go", local)
	if err != nil {
		return nil, false
	}
	t, err := parseUnits("internal/infrastructure/migration/migration.go", target)
	if err != nil {
		return nil, false
	}
	bSeed, bOk := b.units["func:Seed"]
	lSeed, lOk := l.units["func:Seed"]
	tSeed, tOk := t.units["func:Seed"]
	if !bOk || !lOk || !tOk {
		return nil, false
	}
	// Only apply when the user actually customized Seed and the template introduced withMigrationLock.
	if lSeed.text == bSeed.text || bSeed.text == tSeed.text {
		return nil, false
	}
	if _, hasLock := t.units["func:withMigrationLock"]; !hasLock {
		return nil, false
	}
	// Hold target's Seed equal to base's Seed so mergeGo preserves local's custom Seed verbatim.
	patchedTarget := editGo(string(target), []goEdit{{
		start: tSeed.start,
		end:   tSeed.end,
		text:  bSeed.text,
	}})
	merged, err := mergeGo("internal/infrastructure/migration/migration.go", base, local, []byte(patchedTarget))
	if err != nil {
		return nil, false
	}
	return merged, true
}

// lineSpan expands [start, end) to cover the full line including leading indentation and trailing newline.
func lineSpan(src []byte, start, end int) (int, int) {
	s := start
	for s > 0 && (src[s-1] == ' ' || src[s-1] == '\t') {
		s--
	}
	e := end
	for e < len(src) && (src[e] == ' ' || src[e] == '\t') {
		e++
	}
	if e < len(src) && src[e] == '\n' {
		e++
	}
	return s, e
}

// structFieldSpan expands an embedded struct field span, handling both multi-line fields and
// single-line semicolon-separated fields such as `struct { metadata.UnimplementedServiceRegister; x int }`.
func structFieldSpan(src []byte, start, end int) (int, int) {
	e := end
	for e < len(src) && (src[e] == ' ' || src[e] == '\t') {
		e++
	}
	if e < len(src) && src[e] == ';' {
		e++
		return start, e
	}
	return lineSpan(src, start, end)
}

// entrySpan expands [start, end) of a struct literal key-value entry to include its trailing comma and line.
func entrySpan(src []byte, start, end int) (int, int) {
	s := start
	for s > 0 && (src[s-1] == ' ' || src[s-1] == '\t') {
		s--
	}
	e := end
	for e < len(src) && (src[e] == ' ' || src[e] == '\t') {
		e++
	}
	if e < len(src) && src[e] == ',' {
		e++
	}
	for e < len(src) && (src[e] == ' ' || src[e] == '\t') {
		e++
	}
	if e < len(src) && src[e] == '\n' {
		e++
	}
	return s, e
}
