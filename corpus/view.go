package corpus

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/cplieger/deadset-spec/v8/facts"
	"github.com/cplieger/deadset-spec/v8/vocab"
)

// judgedAt is the minimum every fixture's first analysis runs under: every
// finding is reported, so a false finding the default would withhold fails.
const judgedAt = string(vocab.Possible)

// defaultMinimum is analysis.min_confidence's default, the view a fixture
// without reported_at is also run in.
const defaultMinimum = string(vocab.Probable)

// classRank orders the reachability classes from the lowest.
var classRank = map[string]int{string(vocab.Possible): 0, string(vocab.Probable): 1, string(vocab.Certain): 2}

// viewMinimum is the minimum of the fixture's threshold run and whether one
// runs: the default where reported_at is absent, reported_at where it names a
// class above possible, and none where it names possible.
func viewMinimum(expect *Expectation) (minimum string, runs bool) {
	switch expect.ReportedAt {
	case "":
		return "", true
	case judgedAt:
		return "", false
	default:
		return expect.ReportedAt, true
	}
}

// findingKey is one finding as two phases are compared: its code, its subject,
// its position to the column and its confidence.
type findingKey struct {
	Code       string `json:"code"`
	Ref        string `json:"ref"`
	File       string `json:"file"`
	Confidence string `json:"confidence"`
	Line       int    `json:"line"`
	Column     int    `json:"column"`
}

func keyOf(f *wireFinding) findingKey {
	return findingKey{Code: f.Code, Ref: f.Symbol.Ref, File: path.Join(TargetDir, f.Position.Path), Line: f.Position.Line, Column: f.Position.Column, Confidence: f.Confidence}
}

func (k findingKey) String() string {
	return fmt.Sprintf("%s %s at %s:%d:%d (%s)", k.Code, k.Ref, k.File, k.Line, k.Column, k.Confidence)
}

// viewOf is the findings a run under the minimum reports, derived from the
// possible run's: each finding at or above it. A withheld root withholds its
// component whole (contract/config.schema.json analysis.min_confidence), but
// every finding of a component carries the component's one confidence but those
// the possible of production code only tests use lowers
// (grammar/analysis/confidence.md confidence.28), so a finding at or above the
// minimum is in a component no withheld root takes, and one below it is
// withheld whatever takes it.
func viewOf(findings []wireFinding, minimum string) []findingKey {
	var kept []findingKey
	for i := range findings {
		if classRank[findings[i].Confidence] >= classRank[minimum] {
			kept = append(kept, keyOf(&findings[i]))
		}
	}
	return kept
}

// keysOf is every finding's key.
func keysOf(findings []wireFinding) []findingKey {
	keys := make([]findingKey, 0, len(findings))
	for i := range findings {
		keys = append(keys, keyOf(&findings[i]))
	}
	return keys
}

// multisetDifference is how two lists of keys differ as multisets, in one line,
// or "".
func multisetDifference[K comparable](want, got []K, name func(K) string) string {
	counts := map[K]int{}
	for _, k := range want {
		counts[k]++
	}
	for _, k := range got {
		counts[k]--
	}
	var missing, extra []string
	for _, k := range slices.SortedFunc(maps.Keys(counts), func(a, b K) int { return strings.Compare(name(a), name(b)) }) {
		for n := counts[k]; n > 0; n-- {
			missing = append(missing, name(k))
		}
		for n := counts[k]; n < 0; n++ {
			extra = append(extra, name(k))
		}
	}
	var held []string
	if len(missing) > 0 {
		held = append(held, "missing "+strings.Join(missing, ", "))
	}
	if len(extra) > 0 {
		held = append(held, "extra "+strings.Join(extra, ", "))
	}
	return strings.Join(held, "; ")
}

// viewDifference is how the threshold run's findings differ from the possible
// run's at that minimum, or "".
func viewDifference(first, view *wireReport, minimum string) string {
	shown := minimum
	if minimum == "" {
		minimum, shown = defaultMinimum, "the default"
	}
	difference := multisetDifference(viewOf(first.Findings, minimum), keysOf(view.Findings), findingKey.String)
	if difference == "" {
		return ""
	}
	return fmt.Sprintf("the run under %s reports other findings than the run at possible shows at or above %s: %s", shown, minimum, difference)
}

