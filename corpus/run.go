package corpus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/deadset-spec/v8/facts"
	"github.com/cplieger/deadset-spec/v8/suppress"
	"github.com/cplieger/deadset-spec/v8/vocab"
)

// HostEnvironment is the platform every fixture's expectations name as the
// host's, set for a Command run after the caller's environment and before Env
// as the go command reads its default target, so a Go analyzer derives the same
// host configuration on every machine (runner.load).
var HostEnvironment = []string{"GOOS=linux", "GOARCH=amd64"}

// Analyzer is the product a run answers the corpus through. Command is the
// program and any leading arguments; a verb and its options follow.
type Analyzer struct {
	// InProcess, where set, answers every invocation in this program in place of
	// Command and Env, for a product linked into its caller, as a schema reader
	// is: it runs the verb and options args holds, a relative path in them read
	// from dir, writes the files a process would, and returns what the process
	// would print and its exit code. An interrupted run sees ctx cancelled.
	// The runner cannot set an environment per invocation in process: the
	// product answers under HostEnvironment set in the program's own, and Env
	// applies to Command alone.
	InProcess func(ctx context.Context, dir string, args []string) (stdout []byte, stderr string, code int)
	Language  string
	Env       []string
	Command   []string
}

// Options narrow and shape one run.
type Options struct {
	// Scratch is the directory each fixture's scratch copy is made in; the
	// system's temporary directory when empty.
	Scratch string
	// Gaps are the code rows the product declares it does not answer yet, the
	// known false findings it holds, and the record that justifies the gaps;
	// nil where it declares none.
	Gaps *Declared
	// Fixtures names the fixtures to answer; every selected one when empty.
	Fixtures []string
	// Jobs is how many fixtures run at once; one when below one.
	Jobs int
}

// The file names the run writes and reads in a fixture's scratch directory.
const (
	nodeModules   = "node_modules"
	renderingDir  = "rendering"
	runnerReason  = "Written by the conformance run to check that the finding it names is suppressed."
	ignoreSummary = "The adjudications the conformance run writes for its suppression phase."
)

// StaleGap is the message of a row a declared gap names whose expectation the
// analyzer answers as written, which fails until the product removes the gap.
const StaleGap = "the analyzer answers this expectation as written, and a declared gap covers it"

// verbAnalyze is the verb every analysis of a fixture runs.
const verbAnalyze = "analyze"

// errFixture is a fixture the runner could not complete, recorded as its failure.
var errFixture = errors.New("fixture")

func fixtureError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errFixture, fmt.Sprintf(format, args...))
}

// Run answers every fixture of the corpus in fsys that lists the analyzer's
// language through the analyzer's command line, in two phases, and returns the
// results document. The product's name and version are what its describe verb
// prints. An error means the run itself could not proceed; a fixture the runner
// could not complete is a failed row.
func Run(ctx context.Context, fsys fs.FS, analyzer Analyzer, options Options) (*Results, error) {
	doc, err := ReadDocument(fsys)
	if err != nil {
		return nil, err
	}
	product, err := describe(ctx, analyzer)
	if err != nil {
		return nil, err
	}
	selected, err := selectFixtures(fsys, doc, analyzer.Language, options.Fixtures)
	if err != nil {
		return nil, err
	}
	rules, err := ReadRules(&doc.Rules)
	if err != nil {
		return nil, err
	}
	load := func(name string) (*Fixture, error) { return LoadFixture(fsys, doc, name) }
	var declared Declared
	if options.Gaps != nil {
		declared = *options.Gaps
	}
	gaps, err := admitGaps(declared.Rows, load, Product{Name: product.Name, Language: analyzer.Language}, rules, declared.Tagged)
	if err != nil {
		return nil, err
	}
	held, err := heldBy(declared.Held, load, analyzer.Language)
	if err != nil {
		return nil, err
	}
	r := &runner{analyzer: analyzer, options: options, gaps: gaps, held: held, rows: map[string]bool{}}
	for _, kind := range doc.SubjectShapes.Row {
		r.rows[kind] = true
	}
	rows := make([]FixtureResult, len(selected))
	work := make(chan int)
	var wg sync.WaitGroup
	for range max(options.Jobs, 1) {
		wg.Go(func() {
			for i := range work {
				rows[i] = r.answerFixture(ctx, selected[i])
			}
		})
	}
	for i := range selected {
		work <- i
	}
	close(work)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	results := &Results{
		CorpusVersion: doc.CorpusVersion,
		Product:       Product{Name: product.Name, Version: product.Version, Language: analyzer.Language},
		Fixtures:      rows,
	}
	results.tally(len(options.Fixtures) > 0)
	return results, nil
}

