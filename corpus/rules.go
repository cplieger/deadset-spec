package corpus

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	spec "github.com/cplieger/deadset-spec/v8"
)

const (
	rulePagesDir = "contract/grammar/analysis"
	// ruleIndexPage is the page that introduces the analysis pages; its own
	// rules are cited as analysis.<n>.
	ruleIndexPage = "contract/grammar/analysis.md"
)

// The coverage defects of the corpus's rule citations.
var (
	ErrUnknownRule         = errors.New("fixture cites a rule id no analysis page states")
	ErrRuleLanguageMissing = errors.New("fixture cites a rule its language scope does not cover")
	ErrRuleOneLanguage     = errors.New("a rule of several languages is cited by no fixture rendered in every language of its scope")
	ErrRuleUnclassified    = errors.New("a rule the analysis pages state is in neither rules.liveness nor rules.not_liveness")
	ErrRuleClassifiedTwice = errors.New("a rule is in both rules.liveness and rules.not_liveness")
	ErrRuleNotStated       = errors.New("corpus.json classifies a rule id no analysis page states")
	ErrRuleUnpinned        = errors.New("a rule is pinned by no fixture and listed in no rules.uncited entry")
	ErrRulePinnedAndListed = errors.New("a rule a fixture pins is listed in rules.uncited")
	ErrUncitedShape        = errors.New("a rules.uncited entry lacks what its class names")
	ErrWitness             = errors.New("a row witnesses a rule it cannot witness")
)

var ruleIDPattern = regexp.MustCompile(`\*\*([a-z][a-z-]*\.\d+)\*\*`)

// Rules maps each rule id the analysis pages state, and corpus.json classifies,
// to its language scope: the languages that follow it.
type Rules map[string][]string

// ReadRules reads the rule ids of every analysis page of the Contract, the
// index page analysis.md among them, and gives each the language scope the
// corpus document's rule index states for it. An id the index does not classify
// has no scope and is left out, which checkRuleIndex refuses.
func ReadRules(index *RuleIndex) (Rules, error) {
	ids, err := ruleIDs()
	if err != nil {
		return nil, err
	}
	rules := Rules{}
	for _, id := range ids {
		if languages, ok := index.Liveness[id]; ok {
			rules[id] = languages
		} else if languages, ok := index.NotLiveness[id]; ok {
			rules[id] = languages
		}
	}
	return rules, nil
}

// ruleIDs is every rule id the analysis pages state, each on its own page, in
// order.
func ruleIDs() ([]string, error) {
	fsys := spec.Contract
	entries, err := fs.ReadDir(fsys, rulePagesDir)
	if err != nil {
		return nil, err
	}
	pages := []string{ruleIndexPage}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".md") {
			pages = append(pages, path.Join(rulePagesDir, entry.Name()))
		}
	}
	seen := map[string]bool{}
	for _, file := range pages {
		data, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, err
		}
		page := strings.TrimSuffix(path.Base(file), ".md")
		for _, match := range ruleIDPattern.FindAllStringSubmatch(string(data), -1) {
			if id := match[1]; strings.HasPrefix(id, page+".") {
				seen[id] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(seen)), nil
}

// checkRuleIndex holds the corpus document's rule index to the pages and the
// fixtures. Every stated rule is classified once, as liveness or not, and the
// index classifies nothing the pages do not state. A liveness rule is pinned in
// each language of its scope by a witnesses row of a fixture listing that
// language; any other rule by a fixture citing it. A rule not so pinned in full
// is listed in rules.uncited, and one pinned in full is not; a liveness rule is
// listed only as witness-owed or runner-cannot-render, because no definition or
// refusal can stand in for its witness.
func checkRuleIndex(fixtures []Fixture, index *RuleIndex, ids []string, vectorExists func(name string) bool) []error {
	errs := checkClassified(index, ids)
	cited, witnessed, witnessErrs := pinsOf(fixtures, index)
	errs = append(errs, witnessErrs...)
	for _, id := range ids {
		entry, listed := index.Uncited[id]
		scope, live := index.Liveness[id]
		pinned := cited[id]
		if live {
			pinned = !slices.ContainsFunc(scope, func(language string) bool { return !witnessed[id][language] })
		}
		switch {
		case pinned && listed:
			errs = append(errs, fmt.Errorf("%w: %s", ErrRulePinnedAndListed, id))
		case !pinned && !listed:
			errs = append(errs, fmt.Errorf("%w: %s", ErrRuleUnpinned, id))
		case listed:
			errs = append(errs, uncitedShape(id, &entry, live, vectorExists)...)
		}
	}
	return errs
}

// checkClassified names each stated rule the index classifies in neither list or
// in both, and each id the index names that no page states.
func checkClassified(index *RuleIndex, ids []string) []error {
	var errs []error
	stated := map[string]bool{}
	for _, id := range ids {
		stated[id] = true
		_, live := index.Liveness[id]
		_, other := index.NotLiveness[id]
		switch {
		case live && other:
			errs = append(errs, fmt.Errorf("%w: %s", ErrRuleClassifiedTwice, id))
		case !live && !other:
			errs = append(errs, fmt.Errorf("%w: %s", ErrRuleUnclassified, id))
		}
	}
	named := slices.Concat(slices.Collect(maps.Keys(index.Liveness)), slices.Collect(maps.Keys(index.NotLiveness)), slices.Collect(maps.Keys(index.Uncited)))
	for _, id := range slices.Compact(slices.Sorted(slices.Values(named))) {
		if !stated[id] {
			errs = append(errs, fmt.Errorf("%w: %s", ErrRuleNotStated, id))
		}
	}
	return errs
}

