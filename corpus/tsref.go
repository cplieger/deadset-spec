package corpus

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/cplieger/deadset-spec/v8/segment"
	"github.com/cplieger/deadset-spec/v8/vocab"
)

// tsSources are the extensions whose whole file is script, the files tsRefs
// reads; a component file's script blocks sit beside markup it does not read.
var tsSources = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

// tsPackageName is a package name the scope spells as it is.
var tsPackageName = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)

const tsIdent = `[\p{L}_$][\p{L}\p{N}_$]*`

var (
	// tsDeclaration is a module-level or namespace-level declaration that names
	// one symbol at the start of its line.
	tsDeclaration = regexp.MustCompile(`^\s*(export\s+)?(default\s+)?(?:declare\s+)?(?:abstract\s+)?(?:async\s+)?(function\s*\*?|class|interface|type|const\s+enum|enum|namespace|const|let|var)\s+(` + tsIdent + `)(\s|[^\p{L}\p{N}_$]|$)`)
	// tsMember is a class, interface, type-literal or object-literal member at
	// the start of its line, after its modifiers.
	tsMember = regexp.MustCompile(`^\s*((?:(?:public|private|protected|readonly|static|abstract|override|declare|async|accessor|get|set)\s+)*)(\*\s*)?(#?` + tsIdent + `)\s*[?!]?\s*([(:=;,<]|$)`)
	// tsEnumMember is an enum member at the start of its line.
	tsEnumMember = regexp.MustCompile(`^\s*(` + tsIdent + `)\s*(=|,|$)`)
	// tsDependency is one dependency member of a manifest's line.
	tsDependency = regexp.MustCompile(`^\s*"([^"\\]+)"\s*:\s*"`)
)

// tsRefs is every reference contract/grammar/symbol-ref.md establishes for a
// finding under code at one site of a TypeScript rendering, from the
// declaration, the member or the enclosing subject the line holds, the module
// for a file and the manifest for a dependency. It derives none where the line
// is one the grammar spells another way or this reading cannot tell: an
// alias, an import binding, a parameter, a type parameter, a quoted or computed
// key, a class expression's member, a destructuring declaration, a component
// file. A row whose site derives none carries an explicit ref.
func tsRefs(files map[string][]byte, site Site, code string) []string {
	scope, ok := tsScope(files, site.File)
	if !ok {
		return nil
	}
	switch vocab.Code(code).Subject() {
	case vocab.SubjectFile:
		return []string{"ts://" + scope + "#"}
	case vocab.SubjectDependency:
		return tsDependencyRefs(files, site)
	case vocab.SubjectDeclaration, vocab.SubjectPart:
	default:
		return nil
	}
	if !slices.Contains(tsSources, path.Ext(site.File)) {
		return nil
	}
	switch vocab.Code(code) {
	case vocab.UnusedParameter, vocab.UnusedTypeParameter:
		return nil
	}
	lines := strings.Split(string(files[site.File]), "\n")
	if site.Line < 1 || site.Line > len(lines) {
		return nil
	}
	frames := tsFramesAt(lines, site.Line)
	fragment, ok := tsFragment(frames, lines[site.Line-1], vocab.Code(code).Subject() == vocab.SubjectPart)
	if !ok {
		return nil
	}
	return []string{"ts://" + scope + "#" + fragment}
}

// tsScope is the module scope of a source file: the name of the nearest
// manifest at or above its directory within its top directory that carries one,
// and the file's path from that manifest's directory, or a single dot and the
// path from the top directory.
func tsScope(files map[string][]byte, file string) (string, bool) {
	top, _, _ := strings.Cut(file, "/")
	for dir := path.Dir(file); ; dir = path.Dir(dir) {
		if name, ok := tsManifestName(files, dir); ok {
			if !tsPackageName.MatchString(name) {
				return "", false
			}
			return name + "/" + segment.SpellPath(segment.SourcePath, strings.TrimPrefix(file, dir+"/")), true
		}
		if dir == top || dir == "." {
			return "./" + segment.SpellPath(segment.SourcePath, strings.TrimPrefix(file, top+"/")), true
		}
	}
}

func tsManifestName(files map[string][]byte, dir string) (string, bool) {
	data, ok := files[path.Join(dir, "package.json")]
	if !ok {
		return "", false
	}
	var manifest struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(data, &manifest) != nil || manifest.Name == "" {
		return "", false
	}
	return manifest.Name, true
}