// selectFixtures loads every fixture whose expectation file lists the language,
// or of those only the ones named.
func selectFixtures(fsys fs.FS, doc *Document, language string, named []string) ([]*Fixture, error) {
	names, err := Names(fsys)
	if err != nil {
		return nil, err
	}
	var selected []*Fixture
	for _, name := range names {
		if len(named) > 0 && !slices.Contains(named, name) {
			continue
		}
		fixture, err := LoadFixture(fsys, doc, name)
		if err != nil {
			return nil, fmt.Errorf("fixture %s: %w", name, err)
		}
		if slices.Contains(fixture.Expect.Languages, language) {
			selected = append(selected, fixture)
		}
	}
	return selected, nil
}

// describe reads the product's name and version from its describe verb.
func describe(ctx context.Context, analyzer Analyzer) (*GapProduct, error) {
	out, stderr, code, err := invoke(ctx, analyzer, "", "", "describe")
	if err != nil {
		return nil, err
	}
	if code != vocab.ExitClean {
		return nil, fmt.Errorf("describe exited %d: %s", code, strings.TrimSpace(stderr))
	}
	var described struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(out, &described); err != nil {
		return nil, fmt.Errorf("describe: %w", err)
	}
	return &GapProduct{Name: described.Name, Version: described.Version}, nil
}

// invoke runs one verb of the analyzer in dir and returns its standard output,
// its standard error and its exit code; err is a failure to run it at all. A
// non-empty interrupt is a path: once a file is there, the run is sent an
// interrupt.
func invoke(ctx context.Context, analyzer Analyzer, dir, interrupt string, args ...string) (stdout []byte, stderr string, code int, err error) {
	if analyzer.InProcess != nil {
		running, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := make(chan struct{})
		if interrupt != "" {
			go interruptOnce(cancel, interrupt, stop)
		}
		stdout, stderr, code = analyzer.InProcess(running, dir, args)
		close(stop)
		return stdout, stderr, code, nil
	}
	argv := append(slices.Clone(analyzer.Command[1:]), args...)
	cmd := exec.CommandContext(ctx, analyzer.Command[0], argv...) //nolint:gosec // the analyzer under test, named by its caller
	cmd.Dir = dir
	// Environ, with Dir set, names dir in PWD: a run reads its directory as the case
	// spells it, not as the inherited PWD would leave it, resolved past every link.
	cmd.Env = append(append(cmd.Environ(), HostEnvironment...), analyzer.Env...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Start(); err != nil {
		return nil, "", 0, fmt.Errorf("run %s: %w", analyzer.Command[0], err)
	}
	stop := make(chan struct{})
	if interrupt != "" {
		go interruptOnce(func() { _ = cmd.Process.Signal(os.Interrupt) }, interrupt, stop) // a run that already ended is not interrupted
	}
	runErr := cmd.Wait()
	close(stop)
	if exit, exited := errors.AsType[*exec.ExitError](runErr); exited {
		return out.Bytes(), errOut.String(), exit.ExitCode(), nil
	}
	if runErr != nil {
		return nil, "", 0, fmt.Errorf("run %s: %w", analyzer.Command[0], runErr)
	}
	return out.Bytes(), errOut.String(), 0, nil
}

// interruptOnce calls interrupt once a file is at marker, unless stop closes
// first.
func interruptOnce(interrupt func(), marker string, stop <-chan struct{}) {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			if _, err := os.Stat(marker); err == nil {
				interrupt()
				return
			}
		}
	}
}

// classLines counts the lines of stderr a group prefix of failure_classes opens.
func classLines(stderr string) int {
	n := 0
	for line := range strings.SplitSeq(stderr, "\n") {
		if strings.HasPrefix(line, vocab.SetupFailurePrefix) || strings.HasPrefix(line, vocab.RunFailurePrefix) {
			n++
		}
	}
	return n
}

type runner struct {
	rows     map[string]bool
	gaps     map[gapKey]*GapRow
	held     map[string][]HeldRow
	analyzer Analyzer
	options  Options
}

// scratch is one fixture's run: where it is copied and the documents both
// analyses read.
type scratch struct {
	dir       string
	rendering string
	config    string // the configuration document the current analysis reads
	scope     bool
	facts     bool // the first analysis is asked for a facts document
}

// The configuration documents of a fixture's run: the one every analysis at
// possible reads and the one its threshold run reads.
const (
	possibleConfig = "deadset.json"
	viewConfig     = "view.json"
)

