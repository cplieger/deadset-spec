package corpus

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strings"

	"github.com/cplieger/deadset-spec/v8/segment"
	"github.com/cplieger/deadset-spec/v8/vocab"
	"golang.org/x/mod/modfile"
)

// goRefs is every reference contract/grammar/symbol-ref.md establishes for a
// finding under code at one site of a Go rendering, from the declaration or the
// enclosing subject the site holds: one where the site names one subject, more
// where the line declares several (two fields, two parameters) and the grammar
// cannot tell which one the row means, none where the grammar gives the site no
// reference the corpus can derive (a satisfaction assertion, a record, a type
// parameter of a type). A row whose site derives none carries an explicit ref.
func goRefs(files map[string][]byte, site Site, code string) []string {
	modDir, mod, ok := goModuleOf(files, path.Dir(site.File))
	if !ok {
		return nil
	}
	scope := goScope(mod.Module.Mod.Path, modDir, path.Dir(site.File))
	switch vocab.Code(code).Subject() {
	case vocab.SubjectFile:
		return []string{"go://" + scope + "#" + segment.Spell(segment.FileOperand, path.Base(site.File)) + ":file"}
	case vocab.SubjectDependency:
		if site.File != path.Join(modDir, "go.mod") {
			return nil
		}
		return goDirectiveRefs(mod, site.Line)
	case vocab.SubjectDeclaration, vocab.SubjectPart:
	default:
		return nil
	}
	if path.Ext(site.File) != ".go" {
		return nil
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, site.File, files[site.File], parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	if strings.HasSuffix(file.Name.Name, "_test") && strings.HasSuffix(site.File, "_test.go") {
		scope += "_test"
	}
	at := &goSite{fset: fset, line: site.Line}
	var fragments []string
	switch {
	case vocab.Code(code) == vocab.UnusedSatisfactionAssertion:
		fragments = at.assertion(file)
	case vocab.Code(code).Subject() == vocab.SubjectPart:
		fragments = at.parts(file, code)
	default:
		fragments = at.declarations(file, vocab.Code(code) == vocab.UnusedTypeParameter)
	}
	refs := make([]string, 0, len(fragments))
	for _, fragment := range fragments {
		refs = append(refs, "go://"+scope+"#"+fragment)
	}
	slices.Sort(refs)
	return slices.Compact(refs)
}

// goModuleOf is the nearest go.mod at or above dir in the rendering, and the
// directory that holds it.
func goModuleOf(files map[string][]byte, dir string) (string, *modfile.File, bool) {
	for {
		if data, ok := files[path.Join(dir, "go.mod")]; ok {
			mod, err := modfile.Parse(path.Join(dir, "go.mod"), data, nil)
			if err != nil || mod.Module == nil {
				return "", nil, false
			}
			return dir, mod, true
		}
		if dir == "." || dir == "/" || dir == "" {
			return "", nil, false
		}
		dir = path.Dir(dir)
	}
}

// goScope is the import path of the package directory dir below the module
// rooted at modDir, each element spelled as a path segment.
func goScope(module, modDir, dir string) string {
	scope := segment.SpellPath(segment.GoElement, module)
	if rel := strings.TrimPrefix(dir, modDir); rel != "" {
		scope += "/" + segment.SpellPath(segment.GoElement, strings.TrimPrefix(rel, "/"))
	}
	return scope
}

// goDirectiveRefs is the reference of the require or replace directive on line
// of the module file.
func goDirectiveRefs(mod *modfile.File, line int) []string {
	scope := "go://" + segment.SpellPath(segment.GoElement, mod.Module.Mod.Path) + "#"
	for _, r := range mod.Require {
		if r.Syntax != nil && r.Syntax.Start.Line == line {
			return []string{scope + segment.SpellPath(segment.GoElement, r.Mod.Path) + ":require"}
		}
	}
	for _, r := range mod.Replace {
		if r.Syntax != nil && r.Syntax.Start.Line == line {
			ref := scope + segment.SpellPath(segment.GoElement, r.Old.Path)
			if r.Old.Version != "" {
				ref += "@" + r.Old.Version
			}
			return []string{ref + ":replace"}
		}
	}
	return nil
}

type goSite struct {
	fset *token.FileSet
	line int
}

func (s *goSite) on(n ast.Node) bool { return n != nil && s.fset.Position(n.Pos()).Line == s.line }

func (s *goSite) within(n ast.Node) bool {
	return n != nil && s.fset.Position(n.Pos()).Line <= s.line && s.line <= s.fset.Position(n.End()).Line
}

// declarations is the fragment of every declaration whose name the line holds,
// or, for a line inside a function body or a blank declaration's initializer
// that declares no package-level name, the enclosing subject's, which stands for
// a local declaration: the function's, or the package's empty fragment.
func (s *goSite) declarations(file *ast.File, typeParameter bool) []string {
	var named []string
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			own := funcFragment(d)
			if typeParameter {
				named = append(named, s.typeParameters(own, d.Type.TypeParams)...)
				continue
			}
			if s.on(d.Name) {
				named = append(named, own)
			}
		case *ast.GenDecl:
			if !typeParameter {
				named = append(named, s.genNames(d)...)
			}
		}
	}
	if len(named) > 0 || typeParameter {
		return named
	}
	if own, ok := s.enclosing(file); ok {
		return []string{own}
	}
	return nil
}

