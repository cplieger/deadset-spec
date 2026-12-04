package corpus

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

// FillRefs is every manifest of the corpus in fsys rewritten so that each row
// reporting a finding about a subject whose manifest entry spells no ref
// carries the one contract/grammar/symbol-ref.md establishes from its site,
// where the grammar establishes exactly one, keyed by the file's slash path
// from the module root. A manifest it changes nothing in is left out, and a row
// whose site derives none or several keeps no ref, which Check then refuses
// until an explicit one is written.
func FillRefs(fsys fs.FS) (map[string][]byte, error) {
	doc, err := ReadDocument(fsys)
	if err != nil {
		return nil, err
	}
	names, err := Names(fsys)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, name := range names {
		fixture, err := LoadFixture(fsys, doc, name)
		if err != nil {
			return nil, fmt.Errorf("fixture %s: %w", name, err)
		}
		for _, language := range slices.Sorted(maps.Keys(fixture.Renderings)) {
			if err := fillRendering(fsys, out, fixture, language, doc.Layout.Renderings[language]); err != nil {
				return nil, fmt.Errorf("fixture %s rendering %q: %w", name, language, err)
			}
		}
	}
	return out, nil
}

// fillRendering writes the derived refs into one rendering's manifest, adding
// the file to out where it changes.
func fillRendering(fsys fs.FS, out map[string][]byte, fixture *Fixture, language, form string) error {
	file, section := manifestFile(fixture.Name, form)
	data, err := fs.ReadFile(fsys, file)
	if err != nil {
		return err
	}
	filled, changed, err := fillManifest(data, section, &fixture.Expect, fixture.Renderings[language])
	if err != nil {
		return err
	}
	if changed {
		out[file] = filled
	}
	return nil
}

// manifestFile is the file holding a rendering's manifest, and whether the
// manifest is a section of a txtar archive there.
func manifestFile(fixture, form string) (file string, section bool) {
	dir := path.Join(FixturesDir, fixture)
	if root, isDir := strings.CutSuffix(form, "/"); isDir {
		return path.Join(dir, root, ManifestFile), false
	}
	return path.Join(dir, form), true
}

// fillManifest writes each derivable missing ref into the manifest text, which
// is the whole of data or, for an archive, its fixture.json section, keeping
// every other byte as it is.
func fillManifest(data []byte, section bool, expect *Expectation, rendering *Rendering) (filled []byte, changed bool, err error) {
	start, end, err := manifestSpan(data, section)
	if err != nil {
		return nil, false, err
	}
	text := slices.Clone(data[start:end])
	for i := range expect.Expect {
		row := &expect.Expect[i]
		if _, _, configured := configuredEntry(expect, row.Symbol); configured || !row.pinsRef() {
			continue
		}
		entry, ok := rendering.Manifest.Symbols[row.Symbol]
		if !ok || entry.Ref != "" || entry.Line == nil {
			continue
		}
		derived := DerivedRefs(rendering, Site{File: entry.File, Line: *entry.Line}, row.Report)
		if len(derived) != 1 {
			continue
		}
		next, insertErr := insertRef(text, row.Symbol, derived[0])
		if insertErr != nil {
			return nil, false, insertErr
		}
		text, changed = next, true
		entry.Ref = derived[0]
		rendering.Manifest.Symbols[row.Symbol] = entry
	}
	if !changed {
		return data, false, nil
	}
	return slices.Concat(data[:start], text, data[end:]), true, nil
}

// manifestSpan is where the manifest text sits in data: all of it, or the
// fixture.json section of an archive.
func manifestSpan(data []byte, section bool) (start, end int, err error) {
	if !section {
		return 0, len(data), nil
	}
	marker := []byte("-- " + ManifestFile + " --\n")
	at := bytes.Index(data, marker)
	if at < 0 {
		return 0, 0, fmt.Errorf("no %s section", ManifestFile)
	}
	start, end = at+len(marker), len(data)
	if next := bytes.Index(data[start:], []byte("\n-- ")); next >= 0 {
		end = start + next + 1
	}
	return start, end, nil
}

// manifestLine is the line member of a manifest entry.
var manifestLine = regexp.MustCompile(`"line":\s*\d+`)

// insertRef adds a ref member after the line member of name's entry, in the
// layout the entry is written in.
func insertRef(text []byte, name, ref string) ([]byte, error) {
	key, _ := json.Marshal(name)  //nolint:errchkjson // a string
	value, _ := json.Marshal(ref) //nolint:errchkjson // a string
	value = bytes.ReplaceAll(value, []byte(`\u0026`), []byte("&"))
	opened := regexp.MustCompile(regexp.QuoteMeta(string(key)) + `\s*:\s*\{`).FindIndex(text)
	if opened == nil {
		return nil, fmt.Errorf("manifest entry %s opens no object", key)
	}
	open := opened[0]
	closeAt := bytes.IndexByte(text[open:], '}')
	if closeAt < 0 {
		return nil, fmt.Errorf("manifest entry %s is not closed", key)
	}
	body := text[open : open+closeAt]
	loc := manifestLine.FindIndex(body)
	if loc == nil {
		return nil, fmt.Errorf("manifest entry %s has no line member", key)
	}
	at := open + loc[1]
	var member []byte
	if bytes.IndexByte(body, '\n') < 0 {
		member = append([]byte(`, "ref": `), value...)
	} else {
		lineStart := bytes.LastIndexByte(text[:open+loc[0]], '\n') + 1
		indent := text[lineStart : open+loc[0]]
		member = slices.Concat([]byte(",\n"), indent, []byte(`"ref": `), value)
	}
	return slices.Concat(text[:at], member, text[at:]), nil
}
