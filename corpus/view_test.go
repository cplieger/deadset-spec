package corpus

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	spec "github.com/cplieger/deadset-spec/v8"
)

// finding is one wire finding at a position, in a component, at a confidence.
func finding(code, ref, file string, line, column int, confidence, component string, root bool) wireFinding {
	f := wireFinding{Code: code, Confidence: confidence, Position: wirePosition{Path: file, Line: line, Column: column}}
	f.Symbol.Ref = ref
	id, _ := json.Marshal(component)
	isRoot, _ := json.Marshal(root)
	f.Component = map[string]json.RawMessage{"id": id, "root": isRoot}
	return f
}

// TestTheThresholdRunEqualsThePossibleRunAtItsMinimum holds the threshold run
// to the possible run's findings at or above its minimum, finding for finding
// with the column and the confidence: a root the possible of production code
// only tests use lowers withholds itself alone.
func TestTheThresholdRunEqualsThePossibleRunAtItsMinimum(t *testing.T) {
	sure := finding("DS1002", "go://m#spare", "a.go", 3, 6, "certain", "c-1", true)
	library := finding("DS1001", "go://m#Exported", "a.go", 7, 6, "possible", "c-2", true)
	tested := finding("DS1103", "go://m#TestHelper", "a_test.go", 4, 6, "possible", "c-3", true)
	falls := finding("DS1002", "go://m#helper", "a.go", 9, 6, "certain", "c-3", false)
	cases := []struct {
		name    string
		view    []wireFinding
		minimum string
		want    string
		members bool
	}{
		{name: "the_default_view", view: []wireFinding{sure}},
		{name: "a_wrong_default", view: []wireFinding{sure, library}, want: "extra DS1001 go://m#Exported"},
		{name: "a_member_of_a_test_lowered_root_dropped", view: []wireFinding{sure}, members: true, want: "missing DS1002 go://m#helper"},
		{name: "a_dropped_finding", view: nil, want: "missing DS1002 go://m#spare"},
		{name: "a_certain_finding_downgraded", view: []wireFinding{finding("DS1002", "go://m#spare", "a.go", 3, 6, "possible", "c-1", true)}, want: "(possible)"},
		{name: "a_store_moved_to_another_column", view: []wireFinding{finding("DS1002", "go://m#spare", "a.go", 3, 9, "certain", "c-1", true)}, want: "a.go:3:9"},
		{name: "a_named_minimum", minimum: "certain", view: []wireFinding{sure}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			first := &wireReport{Findings: []wireFinding{sure, library}}
			if tc.members {
				first.Findings = append(first.Findings, tested, falls)
			}
			got := viewDifference(first, &wireReport{Findings: tc.view}, tc.minimum)
			if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Errorf("viewDifference(%s) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
	if got := viewDifference(&wireReport{Findings: []wireFinding{sure, tested, falls}}, &wireReport{Findings: []wireFinding{sure, falls}}, ""); got != "" {
		t.Errorf("viewDifference(a test-lowered root withholds itself alone) = %q, want none", got)
	}
}

// TestThePhasesCompareFindingsAndRecordsByEntryAndSite holds the suppression
// phase to its entries: where no entry can change liveness the second report is
// the first less the findings they bind, a stale record the fixture wrote
// survives, and an entry that marks a declaration live may expose a finding, as
// suppressing DS1002 on spare exposes DS1003 on spare.field.
func TestThePhasesCompareFindingsAndRecordsByEntryAndSite(t *testing.T) {
	param := finding("DS1401", "go://m#run(arg)", "a.go", 4, 10, "certain", "c-1", true)
	store := finding("DS1404", "go://m#main", "a.go", 8, 2, "certain", "c-2", true)
	partEntry := []ignoreEntry{{Code: "DS1401", Symbol: "go://m#run(arg)", Path: "a.go"}}
	record := wireStale{Mechanism: "inline", Entry: wireEntry{Code: "DS1001", Symbol: "go://m#Gone", Path: "a.go"}, Position: wirePosition{Path: "a.go", Line: 1, Column: 1}}
	cases := []struct {
		name          string
		first, second *wireReport
		entries       []ignoreEntry
		want          string
	}{
		{name: "an_isolated_entry", first: &wireReport{Findings: []wireFinding{param, store}}, second: &wireReport{Findings: []wireFinding{store}}, entries: partEntry},
		{
			name: "a_store_moved_on_its_line", first: &wireReport{Findings: []wireFinding{param, store}},
			second:  &wireReport{Findings: []wireFinding{finding("DS1404", "go://m#main", "a.go", 8, 14, "certain", "c-2", true)}},
			entries: partEntry, want: "a.go:8:14",
		},
		{name: "a_finding_the_entry_does_not_bind_vanishes", first: &wireReport{Findings: []wireFinding{param, store}}, second: &wireReport{}, entries: partEntry, want: "missing DS1404"},
		{
			name:  "a_stale_record_vanishes",
			first: &wireReport{Findings: []wireFinding{param}, StaleSuppressions: []wireStale{record}}, second: &wireReport{},
			entries: partEntry, want: "is gone after the suppression phase",
		},
		{
			name:    "the_spare_field_control",
			first:   &wireReport{Findings: []wireFinding{finding("DS1002", "go://m#spare", "a.go", 3, 6, "certain", "c-1", true)}},
			second:  &wireReport{Findings: []wireFinding{finding("DS1003", "go://m#spare.field", "a.go", 4, 2, "certain", "c-3", true)}},
			entries: []ignoreEntry{{Code: "DS1002", Symbol: "go://m#spare", Path: "a.go"}},
		},
		{
			name:  "a_stale_record_vanishes_beside_a_declaration_entry",
			first: &wireReport{StaleSuppressions: []wireStale{record}}, second: &wireReport{},
			entries: []ignoreEntry{{Code: "DS1002", Symbol: "go://m#spare", Path: "a.go"}}, want: "is gone",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := phaseDifference(tc.first, tc.second, tc.entries)
			if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Errorf("phaseDifference(%s) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

// TestAHeldFindingCountsAsExpectedUntilItGoes holds a product's held list to
// exactly the findings it names: each one matched once is taken out of the
// report and counted, and one that no longer appears fails.
func TestAHeldFindingCountsAsExpectedUntilItGoes(t *testing.T) {
	wrong := finding("DS1001", "go://m#Mobile", "lib/mobile.go", 4, 6, "possible", "c-1", true)
	other := finding("DS1001", "go://m#Other", "lib/mobile.go", 9, 6, "possible", "c-2", true)
	row := HeldRow{Fixture: "f", Symbol: "go://m#Mobile", Code: "DS1001", Confidence: "possible", File: "target/lib/mobile.go", Line: 4, Ledger: "x2-held-mobile"}
	kept, matched, message := withoutHeld(&wireReport{Findings: []wireFinding{wrong, other}}, []HeldRow{row})
	if matched != 1 || message != "" || len(kept.Findings) != 1 || kept.Findings[0].Symbol.Ref != "go://m#Other" {
		t.Errorf("withoutHeld(a held finding beside another) = %+v, %d, %q, want only the other finding left and one matched", kept.Findings, matched, message)
	}
	moved := row
	moved.Confidence = "probable"
	if _, matched, message := withoutHeld(&wireReport{Findings: []wireFinding{wrong}}, []HeldRow{moved}); matched != 0 || !strings.Contains(message, "no longer appear") {
		t.Errorf("withoutHeld(a held finding at another confidence) = %d, %q, want it failed as gone", matched, message)
	}
	load := func(string) (*Fixture, error) { return &Fixture{Expect: Expectation{Languages: []string{"go"}}}, nil }
	unledgered := row
	unledgered.Ledger = " "
	for name, rows := range map[string][]HeldRow{"no_ledger": {unledgered}, "twice": {row, row}} {
		if _, err := heldBy(rows, load, "go"); err == nil {
			t.Errorf("heldBy(%s) = nil, want it refused", name)
		}
	}
	if _, err := heldBy([]HeldRow{row}, load, "ts"); err == nil {
		t.Error("heldBy(a fixture with no rendering in the language) = nil, want it refused")
	}
	results := &Results{Fixtures: []FixtureResult{{Fixture: "f", Result: Pass, Held: 1}, {Fixture: "g", Result: Pass}}}
	if results.tally(false); results.Totals.Held != 1 || results.Result != Pass {
		t.Errorf("tally(one held finding) = %+v, %q, want held 1 and a pass", results.Totals, results.Result)
	}
}

// viewFixture is a Go fixture of one none row, under the default view.
func viewFixture() *Fixture {
	manifest := `{"symbols": {"Kept": {"file": "target/main.go", "line": 3}}}`
	fixture := &Fixture{Name: "view", Renderings: map[string]*Rendering{"go": {Language: "go", Files: map[string][]byte{
		ManifestFile:     []byte(manifest),
		"target/go.mod":  []byte("module example.com/app\n"),
		"target/main.go": []byte("package main\n\nfunc main() {}\n"),
	}}}}
	fixture.Expect = Expectation{Name: "view", Languages: []string{"go"}, TargetKind: TargetKind{One: "application"}, Expect: []Row{{Symbol: "Kept", Report: ReportNone}}}
	if err := json.Unmarshal(fixture.Renderings["go"].Files[ManifestFile], &fixture.Renderings["go"].Manifest); err != nil {
		panic(err)
	}
	return fixture
}

// TestAFixtureIsJudgedAtPossibleAndInItsDefaultView runs a fixture through an
// analyzer that withholds a false finding under the default minimum and
// reports it at possible: the fixture fails. An analyzer reporting nothing in
// either view passes it, and one whose default view reports what possible
// withholds fails it.
func TestAFixtureIsJudgedAtPossibleAndInItsDefaultView(t *testing.T) {
	clean, err := spec.Examples.ReadFile("examples/reports/clean.json")
	if err != nil {
		t.Fatal(err)
	}
	found, err := spec.Examples.ReadFile("examples/reports/findings.json")
	if err != nil {
		t.Fatal(err)
	}
	answering := func(atPossible, atDefault []byte) func(context.Context, string, []string) ([]byte, string, int) {
		return func(_ context.Context, _ string, args []string) ([]byte, string, int) {
			written := atDefault
			for _, arg := range args {
				if config, ok := strings.CutPrefix(arg, "--config="); ok {
					if data, _ := os.ReadFile(config); strings.Contains(string(data), `"min_confidence":"possible"`) {
						written = atPossible
					}
				}
			}
			for _, arg := range args {
				if name, ok := strings.CutPrefix(arg, "--report="); ok {
					_ = os.WriteFile(name, written, 0o600)
				}
			}
			return nil, "", 0
		}
	}
	for _, tc := range []struct {
		name                  string
		atPossible, atDefault []byte
		want                  string
	}{
		{name: "nothing_in_either_view", atPossible: clean, atDefault: clean, want: Pass},
		{name: "a_false_finding_only_at_possible", atPossible: found, atDefault: clean, want: Fail},
		{name: "a_wrong_default_view", atPossible: clean, atDefault: found, want: Fail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &runner{analyzer: Analyzer{Language: "go", InProcess: answering(tc.atPossible, tc.atDefault)}, rows: map[string]bool{}}
			if got := r.answerFixture(t.Context(), viewFixture()); got.Result != tc.want {
				t.Errorf("answerFixture(%s) = %+v, want %s", tc.name, got, tc.want)
			}
		})
	}
}

// factsFixture is viewFixture with one schema record expected live, the way
// proto-reader-withholds-rpc expects a possible service the default withholds.
func factsFixture() *Fixture {
	fixture := viewFixture()
	line := 1
	fixture.Renderings["go"].Manifest.Symbols["Hint"] = ManifestPosition{File: "target/main.go", Line: &line, Ref: "proto://v1#PingRequest.trace_hint"}
	fixture.Expect.Facts = []FactRow{{Symbol: "Hint", Role: "schema", Schema: "proto://v1#PingRequest.trace_hint", State: "live"}}
	return fixture
}

// factsAt is the proto reader example's facts document with its trace_hint
// record dead at confidence, or live with no finding where confidence is "".
func factsAt(t *testing.T, confidence string) []byte {
	t.Helper()
	data, err := spec.Examples.ReadFile("examples/facts/proto-reader.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for _, one := range doc["bindings"].([]any) {
		binding := one.(map[string]any)
		if binding["symbol"] != "proto://v1#PingRequest.trace_hint" {
			continue
		}
		if confidence == "" {
			binding["state"] = "live"
			delete(binding, "finding")
			continue
		}
		finding := binding["finding"].(map[string]any)
		finding["confidence"], finding["reachability_class"] = confidence, confidence
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAFixturesFactsAreAnsweredInItsThresholdView runs a fixture expecting a
// record live through an analyzer that publishes it dead at possible: the
// fixture passes only where the record's finding lies below the default
// minimum and the default run publishes it live with no finding, as schemas.20
// states, and fails when the default run publishes it dead, or the possible
// run's dead record is one the default does not withhold.
func TestAFixturesFactsAreAnsweredInItsThresholdView(t *testing.T) {
	clean, err := spec.Examples.ReadFile("examples/reports/clean.json")
	if err != nil {
		t.Fatal(err)
	}
	answering := func(atPossible, atDefault []byte) func(context.Context, string, []string) ([]byte, string, int) {
		return func(_ context.Context, _ string, args []string) ([]byte, string, int) {
			written := atDefault
			for _, arg := range args {
				if config, ok := strings.CutPrefix(arg, "--config="); ok {
					if data, _ := os.ReadFile(config); strings.Contains(string(data), `"min_confidence":"possible"`) {
						written = atPossible
					}
				}
			}
			for _, arg := range args {
				if name, ok := strings.CutPrefix(arg, "--report="); ok {
					_ = os.WriteFile(name, clean, 0o600)
				}
				if name, ok := strings.CutPrefix(arg, "--facts="); ok {
					_ = os.WriteFile(name, written, 0o600)
				}
			}
			return nil, "", 0
		}
	}
	live := factsAt(t, "")
	for _, tc := range []struct {
		name                  string
		atPossible, atDefault []byte
		want                  string
	}{
		{name: "live_in_both_views", atPossible: live, atDefault: live, want: Pass},
		{name: "a_possible_record_the_default_withholds", atPossible: factsAt(t, "possible"), atDefault: live, want: Pass},
		{name: "a_probable_record_the_default_publishes_live", atPossible: factsAt(t, "probable"), atDefault: live, want: Fail},
		{name: "dead_in_the_default_view", atPossible: factsAt(t, "possible"), atDefault: factsAt(t, "possible"), want: Fail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &runner{analyzer: Analyzer{Language: "go", InProcess: answering(tc.atPossible, tc.atDefault)}, rows: map[string]bool{}}
			if got := r.answerFixture(t.Context(), factsFixture()); got.Result != tc.want {
				t.Errorf("answerFixture(%s) = %+v, want %s", tc.name, got, tc.want)
			}
		})
	}
}