// assertion is the fragment of the interface a blank satisfaction assertion on
// the line names, where the package declares it: the assertion has no reference
// of its own and carries the interface's.
func (s *goSite) assertion(file *ast.File) []string {
	var named []string
	for _, decl := range file.Decls {
		d, ok := decl.(*ast.GenDecl)
		if !ok || d.Tok != token.VAR {
			continue
		}
		for _, spec := range d.Specs {
			vs, isValue := spec.(*ast.ValueSpec)
			if !isValue {
				continue
			}
			if ident, local := vs.Type.(*ast.Ident); local && len(vs.Names) == 1 && vs.Names[0].Name == "_" && s.on(vs.Names[0]) {
				named = append(named, ident.Name)
			}
		}
	}
	return named
}

func (s *goSite) typeParameters(own string, params *ast.FieldList) []string {
	var named []string
	if params == nil {
		return nil
	}
	for _, field := range params.List {
		for _, name := range field.Names {
			if s.on(name) {
				named = append(named, own+"["+name.Name+"]")
			}
		}
	}
	return named
}

func (s *goSite) genNames(d *ast.GenDecl) []string {
	var named []string
	for _, spec := range d.Specs {
		switch sp := spec.(type) {
		case *ast.TypeSpec:
			if s.on(sp.Name) {
				named = append(named, sp.Name.Name)
			}
			named = append(named, s.members(sp.Name.Name, sp.Type)...)
		case *ast.ValueSpec:
			for _, name := range sp.Names {
				if s.on(name) && name.Name != "_" {
					named = append(named, name.Name)
				}
			}
		}
	}
	return named
}

// members is the fragment of every field or interface method on the line,
// reached from the container through anonymous struct types behind pointer,
// slice, array, channel and map-value wrappers.
func (s *goSite) members(container string, typ ast.Expr) []string {
	var named []string
	switch t := typ.(type) {
	case *ast.StarExpr:
		return s.members(container, t.X)
	case *ast.ArrayType:
		return s.members(container, t.Elt)
	case *ast.ChanType:
		return s.members(container, t.Value)
	case *ast.MapType:
		return s.members(container, t.Value)
	case *ast.ParenExpr:
		return s.members(container, t.X)
	case *ast.StructType:
		for _, field := range t.Fields.List {
			named = append(named, s.fieldMembers(container, field)...)
		}
	case *ast.InterfaceType:
		for _, method := range t.Methods.List {
			named = append(named, s.methodMembers(container, method)...)
		}
	}
	return named
}

// fieldMembers is the fragment of a field on the line and of every member of
// an anonymous struct its type carries.
func (s *goSite) fieldMembers(container string, field *ast.Field) []string {
	var named []string
	for _, name := range fieldNames(field) {
		if s.on(field) && name != "_" {
			named = append(named, container+"."+name)
		}
		named = append(named, s.members(container+"."+name, field.Type)...)
	}
	return named
}