// tsDependencySections are the manifest sections DS1701 names, by the selector
// each spells.
var tsDependencySections = map[string]string{"dependencies": "dependency", "devDependencies": "dev-dependency", "peerDependencies": "peer-dependency"}

// tsDependencyRefs is the reference of the dependency a manifest's line names,
// under the manifest's own scope and the selector of the section holding the
// line. A name holding a character the package-name form does not spell as
// itself derives none.
func tsDependencyRefs(files map[string][]byte, site Site) []string {
	if path.Base(site.File) != "package.json" {
		return nil
	}
	scope, ok := tsScope(files, site.File)
	if !ok {
		return nil
	}
	lines := strings.Split(string(files[site.File]), "\n")
	if site.Line < 1 || site.Line > len(lines) {
		return nil
	}
	match := tsDependency.FindStringSubmatch(lines[site.Line-1])
	if len(match) < 2 || !tsPackageName.MatchString(match[1]) {
		return nil
	}
	section, depth := "", 0
	for _, text := range lines[:site.Line-1] {
		if key := tsSectionKey.FindStringSubmatch(text); key != nil && depth == 1 {
			section = key[1]
		}
		depth += strings.Count(text, "{") - strings.Count(text, "}")
		if depth <= 1 {
			section = ""
		}
	}
	selector, known := tsDependencySections[section]
	if !known || depth != 2 {
		return nil
	}
	return []string{"ts://" + scope + "#" + match[1] + ":" + selector}
}

// tsSectionKey is a manifest member that opens an object on its line.
var tsSectionKey = regexp.MustCompile(`^\s*"([A-Za-z]+)"\s*:\s*\{\s*$`)

// tsFrameKind is what a brace opens, which decides what a line inside it
// declares.
type tsFrameKind int

const (
	tsScopeFrame   tsFrameKind = iota // the module's top level or a namespace body
	tsClassFrame                      // a class body
	tsMembersFrame                    // an interface body or a type alias's object type
	tsEnumFrame                       // an enum body
	tsLiteralFrame                    // the object literal a module-level const holds
	tsBodyFrame                       // a function body, owned by the subject it stands for
	tsOtherFrame                      // anything else, which declares nothing this reading spells
)

// The default export's name and a static member's selector, as the grammar
// spells them.
const (
	tsDefault = "default"
	tsStatic  = ":static"
)

// tsFrame is one brace a line sits inside: what it opens, and the fragment of
// the container or the enclosing subject it belongs to, "" for none.
type tsFrame struct {
	owner string
	kind  tsFrameKind
}

// tsFramesAt is the stack of braces open at the start of line, read from the
// top of the file with comments, a hashbang line, strings and template literals
// skipped.
func tsFramesAt(lines []string, line int) []tsFrame {
	scan := &tsScan{}
	for n := range line - 1 {
		if n == 0 && strings.HasPrefix(lines[n], "#!") {
			continue // a hashbang comment, which only the first line may hold
		}
		scan.line(lines[n])
	}
	return scan.frames
}

// tsScan is the state of the brace scan: the open frames, the text since the
// last statement boundary at the innermost depth, and an open block comment.
type tsScan struct {
	header  strings.Builder
	frames  []tsFrame
	inBlock bool
}

func (s *tsScan) line(text string) {
	for i := 0; i < len(text); i++ {
		i = s.char(text, i)
	}
	s.header.WriteByte('\n')
}

// char reads the character at i and returns the index of the last character
// it consumed.
func (s *tsScan) char(text string, i int) int {
	c, next := text[i], byte(0)
	if i+1 < len(text) {
		next = text[i+1]
	}
	if end, comment := s.comment(text, i, c, next); comment {
		return end
	}
	switch c {
	case '\'', '"', '`':
		s.header.WriteByte('\'')
		return skipString(text, i)
	case '{':
		s.frames = append(s.frames, tsOpen(s.top(), s.header.String()))
		s.header.Reset()
	case '}':
		if len(s.frames) > 0 {
			s.frames = s.frames[:len(s.frames)-1]
		}
		s.header.Reset()
	case ';':
		s.header.Reset()
	default:
		s.header.WriteByte(c)
	}
	return i
}