func (r *runner) answerFixture(ctx context.Context, fixture *Fixture) FixtureResult {
	row, err := r.answer(ctx, fixture)
	if err != nil {
		row = FixtureResult{
			Fixture: fixture.Name, Result: Fail, Expectations: []ExpectationResult{}, Unexpected: []Unexpected{},
			Message: strings.TrimPrefix(err.Error(), errFixture.Error()+": "),
		}
	}
	return row
}

func (r *runner) answer(ctx context.Context, fixture *Fixture) (FixtureResult, error) {
	expect := &fixture.Expect
	rendering := fixture.Renderings[r.analyzer.Language]
	dir, err := os.MkdirTemp(r.options.Scratch, "deadset-corpus-")
	if err != nil {
		return FixtureResult{}, err
	}
	defer os.RemoveAll(dir)
	sites, err := Resolve(expect, r.analyzer.Language, &rendering.Manifest)
	if err != nil {
		return FixtureResult{}, fixtureError("%v", err)
	}
	at := &scratch{dir: dir, rendering: filepath.Join(dir, renderingDir), scope: len(expect.Consumers) > 0}
	before, err := at.prepare(expect, rendering, r.analyzer.Language)
	if err != nil {
		return FixtureResult{}, err
	}
	if expect.Failure != nil {
		return r.failureFixture(ctx, at, fixture.Name, expect.Failure)
	}
	at.facts = len(expect.Facts) > 0 || len(expect.Generated) > 0
	raw, err := r.analyze(ctx, at, "first", slices.ContainsFunc(expect.Expect, func(row Row) bool { return row.Report == ReportNone }))
	if err != nil {
		return FixtureResult{}, err
	}
	view, messages, err := r.viewPhase(ctx, at, expect, raw)
	if err != nil {
		return FixtureResult{}, err
	}
	first := *raw
	report, matched, heldMessage := withoutHeld(raw.report, r.held[fixture.Name])
	first.report = report
	messages = append(messages, heldMessage)
	rows := slices.SortedFunc(slices.Values(expect.Expect), func(a, b Row) int { return strings.Compare(a.Symbol, b.Symbol) })
	held := make([]ExpectationResult, len(rows))
	for i := range rows {
		answering := &first
		if len(rows[i].Beside) > 0 {
			answering = view
		}
		actual, message := answerOf(expect, &rows[i], sites, &rendering.Manifest, answering)
		held[i] = ExpectationResult{Symbol: rows[i].Symbol, Result: Fail, Actual: actual, Message: message}
	}
	written, phaseMessage, err := r.suppressionPhase(ctx, at, expect, sites, &rendering.Manifest, &first, raw, rows, held)
	if err != nil {
		return FixtureResult{}, err
	}
	messages = append(messages, phaseMessage)
	if written != "" {
		before[path.Join(TargetDir, suppress.IgnoreFileName)] = written
	}
	after, err := digests(at.rendering)
	if err != nil {
		return FixtureResult{}, err
	}
	if !maps.Equal(after, before) {
		return FixtureResult{}, fixtureError("the analyses changed a file of the rendering")
	}
	for i := range rows {
		decide(&held[i], gapFor(r.gaps, fixture.Name, rows[i].Symbol))
	}
	result := r.fixtureResult(fixture, sites, &first, view, held, messages)
	result.Held = matched
	return result, nil
}

// viewPhase runs the fixture's threshold analysis, over the scratch copy before
// any suppression is written, and holds its findings to those the possible run
// shows at that minimum; it returns the analysis the threshold-phase members are
// answered from, the possible run where no threshold run is owed.
func (r *runner) viewPhase(ctx context.Context, at *scratch, expect *Expectation, first *analysis) (*analysis, []string, error) {
	minimum, runs := viewMinimum(expect)
	if !runs {
		return first, nil, nil
	}
	at.config = viewConfig
	defer func() { at.config = possibleConfig }()
	view, err := r.analyze(ctx, at, "view", false)
	if err != nil {
		return nil, nil, err
	}
	return view, []string{viewDifference(first.report, view.report, minimum), factsViewDifference(first.facts, view.facts, minimum)}, nil
}

// prepare writes the rendering, the configuration document and the scope
// document of one fixture, and returns the digests of the rendering's files.
func (at *scratch) prepare(expect *Expectation, rendering *Rendering, language string) (map[string]string, error) {
	if _, err := writeRendering(at.rendering, rendering); err != nil {
		return nil, err
	}
	for _, file := range expect.Unnameable {
		if err := os.Rename(filepath.Join(at.rendering, filepath.FromSlash(file)), filepath.Join(at.rendering, filepath.FromSlash(unnameableName(file)))); err != nil {
			return nil, fixtureError("rename %s for the run: %v", file, err)
		}
	}
	before, err := digests(at.rendering)
	if err != nil {
		return nil, err
	}
	at.config = possibleConfig
	if err := writeConfig(filepath.Join(at.dir, possibleConfig), expect, &rendering.Manifest, language, judgedAt); err != nil {
		return nil, err
	}
	if minimum, runs := viewMinimum(expect); runs {
		if err := writeConfig(filepath.Join(at.dir, viewConfig), expect, &rendering.Manifest, language, minimum); err != nil {
			return nil, err
		}
	}
	if at.scope {
		if err := os.WriteFile(filepath.Join(at.dir, "scope.json"), scopeOf(expect, at.rendering), 0o600); err != nil {
			return nil, err
		}
	}
	return before, nil
}

