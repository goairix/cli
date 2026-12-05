package scaffold

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

type goUnit struct {
	start, end int
	text       string
	decl       ast.Decl
}
type goSource struct {
	units      map[string]goUnit
	order      []string
	packageEnd int
	files      *token.FileSet
}

func parseUnits(path string, data []byte) (goSource, error) {
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, path, data, parser.ParseComments)
	if err != nil {
		return goSource{}, fmt.Errorf("%s: invalid Go source", path)
	}
	pos := func(p token.Pos) int { return fs.Position(p).Offset }
	result := goSource{files: fs, units: map[string]goUnit{}, packageEnd: pos(f.Name.End())}
	add := func(key string, start, end token.Pos, d ast.Decl) {
		a, b := pos(start), pos(end)
		result.units[key] = goUnit{a, b, string(data[a:b]), d}
		result.order = append(result.order, key)
	}
	for _, d := range f.Decls {
		switch x := d.(type) {
		case *ast.GenDecl:
			if x.Tok == token.IMPORT {
				for _, s := range x.Specs {
					i := s.(*ast.ImportSpec)
					p, _ := strconv.Unquote(i.Path.Value)
					add("import:"+p, i.Pos(), i.End(), x)
				}
				continue
			}
			var names []string
			for _, s := range x.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					names = append(names, s.Name.Name)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						names = append(names, n.Name)
					}
				}
			}
			add(x.Tok.String()+":"+strings.Join(names, ","), d.Pos(), d.End(), x)
		case *ast.FuncDecl:
			key := x.Name.Name
			if x.Recv != nil && len(x.Recv.List) > 0 {
				key = exprText(x.Recv.List[0].Type) + "." + key
			}
			add("func:"+key, d.Pos(), d.End(), x)
		}
	}
	return result, nil
}

func exprText(n ast.Node) string {
	var b bytes.Buffer
	_ = format.Node(&b, token.NewFileSet(), n)
	return b.String()
}

type goEdit struct {
	start, end int
	text       string
}

func editGo(s string, edits []goEdit) string {
	slices.SortStableFunc(edits, func(a, b goEdit) int { return b.start - a.start })
	for _, e := range edits {
		s = s[:e.start] + e.text + s[e.end:]
	}
	return s
}

// A Wire provider set is a set of references. Concurrent insertions into the same
// call are compatible, including provider expressions such as wire.Bind(...).
func mergeProviders(base, local, target goUnit, files *token.FileSet) (string, bool) {
	extract := func(d ast.Decl) *ast.CallExpr {
		var calls []*ast.CallExpr
		ast.Inspect(d, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				switch exprText(c.Fun) {
				case "wire.Build", "wire.NewSet":
					calls = append(calls, c)
				}
			}
			return true
		})
		if len(calls) == 1 {
			return calls[0]
		}
		return nil
	}
	b, l, t := extract(base.decl), extract(local.decl), extract(target.decl)
	if b == nil || l == nil || t == nil || exprText(b.Fun) != exprText(l.Fun) || exprText(b.Fun) != exprText(t.Fun) {
		return "", false
	}
	// Only merge by membership when the target changed this call alone.
	before, after := b.Args, t.Args
	t.Args = b.Args
	same := exprText(base.decl) == exprText(target.decl)
	t.Args = after
	if !same {
		return "", false
	}
	names := func(args []ast.Expr) []string {
		var out []string
		for _, a := range args {
			out = append(out, exprText(a))
		}
		return out
	}
	orig, have, want := names(before), names(l.Args), names(after)
	for _, arg := range orig {
		if !slices.Contains(want, arg) {
			return "", false
		}
	}
	var added []string
	for _, arg := range want {
		if !slices.Contains(orig, arg) && !slices.Contains(have, arg) {
			added = append(added, arg)
		}
	}
	if len(added) == 0 {
		return local.text, true
	}
	at := files.Position(l.Lparen).Offset + 1 - local.start
	insertion := strings.Join(added, ", ")
	if len(l.Args) > 0 {
		insertion += ", "
	}
	return local.text[:at] + insertion + local.text[at:], true
}