// comment reads a comment opening or continuing at i and returns the index of
// the last character it consumed, and whether i was inside one.
func (s *tsScan) comment(text string, i int, c, next byte) (end int, comment bool) {
	switch {
	case s.inBlock:
		if c == '*' && next == '/' {
			s.inBlock = false
			return i + 1, true
		}
		return i, true
	case c == '/' && next == '/':
		return len(text), true
	case c == '/' && next == '*':
		s.inBlock = true
		return i + 1, true
	}
	return i, false
}

func (s *tsScan) top() tsFrame { return topFrame(s.frames) }

func topFrame(frames []tsFrame) tsFrame {
	if len(frames) == 0 {
		return tsFrame{kind: tsScopeFrame}
	}
	return frames[len(frames)-1]
}

// skipString is the index of the quote closing the string opened at i, or the
// line's end.
func skipString(text string, i int) int {
	quote := text[i]
	for i++; i < len(text) && text[i] != quote; i++ {
		if text[i] == '\\' {
			i++
		}
	}
	return i
}

var (
	tsContainer = regexp.MustCompile(`(?s)^\s*(export\s+)?(default\s+)?(?:declare\s+)?(?:abstract\s+)?(class|interface|enum|const\s+enum|namespace|module)\s+(` + tsIdent + `)`)
	tsTypeAlias = regexp.MustCompile(`(?s)^\s*(?:export\s+)?(?:declare\s+)?type\s+(` + tsIdent + `)(?:<[^=]*>)?\s*=\s*$`)
	tsLiteral   = regexp.MustCompile(`(?s)^\s*(?:export\s+)?const\s+(` + tsIdent + `)\s*(?::[^=]*)?=\s*$`)
	tsFunction  = regexp.MustCompile(`(?s)^\s*(export\s+)?(default\s+)?(?:declare\s+)?(?:async\s+)?function\s*\*?\s*(` + tsIdent + `)?`)
	tsArrow     = regexp.MustCompile(`(?s)^\s*(?:export\s+)?(?:const|let|var)\s+(` + tsIdent + `)\s*(?::[^=]*)?=`)
)

// tsContainerKinds is the frame each container keyword opens.
var tsContainerKinds = map[string]tsFrameKind{"class": tsClassFrame, "interface": tsMembersFrame, "namespace": tsScopeFrame, "module": tsScopeFrame, "enum": tsEnumFrame, "const": tsEnumFrame}

// tsOpen is the frame a brace opens inside parent after header, the text since
// the statement before it at its depth.
func tsOpen(parent tsFrame, header string) tsFrame {
	switch parent.kind {
	case tsBodyFrame, tsOtherFrame:
		return tsFrame{kind: tsBodyFrame, owner: parent.owner}
	case tsLiteralFrame:
		if m := tsMember.FindStringSubmatch(header); len(m) > 4 && m[4] != ":" {
			return tsFrame{kind: tsBodyFrame, owner: parent.owner + "." + m[3]}
		}
		return tsFrame{kind: tsOtherFrame}
	case tsClassFrame:
		return tsOpenInClass(parent, header)
	case tsMembersFrame, tsEnumFrame:
		return tsFrame{kind: tsOtherFrame}
	}
	return tsOpenInScope(parent, header)
}

// tsOpenInClass is the frame a brace opens in a class body: a method's or a
// property initializer's body, owned by that member, or the constructor's,
// owned by the class.
func tsOpenInClass(parent tsFrame, header string) tsFrame {
	m := tsMember.FindStringSubmatch(header)
	if len(m) < 5 || m[4] != "(" && m[4] != "=" {
		return tsFrame{kind: tsOtherFrame}
	}
	if m[4] == "(" && m[3] == "constructor" {
		return tsFrame{kind: tsBodyFrame, owner: parent.owner}
	}
	return tsFrame{kind: tsBodyFrame, owner: memberFragment(parent.owner, m[3], m[1])}
}

// memberFragment is a class member's fragment, a static one carrying its
// selector.
func memberFragment(container, name, modifiers string) string {
	own := container + "." + name
	if strings.Contains(modifiers, "static") {
		own += tsStatic
	}
	return own
}