// fixtureResult is the fixture's row from its decided expectations, the
// messages its phases gave and the fixture-level members its reports answer:
// the first report all but suppressions_in_effect, which the threshold run's
// report answers.
func (r *runner) fixtureResult(fixture *Fixture, sites map[string]Site, first, view *analysis, held []ExpectationResult, phases []string) FixtureResult {
	rendering := fixture.Renderings[r.analyzer.Language]
	expect, manifest := &fixture.Expect, &rendering.Manifest
	unexpected := unexpectedOf(first.report, expect, sites, manifest)
	messages := slices.DeleteFunc(slices.Clone(phases), func(message string) bool { return message == "" })
	sides := map[string]string{}
	if data, held := rendering.Files[edgesDocumentPath]; held {
		var err error
		if sides, err = edgeSides(data); err != nil {
			messages = append(messages, fmt.Sprintf("the rendering's %s: %v", edgesDocumentPath, err))
		}
	}
	for _, message := range []string{
		edgeDifferences(expect, manifest, sides, first.report),
		factsDifferences(expect, manifest, r.analyzer.Language, view.facts),
		notBuiltDifference(manifest, first.report),
		skipDifferences(expect, manifest, first.report),
		noteDifferences(expect, first.report),
		conventionDifferences(expect, first.report),
		inEffectDifference(expect, view.report),
	} {
		if message != "" {
			messages = append(messages, message)
		}
	}
	result := Pass
	switch {
	case len(unexpected) > 0 || len(messages) > 0 || slices.ContainsFunc(held, func(row ExpectationResult) bool { return row.Result == Fail }):
		result = Fail
	case slices.ContainsFunc(held, func(row ExpectationResult) bool { return row.Result == Gap }):
		result = Gap
	}
	return FixtureResult{Fixture: fixture.Name, Result: result, Expectations: held, Unexpected: unexpected, Message: strings.Join(messages, "; ")}
}

// writeRendering writes the rendering's files below dir, an installed tree under
// the name node_modules, and returns each file's digest by its rendered path.
func writeRendering(dir string, rendering *Rendering) (map[string]string, error) {
	for _, name := range rendering.Sorted() {
		target := filepath.Join(dir, filepath.FromSlash(installedAs(name)))
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return nil, err
		}
		if err := os.WriteFile(target, rendering.Files[name], 0o600); err != nil {
			return nil, err
		}
	}
	return digests(dir)
}

// installedAs is a rendering path with an installed directory at the rendering
// root or in the target named node_modules, as the corpus layout states.
func installedAs(name string) string {
	for _, prefix := range installedPrefixes {
		if rest, below := strings.CutPrefix(name, prefix); below {
			return strings.TrimSuffix(prefix, InstalledDir+"/") + nodeModules + "/" + rest
		}
	}
	return name
}

// digests is the SHA-256 of every file below dir, by its slash path from dir.
func digests(dir string) (map[string]string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	tree := root.FS()
	held := map[string]string{}
	err = fs.WalkDir(tree, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		data, readErr := fs.ReadFile(tree, p)
		if readErr != nil {
			return readErr
		}
		held[p] = fmt.Sprintf("%x", sha256.Sum256(data))
		return nil
	})
	return held, err
}

// disabledExemptions writes the classes the fixture switches off into the
// document's exemptions.disabled, where it names any.
func disabledExemptions(expect *Expectation, doc map[string]any) {
	if len(expect.DisabledExemptions) == 0 {
		return
	}
	disabled := make([]string, 0, len(expect.DisabledExemptions))
	for _, one := range expect.DisabledExemptions {
		disabled = append(disabled, one.Class)
	}
	doc["exemptions"] = map[string]any{"disabled": disabled}
}

// writeConfig writes the configuration document the fixture is answered under
// at a minimum to name.
func writeConfig(name string, expect *Expectation, manifest *Manifest, language, minimum string) error {
	config, err := configOf(expect, manifest, language, minimum)
	if err != nil {
		return err
	}
	return os.WriteFile(name, config, 0o600)
}