// pinsOf is what the fixtures pin: the rules they cite, the languages in which a
// row witnesses each rule, and why a row that names a witness cannot.
func pinsOf(fixtures []Fixture, index *RuleIndex) (cited map[string]bool, witnessed map[string]map[string]bool, errs []error) {
	cited = map[string]bool{}
	witnessed = map[string]map[string]bool{}
	for i := range fixtures {
		expect := &fixtures[i].Expect
		for _, id := range expect.Rules {
			cited[id] = true
		}
		for j := range expect.Expect {
			errs = append(errs, witnessesOf(expect, &expect.Expect[j], index, witnessed)...)
		}
	}
	return cited, witnessed, errs
}

// witnessesOf records the languages of the fixture under each rule the row
// witnesses, and names each witness the row cannot carry.
func witnessesOf(expect *Expectation, row *Row, index *RuleIndex, witnessed map[string]map[string]bool) []error {
	var errs []error
	for _, id := range row.Witnesses {
		if err := witnessShape(expect, row, id, index); err != nil {
			errs = append(errs, err)
			continue
		}
		if witnessed[id] == nil {
			witnessed[id] = map[string]bool{}
		}
		for _, language := range expect.Languages {
			witnessed[id][language] = true
		}
	}
	return errs
}

// witnessShape is why a row cannot witness the rule id, or nil: the rule is a
// liveness rule the fixture cites, and its scope holds every language the
// fixture lists.
func witnessShape(expect *Expectation, row *Row, id string, index *RuleIndex) error {
	where := expect.Name + " " + row.Symbol
	scope, live := index.Liveness[id]
	switch {
	case !live:
		return fmt.Errorf("fixture %s: %w: %s is no rule rules.liveness lists", where, ErrWitness, id)
	case !slices.Contains(expect.Rules, id):
		return fmt.Errorf("fixture %s: %w: the fixture does not cite %s", where, ErrWitness, id)
	}
	for _, language := range expect.Languages {
		if !slices.Contains(scope, language) {
			return fmt.Errorf("fixture %s: %w: %s is followed by %v and the fixture lists %s", where, ErrWitness, id, scope, language)
		}
	}
	return nil
}

// uncitedShape names what one rules.uncited entry lacks: a known class, one a
// liveness rule may take, and the evidence that class names.
func uncitedShape(id string, entry *Uncited, live bool, vectorExists func(name string) bool) []error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s: %s", ErrUncitedShape, id, fmt.Sprintf(format, args...))
	}
	var errs []error
	switch entry.Class {
	case UncitedDefinesATerm, UncitedRefusalOnly:
		if live {
			errs = append(errs, fail("a liveness rule is listed as %s, want witness-owed or runner-cannot-render", entry.Class))
		}
	case UncitedWitnessOwed, UncitedRunnerCannotRender:
	default:
		return []error{fail("class %q is no uncited class", entry.Class)}
	}
	want := map[string]bool{
		"vector": entry.Class == UncitedRefusalOnly,
		"ledger": entry.Class == UncitedWitnessOwed,
		"limit":  entry.Class == UncitedRunnerCannotRender,
		"tests":  entry.Class == UncitedRunnerCannotRender,
	}
	have := map[string]bool{"vector": entry.Vector != "", "ledger": entry.Ledger != "", "limit": entry.Limit != "", "tests": len(entry.Tests) > 0}
	for _, member := range slices.Sorted(maps.Keys(want)) {
		switch {
		case want[member] && !have[member]:
			errs = append(errs, fail("class %s names its %s", entry.Class, member))
		case !want[member] && have[member]:
			errs = append(errs, fail("class %s names no %s", entry.Class, member))
		}
	}
	if entry.Vector != "" && !vectorExists(entry.Vector) {
		errs = append(errs, fail("no command-line vector %q", entry.Vector))
	}
	if slices.Contains(entry.Tests, "") {
		errs = append(errs, fail("an empty product test name"))
	}
	return errs
}

// checkCoverage holds the rule citations of the fixtures to the pages: every
// cited id is stated and classified, its scope holds every language its fixture
// lists, and a rule whose scope holds several languages that a fixture cites is
// cited by one fixture listing every language of the scope, so its parity is
// pinned in each.
func checkCoverage(fixtures []Fixture, rules Rules) []error {
	var errs []error
	citing := map[string][]string{}
	both := map[string]bool{}
	for i := range fixtures {
		expect := &fixtures[i].Expect
		for _, id := range expect.Rules {
			languages, known := rules[id]
			if !known {
				errs = append(errs, fmt.Errorf("fixture %s: %w: %s", expect.Name, ErrUnknownRule, id))
				continue
			}
			errs = append(errs, followedBy(expect, id, languages)...)
			if len(languages) < 2 {
				continue
			}
			citing[id] = append(citing[id], expect.Name)
			both[id] = both[id] || !slices.ContainsFunc(languages, func(language string) bool { return !slices.Contains(expect.Languages, language) })
		}
	}
	for _, id := range slices.Sorted(maps.Keys(citing)) {
		if !both[id] {
			errs = append(errs, fmt.Errorf("%w: %s, cited by %v", ErrRuleOneLanguage, id, citing[id]))
		}
	}
	return errs
}

// followedBy names each language the fixture lists that the cited rule's page
// does not cover.
func followedBy(expect *Expectation, id string, languages []string) []error {
	var errs []error
	for _, language := range expect.Languages {
		if !slices.Contains(languages, language) {
			errs = append(errs, fmt.Errorf("fixture %s: %w: %s is followed by %v and the fixture lists %s", expect.Name, ErrRuleLanguageMissing, id, languages, language))
		}
	}
	return errs
}
