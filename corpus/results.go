package corpus

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
)

// The results a fixture and an expectation end as, Diagnostic the result of a
// run that answered a selection rather than every fixture of its language, and
// Unsupported a command-line case the host cannot run.
const (
	Pass        = "pass"
	Gap         = "gap"
	Fail        = "fail"
	Diagnostic  = "diagnostic"
	Unsupported = "unsupported"
)

// Gaps is the conformance.json a product commits: the findings it declares it
// does not produce yet.
type Gaps struct {
	CorpusVersion string     `json:"corpus_version"`
	Product       GapProduct `json:"product"`
	Gaps          []GapRow   `json:"gaps"`
	Held          []HeldRow  `json:"held,omitempty"`
}

// GapProduct is the product a gaps document belongs to.
type GapProduct struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// GapRow is one declared gap: one code row of one fixture whose finding the
// product does not produce, the rule of the analysis pages that states it, and
// why.
type GapRow struct {
	Fixture    string `json:"fixture"`
	Symbol     string `json:"symbol"`
	Capability string `json:"capability"`
	Rule       string `json:"rule"`
	Reason     string `json:"reason"`
}

// Declared is what a run is handed about a product's declared gaps: the rows
// its conformance.json commits and the committed results record of its last
// tagged release, which every row must be justified by.
type Declared struct {
	Tagged *Results
	Rows   []GapRow
	Held   []HeldRow
}

type gapKey struct{ fixture, symbol string }

// The ways a declared gap is refused before any fixture runs.
var (
	ErrGapShape       = errors.New("declared gap names no single code row and rule")
	ErrGapUnjustified = errors.New("declared gap is not justified by the tagged results record")
)

// admitGaps holds every declared gap to its shape and to the frozen tagged
// product's committed results record, and returns the admitted gaps by fixture
// and symbol. A gap names one fixture, one symbol and the code of that symbol's
// code row, and a rule the fixture cites that the product's language follows. It
// is justified only where the tagged record of the same product and language
// already lacked that finding: in a fixture the record marks pending, or in a row
// the record reports as the same gap. A row the record passes or fails cannot
// become a gap.
func admitGaps(gaps []GapRow, load func(name string) (*Fixture, error), product Product, rules Rules, tagged *Results) (map[gapKey]*GapRow, error) {
	admitted := map[gapKey]*GapRow{}
	var errs []error
	if len(gaps) > 0 && tagged == nil {
		return nil, fmt.Errorf("%w: %d gaps are declared and no tagged results record is given", ErrGapUnjustified, len(gaps))
	}
	if tagged != nil && (tagged.Product.Name != product.Name || tagged.Product.Language != product.Language) {
		return nil, fmt.Errorf("%w: the tagged results record is %s for %s, another product than %s for %s",
			ErrGapUnjustified, tagged.Product.Name, tagged.Product.Language, product.Name, product.Language)
	}
	for i := range gaps {
		gap := &gaps[i]
		key := gapKey{gap.Fixture, gap.Symbol}
		if _, twice := admitted[key]; twice {
			errs = append(errs, fmt.Errorf("%w: %s %s is declared twice", ErrGapShape, gap.Fixture, gap.Symbol))
			continue
		}
		if err := gapShape(gap, load, product.Language, rules); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := gapJustified(gap, tagged); err != nil {
			errs = append(errs, err)
			continue
		}
		admitted[key] = gap
	}
	return admitted, errors.Join(errs...)
}

// gapShape is why one declared gap names no single code row of its fixture under
// a rule the fixture cites and the language follows, or nil.
func gapShape(gap *GapRow, load func(name string) (*Fixture, error), language string, rules Rules) error {
	where := gap.Fixture + " " + gap.Symbol
	if gap.Symbol == "" {
		return fmt.Errorf("%w: the gap in %s names no symbol", ErrGapShape, gap.Fixture)
	}
	fixture, err := load(gap.Fixture)
	if err != nil {
		return fmt.Errorf("%w: %s: no fixture of that name: %v", ErrGapShape, where, err)
	}
	expect := &fixture.Expect
	i := slices.IndexFunc(expect.Expect, func(row Row) bool { return row.Symbol == gap.Symbol })
	if i < 0 || expect.Expect[i].Report == ReportNone || expect.Expect[i].Report == "" {
		return fmt.Errorf("%w: %s is no code row of the fixture", ErrGapShape, where)
	}
	if row := &expect.Expect[i]; row.Report != gap.Capability {
		return fmt.Errorf("%w: %s declares %s and the row reports %s", ErrGapShape, where, gap.Capability, row.Report)
	}
	if !slices.Contains(expect.Rules, gap.Rule) || !slices.Contains(rules[gap.Rule], language) {
		return fmt.Errorf("%w: %s names the rule %q, which the fixture does not cite or %s does not follow", ErrGapShape, where, gap.Rule, language)
	}
	return nil
}

