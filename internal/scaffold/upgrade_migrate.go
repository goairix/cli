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
	legacyRPCConfigPath   = "github.com/goairix/rpc/config"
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

// listProjectGoFiles returns relative paths of all .go files (including tests) under standard
// project source roots (cmd, internal, pkg), skipping hidden/vendor/testdata directories.
func listProjectGoFiles(dir *os.Root) ([]string, error) {
	var out []string
	for _, root := range []string{"cmd", "internal", "pkg"} {
		if _, err := fs.Stat(dir.FS(), root); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		err := fs.WalkDir(dir.FS(), root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			if d.IsDir() {
				if p != root && (strings.HasPrefix(name, ".") || name == "vendor" || name == "testdata" || name == "node_modules") {
					return fs.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(name, ".go") {
				out = append(out, p)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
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

// inferGRPCServerInterfaceType derives the protoc-gen-go-grpc Server interface type from a
// Register<Name>Server function expression (e.g. "authv1.RegisterAuthServiceServer" -> "authv1.AuthServiceServer").
// Explicit type arguments are required because Go generic type inference does not widen a concrete
// *Service pointer argument to match an interface parameter in func(grpc.ServiceRegistrar, T).
func inferGRPCServerInterfaceType(regFnStr string) string {
	if pkg, fn, ok := strings.Cut(regFnStr, "."); ok {
		if iface, ok := strings.CutPrefix(fn, "Register"); ok && strings.HasSuffix(iface, "Server") {
			return pkg + "." + iface
		}
		return ""
	}
	if iface, ok := strings.CutPrefix(regFnStr, "Register"); ok && strings.HasSuffix(iface, "Server") {
		return iface
	}
	return ""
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
	if !bytes.Contains(src, []byte(legacyRPCMetadataPath)) {
		return src, false, nil
	}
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

	// Detect the common v1.4.0 hello.go-derived service pattern where a single service struct
	// initializes `AppName: <expr>` inside `metadata.ServiceRegisterMetadata{...}` in its
	// constructor and reads `<meta>.AppName` inside receiver methods (such as Metadata()).
	// When cleanly matched, lift `appName string` onto the struct (matching v1.0 hello.go).
	type appNameLift struct {
		structName    string
		structType    *ast.StructType
		ctorLit       *ast.CompositeLit
		appNameExpr   string
		hasAppNameFld bool
	}
	var lift *appNameLift
	structDefs := map[string]*ast.StructType{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			if st, ok := ts.Type.(*ast.StructType); ok {
				structDefs[ts.Name.Name] = st
			}
		}
	}
	var liftCandidates []appNameLift
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		id, ok := lit.Type.(*ast.Ident)
		if !ok {
			return true
		}
		st, ok := structDefs[id.Name]
		if !ok {
			return true
		}
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			metaLit, ok := kv.Value.(*ast.CompositeLit)
			if !ok || !isMetaSelector(metaLit.Type, "ServiceRegisterMetadata") {
				continue
			}
			for _, melt := range metaLit.Elts {
				mkv, ok := melt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if keyIdent, ok := mkv.Key.(*ast.Ident); ok && keyIdent.Name == "AppName" {
					hasField := false
					for _, f := range st.Fields.List {
						for _, fn := range f.Names {
							if fn.Name == "appName" {
								hasField = true
							}
						}
					}
					liftCandidates = append(liftCandidates, appNameLift{
						structName:    id.Name,
						structType:    st,
						ctorLit:       lit,
						appNameExpr:   string(src[offset(mkv.Value.Pos()):offset(mkv.Value.End())]),
						hasAppNameFld: hasField,
					})
				}
			}
		}
		return true
	})
	if len(liftCandidates) == 1 && !liftCandidates[0].hasAppNameFld {
		lift = &liftCandidates[0]
	}

	// Map each method receiver on the lift struct to its receiver identifier so we can safely
	// rewrite `<meta>.AppName` -> `<recv>.appName` inside methods of that struct only.
	methodRecvForRange := func(pos token.Pos) string {
		if lift == nil {
			return ""
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 || fn.Body == nil {
				continue
			}
			if pos < fn.Body.Pos() || pos > fn.Body.End() {
				continue
			}
			recv := fn.Recv.List[0]
			if len(recv.Names) != 1 || recv.Names[0].Name == "_" {
				continue
			}
			recvType := exprText(recv.Type)
			if recvType == lift.structName || recvType == "*"+lift.structName {
				return recv.Names[0].Name
			}
		}
		return ""
	}
	liftedAppName := false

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
				isMetaAppName := false
				var label string
				switch base := x.X.(type) {
				case *ast.Ident:
					if metaTypedNames[base.Name] {
						isMetaAppName = true
						label = fmt.Sprintf("uses removed field %s.AppName", base.Name)
					}
				case *ast.SelectorExpr:
					if metaTypedNames[base.Sel.Name] {
						isMetaAppName = true
						label = fmt.Sprintf("uses removed field %s.AppName", exprText(base))
					}
				case *ast.CallExpr:
					if sel, ok := base.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "RegisterMetadata" {
						isMetaAppName = true
						label = "uses removed field RegisterMetadata().AppName"
					}
				}
				if isMetaAppName {
					if recv := methodRecvForRange(x.Pos()); recv != "" {
						liftedAppName = true
						edits = append(edits, goEdit{
							start: offset(x.Pos()),
							end:   offset(x.End()),
							text:  recv + ".appName",
						})
					} else {
						unresolved = append(unresolved, label)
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

	if liftedAppName && lift != nil {
		// Insert `appName string` into the struct definition and `appName: <expr>,` into its constructor literal.
		stClose := offset(lift.structType.Fields.Closing)
		edits = append(edits, goEdit{
			start: stClose,
			end:   stClose,
			text:  "\tappName string\n",
		})
		ctorRbrace := offset(lift.ctorLit.Rbrace)
		insertInit := fmt.Sprintf("\tappName: %s,\n", lift.appNameExpr)
		if len(lift.ctorLit.Elts) > 0 {
			lastElt := lift.ctorLit.Elts[len(lift.ctorLit.Elts)-1]
			if !hasLeadingCommaToken(src[offset(lastElt.End()):ctorRbrace]) {
				insertInit = ",\n" + insertInit
			}
		}
		edits = append(edits, goEdit{
			start: ctorRbrace,
			end:   ctorRbrace,
			text:  insertInit,
		})
	}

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

// migrateLegacyRPCLocalServerFile rewrites user/test Go files that still use v0.x
// github.com/goairix/rpc/config and rpc.NewLocalServer / rpc.LocalServer to v1.x
// rpc.NewServer(opts...) and rpc.Server. If any legacy rpc/config symbol or NewLocalServer
// call cannot be converted safely, it leaves src untouched and returns unresolved reasons.
func migrateLegacyRPCLocalServerFile(filePath string, src []byte) ([]byte, bool, []string) {
	if !bytes.Contains(src, []byte(legacyRPCConfigPath)) &&
		!bytes.Contains(src, []byte("NewLocalServer")) &&
		!bytes.Contains(src, []byte("LocalServer")) {
		return src, false, nil
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filePath, src, parser.ParseComments)
	if err != nil {
		return src, false, nil
	}

	var rpcConfigImport *ast.ImportSpec
	var rpcConfigImportDecl *ast.GenDecl
	cfgIdent := "config"
	var rpcImport *ast.ImportSpec
	rpcIdent := "rpc"
	testingIdent := ""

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
			case legacyRPCConfigPath:
				rpcConfigImport = imp
				rpcConfigImportDecl = gen
				if imp.Name != nil {
					if imp.Name.Name == "_" || imp.Name.Name == "." {
						return src, false, []string{"unsupported blank or dot import of " + legacyRPCConfigPath}
					}
					cfgIdent = imp.Name.Name
				}
			case rpcModulePath:
				rpcImport = imp
				if imp.Name != nil {
					if imp.Name.Name == "_" || imp.Name.Name == "." {
						if rpcConfigImport != nil {
							return src, false, []string{"unsupported blank or dot import of " + rpcModulePath}
						}
						rpcIdent = ""
					} else {
						rpcIdent = imp.Name.Name
					}
				}
			case "testing":
				testingIdent = "testing"
				if imp.Name != nil {
					if imp.Name.Name == "_" || imp.Name.Name == "." {
						testingIdent = ""
					} else {
						testingIdent = imp.Name.Name
					}
				}
			}
		}
	}

	if rpcConfigImport == nil && rpcImport == nil {
		return src, false, nil
	}
	if rpcImport == nil && rpcConfigImport != nil {
		return src, false, []string{"imports removed package " + legacyRPCConfigPath + " without " + rpcModulePath}
	}
	if rpcIdent == "" {
		if rpcConfigImport != nil {
			return src, false, []string{"unsupported blank or dot import of " + rpcModulePath}
		}
		return src, false, nil
	}

	hasLegacyRPCRef := rpcConfigImport != nil
	if !hasLegacyRPCRef {
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == rpcIdent && (sel.Sel.Name == "NewLocalServer" || sel.Sel.Name == "LocalServer") {
				hasLegacyRPCRef = true
				return false
			}
			return true
		})
	}
	if !hasLegacyRPCRef {
		return src, false, nil
	}

	offset := func(pos token.Pos) int { return fset.Position(pos).Offset }
	var edits []goEdit
	var unresolved []string

	if rpcConfigImport != nil {
		startPos, endPos := rpcConfigImport.Pos(), rpcConfigImport.End()
		if rpcConfigImport.Comment != nil && rpcConfigImport.Comment.End() > endPos {
			endPos = rpcConfigImport.Comment.End()
		}
		if rpcConfigImportDecl != nil && len(rpcConfigImportDecl.Specs) == 1 {
			startPos, endPos = rpcConfigImportDecl.Pos(), rpcConfigImportDecl.End()
		}
		start, end := lineSpan(src, offset(startPos), offset(endPos))
		edits = append(edits, goEdit{start: start, end: end, text: ""})
	}

	type funcFrame struct {
		node      ast.Node
		fnType    *ast.FuncType
		inGoStmt  bool
		used      map[string]bool
		allocated map[string]bool
	}
	collectUsed := func(root ast.Node) map[string]bool {
		used := map[string]bool{}
		ast.Inspect(root, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				used[id.Name] = true
			}
			return true
		})
		return used
	}
	chooseErrVar := func(frame *funcFrame) string {
		if frame.used == nil {
			frame.used = collectUsed(frame.node)
		}
		if frame.allocated == nil {
			frame.allocated = map[string]bool{}
		}
		if !frame.used["srvErr"] && !frame.allocated["srvErr"] {
			frame.allocated["srvErr"] = true
			return "srvErr"
		}
		for i := 2; ; i++ {
			cand := fmt.Sprintf("srvErr%d", i)
			if !frame.used[cand] && !frame.allocated[cand] {
				frame.allocated[cand] = true
				return cand
			}
		}
	}

	var nodeStack []ast.Node
	var funcStack []*funcFrame
	handled := map[ast.Node]bool{}

	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			if len(nodeStack) > 0 {
				popped := nodeStack[len(nodeStack)-1]
				nodeStack = nodeStack[:len(nodeStack)-1]
				if len(funcStack) > 0 && funcStack[len(funcStack)-1].node == popped {
					funcStack = funcStack[:len(funcStack)-1]
				}
			}
			return false
		}

		var parent ast.Node
		if len(nodeStack) > 0 {
			parent = nodeStack[len(nodeStack)-1]
		}
		nodeStack = append(nodeStack, n)

		switch x := n.(type) {
		case *ast.FuncDecl:
			funcStack = append(funcStack, &funcFrame{node: x, fnType: x.Type})
			return true
		case *ast.FuncLit:
			inGo := false
			if len(nodeStack) >= 3 {
				if call, ok := nodeStack[len(nodeStack)-2].(*ast.CallExpr); ok && call.Fun == x {
					if _, ok := nodeStack[len(nodeStack)-3].(*ast.GoStmt); ok {
						inGo = true
					}
				}
			}
			funcStack = append(funcStack, &funcFrame{node: x, fnType: x.Type, inGoStmt: inGo})
			return true
		}

		if handled[n] {
			return false
		}

		switch x := n.(type) {
		case *ast.AssignStmt:
			if len(x.Lhs) != 1 || len(x.Rhs) != 1 || (x.Tok != token.DEFINE && x.Tok != token.ASSIGN) {
				return true
			}
			call, ok := x.Rhs[0].(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "NewLocalServer" {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok || id.Name != rpcIdent {
				return true
			}
			// Must be a standalone statement inside a block/case/comm clause so we can emit
			// an explicit error check after rpc.NewServer(...).
			switch parent.(type) {
			case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause:
			default:
				unresolved = append(unresolved, fmt.Sprintf("%s.NewLocalServer inside non-block statement", rpcIdent))
				handled[call] = true
				handled[call.Fun] = true
				return true
			}
			if len(funcStack) == 0 {
				unresolved = append(unresolved, fmt.Sprintf("%s.NewLocalServer outside function body", rpcIdent))
				handled[call] = true
				handled[call.Fun] = true
				return true
			}

			var errActionFmt string
			cur := funcStack[len(funcStack)-1]
			if tName := findTestingParam(cur.fnType, testingIdent); tName != "" {
				errActionFmt = tName + ".Fatal(%s)"
			} else if retFmt, ok := errorReturnStmtFmt(cur.fnType, rpcIdent); ok {
				errActionFmt = retFmt
			} else if _, isLit := cur.node.(*ast.FuncLit); isLit && !cur.inGoStmt {
				for i := len(funcStack) - 2; i >= 0; i-- {
					if tName := findTestingParam(funcStack[i].fnType, testingIdent); tName != "" {
						errActionFmt = tName + ".Fatal(%s)"
						break
					}
					if funcStack[i].inGoStmt {
						break
					}
				}
			}
			if errActionFmt == "" {
				unresolved = append(unresolved, fmt.Sprintf("cannot handle error returned by %s.NewServer in enclosing function", rpcIdent))
				handled[call] = true
				handled[call.Fun] = true
				return true
			}

			opts, argUnresolved := mapLegacyServerConfigArg(call.Args[0], src, offset, rpcIdent, cfgIdent, rpcConfigImport != nil, handled)
			if len(argUnresolved) > 0 {
				unresolved = append(unresolved, argUnresolved...)
				handled[call] = true
				handled[call.Fun] = true
				return true
			}
			for i, extra := range call.Args[1:] {
				argSrc := strings.TrimSpace(string(src[offset(extra.Pos()):offset(extra.End())]))
				if i == len(call.Args)-2 && call.Ellipsis.IsValid() {
					argSrc += "..."
				}
				opts = append(opts, argSrc)
			}

			lhsSrc := strings.TrimSpace(string(src[offset(x.Lhs[0].Pos()):offset(x.Lhs[0].End())]))
			errVar := chooseErrVar(cur)
			newServerCall := fmt.Sprintf("%s.NewServer(%s)", rpcIdent, strings.Join(opts, ", "))
			errAction := fmt.Sprintf(errActionFmt, errVar)

			var replacement string
			if x.Tok == token.DEFINE {
				replacement = fmt.Sprintf("%s, %s := %s\nif %s != nil {\n\t%s\n}", lhsSrc, errVar, newServerCall, errVar, errAction)
			} else {
				replacement = fmt.Sprintf("var %s error\n%s, %s = %s\nif %s != nil {\n\t%s\n}", errVar, lhsSrc, errVar, newServerCall, errVar, errAction)
			}
			handled[call] = true
			handled[call.Fun] = true
			edits = append(edits, goEdit{
				start: offset(x.Pos()),
				end:   offset(x.End()),
				text:  replacement,
			})
			return true
		case *ast.SelectorExpr:
			id, ok := x.X.(*ast.Ident)
			if !ok {
				return true
			}
			if id.Name == rpcIdent {
				switch x.Sel.Name {
				case "LocalServer":
					edits = append(edits, goEdit{
						start: offset(x.Pos()),
						end:   offset(x.End()),
						text:  rpcIdent + ".Server",
					})
				case "NewLocalServer":
					unresolved = append(unresolved, fmt.Sprintf("unsupported %s.NewLocalServer expression", rpcIdent))
				}
				return true
			}
			if rpcConfigImport != nil && id.Name == cfgIdent {
				unresolved = append(unresolved, fmt.Sprintf("unsupported %s.%s reference", cfgIdent, x.Sel.Name))
			}
		}
		return true
	})

	if len(unresolved) > 0 {
		slices.Sort(unresolved)
		unresolved = slices.Compact(unresolved)
		return src, false, unresolved
	}
	if len(edits) == 0 {
		return src, false, nil
	}

	edited := editGo(string(src), edits)
	formatted, err := format.Source([]byte(edited))
	if err != nil {
		return src, false, []string{"migrated source failed formatting: " + err.Error()}
	}

	checkFset := token.NewFileSet()
	checkFile, err := parser.ParseFile(checkFset, filePath, formatted, parser.ParseComments)
	if err != nil {
		return src, false, []string{"migrated source failed parsing: " + err.Error()}
	}
	for _, imp := range checkFile.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err == nil && p == legacyRPCConfigPath {
			return src, false, []string{"legacy rpc/config import remained after migration"}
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
		if id.Name == rpcIdent && (sel.Sel.Name == "NewLocalServer" || sel.Sel.Name == "LocalServer") {
			leftover = id.Name + "." + sel.Sel.Name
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

func findTestingParam(ft *ast.FuncType, testingIdent string) string {
	if testingIdent == "" || ft == nil || ft.Params == nil {
		return ""
	}
	for _, field := range ft.Params.List {
		switch exprText(field.Type) {
		case "*" + testingIdent + ".T", "*" + testingIdent + ".B", "*" + testingIdent + ".F", testingIdent + ".TB":
			for _, name := range field.Names {
				if name.Name != "_" {
					return name.Name
				}
			}
		}
	}
	return ""
}

func errorReturnStmtFmt(ft *ast.FuncType, rpcIdent string) (string, bool) {
	if ft == nil || ft.Results == nil || len(ft.Results.List) == 0 {
		return "", false
	}
	var resultTypes []ast.Expr
	for _, field := range ft.Results.List {
		count := len(field.Names)
		if count == 0 {
			count = 1
		}
		for range count {
			resultTypes = append(resultTypes, field.Type)
		}
	}
	if len(resultTypes) == 0 || exprText(resultTypes[len(resultTypes)-1]) != "error" {
		return "", false
	}
	if len(resultTypes) == 1 {
		return "return %s", true
	}
	zeros := make([]string, 0, len(resultTypes))
	for _, rt := range resultTypes[:len(resultTypes)-1] {
		z, ok := zeroExprForType(rt, rpcIdent)
		if !ok {
			return "", false
		}
		zeros = append(zeros, z)
	}
	zeros = append(zeros, "%s")
	return "return " + strings.Join(zeros, ", "), true
}

func zeroExprForType(t ast.Expr, rpcIdent string) (string, bool) {
	switch x := t.(type) {
	case *ast.StarExpr, *ast.MapType, *ast.ChanType, *ast.FuncType, *ast.InterfaceType:
		return "nil", true
	case *ast.ArrayType:
		if x.Len == nil {
			return "nil", true
		}
		return "", false
	default:
		switch exprText(t) {
		case rpcIdent + ".LocalServer", rpcIdent + ".Server", "error", "any":
			return "nil", true
		case "string":
			return `""`, true
		case "bool":
			return "false", true
		case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "float32", "float64":
			return "0", true
		default:
			return "", false
		}
	}
}

func mapLegacyServerConfigArg(arg ast.Expr, src []byte, offset func(token.Pos) int, rpcIdent, cfgIdent string, hasCfgImport bool, handled map[ast.Node]bool) ([]string, []string) {
	for {
		paren, ok := arg.(*ast.ParenExpr)
		if !ok {
			break
		}
		arg = paren.X
	}
	if id, ok := arg.(*ast.Ident); ok && id.Name == "nil" {
		return nil, nil
	}
	if u, ok := arg.(*ast.UnaryExpr); ok && u.Op == token.AND {
		arg = u.X
	}
	lit, ok := arg.(*ast.CompositeLit)
	if !ok || !hasCfgImport {
		return nil, []string{"unsupported NewLocalServer config argument " + exprText(arg)}
	}
	sel, ok := lit.Type.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "ServerConfig" {
		return nil, []string{"unsupported NewLocalServer config type " + exprText(lit.Type)}
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || id.Name != cfgIdent {
		return nil, []string{"unsupported NewLocalServer config type " + exprText(lit.Type)}
	}
	handled[lit.Type] = true

	var opts []string
	var unresolved []string
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			unresolved = append(unresolved, "unkeyed ServerConfig composite literal")
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			unresolved = append(unresolved, "non-identifier ServerConfig field")
			continue
		}
		valSrc := strings.TrimSpace(string(src[offset(kv.Value.Pos()):offset(kv.Value.End())]))
		switch key.Name {
		case "ServiceAddr":
			opts = append(opts, fmt.Sprintf("%s.WithAddress(%s)", rpcIdent, valSrc))
		case "ServiceReflection":
			opts = append(opts, fmt.Sprintf("%s.WithReflection(%s)", rpcIdent, valSrc))
		case "OtelCollectorEndpoint":
			if bl, ok := kv.Value.(*ast.BasicLit); ok && bl.Kind == token.STRING && bl.Value == `""` {
				continue
			}
			unresolved = append(unresolved, "ServerConfig.OtelCollectorEndpoint has no direct rpc.ServerOption equivalent")
		case "EtcdConfig":
			if cLit, ok := kv.Value.(*ast.CompositeLit); ok && len(cLit.Elts) == 0 {
				if cSel, ok := cLit.Type.(*ast.SelectorExpr); ok {
					if cID, ok := cSel.X.(*ast.Ident); ok && cID.Name == cfgIdent && cSel.Sel.Name == "EtcdConfig" {
						handled[cLit.Type] = true
						continue
					}
				}
			}
			unresolved = append(unresolved, "ServerConfig.EtcdConfig must be migrated to registry/etcd + rpc.WithRegistry")
		default:
			unresolved = append(unresolved, "unsupported ServerConfig field "+key.Name)
		}
	}
	return opts, unresolved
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
	if len(srvParam.Names) > 1 || exprText(srvParam.Type) != "rpc.LocalServer" {
		return nil, false
	}
	srvName := ""
	if len(srvParam.Names) == 1 {
		srvName = srvParam.Names[0].Name
	}

	if bindFn.Type.Results == nil || len(bindFn.Type.Results.List) != 2 {
		return nil, false
	}
	wantRetSlice := "[]" + metaIdent + ".ServiceRegisterMetadata"
	if exprText(bindFn.Type.Results.List[0].Type) != wantRetSlice || exprText(bindFn.Type.Results.List[1].Type) != "error" {
		return nil, false
	}

	// Collect service receiver expressions that expose RegisterMetadata() anywhere inside Bind
	// (including direct return literals and slice append statements).
	metaServices := map[string]bool{}
	ast.Inspect(bindFn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if ok && sel.Sel.Name == "RegisterMetadata" {
			metaServices[exprText(sel.X)] = true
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
		if srvName == "" || srvName == "_" {
			return nil, nil, false
		}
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

	ast.Inspect(bindFn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.IfStmt:
			if x.Else != nil {
				return true
			}
			assign, ok := x.Init.(*ast.AssignStmt)
			if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
				return true
			}
			implExpr, regFnExpr, ok := matchBindCall(assign.Rhs[0])
			if !ok {
				return true
			}
			implStr := exprText(implExpr)
			regFnStr := exprText(regFnExpr)
			isMetadataSvc := strings.HasSuffix(regFnStr, ".RegisterMetadataServiceServer") || regFnStr == "RegisterMetadataServiceServer"
			errVar := exprText(assign.Lhs[0])
			condStr := string(local[offset(x.Cond.Pos()):offset(x.Cond.End())])
			bodyStr := string(local[offset(x.Body.Pos()):offset(x.Body.End())])

			var typeArg string
			if iface := inferGRPCServerInterfaceType(regFnStr); iface != "" {
				typeArg = "[" + iface + "]"
			}
			var replacement string
			if metaServices[implStr] && !isMetadataSvc && !attachedMeta[implStr] {
				attachedMeta[implStr] = true
				metaVar := "meta"
				if implStr == "meta" {
					metaVar = "svcMeta"
				}
				replacement = fmt.Sprintf(`{
	%s := %s.RegisterMetadata()
	if %s %s rpc.RegisterService%s(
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
}`, metaVar, implStr, errVar, assign.Tok.String(), typeArg, srvName, regFnStr, implStr, metaVar, metaVar, metaVar, metaVar, metaVar, metaVar, condStr, bodyStr)
			} else {
				replacement = fmt.Sprintf(`if %s %s rpc.RegisterService%s(
	%s,
	%s,
	%s,
); %s %s`, errVar, assign.Tok.String(), typeArg, srvName, regFnStr, implStr, condStr, bodyStr)
			}
			edits = append(edits, goEdit{
				start: offset(x.Pos()),
				end:   offset(x.End()),
				text:  replacement,
			})
			return false
		case *ast.ArrayType:
			if x.Len == nil && exprText(x) == wantRetSlice {
				edits = append(edits, goEdit{
					start: offset(x.Pos()),
					end:   offset(x.End()),
					text:  "[]" + namingIdent + ".Instance",
				})
				return false
			}
		}
		return true
	})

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
			(srvName != "" && srvName != "_" && id.Name == srvName && sel.Sel.Name == "Bind") {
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

// mergeMigrationGoPreservingCustomHooks resolves conflicts on internal/infrastructure/migration/migration.go
// when the template wraps Migrate() and/or Seed() in withMigrationLock while the user customized
// Migrate() and/or Seed() (for example adding an empty-steps guard or custom seed logic).
// It preserves those customized functions verbatim while still installing withMigrationLock,
// migrationLockName, and all required imports.
func mergeMigrationGoPreservingCustomHooks(base, local, target []byte) ([]byte, []string, bool) {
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
		return nil, nil, false
	}
	l, err := parseUnits("internal/infrastructure/migration/migration.go", local)
	if err != nil {
		return nil, nil, false
	}
	t, err := parseUnits("internal/infrastructure/migration/migration.go", target)
	if err != nil {
		return nil, nil, false
	}
	if _, hasLock := t.units["func:withMigrationLock"]; !hasLock {
		return nil, nil, false
	}

	var edits []goEdit
	var preserved []string
	for _, fn := range []struct{ key, label string }{
		{"func:Migrate", "Migrate()"},
		{"func:Seed", "Seed()"},
	} {
		bUnit, bOk := b.units[fn.key]
		lUnit, lOk := l.units[fn.key]
		tUnit, tOk := t.units[fn.key]
		if !bOk || !lOk || !tOk {
			continue
		}
		if lUnit.text != bUnit.text && bUnit.text != tUnit.text {
			edits = append(edits, goEdit{
				start: tUnit.start,
				end:   tUnit.end,
				text:  bUnit.text,
			})
			preserved = append(preserved, fn.label)
		}
	}
	if len(edits) == 0 {
		return nil, nil, false
	}

	patchedTarget := editGo(string(target), edits)
	merged, err := mergeGo("internal/infrastructure/migration/migration.go", base, local, []byte(patchedTarget))
	if err != nil {
		return nil, nil, false
	}
	return merged, preserved, true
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
