package corpus

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	spec "github.com/cplieger/deadset-spec/v8"
)

// TestNoFixtureOrCaseIsPending holds the corpus to no label that turns a red
// answer into a pass: an expectation file, a command-line case and a results
// document naming pending are each refused.
func TestNoFixtureOrCaseIsPending(t *testing.T) {
	var expect Expectation
	if err := DecodeStrict([]byte(`{"name": "a", "pending": "a rule"}`), &expect); err == nil {
		t.Error("DecodeStrict(an expectation file naming pending) = nil, want it refused")
	}
	var c Case
	if err := DecodeStrict([]byte(`{"description": "d", "pending": "a rule"}`), &c); err == nil {
		t.Error("DecodeStrict(a case naming pending) = nil, want it refused")
	}
	results := `{"corpus_version": "7.0.0", "product": {"name": "p", "version": "1.0.0", "language": "go"}, "result": "pass",
		"totals": {"fixtures": 1, "pass": 0, "gap": 0, "fail": 0, "pending": 1},
		"fixtures": [{"fixture": "a", "result": "pending", "expectations": [], "unexpected": []}]}`
	if err := Validate(ResultsSchemaPath, []byte(results)); err == nil {
		t.Error("Validate(a results document with a pending fixture) = nil, want it refused")
	}
}

// gapFixture is one fixture of two code rows and a none row citing one rule
// each language follows.
func gapFixture() *Fixture {
	return &Fixture{Name: "f", Expect: Expectation{
		Name: "f", Languages: []string{"go"}, Rules: []string{"confidence.23"},
		Expect: []Row{
			{Symbol: "Initial", Report: "DS1404", Confidence: "certain"},
			{Symbol: "Kept", Report: ReportNone},
			{Symbol: "Held", Report: ReportNone, RetainedBy: []string{"interface-satisfaction"}},
		},
	}}
}

// taggedRecord is a frozen product record for gapFixture: Initial at the
// fixture's result and the expectation's result, answered as report.
func taggedRecord(fixtureResult, rowResult, report string) *Results {
	return &Results{Product: Product{Name: "p", Language: "go"}, Fixtures: []FixtureResult{{
		Fixture: "f", Result: fixtureResult,
		Expectations: []ExpectationResult{{Symbol: "Initial", Result: rowResult, Capability: capabilityOf(rowResult), Actual: Answer{Report: report}}},
	}}}
}

// capabilityOf is the capability a tagged row of the result carries.
func capabilityOf(result string) string {
	if result == Gap {
		return "DS1404"
	}
	return ""
}