// gapJustified is why the tagged record does not show the gap's finding already
// absent, or nil.
func gapJustified(gap *GapRow, tagged *Results) error {
	where := gap.Fixture + " " + gap.Symbol
	i := slices.IndexFunc(tagged.Fixtures, func(row FixtureResult) bool { return row.Fixture == gap.Fixture })
	if i < 0 {
		return fmt.Errorf("%w: %s: the record holds no row for the fixture", ErrGapUnjustified, where)
	}
	fixture := &tagged.Fixtures[i]
	j := slices.IndexFunc(fixture.Expectations, func(row ExpectationResult) bool { return row.Symbol == gap.Symbol })
	if j < 0 {
		return fmt.Errorf("%w: %s: the record holds no row for the symbol", ErrGapUnjustified, where)
	}
	row := &fixture.Expectations[j]
	absent := row.Actual.Report == ReportNone
	carried := row.Result == Gap && row.Capability == gap.Capability
	if absent && (fixture.Result == legacyPending || carried) {
		return nil
	}
	return fmt.Errorf("%w: %s: the record has the fixture %s and the row %s answered %s, and only an absence the record marks pending or reports as this gap becomes one",
		ErrGapUnjustified, where, fixture.Result, row.Result, row.Actual.Report)
}

// legacyPending is the fixture result a results record of an earlier corpus
// major writes for a fixture its expectation file marked pending, which a tagged
// record is read with.
const legacyPending = "pending"

// gapFor is the admitted gap of one row of one fixture, or nil.
func gapFor(gaps map[gapKey]*GapRow, fixture, symbol string) *GapRow {
	return gaps[gapKey{fixture, symbol}]
}

// Results is the conformance-results.json a run writes.
type Results struct { //nolint:govet // the members in the results schema's order, which Encode writes
	CorpusVersion string          `json:"corpus_version"`
	Product       Product         `json:"product"`
	Result        string          `json:"result"`
	Totals        Totals          `json:"totals"`
	Fixtures      []FixtureResult `json:"fixtures"`
}

// Product is the product that ran and the language whose renderings it answered.
type Product struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Language string `json:"language"`
}

// Totals is the fixture count by result.
type Totals struct {
	Fixtures int `json:"fixtures"`
	Pass     int `json:"pass"`
	Gap      int `json:"gap"`
	Fail     int `json:"fail"`
	Held     int `json:"held"`
}

// FixtureResult is one fixture's row.
type FixtureResult struct { //nolint:govet // the members in the results schema's order, which Encode writes
	Fixture      string              `json:"fixture"`
	Result       string              `json:"result"`
	Expectations []ExpectationResult `json:"expectations"`
	Unexpected   []Unexpected        `json:"unexpected"`
	Held         int                 `json:"held,omitempty"`
	Message      string              `json:"message,omitempty"`
}

// ExpectationResult is one expectation's row.
type ExpectationResult struct { //nolint:govet // the members in the results schema's order, which Encode writes
	Symbol      string       `json:"symbol"`
	Result      string       `json:"result"`
	Capability  string       `json:"capability,omitempty"`
	Actual      Answer       `json:"actual"`
	Suppression *Suppression `json:"suppression,omitempty"`
	Message     string       `json:"message,omitempty"`
}

// Answer is what the analyzer reported for one expectation, carrying only the
// members the row names, in the expectation file's vocabulary.
type Answer struct {
	Report            string     `json:"report"`
	SymbolKind        string     `json:"symbol_kind,omitempty"`
	Confidence        string     `json:"confidence,omitempty"`
	ReachabilityClass string     `json:"reachability_class,omitempty"`
	LivenessRelation  string     `json:"liveness_relation,omitempty"`
	Fixability        string     `json:"fixability,omitempty"`
	Configurations    []string   `json:"configurations,omitempty"`
	RetainedBy        []string   `json:"retained_by,omitempty"`
	Details           *Details   `json:"details,omitempty"`
	Component         *Component `json:"component,omitempty"`
	Beside            []Beside   `json:"beside,omitempty"`
}

// Suppression is the second phase's outcome for one row.
type Suppression struct {
	Suppressed bool `json:"suppressed"`
	Stale      bool `json:"stale"`
}

// Unexpected is one finding or record no expectation names, by the rendering's path.
type Unexpected struct { //nolint:govet // the members in the results schema's order, which Encode writes
	File   string `json:"file"`
	Line   int    `json:"line"`
	Report string `json:"report"`
}