// configOf is the configuration document the fixture is answered under at a
// minimum: its target kind, analysis.min_confidence where minimum names one,
// and every key its members name, each other key left at its default.
func configOf(expect *Expectation, manifest *Manifest, language, minimum string) ([]byte, error) {
	doc := map[string]any{"target": map[string]any{"kind": expect.TargetKind}}
	analysis := map[string]any{}
	section := map[string]any{}
	if minimum != "" {
		analysis["min_confidence"] = minimum
	}
	if expect.ConsumerTests != "" {
		analysis["consumer_tests"] = expect.ConsumerTests
	}
	if err := closedWorld(expect, manifest, language, doc, analysis, section); err != nil {
		return nil, err
	}
	if len(analysis) > 0 {
		doc["analysis"] = analysis
	}
	if len(expect.Severity) > 0 {
		doc["severity"] = expect.Severity
	}
	disabledExemptions(expect, doc)
	if len(expect.ConfiguredRoots) > 0 {
		patterns := make([]string, 0, len(expect.ConfiguredRoots))
		for _, name := range slices.Sorted(maps.Keys(expect.ConfiguredRoots)) {
			patterns = append(patterns, expect.ConfiguredRoots[name])
		}
		doc["roots"] = map[string]any{"patterns": patterns}
	}
	configuredDeclarations(expect, section)
	if len(expect.EntryFiles) > 0 {
		section["entry_files"] = expect.EntryFiles
	}
	if len(expect.ImportPaths) > 0 {
		section["import_paths"] = expect.ImportPaths
	}
	if len(expect.DisabledConventions) > 0 {
		section["disabled_conventions"] = expect.DisabledConventions
	}
	if len(section) > 0 {
		doc[language] = section
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// closedWorld sets the keys each fact of the closed_world member names: the
// consumers complete, the matrix complete over the manifest's configurations,
// and the language's roots_complete where its section has the key.
func closedWorld(expect *Expectation, manifest *Manifest, language string, doc, analysis, section map[string]any) error {
	for _, fact := range expect.ClosedWorld {
		switch fact {
		case WorldConsumers:
			doc["consumers"] = map[string]any{"complete": true}
		case WorldMatrix:
			configurations, err := declaredMatrix(manifest.Configurations)
			if err != nil {
				return err
			}
			analysis["matrix"] = map[string]any{"complete": true}
			analysis["configurations"] = configurations
		case WorldRoots:
			if hasRootsComplete(language) {
				section["roots_complete"] = true
			}
		default:
			return fixtureError("the expectation file declares the closed-world fact %q", fact)
		}
	}
	return nil
}

// configuredDeclarations writes each configured declaration under its key in
// ascending order of logical name, an entry of a lifecycle contract's list as
// one contract of its own holding that entry and its members.
func configuredDeclarations(expect *Expectation, section map[string]any) {
	for _, name := range slices.Sorted(maps.Keys(expect.ConfiguredDeclarations)) {
		declared := expect.ConfiguredDeclarations[name]
		_, key, _ := strings.Cut(declared.Key, ".")
		var entry any = declared.Entry
		if contract, list, lifecycle := strings.Cut(key, "."); lifecycle {
			key = contract
			entry = map[string]any{list: []map[string]string{declared.Entry}, "members": slices.Concat([]string{}, declared.Members)}
		}
		held, _ := section[key].([]any)
		section[key] = append(held, entry)
	}
}

// hasRootsComplete reports whether the configuration gives the language a
// roots_complete key, the key a closed-world roots fact sets.
func hasRootsComplete(language string) bool {
	_, declared := vocab.ConfigKeyOf(vocab.Key(language + ".roots_complete"))
	return declared
}

// declaredMatrix is the platform configurations a manifest's identifiers name:
// the operating system, the architecture and any tags joined by hyphens.
func declaredMatrix(identifiers []string) ([]map[string]any, error) {
	declared := make([]map[string]any, 0, len(identifiers))
	for _, id := range identifiers {
		parts := strings.Split(id, "-")
		if len(parts) < 2 {
			return nil, fixtureError("the manifest declares the configuration %q, and an identifier names an operating system and an architecture", id)
		}
		entry := map[string]any{"id": id, "os": parts[0], "arch": parts[1]}
		if len(parts) > 2 {
			entry["tags"] = parts[2:]
		}
		declared = append(declared, entry)
	}
	return declared, nil
}

// scopeOf is the scope document naming each consumer of the fixture beside the
// target, by absolute path, so the rendering holds no file the runner added.
func scopeOf(expect *Expectation, rendering string) []byte {
	type entry struct {
		Path string `json:"path"`
		Role string `json:"role"`
	}
	doc := struct {
		Target    entry   `json:"target"`
		Consumers []entry `json:"consumers"`
	}{Target: entry{Path: filepath.Join(rendering, TargetDir), Role: "target"}}
	for _, name := range expect.Consumers {
		doc.Consumers = append(doc.Consumers, entry{Path: filepath.Join(rendering, name), Role: "consumer"})
	}
	data, _ := json.Marshal(doc) //nolint:errchkjson // strings only
	return append(data, '\n')
}

// options is the analyzer options every verb of a fixture's run takes.
func (at *scratch) options() []string {
	args := []string{"--target=" + path.Join(renderingDir, TargetDir), "--config=" + filepath.Join(at.dir, at.config)}
	if at.scope {
		args = append(args, "--scope="+filepath.Join(at.dir, "scope.json"))
	}
	return args
}

// analysis is what one analysis of the rendering answered: its report, its
// facts document where it was asked for one, and the classes the
// retained-symbol listing names at each site.
type analysis struct {
	report   *wireReport
	facts    *facts.Document
	retained map[Site][]string
}

// analyze runs the analyze verb into a report held to the report schema, and the
// print-retained verb where withRetained asks for the listing.
func (r *runner) analyze(ctx context.Context, at *scratch, phase string, withRetained bool) (*analysis, error) {
	held := &analysis{report: &wireReport{}, retained: map[Site][]string{}}
	if err := r.report(ctx, at, phase, held); err != nil {
		return nil, err
	}
	if !withRetained {
		return held, nil
	}
	out, stderr, code, err := invoke(ctx, r.analyzer, at.dir, "", append([]string{"print-retained"}, at.options()...)...)
	if err != nil {
		return nil, err
	}
	if !retainedExitAccepted(code) {
		return nil, fixtureError("print-retained exited %d, want %d: %s", code, vocab.ExitClean, strings.TrimSpace(stderr))
	}
	if held.retained, err = retainedListing(out); err != nil {
		return nil, fixtureError("print-retained: %v", err)
	}
	return held, nil
}

// report runs the analyze verb and decodes the report it wrote, held to the
// report schema, and, in the first and the view analysis of a fixture naming
// facts, the facts document it wrote, held to the facts schema, with the first
// analysis's report and exit code held to those of an analysis without --facts.
func (r *runner) report(ctx context.Context, at *scratch, phase string, into *analysis) error {
	name := filepath.Join(at.dir, phase+".report.json")
	args := append([]string{verbAnalyze}, append(at.options(), "--report="+name)...)
	asked := at.facts && (phase == "first" || phase == "view")
	factsName := filepath.Join(at.dir, phase+".facts.json")
	if asked {
		args = append(args, "--facts="+factsName)
	}
	_, stderr, code, err := invoke(ctx, r.analyzer, at.dir, "", args...)
	if err != nil {
		return err
	}
	if code != vocab.ExitClean && code != vocab.ExitFindings && code != vocab.ExitPending {
		return fixtureError("the %s analysis exited %d: %s", phase, code, strings.TrimSpace(stderr))
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return fixtureError("the %s analysis wrote no report: %v", phase, err)
	}
	written := data
	if invalid := ValidateReport(data); invalid != nil {
		return fixtureError("the %s report does not meet the report schema: %v", phase, invalid)
	}
	if undecoded := json.Unmarshal(data, into.report); undecoded != nil {
		return fixtureError("the %s report: %v", phase, undecoded)
	}
	if !asked {
		return nil
	}
	if data, err = os.ReadFile(factsName); err != nil {
		return fixtureError("the %s analysis wrote no facts document: %v", phase, err)
	}
	if into.facts, err = facts.Decode(data); err != nil {
		return fixtureError("the %s facts document: %v", phase, err)
	}
	if phase != "first" {
		return nil
	}
	return r.sameWithoutFacts(ctx, at, written, code)
}

// sameWithoutFacts runs the analyze verb once more without --facts and holds
// its report and exit code to those the run with it gave.
func (r *runner) sameWithoutFacts(ctx context.Context, at *scratch, written []byte, code int) error {
	name := filepath.Join(at.dir, "without-facts.report.json")
	_, _, plainCode, err := invoke(ctx, r.analyzer, at.dir, "", append([]string{verbAnalyze}, append(at.options(), "--report="+name)...)...)
	if err != nil {
		return err
	}
	plain, err := os.ReadFile(name)
	switch {
	case err != nil:
		return fixtureError("the analysis without --facts wrote no report: %v", err)
	case plainCode != code:
		return fixtureError("the analysis exited %d with --facts and %d without it", code, plainCode)
	case !bytes.Equal(plain, written):
		return fixtureError("the report written with --facts differs from the one written without it")
	}
	return nil
}

// retainedExitAccepted reports whether print-retained ended as a listing must:
// with the clean code, the one success contract/cli.json lists for the verb.
func retainedExitAccepted(code int) bool { return code == vocab.ExitClean }

// retainedListing reads print-retained's lines: a reference, the declaration's
// position, then each record's class, site and detail, tab-separated; it returns
// the classes at each declaration's site, sorted. A position of the declaration
// or of a record that is no path, positive line and positive column refuses the
// listing.
func retainedListing(out []byte) (map[Site][]string, error) {
	held := map[Site][]string{}
	for line := range strings.SplitSeq(strings.TrimSuffix(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 5 || (len(fields)-2)%3 != 0 {
			return nil, fmt.Errorf("line %q names no reference, position and record", line)
		}
		site, err := positionSite(fields[1])
		if err != nil {
			return nil, err
		}
		classes, err := recordClasses(fields[2:])
		if err != nil {
			return nil, err
		}
		for _, class := range classes {
			if !slices.Contains(held[site], class) {
				held[site] = append(held[site], class)
			}
		}
		slices.Sort(held[site])
	}
	return held, nil
}

// recordClasses is the class of each record of one listing line, its class,
// site and detail fields, each site held to a well-formed position.
func recordClasses(records []string) ([]string, error) {
	var classes []string
	for i := 0; i < len(records); i += 3 {
		if _, err := positionSite(records[i+1]); err != nil {
			return nil, fmt.Errorf("the evidence of %s: %w", records[i], err)
		}
		classes = append(classes, records[i])
	}
	return classes, nil
}

// positionSite reads a path:line:column position relative to the target root,
// a nonempty path and a positive line and column, as the site it names from the
// rendering root.
func positionSite(position string) (Site, error) {
	rest, column, withColumn := strings.CutLast(position, ":")
	file, line, withLine := strings.CutLast(rest, ":")
	n, lineErr := strconv.Atoi(line)
	c, columnErr := strconv.Atoi(column)
	if !withColumn || !withLine || file == "" || lineErr != nil || columnErr != nil || n < 1 || c < 1 {
		return Site{}, fmt.Errorf("position %q is no path, positive line and positive column", position)
	}
	return Site{File: path.Join(TargetDir, file), Line: n}, nil
}

// failureFixture answers a fixture whose run must end with a failure: it names
// fresh --report and --facts destinations, which the run must leave absent.
func (r *runner) failureFixture(ctx context.Context, at *scratch, name string, want *Failure) (FixtureResult, error) {
	report := filepath.Join(at.dir, "first.report.json")
	factsDocument := filepath.Join(at.dir, "first.facts.json")
	args := append([]string{verbAnalyze}, append(at.options(), "--report="+report, "--facts="+factsDocument)...)
	stdout, stderr, code, err := invoke(ctx, r.analyzer, at.dir, "", args...)
	if err != nil {
		return FixtureResult{}, err
	}
	end := failureEnd{code: code, stdout: stdout, stderr: stderr, escaped: want.Class == vocab.RunUnreportablePath}
	for option, destination := range map[string]string{"--report": report, "--facts": factsDocument} {
		if _, err := os.Lstat(destination); !errors.Is(err, fs.ErrNotExist) {
			end.written = append(end.written, option)
		}
	}
	slices.Sort(end.written)
	row := FixtureResult{Fixture: name, Result: Pass, Expectations: []ExpectationResult{}, Unexpected: []Unexpected{}}
	if message := failureDifference(want, &end); message != "" {
		row.Result, row.Message = Fail, message
	}
	return row, nil
}

// failureEnd is how one run that must fail ended: its exit code, its standard
// output and error, the destinations it wrote, and whether its standard error
// must hold no C0 or DEL character, as it must where the failure names a path no
// report can spell.
type failureEnd struct {
	stdout  []byte
	stderr  string
	written []string
	code    int
	escaped bool
}

// failurePrefix is the group prefix of the class's line: setup failure: for a
// setup class and run failure: for a run class.
func failurePrefix(class string) string {
	if slices.ContainsFunc(vocab.RunClasses(), func(c vocab.RunClass) bool { return c.Name == class }) {
		return vocab.RunFailurePrefix
	}
	return vocab.SetupFailurePrefix
}

// failureDifference is why one run's end does not answer the fixture's failure,
// or "": the run exits with the failure code, prints nothing on standard output,
// leaves both destinations absent, and prints exactly one class line, opened by
// the class's group prefix, that contains every name.
func failureDifference(want *Failure, end *failureEnd) string {
	prefix := failurePrefix(want.Class) + want.Class + ": "
	named := false
	for line := range strings.SplitSeq(end.stderr, "\n") {
		if strings.HasPrefix(line, prefix) && !slices.ContainsFunc(want.Names, func(name string) bool { return !names(line, name, end.escaped) }) {
			named = true
		}
	}
	var held []string
	if end.code != vocab.ExitFailure {
		held = append(held, fmt.Sprintf("want exit %d, got %d", vocab.ExitFailure, end.code))
	}
	if len(end.stdout) > 0 {
		held = append(held, fmt.Sprintf("want nothing on standard output, got %d bytes", len(end.stdout)))
	}
	for _, option := range end.written {
		held = append(held, fmt.Sprintf("want %s left absent, got a file there", option))
	}
	if n := classLines(end.stderr); n != 1 {
		held = append(held, fmt.Sprintf("want exactly one class line, got %d", n))
	}
	if end.escaped && strings.ContainsFunc(end.stderr, func(c rune) bool { return c != '\n' && unreportable(c) }) {
		held = append(held, "want every C0 and DEL character escaped on standard error")
	}
	if !named {
		quoted, _ := json.Marshal(strings.TrimSpace(end.stderr)) //nolint:errchkjson // a string
		prefixed, _ := json.Marshal(prefix)                      //nolint:errchkjson // a string
		held = append(held, fmt.Sprintf("want a line starting %s naming %s, got %s", prefixed, strings.Join(want.Names, ", "), quoted))
	}
	return strings.Join(held, "; ")
}

// names reports whether a class line names the string. Where the failure names
// a path no report can spell, the line must name exactly that path: no path
// character stands on either side of it, so a longer or a shorter path that
// holds the name does not answer it.
func names(line, name string, exact bool) bool {
	if !exact {
		return strings.Contains(line, name)
	}
	for at := 0; ; {
		i := strings.Index(line[at:], name)
		if i < 0 {
			return false
		}
		start, end := at+i, at+i+len(name)
		before, _ := utf8.DecodeLastRuneInString(line[:start])
		after, _ := utf8.DecodeRuneInString(line[end:])
		if (start == 0 || !pathCharacter(before)) && (end == len(line) || !pathCharacter(after) || after == '.' && end+1 == len(line)) {
			return true
		}
		at = start + 1
	}
}

// pathCharacter reports whether the character can continue a path a class line
// names: a letter, a digit, a separator, or one of . _ - \ { }.
func pathCharacter(c rune) bool {
	return unicode.IsLetter(c) || unicode.IsDigit(c) || strings.ContainsRune(`/\._-{}`, c)
}

// unreportable reports whether a report path refuses the character: U+0000 to
// U+001F and U+007F, the set contract/finding.schema.json refuses.
func unreportable(c rune) bool { return c <= 0x1f || c == 0x7f }

// escapeUnreportable spells each character a report path refuses as \u{H}, with
// uppercase hexadecimal digits and no leading zero, and leaves every other
// character as it is.
func escapeUnreportable(name string) string {
	var b strings.Builder
	for _, c := range name {
		if unreportable(c) {
			fmt.Fprintf(&b, `\u{%X}`, c)
			continue
		}
		b.WriteRune(c)
	}
	return b.String()
}

// unnameableName is the scratch name the runner gives a file an expectation
// lists under unnameable: U+007F before its extension, or at its end where it
// has none, a character Windows file names admit and no report can spell.
func unnameableName(file string) string {
	dir, base := path.Split(file)
	if dot := strings.LastIndex(base, "."); dot > 0 {
		return dir + base[:dot] + "\x7f" + base[dot:]
	}
	return dir + base + "\x7f"
}

// decide sets one row's outcome: a pass when the answer matches and the
// suppression phase held, and a fail when either does not. A row a declared gap
// names is a gap only where its finding is absent, with no finding of any code
// at its site; it fails where the row passes, and where a finding is there.
func decide(held *ExpectationResult, gap *GapRow) {
	if held.Message == "" && held.Suppression != nil && (!held.Suppression.Suppressed || held.Suppression.Stale) {
		held.Message = fmt.Sprintf("the report phase agrees and the suppression phase does not: suppressed is %t and stale is %t",
			held.Suppression.Suppressed, held.Suppression.Stale)
	}
	held.Result = Pass
	if held.Message != "" {
		held.Result = Fail
	}
	switch {
	case gap == nil:
	case held.Message == "":
		held.Result, held.Message = Fail, StaleGap
	case held.Actual.Report == ReportNone:
		held.Result, held.Capability = Gap, gap.Capability
	default:
		held.Message = fmt.Sprintf("a declared gap covers only an absent finding, and the analyzer answered %s: %s", held.Actual.Report, held.Message)
	}
}
