package corpus

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	spec "github.com/cplieger/deadset-spec/v8"
	"github.com/cplieger/deadset-spec/v8/vocab"
)

func at(path string, line int) wirePosition { return wirePosition{Path: path, Line: line} }

func TestUnexpectedNamesEveryFindingAndRecordNoRowNames(t *testing.T) {
	expect := &Expectation{
		ConfiguredRoots: map[string]string{"Configured": "ts://@example/target#configured"},
		ConfiguredDeclarations: map[string]ConfiguredDeclaration{
			"Absent": {Key: "ts.serializers", Entry: map[string]string{"module": "@example/absent", "name": "encode"}},
		},
		Expect: []Row{
			{Symbol: "Kept", Report: "DS1001"},
			{Symbol: "Configured", Report: "DS9004"},
			{Symbol: "Absent", Report: "DS9006"},
		},
	}
	finding := func(code, ref string, p wirePosition) wireFinding {
		f := wireFinding{Code: code, Position: p}
		f.Symbol.Ref = ref
		return f
	}
	report := &wireReport{
		Findings: []wireFinding{
			finding("DS1001", "ts://@example/target/a.ts#kept", at("a.ts", 3)),
			finding("DS1503", "ts://@example/target/a.ts#kept", at("a.ts", 3)),
			finding("DS1002", "ts://@example/target/b.ts#extra", at("b.ts", 9)),
			finding("DS9004", "ts://@example/target#configured", at("deadset.json", 1)),
			finding("DS9004", "ts://@example/target#other", at("deadset.json", 1)),
			finding("DS9006", "@example/absent#encode", at("deadset.json", 1)),
			finding("DS9006", "#JSON.parse", at("deadset.json", 1)),
		},
		StaleSuppressions: []wireStale{{Code: "DS9003", Position: at("a.ts", 1)}},
	}
	manifest := &Manifest{Symbols: map[string]ManifestPosition{"Kept": {File: "target/a.ts", Line: new(3), Ref: "ts://@example/target/a.ts#kept"}}}
	got := unexpectedOf(report, expect, map[string]Site{"Kept": {File: "target/a.ts", Line: 3}}, manifest)
	want := []Unexpected{
		{File: "target/a.ts", Line: 1, Report: "DS9003"},
		{File: "target/a.ts", Line: 3, Report: "DS1503"},
		{File: "target/b.ts", Line: 9, Report: "DS1002"},
		{File: "target/deadset.json", Line: 1, Report: "DS9004"},
		{File: "target/deadset.json", Line: 1, Report: "DS9006"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("unexpectedOf = %+v, want %+v", got, want)
	}
}

func TestConfiguredDeclarationRefSpellsEachEntryShape(t *testing.T) {
	for entry, want := range map[string]string{
		`{"symbol":"ts://@example/target/codec.ts#encode"}`: "ts://@example/target/codec.ts#encode",
		`{"module":"@example/absent","name":"encode"}`:      "@example/absent#encode",
		`{"global":"JSON.parse"}`:                           "#JSON.parse",
	} {
		var declared ConfiguredDeclaration
		if err := json.Unmarshal([]byte(entry), &declared.Entry); err != nil {
			t.Fatal(err)
		}
		if got := declared.Ref(); got != want {
			t.Errorf("Ref(%s) = %q, want %q", entry, got, want)
		}
	}
}

func TestEdgeDifferencesHoldTheReportToTheEntries(t *testing.T) {
	manifest := &Manifest{Symbols: map[string]ManifestPosition{"Handler": {File: "target/a.ts", Line: new(4)}}}
	finding := &wireFinding{Code: "DS1001", Position: at("a.ts", 4)}
	sides := map[string]string{
		"wire/one provides":   "ts://./a.ts#Handler",
		"wire/two used_by":    "ts://./a%20b.ts#Headers.'content type'",
		"wire/three provides": "ts://./a.ts#Gone",
	}
	expect := &Expectation{EdgeEvaluations: []Evaluation{
		{Edge: "wire/one", Side: "provides", State: "dead", Symbol: "Handler", Report: "DS1001"},
		{Edge: "wire/two", Side: "used_by", State: "live"},
	}}
	agreeing := &wireReport{EdgeEvaluations: []wireEvaluation{
		{Edge: "wire/one", Side: "provides", Symbol: "ts://./a.ts#Handler", State: "dead", Finding: finding},
		{Edge: "wire/two", Side: "used_by", Symbol: "ts://./a%20b.ts#Headers.'content type'", State: "live"},
	}}
	if got := edgeDifferences(expect, manifest, sides, agreeing); got != "" {
		t.Errorf("edgeDifferences(agreeing) = %q, want none", got)
	}
	expect.EdgeEvaluations[0].Report = "DS1002"
	expect.EdgeEvaluations = append(expect.EdgeEvaluations, Evaluation{Edge: "wire/three", Side: "provides", State: "absent"})
	differing := &wireReport{EdgeEvaluations: []wireEvaluation{
		{Edge: "wire/one", Side: "provides", Symbol: "ts://./a.ts#Handler", State: "dead", Finding: finding},
		{Edge: "wire/two", Side: "used_by", Symbol: "ts://./a%20b.ts#Headers.'content type'", State: "absent"},
		{Edge: "wire/four", Side: "used_by", Symbol: "ts://./a.ts#Four", State: "live"},
	}}
	want := "wire/one provides want DS1002 at target/a.ts:4, got DS1001 at target/a.ts:4; " +
		"wire/two used_by state want live got absent; " +
		"want exactly one evaluation of wire/three provides, got 0; " +
		"evaluation of wire/four used_by, which no entry names"
	if got := edgeDifferences(expect, manifest, sides, differing); got != want {
		t.Errorf("edgeDifferences(differing) =\n%q\nwant\n%q", got, want)
	}
	if got := edgeDifferences(&Expectation{}, manifest, sides, agreeing); !strings.Contains(got, "which no entry names") {
		t.Errorf("edgeDifferences(no entries) = %q, want every record named", got)
	}
}

// TestEdgeDifferencesHoldTheSymbolToTheDocumentsBytes pins that a record's
// symbol is the side's reference as the edges document spells it, byte for
// byte, so a side read back decoded, re-encoded or normalized fails.
func TestEdgeDifferencesHoldTheSymbolToTheDocumentsBytes(t *testing.T) {
	sides := map[string]string{"wire/one provides": "ts://./src/a%23b.ts#X"}
	expect := &Expectation{EdgeEvaluations: []Evaluation{{Edge: "wire/one", Side: "provides", State: "live"}}}
	for _, symbol := range []string{"ts://./src/a#b.ts#X", "ts://./src/a%23B.ts#X", "ts://./src/a%2523b.ts#X", ""} {
		report := &wireReport{EdgeEvaluations: []wireEvaluation{{Edge: "wire/one", Side: "provides", Symbol: symbol, State: "live"}}}
		want := "wire/one provides symbol want ts://./src/a%23b.ts#X got " + symbol
		if got := edgeDifferences(expect, &Manifest{}, sides, report); got != want {
			t.Errorf("edgeDifferences(symbol %q) = %q, want %q", symbol, got, want)
		}
	}
}

// TestAnswerOfHoldsAFindingToTheRefTheManifestPins pins that a row is answered
// by a finding carrying exactly the reference its manifest entry spells, the
// bytes of the canonical spelling, and a finding spelling it otherwise answers
// nothing.
func TestAnswerOfHoldsAFindingToTheRefTheManifestPins(t *testing.T) {
	row := &Row{Symbol: "unused", Report: "DS1002", Confidence: "certain"}
	sites := map[string]Site{"unused": {File: "target/src/my file.ts", Line: 1}}
	held := func(ref string) *analysis {
		return &analysis{report: &wireReport{Findings: []wireFinding{func() wireFinding {
			found := wireFinding{Code: "DS1002", Confidence: "certain", Position: at("src/my file.ts", 1)}
			found.Symbol.Ref = ref
			return found
		}()}}}
	}
	pinned := &Manifest{Symbols: map[string]ManifestPosition{"unused": {File: "target/src/my file.ts", Line: new(1), Ref: "ts://./src/my%20file.ts#unused"}}}
	for _, tc := range []struct {
		manifest *Manifest
		ref      string
		want     string
	}{
		{pinned, "ts://./src/my%20file.ts#unused", ""},
		{pinned, "ts://./src/my file.ts#unused", "want DS1002 as the finding at target/src/my file.ts:1 carrying the reference ts://./src/my%20file.ts#unused, got DS1002 naming ts://./src/my file.ts#unused"},
	} {
		if _, got := answerOf(&Expectation{}, row, sites, tc.manifest, held(tc.ref)); got != tc.want {
			t.Errorf("answerOf(ref %q) message = %q, want %q", tc.ref, got, tc.want)
		}
	}
}

func TestNotBuiltAndInEffectDifferences(t *testing.T) {
	report := &wireReport{}
	report.ConfigurationsNotBuilt = append(report.ConfigurationsNotBuilt, struct {
		ID string `json:"id"`
	}{ID: "a/tsconfig.json"})
	report.Totals.SuppressionsInEffect = 2
	if got := notBuiltDifference(&Manifest{}, report); got != "" {
		t.Errorf("notBuiltDifference(no list) = %q, want none", got)
	}
	if got := notBuiltDifference(&Manifest{ConfigurationsNotBuilt: []string{"a/tsconfig.json"}}, report); got != "" {
		t.Errorf("notBuiltDifference(the same list) = %q, want none", got)
	}
	if got, want := notBuiltDifference(&Manifest{ConfigurationsNotBuilt: []string{}}, report), `configurations_not_built want [] got ["a/tsconfig.json"]`; got != want {
		t.Errorf("notBuiltDifference(empty) = %q, want %q", got, want)
	}
	two, three := 2, 3
	if got := inEffectDifference(&Expectation{SuppressionsInEffect: &two}, report); got != "" {
		t.Errorf("inEffectDifference(the report's count) = %q, want none", got)
	}
	if got, want := inEffectDifference(&Expectation{SuppressionsInEffect: &three}, report), "suppressions_in_effect want 3 got 2"; got != want {
		t.Errorf("inEffectDifference(3) = %q, want %q", got, want)
	}
}

func TestConfigOfDeclaresTheWorldTheFixtureNames(t *testing.T) {
	manifest := &Manifest{Configurations: []string{"linux-amd64", "linux-arm64-netgo"}}
	expect := &Expectation{
		TargetKind:      TargetKind{One: "library"},
		ClosedWorld:     []string{WorldConsumers, WorldMatrix, WorldRoots},
		ConfiguredRoots: map[string]string{"B": "go://example.com/app#b*", "A": "go://example.com/app#a*"},
		Severity:        map[string]string{"DS1201": "warn"},
	}
	got, err := configOf(expect, manifest, "go", judgedAt)
	if err != nil {
		t.Fatalf("configOf = %v", err)
	}
	want := `{"analysis":{"configurations":[{"arch":"amd64","id":"linux-amd64","os":"linux"},{"arch":"arm64","id":"linux-arm64-netgo","os":"linux","tags":["netgo"]}],` +
		`"matrix":{"complete":true},"min_confidence":"possible"},"consumers":{"complete":true},` +
		`"roots":{"patterns":["go://example.com/app#a*","go://example.com/app#b*"]},"severity":{"DS1201":"warn"},"target":{"kind":"library"}}` + "\n"
	if string(got) != want {
		t.Errorf("configOf =\n%s\nwant\n%s", got, want)
	}
	expect.ClosedWorld = []string{WorldRoots}
	if got, err := configOf(expect, manifest, "ts", ""); err != nil || !strings.Contains(string(got), `"ts":{"roots_complete":true}`) {
		t.Errorf("configOf(ts, closed roots) = %s, %v, want ts.roots_complete set", got, err)
	}
	if _, err := configOf(&Expectation{ClosedWorld: []string{WorldMatrix}}, &Manifest{Configurations: []string{"linux"}}, "go", ""); !errors.Is(err, errFixture) {
		t.Errorf("configOf(an identifier with no architecture) = %v, want the fixture refused", err)
	}
}

// TestConfiguredDeclarationsAreEntriesOfTheirKey holds the configuration the
// runner writes for every fixture naming configured declarations to the
// configuration schema, so the analyzer reads it rather than refusing it.
func TestConfiguredDeclarationsAreEntriesOfTheirKey(t *testing.T) {
	for _, fixture := range corpusFixtures(t) {
		if len(fixture.Expect.ConfiguredDeclarations) == 0 {
			continue
		}
		language := fixture.Expect.Languages[0]
		data, err := configOf(&fixture.Expect, &fixture.Renderings[language].Manifest, language, judgedAt)
		if err != nil {
			t.Fatalf("configOf(%s) = %v", fixture.Name, err)
		}
		if err := Validate("contract/config.schema.json", data); err != nil {
			t.Errorf("the configuration written for %s does not meet the configuration schema: %v", fixture.Name, err)
		}
	}
	planted := &Expectation{TargetKind: TargetKind{One: "application"}, ConfiguredDeclarations: map[string]ConfiguredDeclaration{
		"BothShapes": {Key: "ts.serializers", Entry: map[string]string{"global": "JSON.stringify", "symbol": "ts://./main.ts#encode"}},
	}}
	data, err := configOf(planted, &Manifest{}, "ts", "")
	if err != nil {
		t.Fatal(err)
	}
	if Validate("contract/config.schema.json", data) == nil {
		t.Error("the configuration of an entry carrying two shapes meets the schema, want it refused")
	}
}

func TestRetainedListingReadsEachDeclarationsSiteAndClasses(t *testing.T) {
	out := "go://example.com/app#Sink.Write\tapp.go:13:16\tinterface-satisfaction\tapp.go:26:23\tsatisfies io.Writer\n" +
		"ts://app/src/a.ts#A.b\tsrc/a.ts:4:3\ttemplate-field\tt.html:1:1\tnamed by {{b}}\tdecorator\tsrc/a.ts:3:1\tdecorated by @x\n"
	got, err := retainedListing([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"interface-satisfaction"}; !slices.Equal(got[Site{File: "target/app.go", Line: 13}], want) {
		t.Errorf("retainedListing = %v, want %v at target/app.go:13", got, want)
	}
	if want := []string{"decorator", "template-field"}; !slices.Equal(got[Site{File: "target/src/a.ts", Line: 4}], want) {
		t.Errorf("retainedListing = %v, want %v at target/src/a.ts:4", got, want)
	}
	if _, err := retainedListing([]byte("go://example.com/app#Sink.Write\tinterface-satisfaction\tapp.go:26:23\tsatisfies io.Writer\n")); err == nil {
		t.Error("retainedListing(a line without the declaration's position) = nil, want it refused")
	}
}

func TestDecideFailsARowTheSecondPhaseDidNotSilence(t *testing.T) {
	failed := ExpectationResult{Symbol: "DeadExport", Suppression: &Suppression{Suppressed: false}}
	if decide(&failed, nil); failed.Result != Fail || !strings.Contains(failed.Message, "suppressed is false") {
		t.Errorf("decide(a row the second phase did not silence) = %+v, want a failure naming the phase", failed)
	}
}

func TestCheckCoverageRefusesATwoLanguageRuleNoTwoLanguageFixtureCites(t *testing.T) {
	rules := Rules{"roots.1": {"go", "ts"}, "references-go.1": {"go"}}
	fixture := func(name string, languages []string, rules ...string) Fixture {
		return Fixture{Name: name, Expect: Expectation{Name: name, Languages: languages, Rules: rules}}
	}
	cases := []struct {
		name     string
		fixtures []Fixture
		want     error
	}{
		{name: "a_two_language_fixture", fixtures: []Fixture{fixture("a", []string{"go", "ts"}, "roots.1"), fixture("b", []string{"go"}, "roots.1")}},
		{name: "one_language_alone", fixtures: []Fixture{fixture("a", []string{"go"}, "roots.1")}, want: ErrRuleOneLanguage},
		{name: "a_rule_of_one_language", fixtures: []Fixture{fixture("a", []string{"go"}, "references-go.1")}},
		{name: "a_rule_of_another_language", fixtures: []Fixture{fixture("a", []string{"ts"}, "references-go.1")}, want: ErrRuleLanguageMissing},
		{name: "an_unknown_rule", fixtures: []Fixture{fixture("a", []string{"go"}, "roots.99")}, want: ErrUnknownRule},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := errors.Join(checkCoverage(tc.fixtures, rules)...)
			if tc.want == nil && got != nil || tc.want != nil && !errors.Is(got, tc.want) {
				t.Errorf("checkCoverage(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestCheckExpectationRefusesValuesOutsideTheVocabularies(t *testing.T) {
	env, err := checkEnvironment(spec.Corpus)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		row  Row
		want string
	}{
		{name: "a_live_code", row: Row{Symbol: "A", Report: "DS1001", Confidence: "certain"}},
		{name: "an_unassigned_code", row: Row{Symbol: "A", Report: "DS1010"}, want: `report = "DS1010"`},
		{name: "a_code_inside_the_reserved_range", row: Row{Symbol: "A", Report: "DS1850"}, want: `report = "DS1850"`},
		{name: "a_kind_name_instead_of_a_code", row: Row{Symbol: "A", Report: "unused-exported"}, want: `report = "unused-exported"`},
		{name: "an_unknown_class", row: Row{Symbol: "A", Report: "none", RetainedBy: []string{"no-such-class"}}, want: "retained_by"},
		{name: "a_relation_on_a_write_only_subject", row: Row{Symbol: "A", Report: "DS1301", LivenessRelation: "reference-counting"}, want: "holds live"},
		{name: "a_relation_on_a_part", row: Row{Symbol: "A", Report: "DS1401", SymbolKind: "parameter", LivenessRelation: "reference-counting"}, want: "no declaration"},
		{name: "a_relation_on_a_dead_declaration", row: Row{Symbol: "A", Report: "DS1001", SymbolKind: "function", LivenessRelation: "reference-counting"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expect := &Expectation{Name: "planted", Languages: []string{"go"}, TargetKind: TargetKind{One: "application"}, Expect: []Row{tc.row}}
			got := errors.Join(checkExpectation(expect, env)...)
			if tc.want == "" && got != nil || tc.want != "" && (got == nil || !strings.Contains(got.Error(), tc.want)) {
				t.Errorf("checkExpectation(%s) = %v, want %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestRunCasesHoldsEachRunToItsOutcome(t *testing.T) {
	vectors := fstest.MapFS{
		"vectors/cli/named/case.json": {Data: []byte(`{"description": "d", "products": ["p"], "argv": ["print-config", "--central=@TARGET@/missing.json"],
			"expect": {"exit": 2, "stderr_contains": ["missing.json"]}}`)},
		"vectors/cli/named/tree/deadset.json": {Data: []byte(`{"target": {"path": "@TARGET@"}}`)},
		"vectors/cli/silent/case.json":        {Data: []byte(`{"description": "d", "products": ["p"], "argv": ["x"], "expect": {"exit": 0}}`)},
		"vectors/cli/silent/tree/a":           {Data: []byte("a\n")},
		"vectors/cli/other/case.json":         {Data: []byte(`{"description": "d", "products": ["q"], "argv": ["x"], "expect": {"exit": 0}}`)},
	}
	refusing := Analyzer{Command: []string{"/bin/sh", "-c", `grep -q "$PWD" deadset.json || exit 9; echo "cannot read ${2#--central=}" >&2; exit 2`, "sh"}}
	got, err := RunCases(t.Context(), vectors, "p", refusing)
	if err != nil {
		t.Fatal(err)
	}
	want := []CaseResult{{Case: "named", Result: Pass}, {Case: "silent", Result: Fail, Message: got[1].Message}}
	if !slices.Equal(got, want) {
		t.Errorf("RunCases = %+v, want %+v", got, want)
	}
	silent := Analyzer{Command: []string{"/bin/sh", "-c", "exit 0", "sh"}}
	if got, err := RunCases(t.Context(), vectors, "p", silent); err != nil || got[0].Result != Fail || !strings.Contains(got[0].Message, "exit 0, want 2") {
		t.Errorf("RunCases(an analyzer exiting 0) = %+v, %v, want the case failed on its exit", got, err)
	}
}

func TestRunCasesHoldsTheOutputAndTheFilesTheRunWrites(t *testing.T) {
	vectors := fstest.MapFS{
		"vectors/cli/written/case.json": {Data: []byte(`{"description": "d", "products": ["p"], "argv": ["x", "--run-dir=@OUT@"],
			"report_file": "@OUT@/report.json",
			"expect": {"exit": 0, "report": "absent", "stdout_contains": ["a.proto:6:3: "], "files_contain": {"@OUT@/report.sarif": ["\"uri\": \"a.proto\""]}}}`)},
		"vectors/cli/written/tree/a": {Data: []byte("a\n")},
	}
	for _, tc := range []struct {
		name, script string
		want         []string
	}{
		{name: "every member held", script: `echo 'a.proto:6:3: deny DS1802'; echo '"uri": "a.proto"' > "${2#--run-dir=}/report.sarif"`},
		{name: "the line absent", script: `echo '"uri": "a.proto"' > "${2#--run-dir=}/report.sarif"`, want: []string{`stdout "" holds no "a.proto:6:3: "`}},
		{name: "the file absent", script: `echo 'a.proto:6:3: deny DS1802'`, want: []string{"no report.sarif"}},
		{
			name: "the report written", script: `echo 'a.proto:6:3: deny DS1802'; echo '"uri": "a.proto"' > "${2#--run-dir=}/report.sarif"; echo '{}' > "${2#--run-dir=}/report.json"`,
			want: []string{"a report was written, want none"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RunCases(t.Context(), vectors, "p", Analyzer{Command: []string{"/bin/sh", "-c", tc.script, "sh"}})
			if err != nil || len(got) != 1 {
				t.Fatalf("RunCases = %+v, %v, want one result", got, err)
			}
			if tc.want == nil && got[0].Result != Pass {
				t.Errorf("RunCases(%s) = %+v, want a pass", tc.name, got[0])
			}
			for _, text := range tc.want {
				if got[0].Result != Fail || !strings.Contains(got[0].Message, text) {
					t.Errorf("RunCases(%s) = %+v, want a failure naming %q", tc.name, got[0], text)
				}
			}
		})
	}
}

func TestRunCasesHoldsTheStandardOutputToTheExpectedDocument(t *testing.T) {
	vectors := fstest.MapFS{
		"vectors/cli/census/case.json": {Data: []byte(`{"description": "d", "products": ["p"], "argv": ["x"],
			"expect": {"exit": 0, "stdout_json": {"at": "@TARGET@/a", "n": [1, "b"]}}}`)},
		"vectors/cli/census/tree/a": {Data: []byte("a\n")},
	}
	for _, tc := range []struct {
		name, script, want string
	}{
		{name: "the document in another layout", script: `printf '{\n  "n": [1, "b"],\n  "at": "%s/a"\n}\n' "$PWD"`},
		{name: "a value differing", script: `printf '{"at": "%s/a", "n": [2, "b"]}' "$PWD"`, want: `"n":[2,"b"]`},
		{name: "the target unreplaced", script: `printf '{"at": "@TARGET@/a", "n": [1, "b"]}'`, want: `"at":"@TARGET@/a"`},
		{name: "a member added", script: `printf '{"at": "%s/a", "n": [1, "b"], "m": 0}' "$PWD"`, want: `"m":0`},
		{name: "a second document", script: `printf '{"at": "%s/a", "n": [1, "b"]} {}' "$PWD"`, want: "data after the document"},
		{name: "a closer after the document", script: `printf '{"at": "%s/a", "n": [1, "b"]}}' "$PWD"`, want: "data after the document"},
		{name: "a bracket after the document", script: `printf '{"at": "%s/a", "n": [1, "b"]}\n]\n' "$PWD"`, want: "data after the document"},
		{name: "no document", script: `echo 'go'`, want: "is not one JSON document"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RunCases(t.Context(), vectors, "p", Analyzer{Command: []string{"/bin/sh", "-c", tc.script, "sh"}})
			if err != nil || len(got) != 1 {
				t.Fatalf("RunCases = %+v, %v, want one result", got, err)
			}
			if tc.want == "" && got[0].Result != Pass || tc.want != "" && (got[0].Result != Fail || !strings.Contains(got[0].Message, tc.want)) {
				t.Errorf("RunCases(%s) = %+v, want %q", tc.name, got[0], tc.want)
			}
		})
	}
}

func TestRunCasesGivesTheRunTheCaseEnvironment(t *testing.T) {
	vectors := fstest.MapFS{
		"vectors/cli/env/case.json": {Data: []byte(`{"description": "d", "products": ["p"], "argv": ["x"], "env": {"CASE_DIR": "@TARGET@"},
			"expect": {"exit": 3}}`)},
		"vectors/cli/env/tree/a": {Data: []byte("a\n")},
	}
	reading := Analyzer{Command: []string{"/bin/sh", "-c", `[ "$CASE_DIR" = "$PWD" ] && echo "run failure: product-fault: f" >&2 && exit 3; exit 9`, "sh"}}
	got, err := RunCases(t.Context(), vectors, "p", reading)
	if err != nil || len(got) != 1 || got[0].Result != Pass {
		t.Errorf("RunCases(a case setting CASE_DIR to @TARGET@) = %+v, %v, want the run to see the target directory", got, err)
	}
}

// TestRunCasesGivesTheRunItsDirectoryAsTheCaseSpellsIt runs a case under a
// temporary directory reached through a link, as macOS spells TMPDIR, and pins
// that the run's PWD names its directory as @TARGET@ does: a child given an
// environment of its own and no PWD inherits the caller's, and resolves its
// directory to the path with no link.
func TestRunCasesGivesTheRunItsDirectoryAsTheCaseSpellsIt(t *testing.T) {
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skipf("Setup: this host makes no link: %v", err)
	}
	t.Setenv("TMPDIR", link)
	vectors := fstest.MapFS{
		"vectors/cli/spelled/case.json": {Data: []byte(`{"description": "d", "products": ["p"], "argv": ["x"], "env": {"CASE_DIR": "@TARGET@"},
			"expect": {"exit": 0}}`)},
		"vectors/cli/spelled/tree/a": {Data: []byte("a\n")},
	}
	reading := Analyzer{Command: []string{"/bin/sh", "-c", `[ "$PWD" = "$CASE_DIR" ] || { echo "PWD $PWD" >&2; exit 9; }`, "sh"}}
	got, err := RunCases(t.Context(), vectors, "p", reading)
	if err != nil || len(got) != 1 || got[0].Result != Pass {
		t.Errorf("RunCases(a target below a link) = %+v, %v, want the run's PWD to be @TARGET@", got, err)
	}
}

// TestEveryChildOfTheModuleTakesItsEnvironmentFromItsCommand refuses os.Environ()
// in any Go file of the module: a child built on it with a directory of its own
// gets no PWD for that directory, so [exec.Cmd.Environ] is the base instead.
func TestEveryChildOfTheModuleTakesItsEnvironmentFromItsCommand(t *testing.T) {
	read := 0
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != ".." && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(p) != ".go" {
			return nil
		}
		read++
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, isCall := n.(*ast.CallExpr)
			if !isCall {
				return true
			}
			if sel, isSel := call.Fun.(*ast.SelectorExpr); isSel && sel.Sel.Name == "Environ" {
				if pkg, isIdent := sel.X.(*ast.Ident); isIdent && pkg.Name == "os" {
					t.Errorf("%s: os.Environ(); build a child's environment on its command's Environ(), which names its directory in PWD", fset.Position(call.Pos()))
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("Setup: walk the module: %v", err)
	}
	if read < 10 {
		t.Fatalf("Setup: the walk read %d Go files, want the module's", read)
	}
}

func TestRunCasesGivesTheRunTheCorpusHostWhateverTheCallersPlatform(t *testing.T) {
	t.Setenv("GOOS", "darwin")
	t.Setenv("GOARCH", "arm64")
	vectors := fstest.MapFS{
		"vectors/cli/host/case.json": {Data: []byte(`{"description": "d", "products": ["p"], "argv": ["x"], "expect": {"exit": 0}}`)},
		"vectors/cli/host/tree/a":    {Data: []byte("a\n")},
	}
	reading := Analyzer{Command: []string{"/bin/sh", "-c", `[ "$GOOS-$GOARCH" = linux-amd64 ] || exit 9`, "sh"}}
	got, err := RunCases(t.Context(), vectors, "p", reading)
	if err != nil || len(got) != 1 || got[0].Result != Pass {
		t.Errorf("RunCases(a caller on darwin-arm64) = %+v, %v, want the run to see GOOS=linux GOARCH=amd64", got, err)
	}
}

func TestHostEnvironmentFollowsTheCallersAndPrecedesTheAnalyzersEnv(t *testing.T) {
	if want := []string{"GOOS=linux", "GOARCH=amd64"}; !slices.Equal(HostEnvironment, want) {
		t.Fatalf("HostEnvironment = %q, want %q", HostEnvironment, want)
	}
	t.Setenv("GOOS", "darwin")
	t.Setenv("GOARCH", "arm64")
	reading := Analyzer{Env: []string{"GOARCH=386"}, Command: []string{"/bin/sh", "-c", `[ "$GOOS-$GOARCH" = linux-386 ] || exit 9`, "sh"}}
	_, _, code, err := invoke(t.Context(), reading, t.TempDir(), "")
	if err != nil || code != 0 {
		t.Errorf("invoke(a caller on darwin-arm64, Env GOARCH=386) = exit %d, %v, want the run to see GOOS=linux GOARCH=386", code, err)
	}
}

func TestRunCasesHoldsARunEndingWithTheFailureCodeToOneClassLine(t *testing.T) {
	vectors := fstest.MapFS{
		"vectors/cli/ended/case.json": {Data: []byte(`{"description": "d", "products": ["p"], "argv": ["x"], "expect": {"exit": 3}}`)},
		"vectors/cli/ended/tree/a":    {Data: []byte("a\n")},
	}
	for _, tc := range []struct {
		name, stderr string
		want         string
	}{
		{name: "one class line and a further failure", stderr: `setup failure: missing-module: a\nmissing-module: b`, want: Pass},
		{name: "a run class line", stderr: `run failure: product-fault: a`, want: Pass},
		{name: "two class lines", stderr: `setup failure: missing-module: a\nsetup failure: missing-module: b`, want: Fail},
		{name: "no class line", stderr: `deadset-go: a`, want: Fail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ending := Analyzer{Command: []string{"/bin/sh", "-c", `printf '` + tc.stderr + `\n' >&2; exit 3`, "sh"}}
			got, err := RunCases(t.Context(), vectors, "p", ending)
			if err != nil || len(got) != 1 || got[0].Result != tc.want {
				t.Errorf("RunCases(an exit 3 printing %q) = %+v, %v, want %s", tc.stderr, got, err, tc.want)
			}
		})
	}
}

func TestFailureDifferenceHoldsTheRunToItsEnd(t *testing.T) {
	setup := &Failure{Class: "missing-module", Names: []string{"gen"}}
	if got := failureDifference(setup, &failureEnd{code: 3, stderr: "setup failure: missing-module: gen\nmissing-module: other\n"}); got != "" {
		t.Errorf("failureDifference(one class line and a further failure) = %q, want \"\"", got)
	}
	unnameable := &Failure{Class: "unreportable-path", Names: []string{`caller\u{7F}.go`}}
	clean := failureEnd{code: 3, stderr: "run failure: unreportable-path: the path caller\\u{7F}.go holds a character no report can spell: rename it\n", escaped: true}
	if got := failureDifference(unnameable, &clean); got != "" {
		t.Errorf("failureDifference(the escaped name on a run class line) = %q, want \"\"", got)
	}
	cases := []struct {
		name string
		want *Failure
		edit func(*failureEnd)
		says string
	}{
		{name: "two_class_lines", want: setup, edit: func(e *failureEnd) {
			e.stderr = "setup failure: missing-module: gen\nsetup failure: missing-module: other\n"
			e.escaped = false
		}, says: "want exactly one class line, got 2"},
		{name: "another_exit", want: unnameable, edit: func(e *failureEnd) { e.code = 1 }, says: "want exit 3, got 1"},
		{name: "a_finding_list_on_stdout", want: unnameable, edit: func(e *failureEnd) { e.stdout = []byte(`{"findings":[]}`) }, says: "want nothing on standard output"},
		{name: "a_report_written", want: unnameable, edit: func(e *failureEnd) { e.written = []string{"--report"} }, says: "want --report left absent"},
		{name: "a_facts_document_written", want: unnameable, edit: func(e *failureEnd) { e.written = []string{"--facts"} }, says: "want --facts left absent"},
		{name: "the_run_class_under_the_setup_prefix", want: unnameable, edit: func(e *failureEnd) { e.stderr = strings.Replace(e.stderr, "run failure:", "setup failure:", 1) }, says: "want a line starting"},
		{name: "the_raw_character_on_stderr", want: unnameable, edit: func(e *failureEnd) { e.stderr += "caller\x7f.go\n" }, says: "want every C0 and DEL character escaped"},
		{name: "the_name_unescaped", want: unnameable, edit: func(e *failureEnd) { e.stderr = strings.ReplaceAll(e.stderr, `\u{7F}`, "\x7f") }, says: "want a line starting"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			end := clean
			end.written = nil
			tc.edit(&end)
			if got := failureDifference(tc.want, &end); !strings.Contains(got, tc.says) {
				t.Errorf("failureDifference(%s) = %q, want it to say %q", tc.name, got, tc.says)
			}
		})
	}
}

func TestEscapeUnreportableSpellsEachC0AndDELCharacter(t *testing.T) {
	for in, want := range map[string]string{
		"caller\x7f.go": `caller\u{7F}.go`,
		"\x01/main.go":  `\u{1}/main.go`,
		"a\x00b":        `a\u{0}b`,
		"tab\there":     `tab\u{9}here`,
		"c1\u0085.ts":   "c1\u0085.ts",
		"bidi\u202e.ts": "bidi\u202e.ts",
		"plain/main.go": "plain/main.go",
	} {
		if got := escapeUnreportable(in); got != want {
			t.Errorf("escapeUnreportable(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUnnameableNamePutsDELBeforeTheExtension(t *testing.T) {
	for in, want := range map[string]string{
		"target/caller.go":     "target/caller\x7f.go",
		"target/src/caller.ts": "target/src/caller\x7f.ts",
		"target/Makefile":      "target/Makefile\x7f",
	} {
		if got := unnameableName(in); got != want {
			t.Errorf("unnameableName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRunCasesRunsTheTreeStubsAndInterruptsAtTheMarker(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows delivers no interrupt to another process; unrunnable's table holds the case unsupported there")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	vectors := fstest.MapFS{
		"vectors/cli/stub/case.json": {Data: []byte(`{"description": "d", "products": ["p"], "argv": ["x"], "stubs": ["bin/stub"],
			"interrupt": "@TARGET@/started", "expect": {"exit": 4}}`)},
		"vectors/cli/stub/tree/bin/stub": {Data: []byte(`{"arms": [{"touch": "@TARGET@/started"}]}`)},
	}
	waiting := Analyzer{Command: []string{"/bin/sh", "-c", `trap 'exit 4' INT; ./bin/stub || exit 9; while :; do sleep 0.05; done`, "sh"}}
	got, err := RunCases(ctx, vectors, "p", waiting)
	if err != nil || len(got) != 1 || got[0].Result != Pass {
		t.Errorf("RunCases(a stub writing the interrupt marker) = %+v, %v, want the run interrupted at the marker", got, err)
	}
}

// TestRunCasesStartsAStubAsItsDocumentAnswers runs the stub program itself as the
// product, on every host, through each member of a stub document.
func TestRunCasesStartsAStubAsItsDocumentAnswers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	stub := `{
		"describe": {"stderr": ["described"], "stdout": "describe.json"},
		"arms": [
			{"when": {"flag": "refuse"}, "stderr": ["handed {arg}"], "exit": 2},
			{"when": {"scope_contains": "/again/"}, "stderr": ["again"], "exit": 5},
			{"writes": {"report": "report.json"}, "identity": {"from_scope": true, "default": "default.example"},
				"stdout": "out.txt", "touch": "@TARGET@/touched", "exit": 4}
		]
	}`
	tree := map[string]string{
		"bin/tool":            stub,
		"bin/describe.json":   `{"name": "stub"}`,
		"bin/out.txt":         "printed",
		"bin/report.json":     `{"identity": "IDENTITY"}`,
		"scope.json":          `{"target": {"id": "scoped.example"}}`,
		"again/scope.json":    `{"target": {}}`,
		"unscoped/scope.json": `{"target": {}}`,
	}
	cases := map[string]string{
		"describe":         `"argv": ["describe"], "expect": {"exit": 0, "stdout_contains": ["{\"name\": \"stub\"}"], "stderr_contains": ["described\n"]}`,
		"refuse":           `"argv": ["analyze", "--refuse=yes"], "expect": {"exit": 2, "stderr_contains": ["handed --refuse=yes\n"]}`,
		"again":            `"argv": ["analyze", "--scope=@TARGET@/again/scope.json"], "expect": {"exit": 5, "stderr_contains": ["again\n"]}`,
		"scoped":           `"argv": ["analyze", "--scope=@TARGET@/scope.json", "--report=@OUT@/r.json"], "expect": {"exit": 4, "stdout_contains": ["printed"], "files_contain": {"@OUT@/r.json": ["\"identity\": \"scoped.example\""], "@TARGET@/touched": [""]}}`,
		"default-identity": `"argv": ["analyze", "--scope=@TARGET@/unscoped/scope.json", "--report=@OUT@/r.json"], "expect": {"exit": 4, "files_contain": {"@OUT@/r.json": ["\"identity\": \"default.example\""]}}`,
	}
	vectors := fstest.MapFS{}
	for name, body := range cases {
		vectors["vectors/cli/"+name+"/case.json"] = &fstest.MapFile{Data: []byte(`{"description": "d", "products": ["p"], "stubs": ["bin/tool"], ` + body + `}`)}
		for file, data := range tree {
			vectors["vectors/cli/"+name+"/tree/"+file] = &fstest.MapFile{Data: []byte(data)}
		}
	}
	got, err := RunCases(ctx, vectors, "p", Analyzer{Command: []string{filepath.Join(".", "bin", "tool")}})
	if err != nil || len(got) != len(cases) {
		t.Fatalf("RunCases(the stub as the product) = %+v, %v, want one result per case", got, err)
	}
	for _, result := range got {
		if result.Result != Pass {
			t.Errorf("%s: %s %s, want pass", result.Case, result.Result, result.Message)
		}
	}
}

func TestRunCasesRefusesAStubDocumentTheProgramCannotRun(t *testing.T) {
	for name, doc := range map[string]string{
		"an unknown member":            `{"arms": [{"exit": 0, "shell": "echo"}]}`,
		"no arm":                       `{"describe": {"stdout": "describe.json"}}`,
		"a condition naming no test":   `{"arms": [{"when": {}, "exit": 0}]}`,
		"a condition naming two tests": `{"arms": [{"when": {"flag": "a", "scope_contains": "b"}, "exit": 0}]}`,
	} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			if err := checkStub([]byte(doc)); err == nil {
				t.Errorf("checkStub(%s) = nil, want a refusal", doc)
			}
		})
	}
	if err := checkStub([]byte(`{"arms": [{"when": {"flag": "a"}, "exit": 3}, {"exit": 0}]}`)); err != nil {
		t.Errorf("checkStub(a document the program runs) = %v, want nil", err)
	}
}

// TestEveryCaseStubIsADocumentTheStubProgramReads holds every stub a published case
// names to the document shape, and the runner's copy of that shape to the one the
// stub program decodes, member for member.
func TestEveryCaseStubIsADocumentTheStubProgramReads(t *testing.T) {
	entries, err := fs.ReadDir(spec.Vectors, casesDir)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	stubs := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		c, err := readCase(spec.Vectors, entry.Name())
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		for _, rel := range c.Stubs {
			stubs++
			data, err := fs.ReadFile(spec.Vectors, path.Join(casesDir, entry.Name(), "tree", rel))
			if err == nil {
				err = checkStub(data)
			}
			if err != nil {
				t.Errorf("%s: stub %s: %v", entry.Name(), rel, err)
			}
		}
	}
	if stubs == 0 {
		t.Error("no published case names a stub, want the stub cases checked")
	}

	program, err := parser.ParseFile(token.NewFileSet(), "main.go", stubSource, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("Setup: parse the stub program: %v", err)
	}
	read := map[string][]string{}
	ast.Inspect(program, func(n ast.Node) bool {
		if spec, isType := n.(*ast.TypeSpec); isType {
			if st, isStruct := spec.Type.(*ast.StructType); isStruct {
				for _, field := range st.Fields.List {
					if field.Tag != nil {
						read[spec.Name.Name] = append(read[spec.Name.Name], reflect.StructTag(strings.Trim(field.Tag.Value, "`")).Get("json"))
					}
				}
			}
		}
		return true
	})
	for program, runner := range map[string]any{"document": stubDocument{}, "arm": stubArm{}, "condition": stubCondition{}, "identity": stubIdentity{}} {
		var checked []string
		for field := range reflect.TypeOf(runner).Fields() {
			checked = append(checked, field.Tag.Get("json"))
		}
		if !slices.Equal(read[program], checked) {
			t.Errorf("the stub program's %s reads %q, the runner checks %q", program, read[program], checked)
		}
	}
}

// readerFixture is a one-language proto fixture whose facts entries the
// published reader examples answer.
func readerFixture() *Fixture {
	manifest := `{"symbols": {
		"PingRequest": {"file": "target/proto/v1/service.proto", "line": 5, "ref": "proto://v1#PingRequest"},
		"PingRequest.trace_hint": {"file": "target/proto/v1/service.proto", "line": 12, "ref": "proto://v1#PingRequest.trace_hint"}}}`
	fixture := &Fixture{Name: "reader", Renderings: map[string]*Rendering{"proto": {Language: "proto", Files: map[string][]byte{
		ManifestFile:                    []byte(manifest),
		"target/proto/v1/service.proto": []byte(strings.Repeat("// line\n", 14)),
	}}}}
	fixture.Expect = Expectation{
		Name: "reader", Languages: []string{"proto"},
		Notes: []Note{{Kind: "unresolved-import", Path: "proto/v1/service.proto"}},
		Facts: []FactRow{
			{
				Symbol: "PingRequest", Role: "schema", Schema: "proto://v1#PingRequest", State: "live",
				Members: []string{"proto://v1#PingRequest.trace_hint", "proto://v1#PingRequest.number"},
			},
			{Symbol: "PingRequest.trace_hint", Role: "schema", Schema: "proto://v1#PingRequest.trace_hint", State: "dead", Report: "DS1802"},
		},
	}
	if err := json.Unmarshal(fixture.Renderings["proto"].Files[ManifestFile], &fixture.Renderings["proto"].Manifest); err != nil {
		panic(err)
	}
	return fixture
}

// TestRunAnswersAnInProcessProductAndHandsEveryProductFacts holds the runner to
// both forms of a product: an in-process one answers a fixture through the
// files a process writes, and a fixture naming facts entries hands each form
// --facts and answers the entries from the document written there.
func TestRunAnswersAnInProcessProductAndHandsEveryProductFacts(t *testing.T) {
	reportDoc, err := spec.Examples.ReadFile("examples/reports/proto-reader.json")
	if err != nil {
		t.Fatal(err)
	}
	factsDoc, err := spec.Examples.ReadFile("examples/facts/proto-reader.json")
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	withoutFacts := reportDoc
	inProcess := func(_ context.Context, _ string, args []string) ([]byte, string, int) {
		asked = append(asked, args...)
		written := withoutFacts
		if slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "--facts=") }) {
			written = reportDoc
		}
		for _, arg := range args {
			if name, ok := strings.CutPrefix(arg, "--report="); ok {
				_ = os.WriteFile(name, written, 0o600)
			}
			if name, ok := strings.CutPrefix(arg, "--facts="); ok {
				_ = os.WriteFile(name, factsDoc, 0o600)
			}
		}
		return nil, "", 0
	}
	r := &runner{analyzer: Analyzer{Language: "proto", InProcess: inProcess}, rows: map[string]bool{}}
	if got := r.answerFixture(t.Context(), readerFixture()); got.Result != Pass {
		t.Errorf("answerFixture(an in-process reader) = %+v, want a pass", got)
	}
	if !slices.ContainsFunc(asked, func(arg string) bool { return strings.HasPrefix(arg, "--facts=") }) {
		t.Errorf("the in-process analysis was invoked with %q, want --facts", asked)
	}
	withoutFacts = append(slices.Clone(reportDoc), ' ')
	if got := r.answerFixture(t.Context(), readerFixture()); got.Result != Fail || !strings.Contains(got.Message, "differs from the one written without it") {
		t.Errorf("answerFixture(a report --facts changes) = %+v, want a failure naming the difference", got)
	}

	dir := t.TempDir()
	reportPath, factsPath := filepath.Join(dir, "report.json"), filepath.Join(dir, "facts.json")
	if err := os.WriteFile(reportPath, reportDoc, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(factsPath, factsDoc, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `for a; do case $a in --report=*) cp "$R" "${a#--report=}";; --facts=*) cp "$F" "${a#--facts=}";; esac; done`
	process := Analyzer{Language: "proto", Env: []string{"R=" + reportPath, "F=" + factsPath}, Command: []string{"/bin/sh", "-c", script, "sh"}}
	r.analyzer = process
	if got := r.answerFixture(t.Context(), readerFixture()); got.Result != Pass {
		t.Errorf("answerFixture(a process handed --facts) = %+v, want a pass", got)
	}
	differing := readerFixture()
	differing.Expect.Facts[1].Report = "DS1801"
	if got := r.answerFixture(t.Context(), differing); got.Result != Fail || !strings.Contains(got.Message, "finding want DS1801") {
		t.Errorf("answerFixture(a facts entry the document answers otherwise) = %+v, want a failure naming the finding", got)
	}
}

func TestCopyTreeWritesTheTargetInATreeFileAsAJSONStringHoldsIt(t *testing.T) {
	vectors := fstest.MapFS{"vectors/cli/doc/tree/scope.json": {Data: []byte(`{"target": {"path": "@TARGET@/lib"}}`)}}
	dir := filepath.Join(t.TempDir(), "target")
	if err := copyTree(vectors, "vectors/cli/doc/tree", dir, &Case{}, ""); err != nil {
		t.Fatalf("copyTree = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "scope.json"))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	var doc struct {
		Target struct{ Path string } `json:"target"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || filepath.Clean(doc.Target.Path) != filepath.Join(dir, "lib") {
		t.Errorf("copyTree wrote %s (decode: %v), want a JSON document naming %s", data, err, filepath.Join(dir, "lib"))
	}
}

func TestACaseNeedingAnInterruptToAProcessIsUnsupportedOnWindows(t *testing.T) {
	inProcess := Analyzer{InProcess: func(context.Context, string, []string) ([]byte, string, int) { return nil, "", 0 }}
	tests := []struct {
		name, goos string
		c          Case
		analyzer   Analyzer
		want       string
	}{
		{"stubs on windows", "windows", Case{Stubs: []string{"bin/go"}}, Analyzer{}, ""},
		{"an interrupt to a process on windows", "windows", Case{Interrupt: "@TARGET@/started"}, Analyzer{}, "no interrupt"},
		{"an interrupt in process on windows", "windows", Case{Interrupt: "@TARGET@/started"}, inProcess, ""},
		{"stubs and an interrupt on darwin", "darwin", Case{Stubs: []string{"bin/go"}, Interrupt: "@TARGET@/started"}, Analyzer{}, ""},
		{"a plain case on windows", "windows", Case{}, Analyzer{}, ""},
	}
	for _, tc := range tests {
		got := unrunnable(&tc.c, &tc.analyzer, tc.goos)
		if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
			t.Errorf("unrunnable(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestRetainedListingRefusesAMalformedPosition(t *testing.T) {
	good := "go://example.com/app#Sink.Write\ttarget-relative\tinterface-satisfaction\tsink.go:14:3\tsatisfies io.Writer\n"
	for name, line := range map[string]string{
		"a_declaration_without_a_column":    "go://example.com/app#Sink.Write\tsink.go:14\tinterface-satisfaction\tsink.go:14:3\tsatisfies io.Writer\n",
		"a_declaration_column_of_text":      "go://example.com/app#Sink.Write\tsink.go:14:oops\tinterface-satisfaction\tsink.go:14:3\tsatisfies io.Writer\n",
		"a_declaration_at_line_zero":        "go://example.com/app#Sink.Write\tsink.go:0:1\tinterface-satisfaction\tsink.go:14:3\tsatisfies io.Writer\n",
		"a_declaration_at_column_zero":      "go://example.com/app#Sink.Write\tsink.go:14:0\tinterface-satisfaction\tsink.go:14:3\tsatisfies io.Writer\n",
		"a_declaration_with_no_path":        "go://example.com/app#Sink.Write\t:14:3\tinterface-satisfaction\tsink.go:14:3\tsatisfies io.Writer\n",
		"an_evidence_column_of_text":        "go://example.com/app#Sink.Write\tsink.go:14:3\tinterface-satisfaction\tsink.go:14:oops\tsatisfies io.Writer\n",
		"an_evidence_position_with_no_path": "go://example.com/app#Sink.Write\tsink.go:14:3\tinterface-satisfaction\t:14:3\tsatisfies io.Writer\n",
		"an_evidence_at_a_negative_line":    "go://example.com/app#Sink.Write\tsink.go:14:3\tinterface-satisfaction\tsink.go:-1:3\tsatisfies io.Writer\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := retainedListing([]byte(line)); err == nil {
				t.Errorf("retainedListing(%q) = nil, want the position refused", line)
			}
		})
	}
	if _, err := retainedListing([]byte(strings.Replace(good, "target-relative", "sink.go:14:3", 1))); err != nil {
		t.Errorf("retainedListing(well-formed) = %v, want nil", err)
	}
}

func TestRetainedExitAcceptsOnlyAClean(t *testing.T) {
	for code, want := range map[int]bool{vocab.ExitClean: true, vocab.ExitFindings: false, vocab.ExitFailure: false, 2: false} {
		if got := retainedExitAccepted(code); got != want {
			t.Errorf("retainedExitAccepted(%d) = %v, want %v", code, got, want)
		}
	}
}