// Generated App and Config types grow by fields. Insert component fields into a
// customized declaration without replacing fields, tags or comments supplied locally.
func mergeStruct(base, local, target goUnit) (string, bool) {
	fields := func(u goUnit) *ast.FieldList {
		d, ok := u.decl.(*ast.GenDecl)
		if !ok || d.Tok != token.TYPE || len(d.Specs) != 1 {
			return nil
		}
		spec, ok := d.Specs[0].(*ast.TypeSpec)
		if !ok {
			return nil
		}
		st, ok := spec.Type.(*ast.StructType)
		if !ok {
			return nil
		}
		return st.Fields
	}
	b, l, t := fields(base), fields(local), fields(target)
	if b == nil || l == nil || t == nil {
		return "", false
	}
	byName := func(fs *ast.FieldList) map[string]string {
		result := map[string]string{}
		for _, f := range fs.List {
			ty := exprText(f.Type)
			var names []string
			for _, n := range f.Names {
				names = append(names, n.Name)
			}
			key := strings.Join(names, ",")
			if key == "" {
				key = ty
			}
			if f.Tag != nil {
				ty += " " + f.Tag.Value
			}
			result[key] = ty
		}
		return result
	}
	old, have, want := byName(b), byName(l), byName(t)
	for k, v := range old {
		if want[k] != v {
			return "", false
		}
	}
	var additions []string
	for _, f := range t.List {
		for key, ty := range byName(&ast.FieldList{List: []*ast.Field{f}}) {
			if _, ok := old[key]; ok {
				continue
			}
			if v, ok := have[key]; ok {
				if v != ty {
					return "", false
				}
				continue
			}
			start, end := int(f.Pos()-target.decl.Pos()), int(f.End()-target.decl.Pos())
			additions = append(additions, target.text[start:end])
		}
	}
	if len(additions) == 0 {
		return local.text, true
	}
	pos := int(l.Opening-local.decl.Pos()) + 1
	return local.text[:pos] + "\n" + strings.Join(additions, "\n") + "\n" + local.text[pos:], true
}

func mergeGo(path string, base, local, target []byte) ([]byte, error) {
	b, err := parseUnits(path, base)
	if err != nil {
		return nil, err
	}
	l, err := parseUnits(path, local)
	if err != nil {
		return nil, err
	}
	t, err := parseUnits(path, target)
	if err != nil {
		return nil, err
	}
	keys := slices.Clone(t.order)
	for _, k := range b.order {
		if _, ok := t.units[k]; !ok {
			keys = append(keys, k)
		}
	}
	var edits []goEdit
	var imports, decls []string
	for _, k := range keys {
		bv, bok := b.units[k]
		lv, lok := l.units[k]
		tv, tok := t.units[k]
		if bv.text == tv.text || lv.text == tv.text {
			continue
		}
		conflict := func() error { return fmt.Errorf("%s: conflict at %s", path, k) }
		if !bok {
			if lok {
				return nil, conflict()
			}
			if strings.HasPrefix(k, "import:") {
				imports = append(imports, tv.text)
			} else {
				decls = append(decls, tv.text)
			}
			continue
		}
		if !lok {
			return nil, conflict()
		}
		next := tv.text
		if lv.text != bv.text && tok {
			var ok bool
			next, ok = mergeStruct(bv, lv, tv)
			if !ok {
				next, ok = mergeProviders(bv, lv, tv, l.files)
			}
			if !ok {
				out, err := mergeText(path, []byte(bv.text+"\n"), []byte(lv.text+"\n"), []byte(tv.text+"\n"))
				if err != nil {
					return nil, conflict()
				}
				next = string(out)
			}
		} else if !tok && lv.text != bv.text {
			return nil, conflict()
		}
		if !tok && strings.HasPrefix(k, "import:") && !lv.decl.(*ast.GenDecl).Lparen.IsValid() {
			lv.start = l.files.Position(lv.decl.Pos()).Offset
		}
		edits = append(edits, goEdit{lv.start, lv.end, next})
	}
	if len(imports) > 0 {
		edits = append(edits, goEdit{l.packageEnd, l.packageEnd, "\n\nimport (\n" + strings.Join(imports, "\n") + "\n)\n"})
	}
	if len(decls) > 0 {
		edits = append(edits, goEdit{len(local), len(local), "\n\n" + strings.Join(decls, "\n\n") + "\n"})
	}
	result, err := format.Source([]byte(editGo(string(local), edits)))
	if err != nil {
		return nil, fmt.Errorf("%s: incompatible Go declarations", path)
	}
	return result, nil
}