// TestADeclaredGapNamesOneCodeRowAndARuleAndTheTaggedRecordJustifiesIt holds a
// declared gap to its shape and to the frozen tagged product's record: one
// fixture, one symbol, the code of a code row, a rule the fixture cites that the
// language follows, and an absence the record already had in a fixture it marked
// pending or a row it already reported as that gap.
func TestADeclaredGapNamesOneCodeRowAndARuleAndTheTaggedRecordJustifiesIt(t *testing.T) {
	rules := Rules{"confidence.23": {"go", "ts"}, "references-ts.1": {"ts"}}
	fixtures := map[string]*Fixture{"f": gapFixture()}
	good := GapRow{Fixture: "f", Symbol: "Initial", Capability: "DS1404", Rule: "confidence.23", Reason: "r"}
	pending := taggedRecord("pending", Fail, ReportNone)
	cases := []struct {
		name   string
		gap    GapRow
		tagged *Results
		want   string
	}{
		{name: "legacy_pending_absence", gap: good, tagged: pending},
		{name: "carried_gap", gap: good, tagged: taggedRecord(Gap, Gap, ReportNone)},
		{name: "no_symbol", gap: GapRow{Fixture: "f", Capability: "DS1404", Rule: "confidence.23", Reason: "r"}, tagged: pending, want: "names no symbol"},
		{name: "none_row", gap: GapRow{Fixture: "f", Symbol: "Kept", Capability: "DS1404", Rule: "confidence.23", Reason: "r"}, tagged: pending, want: "no code row"},
		{name: "retention_class", gap: GapRow{Fixture: "f", Symbol: "Held", Capability: "interface-satisfaction", Rule: "confidence.23", Reason: "r"}, tagged: pending, want: "no code row"},
		{name: "another_code", gap: GapRow{Fixture: "f", Symbol: "Initial", Capability: "DS1001", Rule: "confidence.23", Reason: "r"}, tagged: pending, want: "the row reports DS1404"},
		{name: "no_rule", gap: GapRow{Fixture: "f", Symbol: "Initial", Capability: "DS1404", Reason: "r"}, tagged: pending, want: "the fixture does not cite"},
		{name: "uncited_rule", gap: GapRow{Fixture: "f", Symbol: "Initial", Capability: "DS1404", Rule: "references-ts.1", Reason: "r"}, tagged: pending, want: "the fixture does not cite"},
		{name: "unknown_fixture", gap: GapRow{Fixture: "g", Symbol: "Initial", Capability: "DS1404", Rule: "confidence.23", Reason: "r"}, tagged: pending, want: "no fixture"},
		{name: "no_tagged_record", gap: good, want: "no tagged results record"},
		{name: "tagged_pass", gap: good, tagged: taggedRecord(Pass, Pass, "DS1404"), want: "not justified"},
		{name: "tagged_fail", gap: good, tagged: taggedRecord(Fail, Fail, ReportNone), want: "not justified"},
		{name: "tagged_present", gap: good, tagged: taggedRecord("pending", Fail, "DS1404"), want: "not justified"},
		{name: "tagged_other_product", gap: good, tagged: &Results{Product: Product{Name: "q", Language: "go"}, Fixtures: pending.Fixtures}, want: "another product"},
		{name: "tagged_other_language", gap: good, tagged: &Results{Product: Product{Name: "p", Language: "ts"}, Fixtures: pending.Fixtures}, want: "another product"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := admitGaps([]GapRow{tc.gap}, func(name string) (*Fixture, error) {
				if fixture, ok := fixtures[name]; ok {
					return fixture, nil
				}
				return nil, os.ErrNotExist
			}, Product{Name: "p", Language: "go"}, rules, tc.tagged)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("admitGaps(%s) = %v, want %q", tc.name, err, tc.want)
			}
		})
	}
	if _, err := admitGaps([]GapRow{good, good}, func(string) (*Fixture, error) { return gapFixture(), nil }, Product{Name: "p", Language: "go"}, rules, pending); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("admitGaps(one gap twice) = %v, want it refused", err)
	}
}

// TestADeclaredGapAppliesOnlyToAnAbsentFinding holds an admitted gap to the
// candidate's answer: it reports a gap only where the row's finding is absent,
// and fails where the row passes or a finding sits at the row's site.
func TestADeclaredGapAppliesOnlyToAnAbsentFinding(t *testing.T) {
	row := &Row{Symbol: "Initial", Report: "DS1404", Confidence: "certain"}
	gap := &GapRow{Fixture: "f", Symbol: "Initial", Capability: "DS1404", Rule: "confidence.23", Reason: "r"}
	absent := ExpectationResult{Symbol: row.Symbol, Actual: Answer{Report: ReportNone}, Message: "want DS1404 as the finding at target/main.go:7, got none"}
	if decide(&absent, gap); absent.Result != Gap || absent.Capability != "DS1404" {
		t.Errorf("decide(an absent finding under a gap) = %+v, want a gap", absent)
	}
	passing := ExpectationResult{Symbol: row.Symbol, Actual: Answer{Report: "DS1404", Confidence: "certain"}, Suppression: &Suppression{Suppressed: true}}
	if decide(&passing, gap); passing.Result != Fail || passing.Message != StaleGap {
		t.Errorf("decide(a passing row under a gap) = %+v, want a failure with the stale-gap message", passing)
	}
	downgraded := ExpectationResult{Symbol: row.Symbol, Actual: Answer{Report: "DS1404", Confidence: "possible"}, Message: "confidence want certain got possible"}
	if decide(&downgraded, gap); downgraded.Result != Fail || !strings.Contains(downgraded.Message, "covers only an absent finding") {
		t.Errorf("decide(a finding at the site with another confidence under a gap) = %+v, want a failure", downgraded)
	}
	other := ExpectationResult{Symbol: row.Symbol, Actual: Answer{Report: "DS1002"}, Message: "want DS1404 as the finding at target/main.go:7, got DS1002"}
	if decide(&other, gap); other.Result != Fail {
		t.Errorf("decide(another code at the site under a gap) = %+v, want a failure", other)
	}
}

