package corpus

import (
	"errors"
	"maps"
	"slices"
	"testing"

	spec "github.com/cplieger/deadset-spec/v8"
)

func TestReadRulesReadsEveryPageAndTheScopeTheIndexGives(t *testing.T) {
	doc, err := ReadDocument(spec.Corpus)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := ruleIDs()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"analysis.1", "analysis.3", "roots.30", "roots.31", "confidence.23"} {
		if !slices.Contains(ids, id) {
			t.Errorf("ruleIDs() lacks %s, want every page's rules, analysis.md's among them", id)
		}
	}
	rules, err := ReadRules(&RuleIndex{Liveness: map[string][]string{"roots.30": {"go"}}, NotLiveness: map[string][]string{"analysis.3": {"go", "ts"}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := (Rules{"roots.30": {"go"}, "analysis.3": {"go", "ts"}}); !maps.EqualFunc(rules, want, slices.Equal) {
		t.Errorf("ReadRules(two classified rules) = %v, want %v: the index's scope, and no unclassified rule", rules, want)
	}
	read, err := ReadRules(&doc.Rules)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string][]string{"roots.2": {"ts"}, "roots.30": {"go"}, "confidence.23": {"go", "ts"}, "references-go.1": {"go"}, "schemas.3": {"proto"}} {
		if got := read[id]; !slices.Equal(got, want) {
			t.Errorf("ReadRules(corpus.json)[%s] = %v, want %v", id, got, want)
		}
	}
}

func TestCheckRuleIndexHoldsEveryRuleToOneClassAndItsPin(t *testing.T) {
	index := func() *RuleIndex {
		return &RuleIndex{
			Liveness:    map[string][]string{"roots.30": {"go"}, "roots.1": {"go", "ts"}},
			NotLiveness: map[string][]string{"confidence.1": {"go", "ts"}, "notes.8": {"go"}},
			Uncited:     map[string]Uncited{"confidence.1": {Class: UncitedDefinesATerm}},
		}
	}
	ids := []string{"confidence.1", "notes.8", "roots.1", "roots.30"}
	witness := func(name string, languages, rules []string, witnesses ...string) Fixture {
		return Fixture{Name: name, Expect: Expectation{Name: name, Languages: languages, Rules: rules, Expect: []Row{{Symbol: "s", Report: ReportNone, Witnesses: witnesses}}}}
	}
	pinned := []Fixture{
		witness("a", []string{"go"}, []string{"roots.30", "notes.8"}, "roots.30"),
		witness("b", []string{"go", "ts"}, []string{"roots.1"}, "roots.1"),
	}
	vectors := func(name string) bool { return name == "a-vector" }
	cases := []struct {
		name     string
		fixtures []Fixture
		edit     func(*RuleIndex)
		ids      []string
		want     error
	}{
		{name: "every_rule_pinned", fixtures: pinned},
		{name: "a_rule_in_neither_list", fixtures: pinned, ids: append(slices.Clone(ids), "roots.2"), want: ErrRuleUnclassified},
		{name: "a_rule_in_both_lists", fixtures: pinned, edit: func(i *RuleIndex) { i.NotLiveness["roots.30"] = []string{"go"} }, want: ErrRuleClassifiedTwice},
		{name: "a_classified_rule_no_page_states", fixtures: pinned, edit: func(i *RuleIndex) { i.NotLiveness["notes.99"] = []string{"go"} }, want: ErrRuleNotStated},
		{name: "an_uncited_rule_no_page_states", fixtures: pinned, edit: func(i *RuleIndex) { i.Uncited["notes.99"] = Uncited{Class: UncitedDefinesATerm} }, want: ErrRuleNotStated},
		{name: "a_liveness_rule_cited_and_witnessed_by_no_row", fixtures: []Fixture{witness("a", []string{"go"}, []string{"roots.30", "notes.8"}), pinned[1]}, want: ErrRuleUnpinned},
		{name: "a_liveness_rule_witnessed_in_one_language_of_its_scope", fixtures: []Fixture{pinned[0], witness("b", []string{"go"}, []string{"roots.1"}, "roots.1")}, want: ErrRuleUnpinned},
		{name: "an_uncited_rule_unlisted", fixtures: []Fixture{witness("a", []string{"go"}, []string{"roots.30"}, "roots.30"), pinned[1]}, want: ErrRuleUnpinned},
		{name: "a_pinned_rule_listed", fixtures: pinned, edit: func(i *RuleIndex) { i.Uncited["notes.8"] = Uncited{Class: UncitedDefinesATerm} }, want: ErrRulePinnedAndListed},
		{name: "an_unwitnessed_liveness_rule_owed", fixtures: []Fixture{witness("a", []string{"go"}, []string{"roots.30", "notes.8"}), pinned[1]}, edit: func(i *RuleIndex) {
			i.Uncited["roots.30"] = Uncited{Class: UncitedWitnessOwed, Ledger: "x2-rule-witness-roots"}
		}},
		{name: "a_liveness_rule_the_runner_cannot_render", fixtures: []Fixture{witness("a", []string{"go"}, []string{"notes.8"}), pinned[1]}, edit: func(i *RuleIndex) {
			i.Uncited["roots.30"] = Uncited{Class: UncitedRunnerCannotRender, Limit: "the limit", Tests: []string{"a test"}}
		}},
		{name: "a_liveness_rule_listed_as_a_definition", fixtures: []Fixture{witness("a", []string{"go"}, []string{"notes.8"}), pinned[1]}, edit: func(i *RuleIndex) { i.Uncited["roots.30"] = Uncited{Class: UncitedDefinesATerm} }, want: ErrUncitedShape},
		{name: "a_witness_owed_entry_without_its_ledger_row", fixtures: []Fixture{witness("a", []string{"go"}, []string{"notes.8"}), pinned[1]}, edit: func(i *RuleIndex) { i.Uncited["roots.30"] = Uncited{Class: UncitedWitnessOwed} }, want: ErrUncitedShape},
		{name: "a_refusal_without_its_vector", fixtures: []Fixture{witness("a", []string{"go"}, []string{"roots.30"}, "roots.30"), pinned[1]}, edit: func(i *RuleIndex) { i.Uncited["notes.8"] = Uncited{Class: UncitedRefusalOnly} }, want: ErrUncitedShape},
		{name: "a_refusal_naming_no_vector_the_tree_holds", fixtures: []Fixture{witness("a", []string{"go"}, []string{"roots.30"}, "roots.30"), pinned[1]}, edit: func(i *RuleIndex) { i.Uncited["notes.8"] = Uncited{Class: UncitedRefusalOnly, Vector: "no-vector"} }, want: ErrUncitedShape},
		{name: "a_refusal_with_its_vector", fixtures: []Fixture{witness("a", []string{"go"}, []string{"roots.30"}, "roots.30"), pinned[1]}, edit: func(i *RuleIndex) { i.Uncited["notes.8"] = Uncited{Class: UncitedRefusalOnly, Vector: "a-vector"} }},
		{name: "a_definition_naming_a_ledger_row", fixtures: pinned, edit: func(i *RuleIndex) { i.Uncited["confidence.1"] = Uncited{Class: UncitedDefinesATerm, Ledger: "x"} }, want: ErrUncitedShape},
		{name: "a_cannot_render_entry_without_tests", fixtures: []Fixture{witness("a", []string{"go"}, []string{"roots.30"}, "roots.30"), pinned[1]}, edit: func(i *RuleIndex) {
			i.Uncited["notes.8"] = Uncited{Class: UncitedRunnerCannotRender, Limit: "the limit"}
		}, want: ErrUncitedShape},
		{name: "an_unknown_class", fixtures: pinned, edit: func(i *RuleIndex) { i.Uncited["confidence.1"] = Uncited{Class: "pending"} }, want: ErrUncitedShape},
		{name: "a_witness_of_a_rule_that_is_no_liveness_rule", fixtures: append(slices.Clone(pinned), witness("c", []string{"go"}, []string{"notes.8"}, "notes.8")), want: ErrWitness},
		{name: "a_witness_of_a_rule_the_fixture_does_not_cite", fixtures: append(slices.Clone(pinned), witness("c", []string{"go"}, []string{"notes.8"}, "roots.30")), want: ErrWitness},
		{name: "a_witness_outside_the_rule_s_scope", fixtures: append(slices.Clone(pinned), witness("c", []string{"go", "ts"}, []string{"roots.30"}, "roots.30")), want: ErrWitness},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			i := index()
			if tc.edit != nil {
				tc.edit(i)
			}
			stated := ids
			if tc.ids != nil {
				stated = tc.ids
			}
			got := errors.Join(checkRuleIndex(tc.fixtures, i, stated, vectors)...)
			if tc.want == nil && got != nil || tc.want != nil && !errors.Is(got, tc.want) {
				t.Errorf("checkRuleIndex(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestCliVectorExistsNamesOneVectorDirectory(t *testing.T) {
	for name, want := range map[string]bool{"malformed-ignore-document": true, "no-such-vector": false, "": false, "../cli": false, "README.md": false} {
		if got := cliVectorExists(name); got != want {
			t.Errorf("cliVectorExists(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestPerLanguageTargetKindNamesOnlyKindTakingLanguages(t *testing.T) {
	env := &environment{
		languages:           []string{"go", "ts", "proto"},
		targetKindLanguages: []string{"go", "ts"},
		targetKinds:         []string{"application", "library"},
	}
	doc := &Expectation{TargetKind: TargetKind{PerLanguage: map[string]string{"go": "application", "ts": "library"}}}
	if errs := checkVocabularies(doc, env); len(errs) != 0 {
		t.Errorf("checkVocabularies(go and ts kinds, proto row present) = %v, want none", errs)
	}
	doc.TargetKind.PerLanguage["proto"] = "library"
	if errs := checkVocabularies(doc, env); len(errs) != 1 {
		t.Errorf("checkVocabularies(a proto kind) = %v, want one refusal", errs)
	}
}