// recordKey is one stale-suppression record as two phases are compared: its
// mechanism, the entry it names and its position.
type recordKey struct {
	Mechanism string    `json:"mechanism"`
	Entry     wireEntry `json:"entry"`
	File      string    `json:"file"`
	Line      int       `json:"line"`
	Column    int       `json:"column"`
}

func recordKeyOf(r *wireStale) recordKey {
	return recordKey{Mechanism: r.Mechanism, Entry: r.Entry, File: path.Join(TargetDir, r.Position.Path), Line: r.Position.Line, Column: r.Position.Column}
}

func (k recordKey) String() string {
	return fmt.Sprintf("%s record %s %s %s at %s:%d:%d", k.Mechanism, k.Entry.Code, k.Entry.Symbol, k.Entry.Path, k.File, k.Line, k.Column)
}

// binds reports whether an ignore entry binds a finding: the same code, the
// finding's subject reference and its path, as contract/grammar/suppression.md
// binds an entry.
func (e *ignoreEntry) binds(f *wireFinding) bool {
	return f.Code == e.Code && f.Symbol.Ref == e.Symbol && f.Position.Path == e.Path
}

// isolated reports whether no entry can change liveness: none names a code whose
// subject is a declaration, so none marks a symbol live, and none moves another
// finding or record.
func isolated(entries []ignoreEntry) bool {
	return !slices.ContainsFunc(entries, func(e ignoreEntry) bool {
		return vocab.Code(e.Code).Subject() == vocab.SubjectDeclaration
	})
}

// phaseDifference is how the second analysis departs from the first beyond the
// rows' own entries, or "": every stale record the fixture wrote survives by
// entry and site, and where no entry can change liveness the second report is
// the first less the findings the entries bind, record for record.
func phaseDifference(first, second *wireReport, entries []ignoreEntry) string {
	var held []string
	before := make([]recordKey, 0, len(first.StaleSuppressions))
	after := make([]recordKey, 0, len(second.StaleSuppressions))
	for i := range first.StaleSuppressions {
		before = append(before, recordKeyOf(&first.StaleSuppressions[i]))
	}
	for i := range second.StaleSuppressions {
		after = append(after, recordKeyOf(&second.StaleSuppressions[i]))
	}
	for _, record := range before {
		if !slices.Contains(after, record) {
			held = append(held, fmt.Sprintf("the %s the fixture wrote is gone after the suppression phase", record))
		}
	}
	if isolated(entries) {
		var left []findingKey
		for i := range first.Findings {
			if !slices.ContainsFunc(entries, func(e ignoreEntry) bool { return e.binds(&first.Findings[i]) }) {
				left = append(left, keyOf(&first.Findings[i]))
			}
		}
		if difference := multisetDifference(left, keysOf(second.Findings), findingKey.String); difference != "" {
			held = append(held, "the second analysis reports other findings than the first less those its entries bind: "+difference)
		}
		if difference := multisetDifference(before, after, recordKey.String); difference != "" {
			held = append(held, "the second analysis reports other stale records than the first: "+difference)
		}
	}
	return strings.Join(held, "; ")
}

// HeldRow is one known false finding a product declares: a finding the
// product's last tagged release already published, frozen to what it measured,
// with the ledger entry that tracks its fix. The run counts exactly that
// finding as expected.
type HeldRow struct {
	Fixture    string `json:"fixture"`
	Symbol     string `json:"symbol"`
	Code       string `json:"code"`
	Confidence string `json:"confidence"`
	File       string `json:"file"`
	Ledger     string `json:"ledger"`
	Line       int    `json:"line"`
}

func (h *HeldRow) matches(f *wireFinding) bool {
	return f.Code == h.Code && f.Symbol.Ref == h.Symbol && f.Confidence == h.Confidence &&
		path.Join(TargetDir, f.Position.Path) == h.File && f.Position.Line == h.Line
}

