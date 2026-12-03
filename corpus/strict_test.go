package corpus

import (
	"context"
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