// tsOpenInScope is the frame a brace opens at a module's top level or in a
// namespace body.
func tsOpenInScope(parent tsFrame, header string) tsFrame {
	prefix := ""
	if parent.owner != "" {
		prefix = parent.owner + "."
	}
	if m := tsContainer.FindStringSubmatch(header); m != nil {
		return tsFrame{kind: tsContainerKinds[strings.Fields(m[3])[0]], owner: prefix + exportName(m[4], m[2])}
	}
	if m := tsTypeAlias.FindStringSubmatch(header); m != nil {
		return tsFrame{kind: tsMembersFrame, owner: prefix + m[1]}
	}
	if m := tsLiteral.FindStringSubmatch(header); m != nil && parent.owner == "" {
		return tsFrame{kind: tsLiteralFrame, owner: m[1]}
	}
	if m := tsFunction.FindStringSubmatch(header); m != nil {
		if name := exportName(m[3], m[2]); name != "" {
			return tsFrame{kind: tsBodyFrame, owner: prefix + name}
		}
		return tsFrame{kind: tsOtherFrame}
	}
	if m := tsArrow.FindStringSubmatch(header); m != nil && strings.Contains(header, "=>") {
		return tsFrame{kind: tsBodyFrame, owner: prefix + m[1]}
	}
	return tsFrame{kind: tsOtherFrame}
}

// exportName is a declaration's name, or default for a default export.
func exportName(name, isDefault string) string {
	if isDefault != "" {
		return tsDefault
	}
	return name
}

// tsFragment is the fragment of what the line declares inside frames, or for a
// part, and a local declaration in a body, the enclosing subject's.
func tsFragment(frames []tsFrame, text string, part bool) (string, bool) {
	top := topFrame(frames)
	if part {
		return tsPartFragment(top, text)
	}
	switch top.kind {
	case tsBodyFrame:
		return top.owner, top.owner != ""
	case tsScopeFrame:
		return tsScopeFragment(top, text)
	case tsClassFrame, tsMembersFrame, tsLiteralFrame:
		m := tsMember.FindStringSubmatch(text)
		if len(m) < 4 || m[3] == "constructor" || top.kind == tsLiteralFrame && strings.TrimSpace(m[1]) != "" {
			return "", false
		}
		if top.kind != tsClassFrame {
			return top.owner + "." + m[3], true
		}
		return memberFragment(top.owner, m[3], m[1]), true
	case tsEnumFrame:
		if m := tsEnumMember.FindStringSubmatch(text); len(m) > 1 {
			return top.owner + "." + m[1], true
		}
	}
	return "", false
}

// tsPartFragment is the subject a part on the line belongs to: the body's
// owner, or a module-level function the line declares.
func tsPartFragment(top tsFrame, text string) (string, bool) {
	if top.kind == tsBodyFrame && top.owner != "" {
		return top.owner, true
	}
	m := tsDeclaration.FindStringSubmatch(text)
	if top.kind != tsScopeFrame || top.owner != "" || len(m) < 5 || !strings.HasPrefix(m[3], "function") {
		return "", false
	}
	return exportName(m[4], m[2]), true
}

// tsScopeFragment is the declaration the line declares at a module's top level
// or, exported, in a namespace body, none where the line also fills a body of
// members.
func tsScopeFragment(top tsFrame, text string) (string, bool) {
	m := tsDeclaration.FindStringSubmatch(text)
	if len(m) < 6 || top.owner != "" && m[1] == "" {
		return "", false
	}
	if tsDeclaresMembers(strings.Fields(m[3])[0], text[len(m[0])-len(m[5]):]) {
		return "", false
	}
	name := exportName(m[4], m[2])
	if top.owner != "" {
		name = top.owner + "." + name
	}
	return name, true
}

// tsDeclaresMembers reports whether the rest of a declaration's line opens and
// fills a brace that declares members of their own: a class, interface, enum or
// type body, or an object literal, held on the declaration's own line, so the
// line names more than one subject. A function's body and an arrow function's
// declare none the grammar spells apart from the function.
func tsDeclaresMembers(keyword, rest string) bool {
	open := strings.Index(rest, "{")
	if open < 0 || keyword == "function" || strings.Contains(rest[:open], "=>") {
		return false
	}
	return strings.Trim(rest[open+1:], "{}();,: \t\r") != ""
}