// withoutHeld is the report less every finding a held row of the fixture
// matches, one finding per row, and why a held row matched none, or "".
func withoutHeld(report *wireReport, rows []HeldRow) (kept *wireReport, matched int, message string) {
	if len(rows) == 0 {
		return report, 0, ""
	}
	held := *report
	held.Findings = slices.Clone(report.Findings)
	var missing []string
	for i := range rows {
		j := slices.IndexFunc(held.Findings, func(f wireFinding) bool { return rows[i].matches(&f) })
		if j < 0 {
			missing = append(missing, fmt.Sprintf("%s %s at %s:%d (%s)", rows[i].Code, rows[i].Symbol, rows[i].File, rows[i].Line, rows[i].Confidence))
			continue
		}
		held.Findings = slices.Delete(held.Findings, j, j+1)
	}
	if len(missing) > 0 {
		message = "the held findings " + strings.Join(missing, ", ") + " no longer appear, so the product removes them from its held list"
	}
	return &held, len(rows) - len(missing), message
}

// heldBy is the held rows of each fixture, refusing a row of a fixture the
// corpus does not hold for the language, one with no ledger entry, and a row
// declared twice.
func heldBy(rows []HeldRow, load func(name string) (*Fixture, error), language string) (map[string][]HeldRow, error) {
	byFixture := map[string][]HeldRow{}
	for _, row := range rows {
		fixture, err := load(row.Fixture)
		switch {
		case err != nil:
			return nil, fmt.Errorf("held finding in %s: no fixture of that name: %w", row.Fixture, err)
		case !slices.Contains(fixture.Expect.Languages, language):
			return nil, fmt.Errorf("held finding in %s: the fixture lists no %s rendering", row.Fixture, language)
		case strings.TrimSpace(row.Ledger) == "":
			return nil, fmt.Errorf("held finding %s %s in %s names no ledger entry", row.Code, row.Symbol, row.Fixture)
		case slices.Contains(byFixture[row.Fixture], row):
			return nil, fmt.Errorf("held finding %s %s in %s is declared twice", row.Code, row.Symbol, row.Fixture)
		}
		byFixture[row.Fixture] = append(byFixture[row.Fixture], row)
	}
	return byFixture, nil
}

// factsViewOf is the facts document a run under the minimum publishes, derived
// from the possible run's: each binding as it is, but a schema record dead with
// a finding below the minimum, which is published live with no finding
// (grammar/analysis/schemas.md schemas.20), each binding spelled as its JSON.
func factsViewOf(doc *facts.Document, minimum string) ([]string, error) {
	spelled := make([]string, 0, len(doc.Bindings))
	for i := range doc.Bindings {
		binding := doc.Bindings[i]
		if binding.Role == facts.RoleSchema && binding.State == facts.StateDead && binding.Finding != nil &&
			classRank[string(binding.Finding.Confidence)] < classRank[minimum] {
			binding.State, binding.Finding = facts.StateLive, nil
		}
		data, err := json.Marshal(&binding)
		if err != nil {
			return nil, err
		}
		spelled = append(spelled, string(data))
	}
	return spelled, nil
}

// factsViewDifference is how the threshold run's facts document differs from
// the one the possible run's implies at that minimum, or "". A fixture naming
// no facts has neither document and compares nothing.
func factsViewDifference(first, view *facts.Document, minimum string) string {
	if first == nil && view == nil {
		return ""
	}
	if first == nil || view == nil {
		return "the run under the minimum and the run at possible do not both write a facts document"
	}
	if minimum == "" {
		minimum = defaultMinimum
	}
	want, err := factsViewOf(first, minimum)
	if err != nil {
		return err.Error()
	}
	got, err := factsViewOf(view, string(vocab.Possible))
	if err != nil {
		return err.Error()
	}
	var held []string
	if difference := multisetDifference(want, got, func(s string) string { return s }); difference != "" {
		held = append(held, "bindings: "+difference)
	}
	if first.Evaluated != view.Evaluated {
		held = append(held, fmt.Sprintf("evaluated %t at possible and %t under the minimum", first.Evaluated, view.Evaluated))
	}
	if difference := multisetDifference(generatedSpellings(first.Generated), generatedSpellings(view.Generated), func(s string) string { return s }); difference != "" {
		held = append(held, "generated: "+difference)
	}
	if len(held) == 0 {
		return ""
	}
	return "the facts the run under the minimum publishes differ from those the run at possible shows there: " + strings.Join(held, "; ")
}