// TestAFilteredOrEmptyRunIsDiagnostic holds the runner to a results document
// that is never a release pass unless it answers every fixture of the language:
// a one-fixture selection and an empty one are both diagnostic.
func TestAFilteredOrEmptyRunIsDiagnostic(t *testing.T) {
	clean, err := spec.Examples.ReadFile("examples/reports/clean.json")
	if err != nil {
		t.Fatal(err)
	}
	inProcess := func(_ context.Context, _ string, args []string) ([]byte, string, int) {
		if args[0] == "describe" {
			return []byte(`{"name": "p", "version": "1.0.0"}`), "", 0
		}
		for _, arg := range args {
			if name, ok := strings.CutPrefix(arg, "--report="); ok {
				_ = os.WriteFile(name, clean, 0o600)
			}
		}
		return nil, "", 0
	}
	analyzer := Analyzer{Language: "go", InProcess: inProcess}
	one, err := Run(t.Context(), spec.Corpus, analyzer, Options{Fixtures: []string{"applied-replace-local-dependency"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(one.Fixtures) != 1 || one.Fixtures[0].Result != Pass {
		t.Fatalf("Setup: Run(one fixture) rows = %+v, want one passing row", one.Fixtures)
	}
	if one.Result != Diagnostic {
		t.Errorf("Run(one fixture).Result = %q, want %q", one.Result, Diagnostic)
	}
	empty, err := Run(t.Context(), spec.Corpus, analyzer, Options{Fixtures: []string{"no-such-fixture"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Fixtures) != 0 || empty.Result != Diagnostic {
		t.Errorf("Run(an empty selection) = %d rows, result %q, want none and %q", len(empty.Fixtures), empty.Result, Diagnostic)
	}
	if err := Validate(ResultsSchemaPath, mustEncode(t, one)); err != nil {
		t.Errorf("Validate(a diagnostic results document) = %v, want it to meet the results schema", err)
	}
}

func mustEncode(t *testing.T, results *Results) []byte {
	t.Helper()
	data, err := Encode(results)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestACodeRowNeedsTheRefOfItsSubject holds every row reporting a finding about
// a declaration to a manifest ref: Resolve refuses an entry that spells none,
// so the runner always answers the row by its subject's identity.
func TestACodeRowNeedsTheRefOfItsSubject(t *testing.T) {
	expect := Expectation{Expect: []Row{{Symbol: "Initial", Report: "DS1404", Confidence: "certain"}}}
	manifest := Manifest{Symbols: map[string]ManifestPosition{"Initial": {File: "target/main.go", Line: new(7)}}}
	if _, err := Resolve(&expect, "go", &manifest); !errors.Is(err, ErrNoRef) {
		t.Errorf("Resolve(a DS1404 row with no ref) = %v, want %v", err, ErrNoRef)
	}
}

// TestARowIsAnsweredByTheFindingOfItsRef holds a row to the finding whose
// reference is the row's at its site: a finding for another subject there, or
// for the renamed enclosing function, answers nothing and is unexpected, and a
// second finding beside the row's own leaves the row passing.
func TestARowIsAnsweredByTheFindingOfItsRef(t *testing.T) {
	expect := &Expectation{Expect: []Row{{Symbol: "Initial", Report: "DS1404", Confidence: "certain"}}}
	sites := map[string]Site{"Initial": {File: "target/main.go", Line: 7}}
	manifest := &Manifest{Symbols: map[string]ManifestPosition{"Initial": {File: "target/main.go", Line: new(7), Ref: "go://example.com/app#main"}}}
	finding := func(ref string, column int) wireFinding {
		found := wireFinding{Code: "DS1404", Confidence: "certain", Position: wirePosition{Path: "main.go", Line: 7, Column: column}}
		found.Symbol.Ref = ref
		return found
	}
	for _, tc := range []struct {
		name       string
		findings   []wireFinding
		answered   bool
		unexpected int
	}{
		{"its_own_finding", []wireFinding{finding("go://example.com/app#main", 2)}, true, 0},
		{"the_enclosing_function_renamed", []wireFinding{finding("go://example.com/app#renamed", 2)}, false, 1},
		{"another_subject_beside_its_own", []wireFinding{finding("go://example.com/app#other", 2), finding("go://example.com/app#main", 9)}, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			held := &analysis{report: &wireReport{Findings: tc.findings}}
			_, message := answerOf(expect, &expect.Expect[0], sites, manifest, held)
			if got := message == ""; got != tc.answered {
				t.Errorf("answerOf() message = %q, want answered %t", message, tc.answered)
			}
			if got := unexpectedOf(held.report, expect, sites, manifest); len(got) != tc.unexpected {
				t.Errorf("unexpectedOf() = %v, want %d", got, tc.unexpected)
			}
		})
	}
}

// TestCheckRefusesARefTheGrammarDerivesOtherwise holds a manifest ref to the
// one contract/grammar/symbol-ref.md derives from the declaration at its site,
// in a txtar rendering and a directory rendering alike, and holds a code row
// to carry one.
func TestCheckRefusesARefTheGrammarDerivesOtherwise(t *testing.T) {
	for _, tc := range []struct {
		name, file, from, to, want string
	}{
		{"go_txtar_missing", "corpus/fixtures/planted/go.txtar", `"line":3,"ref":"go://example.test/target#DeadExport"`, `"line":3`, ErrNoRef.Error()},
		{"go_txtar_mismatched", "corpus/fixtures/planted/go.txtar", `#DeadExport"`, `#UsedByConsumer"`, "derives go://example.test/target#DeadExport"},
		{"ts_directory_missing", "corpus/fixtures/planted/ts/fixture.json", `"line":1,"ref":"ts://target/lib.ts#DeadExport"`, `"line":1`, ErrNoRef.Error()},
		{"ts_directory_mismatched", "corpus/fixtures/planted/ts/fixture.json", `lib.ts#DeadExport"`, `lib.ts#Dead"`, "derives ts://target/lib.ts#DeadExport"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fsys := plantedFixture()
			if err := checkPlanted(fsys); err != nil {
				t.Fatalf("Setup: checkPlanted(planted) = %v, want nil", err)
			}
			file := fsys[tc.file]
			if !bytes.Contains(file.Data, []byte(tc.from)) {
				t.Fatalf("Setup: %s holds no %s", tc.file, tc.from)
			}
			file.Data = bytes.Replace(file.Data, []byte(tc.from), []byte(tc.to), 1)
			if err := checkPlanted(fsys); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("checkPlanted(%s) = %v, want an error naming %q", tc.name, err, tc.want)
			}
		})
	}
}

// TestFillRefsWritesTheDerivedRefIntoEachRendering pins that deadset-gen -refs
// writes the ref the grammar derives for a code row that spells none, in a txtar
// rendering and a directory rendering alike, keeping the entry's layout, and
// leaves a corpus whose rows all carry theirs unchanged.
func TestFillRefsWritesTheDerivedRefIntoEachRendering(t *testing.T) {
	fsys := plantedFixture()
	files, err := FillRefs(plantedCorpus(fsys))
	if err != nil || len(files) != 0 {
		t.Fatalf("FillRefs(planted) = %d files, %v, want none and no error", len(files), err)
	}
	for name, spelled := range map[string]string{
		"corpus/fixtures/planted/go.txtar":        `"line":3,"ref":"go://example.test/target#DeadExport"`,
		"corpus/fixtures/planted/ts/fixture.json": `"line":1,"ref":"ts://target/lib.ts#DeadExport"`,
	} {
		file := fsys[name]
		file.Data = bytes.Replace(file.Data, []byte(spelled), []byte(spelled[:strings.Index(spelled, ",")]), 1)
	}
	files, err = FillRefs(plantedCorpus(fsys))
	if err != nil {
		t.Fatalf("FillRefs(planted without refs) error = %v", err)
	}
	for name, want := range map[string]string{
		"corpus/fixtures/planted/go.txtar":        `"line":3, "ref": "go://example.test/target#DeadExport"}`,
		"corpus/fixtures/planted/ts/fixture.json": `"line":1, "ref": "ts://target/lib.ts#DeadExport"}`,
	} {
		if !bytes.Contains(files[name], []byte(want)) {
			t.Errorf("FillRefs wrote %s as %q, want it to hold %s", name, files[name], want)
		}
	}
}