// Encode renders a results document as the products commit it: two-space
// indentation in the schema's member order and a final newline.
func Encode(results *Results) ([]byte, error) {
	data, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// tally sets the totals and the overall result from the fixture rows: fail when
// any fixture failed, otherwise diagnostic when the run answered a selection or
// no fixture, and pass only for a complete run with no failure.
func (r *Results) tally(selected bool) {
	r.Totals = Totals{Fixtures: len(r.Fixtures)}
	for _, row := range r.Fixtures {
		r.Totals.Held += row.Held
		switch row.Result {
		case Pass:
			r.Totals.Pass++
		case Gap:
			r.Totals.Gap++
		case Fail:
			r.Totals.Fail++
		}
	}
	switch {
	case r.Totals.Fail > 0:
		r.Result = Fail
	case selected || r.Totals.Fixtures == 0:
		r.Result = Diagnostic
	default:
		r.Result = Pass
	}
}

// The ways a results document and the corpus disagree about what was answered.
var (
	ErrFixtureUnanswered     = errors.New("results omit a fixture the corpus selects for the product's language")
	ErrFixtureNotSelected    = errors.New("results answer a fixture the corpus does not select for the product's language")
	ErrUnknownFixture        = errors.New("results name a fixture the corpus does not hold")
	ErrExpectationUnanswered = errors.New("results neither answer the expectation nor declare a gap for it")
	ErrExpectationUnexpected = errors.New("results answer a symbol the fixture does not expect")
	ErrGapUndeclared         = errors.New("results report a gap no declared gap covers")
)

// Unanswered reports every place a results document and the corpus disagree: a
// selected fixture the results omit, an answered fixture the corpus does not
// select or hold, an expectation neither answered nor covered by a declared gap,
// a gap no declared gap covers, and a row for a symbol the fixture does not expect.
func Unanswered(fixtures []Fixture, results *Results, gaps []GapRow) []error {
	answered := make(map[string]*FixtureResult, len(results.Fixtures))
	for i := range results.Fixtures {
		answered[results.Fixtures[i].Fixture] = &results.Fixtures[i]
	}
	var errs []error
	held := map[string]bool{}
	for i := range fixtures {
		doc := &fixtures[i].Expect
		held[doc.Name] = true
		selected := slices.Contains(doc.Languages, results.Product.Language)
		got, ok := answered[doc.Name]
		switch {
		case selected && !ok:
			errs = append(errs, fmt.Errorf("%w: %s, language %q", ErrFixtureUnanswered, doc.Name, results.Product.Language))
		case !selected && ok:
			errs = append(errs, fmt.Errorf("%w: %s lists %v, and the product answered %q", ErrFixtureNotSelected, doc.Name, doc.Languages, results.Product.Language))
		case selected:
			errs = append(errs, answeredFixture(doc, got, gaps)...)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(answered)) {
		if !held[name] {
			errs = append(errs, fmt.Errorf("%w: %q", ErrUnknownFixture, name))
		}
	}
	return errs
}

func answeredFixture(doc *Expectation, got *FixtureResult, gaps []GapRow) []error {
	rows := make(map[string]*ExpectationResult, len(got.Expectations))
	for i := range got.Expectations {
		rows[got.Expectations[i].Symbol] = &got.Expectations[i]
	}
	var errs []error
	for i := range doc.Expect {
		want := &doc.Expect[i]
		row, answered := rows[want.Symbol]
		delete(rows, want.Symbol)
		covered := declaredCapabilities(gaps, doc.Name, want)
		switch {
		case !answered && len(covered) == 0:
			errs = append(errs, fmt.Errorf("%w: %s %s reports %s", ErrExpectationUnanswered, doc.Name, want.Symbol, want.Report))
		case answered && row.Result == Gap && !slices.Contains(covered, row.Capability):
			errs = append(errs, fmt.Errorf("%w: %s %s claims capability %q, and the declared gaps cover %v", ErrGapUndeclared, doc.Name, want.Symbol, row.Capability, covered))
		}
	}
	for _, symbol := range slices.Sorted(maps.Keys(rows)) {
		errs = append(errs, fmt.Errorf("%w: %s %s", ErrExpectationUnexpected, doc.Name, symbol))
	}
	return errs
}

// declaredCapabilities is the capability a declared gap names for one
// expectation of one fixture, the code of that code row, or none.
func declaredCapabilities(gaps []GapRow, fixture string, want *Row) []string {
	for _, gap := range gaps {
		if gap.Fixture == fixture && gap.Symbol == want.Symbol && gap.Capability == want.Report && want.Report != ReportNone {
			return []string{gap.Capability}
		}
	}
	return nil
}