// methodMembers is the fragment of an interface method on the line, none for
// an embedded interface.
func (s *goSite) methodMembers(container string, method *ast.Field) []string {
	if _, isFunc := method.Type.(*ast.FuncType); !isFunc {
		return nil
	}
	var named []string
	for _, name := range method.Names {
		if s.on(name) {
			named = append(named, container+"."+name.Name)
		}
	}
	return named
}

// fieldNames is a field's names, an embedded field's the unqualified type name.
func fieldNames(field *ast.Field) []string {
	if len(field.Names) > 0 {
		names := make([]string, len(field.Names))
		for i, name := range field.Names {
			names[i] = name.Name
		}
		return names
	}
	typ := field.Type
	for {
		switch t := typ.(type) {
		case *ast.StarExpr:
			typ = t.X
			continue
		case *ast.IndexExpr:
			typ = t.X
			continue
		case *ast.IndexListExpr:
			typ = t.X
			continue
		case *ast.SelectorExpr:
			return []string{t.Sel.Name}
		case *ast.Ident:
			return []string{t.Name}
		}
		return nil
	}
}

// parts is the fragment a finding about a part of a declaration carries: the
// enclosing subject's, followed for a parameter by its name in parentheses. A
// parameter of a function literal is a part of the subject that encloses it.
func (s *goSite) parts(file *ast.File, code string) []string {
	own, ok := s.enclosing(file)
	if !ok {
		return nil
	}
	if vocab.Code(code) != vocab.UnusedParameter {
		return []string{own}
	}
	var named []string
	ast.Inspect(file, func(n ast.Node) bool {
		switch f := n.(type) {
		case *ast.FuncDecl:
			named = append(named, s.parameters(own, f.Type)...)
		case *ast.FuncLit:
			named = append(named, s.parameters(own, f.Type)...)
		}
		return true
	})
	return named
}

// parameters is the fragment of every named parameter of typ on the line,
// spelled under own.
func (s *goSite) parameters(own string, typ *ast.FuncType) []string {
	if typ.Params == nil {
		return nil
	}
	var named []string
	for _, field := range typ.Params.List {
		for _, name := range field.Names {
			if s.on(name) && name.Name != "_" {
				named = append(named, own+"("+name.Name+")")
			}
		}
	}
	return named
}

// enclosing is the fragment of the package-level subject whose extent holds the
// line: a function or method, or a named variable whose initializer holds it,
// and "" for the package, which stands for a blank declaration's part.
func (s *goSite) enclosing(file *ast.File) (string, bool) {
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if s.within(d) {
				if d.Name.Name == "init" {
					return "init", true
				}
				return funcFragment(d), true
			}
		case *ast.GenDecl:
			if own, found, ok := s.enclosingValue(d); found {
				return own, ok
			}
		}
	}
	return "", false
}

// enclosingValue is the fragment of the package-level variable or constant of
// d whose extent holds the line, and whether one does: a named one's name, the
// package's empty fragment for a blank one, and none for a spec of several
// names, which the line cannot tell apart.
func (s *goSite) enclosingValue(d *ast.GenDecl) (own string, found, ok bool) {
	if d.Tok != token.VAR && d.Tok != token.CONST {
		return "", false, false
	}
	for _, spec := range d.Specs {
		vs, isValue := spec.(*ast.ValueSpec)
		if !isValue || !s.within(vs) {
			continue
		}
		if len(vs.Names) != 1 {
			return "", true, false
		}
		if vs.Names[0].Name == "_" {
			return "", true, true
		}
		return vs.Names[0].Name, true, true
	}
	return "", false, false
}

// funcFragment is a function's name, or a method's receiver base type, a dot and
// its name, with no star and no type arguments.
func funcFragment(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return d.Name.Name
	}
	typ := d.Recv.List[0].Type
	for {
		switch t := typ.(type) {
		case *ast.StarExpr:
			typ = t.X
			continue
		case *ast.IndexExpr:
			typ = t.X
			continue
		case *ast.IndexListExpr:
			typ = t.X
			continue
		case *ast.ParenExpr:
			typ = t.X
			continue
		case *ast.Ident:
			return t.Name + "." + d.Name.Name
		}
		return d.Name.Name
	}
}
